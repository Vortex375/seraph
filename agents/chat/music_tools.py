"""The read-only music tools (US3, ``specs/003-helpful-chat-agent/contracts/agent-tools.md`` Music).

Every returned item carries a ``ref`` and the same item is added to ``ctx.deps.links`` as an
Agent Link: album, track (``context_id`` = its album id, the page a track link opens) and
playlist. Artists carry their id for ``artist_albums`` but no link. There is no tool that plays,
queues, stars, rates or edits: the ``MusicClient`` refuses any Subsonic method outside the
nats.md allowlist (SC-004), and the prompt tells the model to link the item instead.
"""

from __future__ import annotations

from typing import Any

from pydantic_ai import RunContext, ToolFailed

from chat.links import AgentLink, LinkCollector
from chat.tools import ChatDeps, _errors_to_model
from music.client import Album, MusicClient, Playlist, Track

# The contract caps each result kind of search_music at 20 items.
MAX_ITEMS = 20


async def _require_library(ctx: RunContext[ChatDeps]) -> MusicClient:
    """The music client, once the user's Music Folders prove a library is set up."""
    client = ctx.deps.music_library()
    folders = await client.get_music_folders(user_id=ctx.deps.user_id)
    if not folders:
        raise ToolFailed("no music library is set up")
    return client


def _album_item(collector: LinkCollector, album: Album) -> dict[str, Any]:
    """The album's Music item with its album link ref; only the fields the kind has."""
    ref = collector.add(AgentLink(kind="album", target_id=album.id, label=album.name))
    item: dict[str, Any] = {"ref": ref, "kind": "album", "id": album.id, "name": album.name}
    if album.artist:
        item["artist"] = album.artist
    if album.year:
        item["year"] = album.year
    item["track_count"] = album.track_count
    return item


def _track_item(collector: LinkCollector, track: Track) -> dict[str, Any]:
    """The track's Music item with its track link ref; the link opens the track's album page."""
    ref = collector.add(
        AgentLink(kind="track", target_id=track.id, context_id=track.album_id or None, label=track.name)
    )
    item: dict[str, Any] = {"ref": ref, "kind": "track", "id": track.id, "name": track.name}
    if track.artist:
        item["artist"] = track.artist
    if track.album:
        item["album"] = track.album
    if track.year:
        item["year"] = track.year
    if track.duration:
        item["duration"] = track.duration
    return item


def _playlist_item(collector: LinkCollector, playlist: Playlist) -> dict[str, Any]:
    """The playlist's Music item with its playlist link ref."""
    ref = collector.add(AgentLink(kind="playlist", target_id=playlist.id, label=playlist.name))
    return {"ref": ref, "kind": "playlist", "id": playlist.id, "name": playlist.name, "track_count": playlist.song_count}


async def search_music(ctx: RunContext[ChatDeps], query: str) -> Any:
    """Search the user's music library for artists, albums and tracks by words from their names; up to 20 of each.

    Use when the user names music they want to find: an artist, an album or words from a song title.
    Do not use to play anything; there is no playback tool, link the item instead.

    Args:
        query: Words from the artist, album or track name.
    """
    client = await _require_library(ctx)
    result = await client.search3(user_id=ctx.deps.user_id, query=query)
    return {
        "artists": [{"id": artist.id, "name": artist.name} for artist in result.artists[:MAX_ITEMS]],
        "albums": [_album_item(ctx.deps.links, album) for album in result.albums[:MAX_ITEMS]],
        "tracks": [_track_item(ctx.deps.links, track) for track in result.tracks[:MAX_ITEMS]],
    }


async def artist_albums(ctx: RunContext[ChatDeps], artist_id: str) -> Any:
    """List one artist's albums from the library.

    Use after search_music when the user asks which albums an artist they found has.
    Do not use to find the artist or tracks first; use search_music.

    Args:
        artist_id: The artist's id from search_music.
    """
    client = await _require_library(ctx)
    artist = await client.get_artist(user_id=ctx.deps.user_id, artist_id=artist_id)
    if artist is None:
        raise ToolFailed("not found")
    return [_album_item(ctx.deps.links, album) for album in artist.albums]


async def album_tracks(ctx: RunContext[ChatDeps], album_id: str) -> Any:
    """Get one album with its tracks.

    Use when the user asks what an album contains, given the album or one of its search_music results.
    Do not use to find albums; use search_music.

    Args:
        album_id: The album's id from search_music or artist_albums.
    """
    client = await _require_library(ctx)
    album = await client.get_album(user_id=ctx.deps.user_id, album_id=album_id)
    if album is None:
        raise ToolFailed("not found")
    return {
        "album": _album_item(ctx.deps.links, album),
        "tracks": [_track_item(ctx.deps.links, track) for track in album.tracks],
    }


async def list_playlists(ctx: RunContext[ChatDeps]) -> Any:
    """List the user's playlists in the music library.

    Use when the user asks which playlists they have, or names a playlist to look up.
    Do not use for the tracks of one playlist; use playlist_tracks.
    """
    client = await _require_library(ctx)
    playlists = await client.get_playlists(user_id=ctx.deps.user_id)
    return [_playlist_item(ctx.deps.links, playlist) for playlist in playlists]


async def playlist_tracks(ctx: RunContext[ChatDeps], playlist_id: str) -> Any:
    """List the tracks of one playlist.

    Use when the user asks for the contents of a playlist, given the playlist or a list_playlists result.
    Do not use to list playlists; use list_playlists.

    Args:
        playlist_id: The playlist's id from list_playlists.
    """
    client = await _require_library(ctx)
    playlist = await client.get_playlist(user_id=ctx.deps.user_id, playlist_id=playlist_id)
    if playlist is None:
        raise ToolFailed("not found")
    return {
        "playlist": _playlist_item(ctx.deps.links, playlist),
        "tracks": [_track_item(ctx.deps.links, track) for track in playlist.tracks],
    }


MUSIC_TOOLS: list[Any] = [
    _errors_to_model(tool)
    for tool in (search_music, artist_albums, album_tracks, list_playlists, playlist_tracks)
]
