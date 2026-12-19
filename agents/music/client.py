"""Async NATS client for the music service's read-only Subsonic surface.

One request per Subsonic call over ``seraph.music.subsonic`` with the turn's ``userId`` and
``client = "seraph-agent"``, never a client-supplied one. The client allows only the read-only
methods of ``specs/003-helpful-chat-agent/contracts/nats.md`` and raises before sending anything
outside them (SC-004: no conversation changes the player's state or any playlist). Subsonic error
70 (not found) becomes :class:`SubsonicNotFound`, whose message is the tool contract's
``not found``. Trace context is propagated on every hop like ``chat.gallery_client`` does.
"""

from __future__ import annotations

import json
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from typing import Any

from fileprovider.trace_context import inject_trace_context

MUSIC_SUBSONIC_TOPIC = "seraph.music.subsonic"

# The Subsonic client identifier the agents send; the music service uses it for the
# protocol version and feature set.
AGENT_CLIENT_ID = "seraph-agent"

# The read-only allowlist from contracts/nats.md. Everything else (scrobble, star,
# createPlaylist, updatePlaylist, setRating, ...) raises before anything is sent.
ALLOWED_METHODS = frozenset(
    {
        "getMusicFolders",
        "search3",
        "getArtist",
        "getAlbum",
        "getSong",
        "getPlaylists",
        "getPlaylist",
    }
)

# Subsonic's "everything else not found" code, mapped to the tool contract's message.
SUBSONIC_NOT_FOUND = 70

DEFAULT_TIMEOUT = 30.0


class MusicNotAllowed(ValueError):
    """The method is outside the read-only allowlist in contracts/nats.md (SC-004)."""

    def __init__(self, method: str) -> None:
        super().__init__(f"music method '{method}' is not allowed")
        self.method = method


class SubsonicNotFound(RuntimeError):
    """The music service answered Subsonic error 70; the tool contract's message is ``not found``."""

    def __init__(self) -> None:
        super().__init__("not found")


class MusicError(RuntimeError):
    """Any other Subsonic error from the music service."""


@dataclass(frozen=True)
class MusicFolder:
    """One of the user's Music Folders."""

    id: str
    name: str = ""


@dataclass(frozen=True)
class Track:
    """One song (a ``song``/``entry`` in the Subsonic payload). ``name`` is its title."""

    id: str
    name: str
    artist: str = ""
    album: str = ""
    album_id: str = ""
    duration: int = 0
    track_number: int = 0
    year: int = 0


@dataclass(frozen=True)
class Album:
    """One album, with its songs when the call returned them."""

    id: str
    name: str
    artist: str = ""
    year: int = 0
    track_count: int = 0
    duration: int = 0
    tracks: list[Track] = field(default_factory=list)


@dataclass(frozen=True)
class Artist:
    """One artist, with its albums when the call returned them."""

    id: str
    name: str
    album_count: int = 0
    albums: list[Album] = field(default_factory=list)


@dataclass(frozen=True)
class Playlist:
    """One playlist, with its entries when the call returned them."""

    id: str
    name: str
    song_count: int = 0
    tracks: list[Track] = field(default_factory=list)


@dataclass(frozen=True)
class SearchResult:
    """The artist, album and track groups of one ``search3`` call."""

    artists: list[Artist] = field(default_factory=list)
    albums: list[Album] = field(default_factory=list)
    tracks: list[Track] = field(default_factory=list)


def _text(entry: Mapping[str, Any], *keys: str) -> str:
    """The first non-empty string among ``keys``; gonic spells some names differently per method."""
    for key in keys:
        value = entry.get(key)
        if isinstance(value, str) and value:
            return value
    return ""


def _int(entry: Mapping[str, Any], key: str) -> int:
    value = entry.get(key)
    return int(value) if isinstance(value, (int, float)) else 0


def _parse_track(entry: Mapping[str, Any]) -> Track:
    return Track(
        id=str(entry.get("id") or ""),
        name=_text(entry, "title", "name"),
        artist=_text(entry, "artist", "displayArtist"),
        album=_text(entry, "album"),
        album_id=str(entry.get("albumId") or ""),
        duration=_int(entry, "duration"),
        track_number=_int(entry, "track"),
        year=_int(entry, "year"),
    )


def _parse_album(entry: Mapping[str, Any]) -> Album:
    return Album(
        id=str(entry.get("id") or ""),
        name=_text(entry, "name", "title", "album"),
        artist=_text(entry, "artist", "displayArtist"),
        year=_int(entry, "year"),
        track_count=_int(entry, "songCount"),
        duration=_int(entry, "duration"),
        tracks=[_parse_track(item) for item in entry.get("song") or []],
    )


def _parse_artist(entry: Mapping[str, Any]) -> Artist:
    return Artist(
        id=str(entry.get("id") or ""),
        name=_text(entry, "name"),
        album_count=_int(entry, "albumCount"),
        albums=[_parse_album(item) for item in entry.get("album") or []],
    )


def _parse_playlist(entry: Mapping[str, Any]) -> Playlist:
    return Playlist(
        id=str(entry.get("id") or ""),
        name=_text(entry, "name"),
        song_count=_int(entry, "songCount"),
        tracks=[_parse_track(item) for item in entry.get("entry") or []],
    )


class MusicClient:
    """JSON request/reply client for ``seraph.music.subsonic``, read-only by construction."""

    def __init__(self, nc: Any, timeout: float = DEFAULT_TIMEOUT) -> None:
        self._nc = nc
        self._timeout = timeout

    async def call(
        self,
        user_id: str,
        method: str,
        params: Mapping[str, str | Sequence[str]] | None = None,
    ) -> dict[str, Any]:
        """One Subsonic call, returning the response ``body`` (the payload dict).

        Raises :class:`MusicNotAllowed` before anything is sent when ``method`` is outside
        :data:`ALLOWED_METHODS`; scalar param values are wrapped into the multi-valued
        ``map[string][]string`` of the wire format.
        """
        if method not in ALLOWED_METHODS:
            raise MusicNotAllowed(method)
        payload = {
            "userId": user_id,
            "client": AGENT_CLIENT_ID,
            "method": method,
            "params": {
                key: [value] if isinstance(value, str) else list(value) for key, value in (params or {}).items()
            },
        }
        msg = await self._nc.request(
            MUSIC_SUBSONIC_TOPIC,
            json.dumps(payload).encode("utf-8"),
            timeout=self._timeout,
            headers=inject_trace_context({}),
        )
        response: dict[str, Any] = json.loads(msg.data.decode("utf-8"))
        error = response.get("error")
        if isinstance(error, Mapping) and error:
            code = int(error.get("code") or 0)
            if code == SUBSONIC_NOT_FOUND:
                raise SubsonicNotFound()
            raise MusicError(f"subsonic {method} failed: {error.get('message')} (code {code})")
        body = response.get("body")
        return body if isinstance(body, dict) else {}

    async def get_music_folders(self, user_id: str) -> list[MusicFolder]:
        """The user's Music Folders; empty means no music library is set up."""
        body = await self.call(user_id, "getMusicFolders")
        folders = body.get("musicFolders")
        entries = folders.get("musicFolder") if isinstance(folders, Mapping) else None
        return [
            MusicFolder(id=str(entry.get("id") or ""), name=_text(entry, "name"))
            for entry in entries or []
            if isinstance(entry, Mapping)
        ]

    async def search3(self, user_id: str, query: str) -> SearchResult:
        """Search artists, albums and tracks by words from their names."""
        body = await self.call(user_id, "search3", {"query": query})
        result = body.get("searchResult3")
        if not isinstance(result, Mapping):
            return SearchResult()
        return SearchResult(
            artists=[_parse_artist(entry) for entry in result.get("artist") or [] if isinstance(entry, Mapping)],
            albums=[_parse_album(entry) for entry in result.get("album") or [] if isinstance(entry, Mapping)],
            tracks=[_parse_track(entry) for entry in result.get("song") or [] if isinstance(entry, Mapping)],
        )

    async def get_artist(self, user_id: str, artist_id: str) -> Artist | None:
        """One artist with its albums; ``None`` when the payload carries no artist."""
        body = await self.call(user_id, "getArtist", {"id": artist_id})
        entry = body.get("artist")
        return _parse_artist(entry) if isinstance(entry, Mapping) else None

    async def get_album(self, user_id: str, album_id: str) -> Album | None:
        """One album with its songs; ``None`` when the payload carries no album."""
        body = await self.call(user_id, "getAlbum", {"id": album_id})
        entry = body.get("album")
        return _parse_album(entry) if isinstance(entry, Mapping) else None

    async def get_song(self, user_id: str, song_id: str) -> Track | None:
        """One song; ``None`` when the payload carries no song."""
        body = await self.call(user_id, "getSong", {"id": song_id})
        entry = body.get("song")
        return _parse_track(entry) if isinstance(entry, Mapping) else None

    async def get_playlists(self, user_id: str) -> list[Playlist]:
        """The user's playlists."""
        body = await self.call(user_id, "getPlaylists")
        playlists = body.get("playlists")
        entries = playlists.get("playlist") if isinstance(playlists, Mapping) else None
        return [
            _parse_playlist(entry)
            for entry in entries or []
            if isinstance(entry, Mapping)
        ]

    async def get_playlist(self, user_id: str, playlist_id: str) -> Playlist | None:
        """One playlist with its entries; ``None`` when the payload carries no playlist."""
        body = await self.call(user_id, "getPlaylist", {"id": playlist_id})
        entry = body.get("playlist")
        return _parse_playlist(entry) if isinstance(entry, Mapping) else None
