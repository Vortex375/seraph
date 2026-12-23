"""Test doubles shared by the chat tests."""

from collections.abc import AsyncIterator, Mapping, Sequence
from typing import Any

from pydantic_ai import ModelMessage, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall

from chat.gallery_client import GalleryHit, GalleryPerson, GalleryPlace
from chat.search_client import SearchFileHit
from music.client import Album, Artist, MusicClient, MusicFolder, Playlist, SearchResult, Track
from retrieval.repository import RetrievalResult
from spaces.access import SpaceScope
from spaces.client import NoSpaceAccess, ResolvedSpace


SPEC_CITATION = {
    "provider_id": "space-a",
    "path": "/team/spec.md",
    "label": "/team/spec.md",
    "kind": "file",
    "target_id": None,
    "context_id": None,
    "ref": "L1",
}


async def search_then_answer(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
    """Call the knowledge tool once, then answer in two chunks."""
    del info
    if not any(isinstance(part, ToolReturnPart) for message in messages for part in message.parts):
        yield {0: DeltaToolCall(name="search_knowledge_base", json_args='{"query": "launch"}')}
        return
    yield "July "
    yield "first"


class StubRetrieval:
    """Returns one fixed chunk for every query; ``results`` can be replaced per test."""

    def __init__(self) -> None:
        self.results = [
            RetrievalResult(
                chunk_id="chunk-1",
                document_id="doc-1",
                provider_id="provider-a",
                path="/team/spec.md",
                content="The launch date is 2026-07-01.",
                score=0.9,
                chunk_index=0,
                total_chunks=1,
            )
        ]

    async def retrieve(self, query: str, scopes: list[SpaceScope], limit: int = 5) -> list[RetrievalResult]:
        return self.results


class StubSpaces:
    """Spaces double: knowledge scopes plus Space-coordinate resolution (US1 file tools)."""

    def __init__(
        self, scopes: list[SpaceScope] | None = None, spaces: dict[str, ResolvedSpace] | None = None
    ) -> None:
        self.scopes = scopes or [SpaceScope(space="space-a", provider_id="provider-a", path_prefix="/")]
        self.spaces = spaces or {}
        self.resolve_calls: list[tuple[str, str]] = []

    async def get_scopes_for_user(self, user_id: str) -> list[SpaceScope]:
        return self.scopes

    async def resolve(self, user_id: str, space: str) -> ResolvedSpace:
        self.resolve_calls.append((user_id, space))
        resolved = self.spaces.get(space)
        if resolved is None:
            raise NoSpaceAccess(space)
        return resolved

    async def list_space_names(self, user_id: str) -> list[str]:
        del user_id
        return sorted(self.spaces)


class StubFile:
    """File handle double: yields ``payload`` once, then end of file."""

    def __init__(self, payload: bytes = b"") -> None:
        self._payload = payload
        self._done = False

    async def read(self, size: int) -> bytes:
        del size
        if self._done:
            return b""
        self._done = True
        return self._payload

    async def close(self) -> None:
        return None


class StubDirHandle:
    """Directory handle double: returns the configured entries."""

    def __init__(self, entries: list[Any]) -> None:
        self._entries = entries

    async def readdir(self, count: int) -> list[Any]:
        del count
        return self._entries

    async def close(self) -> None:
        return None


def make_file_info(name: str, size: int, mod_time: int, is_dir: bool) -> Any:
    return type("Info", (), {"name": name, "size": size, "mod_time": mod_time, "is_dir": is_dir})()


class StubFileProvider:
    """File provider double keyed by provider-space path: ``paths`` for stat, ``dirs`` for readdir,
    ``files`` for readable handles; ``stat_calls`` records every stat."""

    def __init__(
        self,
        paths: dict[str, Any] | None = None,
        dirs: dict[str, list[Any]] | None = None,
        files: dict[str, StubFile] | None = None,
    ) -> None:
        self._paths = paths or {}
        self._dirs = dirs or {}
        self._files = files or {}
        self.stat_calls: list[str] = []

    async def stat(self, path: str):
        self.stat_calls.append(path)
        info = self._paths.get(path)
        if info is None:
            raise FileNotFoundError(path)
        return info

    async def open_file(self, path: str, flag: int, perm: int):
        del flag, perm
        if path in self._dirs:
            return StubDirHandle(self._dirs[path])
        handle = self._files.get(path)
        if handle is None:
            raise FileNotFoundError(path)
        return handle


class StubSearchClient:
    """Search client double returning the configured hits."""

    def __init__(self, hits: list[SearchFileHit] | None = None) -> None:
        self.hits = hits or []
        self.calls: list[tuple[str, str]] = []

    async def search_files(self, *, user_id: str, query: str) -> list[SearchFileHit]:
        self.calls.append((user_id, query))
        return self.hits


class FakeGalleryClient:
    """Stand-in for :class:`chat.gallery_client.GalleryClient`.

        Returns the configured people, places, tags and search hits and records
    every call; set ``error`` to make every method raise it (e.g.
        ``GalleryAiUnavailable``).
    """

    def __init__(
        self,
        people: list[GalleryPerson] | None = None,
        places: list[GalleryPlace] | None = None,
        hits: list[GalleryHit] | None = None,
        tags: list[str] | None = None,
        error: Exception | None = None,
    ) -> None:
        self.people_result = list(people or [])
        self.places_result = list(places or [])
        self.search_result = list(hits or [])
        self.tags_result = list(tags or [])
        self.error = error
        self.people_calls: list[str] = []
        self.places_calls: list[str] = []
        self.tags_calls: list[str] = []
        self.search_calls: list[dict[str, Any]] = []

    async def people(self, user_id: str) -> list[GalleryPerson]:
        self.people_calls.append(user_id)
        if self.error is not None:
            raise self.error
        return self.people_result

    async def places(self, user_id: str) -> list[GalleryPlace]:
        self.places_calls.append(user_id)
        if self.error is not None:
            raise self.error
        return self.places_result

    async def tags(self, user_id: str) -> list[str]:
        self.tags_calls.append(user_id)
        if self.error is not None:
            raise self.error
        return self.tags_result

    async def search(
        self,
        user_id: str,
        *,
        text: str = "",
        tag: str = "",
        person_ids: Sequence[str] | None = None,
        place: Mapping[str, Any] | None = None,
        captured_from: str | None = None,
        captured_to: str | None = None,
        utc_offset: int = 0,
        limit: int = 50,
    ) -> list[GalleryHit]:
        self.search_calls.append(
            {
                "user_id": user_id,
                "text": text,
                "tag": tag,
                "person_ids": list(person_ids or []),
                "place": dict(place) if place is not None else None,
                "captured_from": captured_from,
                "captured_to": captured_to,
                "utc_offset": utc_offset,
                "limit": limit,
            }
        )
        if self.error is not None:
            raise self.error
        return self.search_result[:limit]


class FakeMusicClient(MusicClient):
    """Stand-in for :class:`music.client.MusicClient` for the music tool tests.

    Returns the configured results, records every call as ``(method, user_id, argument)``, and
    raises ``error`` from every method when it is set (e.g. ``SubsonicNotFound``). It never
    touches NATS.
    """

    def __init__(
        self,
        folders: Sequence[MusicFolder] | None = None,
        search: SearchResult | None = None,
        artist: Artist | None = None,
        album: Album | None = None,
        song: Track | None = None,
        playlists: Sequence[Playlist] | None = None,
        playlist: Playlist | None = None,
        error: Exception | None = None,
    ) -> None:
        self.folders = list(folders or [])
        self.search = search if search is not None else SearchResult()
        self.artist = artist
        self.album = album
        self.song = song
        self.playlists = list(playlists or [])
        self.playlist = playlist
        self.error = error
        self.calls: list[tuple[str, str, Any]] = []

    async def _record(self, method: str, user_id: str, argument: Any = None) -> None:
        self.calls.append((method, user_id, argument))
        if self.error is not None:
            raise self.error

    async def get_music_folders(self, user_id: str) -> list[MusicFolder]:
        await self._record("getMusicFolders", user_id)
        return self.folders

    async def search3(self, user_id: str, query: str) -> SearchResult:
        await self._record("search3", user_id, query)
        return self.search

    async def get_artist(self, user_id: str, artist_id: str) -> Artist | None:
        await self._record("getArtist", user_id, artist_id)
        return self.artist

    async def get_album(self, user_id: str, album_id: str) -> Album | None:
        await self._record("getAlbum", user_id, album_id)
        return self.album

    async def get_song(self, user_id: str, song_id: str) -> Track | None:
        await self._record("getSong", user_id, song_id)
        return self.song

    async def get_playlists(self, user_id: str) -> list[Playlist]:
        await self._record("getPlaylists", user_id)
        return self.playlists

    async def get_playlist(self, user_id: str, playlist_id: str) -> Playlist | None:
        await self._record("getPlaylist", user_id, playlist_id)
        return self.playlist

