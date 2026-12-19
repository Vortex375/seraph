"""Wire-level tests for the agents' read-only music NATS client (T020, contracts/nats.md).

The client sends ``seraph.music.subsonic`` with the turn's ``userId`` and ``client = "seraph-agent"``;
any Subsonic method outside the allowlist raises before anything is sent (SC-004), and Subsonic
error 70 becomes ``not found``.
"""

from __future__ import annotations

import json
from typing import Any

import pytest

from music.client import (
    AGENT_CLIENT_ID,
    ALLOWED_METHODS,
    MUSIC_SUBSONIC_TOPIC,
    MusicClient,
    MusicError,
    MusicNotAllowed,
    SubsonicNotFound,
)


class StubMsg:
    def __init__(self, data: dict[str, Any]) -> None:
        self.data = json.dumps(data).encode("utf-8")


class StubNats:
    """Records every request and replies with the configured response."""

    def __init__(self, response: dict[str, Any]) -> None:
        self.response = response
        self.calls: list[tuple[str, dict[str, Any], float, dict[str, str]]] = []

    async def request(self, subject: str, payload: bytes, timeout: float, headers: dict[str, str]) -> StubMsg:
        self.calls.append((subject, json.loads(payload.decode("utf-8")), timeout, headers))
        return StubMsg(self.response)


@pytest.mark.asyncio
async def test_call_sends_the_topic_with_the_turn_user_and_the_agent_client() -> None:
    nc = StubNats({"error": None, "body": {"album": {}}})

    await MusicClient(nc=nc).call("u1", "getAlbum", {"id": "al-42"})

    assert AGENT_CLIENT_ID == "seraph-agent"
    assert len(nc.calls) == 1
    subject, payload, _, _ = nc.calls[0]
    assert subject == MUSIC_SUBSONIC_TOPIC
    assert payload == {
        "userId": "u1",
        "client": AGENT_CLIENT_ID,
        "method": "getAlbum",
        "params": {"id": ["al-42"]},
    }


def test_allowlist_is_the_nats_md_seven_read_only_methods() -> None:
    assert ALLOWED_METHODS == {
        "getMusicFolders",
        "search3",
        "getArtist",
        "getAlbum",
        "getSong",
        "getPlaylists",
        "getPlaylist",
    }


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "method",
    ["scrobble", "star", "unstar", "createPlaylist", "updatePlaylist", "deletePlaylist", "setRating", "playMusic"],
)
async def test_methods_outside_the_allowlist_raise_before_anything_is_sent(method: str) -> None:
    nc = StubNats({"error": None, "body": {}})

    with pytest.raises(MusicNotAllowed):
        await MusicClient(nc=nc).call("u1", method, {"id": "al-42"})

    assert nc.calls == []


@pytest.mark.asyncio
async def test_subsonic_error_70_becomes_not_found() -> None:
    nc = StubNats({"error": {"code": 70, "message": "Album not found"}, "body": {}})

    with pytest.raises(SubsonicNotFound) as excinfo:
        await MusicClient(nc=nc).call("u1", "getAlbum", {"id": "nope"})

    assert str(excinfo.value) == "not found"


@pytest.mark.asyncio
async def test_other_subsonic_errors_raise_their_message() -> None:
    nc = StubNats({"error": {"code": 10, "message": "Required parameter is missing"}, "body": {}})

    with pytest.raises(MusicError, match="Required parameter is missing"):
        await MusicClient(nc=nc).call("u1", "getAlbum", {})


@pytest.mark.asyncio
async def test_get_music_folders_parses_the_folders() -> None:
    nc = StubNats(
        {
            "error": None,
            "body": {"musicFolders": {"musicFolder": [{"id": "mf-1", "name": "Music"}, {"id": "mf-2"}]}},
        }
    )

    folders = await MusicClient(nc=nc).get_music_folders("u1")

    assert nc.calls[0][1]["method"] == "getMusicFolders"
    assert nc.calls[0][1]["userId"] == "u1"
    assert [(folder.id, folder.name) for folder in folders] == [("mf-1", "Music"), ("mf-2", "")]


@pytest.mark.asyncio
async def test_search3_sends_the_query_and_parses_artists_albums_and_tracks() -> None:
    nc = StubNats(
        {
            "error": None,
            "body": {
                "searchResult3": {
                    "artist": [{"id": "ar-1", "name": "Radiohead", "albumCount": 3}],
                    "album": [
                        {
                            "id": "al-1",
                            "name": "Kid A",
                            "artist": "Radiohead",
                            "year": 2000,
                            "songCount": 10,
                            "duration": 2600,
                        }
                    ],
                    "song": [
                        {
                            "id": "tr-1",
                            "title": "Everything In Its Right Place",
                            "artist": "Radiohead",
                            "album": "Kid A",
                            "albumId": "al-1",
                            "duration": 260,
                            "track": 1,
                            "year": 2000,
                        }
                    ],
                }
            },
        }
    )

    result = await MusicClient(nc=nc).search3("u1", "river")

    assert nc.calls[0][1]["method"] == "search3"
    assert nc.calls[0][1]["params"] == {"query": ["river"]}
    artist, = result.artists
    album, = result.albums
    track, = result.tracks
    assert (artist.id, artist.name, artist.album_count) == ("ar-1", "Radiohead", 3)
    assert (album.id, album.name, album.artist, album.year, album.track_count) == ("al-1", "Kid A", "Radiohead", 2000, 10)
    assert (track.id, track.name, track.artist, track.album, track.album_id) == (
        "tr-1",
        "Everything In Its Right Place",
        "Radiohead",
        "Kid A",
        "al-1",
    )
    assert (track.duration, track.track_number, track.year) == (260, 1, 2000)


@pytest.mark.asyncio
async def test_get_artist_parses_the_artist_with_its_albums() -> None:
    nc = StubNats(
        {
            "error": None,
            "body": {
                "artist": {
                    "id": "ar-1",
                    "name": "Radiohead",
                    "albumCount": 2,
                    "album": [{"id": "al-1", "name": "Kid A"}, {"id": "al-2", "title": "Amnesiac"}],
                }
            },
        }
    )

    artist = await MusicClient(nc=nc).get_artist("u1", "ar-1")

    assert nc.calls[0][1]["params"] == {"id": ["ar-1"]}
    assert artist is not None
    assert (artist.id, artist.name, artist.album_count) == ("ar-1", "Radiohead", 2)
    assert [(album.id, album.name) for album in artist.albums] == [("al-1", "Kid A"), ("al-2", "Amnesiac")]


@pytest.mark.asyncio
async def test_get_album_parses_the_album_with_its_songs() -> None:
    nc = StubNats(
        {
            "error": None,
            "body": {
                "album": {
                    "id": "al-1",
                    "name": "Kid A",
                    "artist": "Radiohead",
                    "songCount": 1,
                    "song": [
                        {
                            "id": "tr-1",
                            "title": "Everything In Its Right Place",
                            "artist": "Radiohead",
                            "album": "Kid A",
                            "albumId": "al-1",
                        }
                    ],
                }
            },
        }
    )

    album = await MusicClient(nc=nc).get_album("u1", "al-1")

    assert nc.calls[0][1]["params"] == {"id": ["al-1"]}
    assert album is not None
    assert (album.id, album.name, album.artist, album.track_count) == ("al-1", "Kid A", "Radiohead", 1)
    [(track,)] = [album.tracks]
    assert (track.id, track.name, track.album_id) == ("tr-1", "Everything In Its Right Place", "al-1")


@pytest.mark.asyncio
async def test_get_song_parses_the_track() -> None:
    nc = StubNats(
        {
            "error": None,
            "body": {
                "song": {
                    "id": "tr-1",
                    "title": "Everything In Its Right Place",
                    "artist": "Radiohead",
                    "album": "Kid A",
                    "albumId": "al-1",
                    "duration": 260,
                }
            },
        }
    )

    track = await MusicClient(nc=nc).get_song("u1", "tr-1")

    assert nc.calls[0][1]["method"] == "getSong"
    assert track is not None
    assert (track.id, track.name, track.album_id, track.duration) == ("tr-1", "Everything In Its Right Place", "al-1", 260)


@pytest.mark.asyncio
async def test_get_playlists_parses_the_playlists() -> None:
    nc = StubNats(
        {
            "error": None,
            "body": {
                "playlists": {
                    "playlist": [
                        {"id": "pl-9", "name": "Road trip", "songCount": 12},
                        {"id": "pl-10", "name": "Morning Mix", "songCount": 3},
                    ]
                }
            },
        }
    )

    playlists = await MusicClient(nc=nc).get_playlists("u1")

    assert [(playlist.id, playlist.name, playlist.song_count) for playlist in playlists] == [
        ("pl-9", "Road trip", 12),
        ("pl-10", "Morning Mix", 3),
    ]


@pytest.mark.asyncio
async def test_get_playlist_parses_the_playlist_with_its_entries() -> None:
    nc = StubNats(
        {
            "error": None,
            "body": {
                "playlist": {
                    "id": "pl-9",
                    "name": "Road trip",
                    "songCount": 1,
                    "entry": [
                        {
                            "id": "tr-1",
                            "title": "Everything In Its Right Place",
                            "artist": "Radiohead",
                            "album": "Kid A",
                            "albumId": "al-1",
                        }
                    ],
                }
            },
        }
    )

    playlist = await MusicClient(nc=nc).get_playlist("u1", "pl-9")

    assert nc.calls[0][1]["params"] == {"id": ["pl-9"]}
    assert playlist is not None
    assert (playlist.id, playlist.name, playlist.song_count) == ("pl-9", "Road trip", 1)
    [(track,)] = [playlist.tracks]
    assert (track.id, track.name, track.album_id) == ("tr-1", "Everything In Its Right Place", "al-1")
