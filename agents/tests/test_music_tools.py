"""Tests for the five read-only music tools (US3, contracts/agent-tools.md Music).

They run the real chat agent with a FunctionModel scripting the tool calls and a
``FakeMusicClient`` over typed results, so no NATS, Postgres or model key is needed and these
tests never skip. Every returned item carries a ``ref`` and the same item is added to
``deps.links``: album, track (``context_id`` = its album id) and playlist links. Artists carry
their id for ``artist_albums`` but no link. There is no playback or edit tool, and the music
client refuses any Subsonic method outside the nats.md allowlist (SC-004).
"""

from __future__ import annotations

import json
from collections.abc import AsyncIterator, Sequence
from typing import Any, cast

import pytest
from pydantic_ai.messages import ModelMessage, ModelResponse, TextPart, ToolCallPart, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, FunctionModel

from chat.agent_factory import AgentFactory
from chat.prompts import DOCUMENT_CHAT_PROMPT
from music.client import Album, Artist, MusicFolder, Playlist, SearchResult, SubsonicNotFound, Track
from tests.support import FakeMusicClient, StubRetrieval, StubSpaces

FOLDER = MusicFolder(id="mf-1", name="Music")

ALBUM_ONE = Album(id="al-1", name="Kid A", artist="Radiohead", year=2000, track_count=10)
TRACK_ONE = Track(
    id="tr-1",
    name="Everything In Its Right Place",
    artist="Radiohead",
    album="Kid A",
    album_id="al-1",
    duration=260,
)
SEARCH = SearchResult(artists=[Artist(id="ar-1", name="Radiohead")], albums=[ALBUM_ONE], tracks=[TRACK_ONE])

ARTIST = Artist(
    id="ar-1",
    name="Radiohead",
    album_count=3,
    albums=[
        Album(id="al-1", name="Kid A", artist="Radiohead"),
        Album(id="al-2", name="Amnesiac", artist="Radiohead"),
        Album(id="al-3", name="In Rainbows", artist="Radiohead"),
    ],
)

FULL_ALBUM = Album(
    id="al-1",
    name="Kid A",
    artist="Radiohead",
    year=2000,
    track_count=2,
    tracks=[
        TRACK_ONE,
        Track(id="tr-2", name="Treehorn", artist="Radiohead", album="Kid A", album_id="al-1", duration=190),
    ],
)

PLAYLIST = Playlist(
    id="pl-9",
    name="Road trip",
    song_count=1,
    tracks=[TRACK_ONE],
)


def _factory(script: FunctionModel, music: FakeMusicClient, with_files: bool = False) -> AgentFactory:
    return AgentFactory(
        model=script,
        retrieval_service=StubRetrieval(),
        spaces_client=StubSpaces(),
        file_access_factory=cast(Any, lambda: object()) if with_files else None,
        music=music,
    )


def tool_script(tools: Sequence[tuple[str, dict[str, Any]]]) -> FunctionModel:
    """Call the given tools in order (one per request), then answer "done"."""

    def returns_so_far(messages: list[ModelMessage]) -> int:
        return sum(1 for message in messages for part in message.parts if isinstance(part, ToolReturnPart))

    def respond(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
        del info
        index = returns_so_far(messages)
        if index < len(tools):
            name, args = tools[index]
            return ModelResponse(parts=[ToolCallPart(name, args)])
        return ModelResponse(parts=[TextPart("done")])

    async def stream(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        index = returns_so_far(messages)
        if index < len(tools):
            name, args = tools[index]
            yield {0: DeltaToolCall(name=name, json_args=json.dumps(args))}
            return
        yield "done"

    return FunctionModel(function=respond, stream_function=stream)


async def _run(
    tools: Sequence[tuple[str, dict[str, Any]]], music: FakeMusicClient
) -> tuple[list[ToolReturnPart], list]:
    """Run one turn calling ``tools`` in order; return its tool returns and collected links."""
    chat_agent = _factory(tool_script(tools), music).create("alice", [], session_id="session-1")
    result = await chat_agent.agent.run("ask about music", deps=chat_agent.deps)
    returns = [
        part
        for message in result.all_messages()
        for part in message.parts
        if isinstance(part, ToolReturnPart) and part.tool_name in {name for name, _ in tools}
    ]
    return returns, chat_agent.deps.links.collected


def _link_dicts(collected: list) -> list[dict[str, Any]]:
    return [
        {
            "ref": item.ref,
            "kind": item.link.kind,
            "target_id": item.link.target_id,
            "context_id": item.link.context_id,
            "label": item.link.label,
        }
        for item in collected
    ]


@pytest.mark.asyncio
async def test_search_music_returns_items_and_album_track_links() -> None:
    returns, links = await _run([("search_music", {"query": "river"})], FakeMusicClient(folders=[FOLDER], search=SEARCH))

    assert len(returns) == 1
    # Artists carry their id for artist_albums and no link; albums and tracks carry a ref.
    assert returns[0].content == {
        "artists": [{"id": "ar-1", "name": "Radiohead"}],
        "albums": [
            {"ref": "L1", "kind": "album", "id": "al-1", "name": "Kid A", "artist": "Radiohead", "year": 2000, "track_count": 10}
        ],
        "tracks": [
            {
                "ref": "L2",
                "kind": "track",
                "id": "tr-1",
                "name": "Everything In Its Right Place",
                "artist": "Radiohead",
                "album": "Kid A",
                "duration": 260,
            }
        ],
    }
    assert _link_dicts(links) == [
        {"ref": "L1", "kind": "album", "target_id": "al-1", "context_id": None, "label": "Kid A"},
        {"ref": "L2", "kind": "track", "target_id": "tr-1", "context_id": "al-1", "label": "Everything In Its Right Place"},
    ]


@pytest.mark.asyncio
async def test_artist_albums_returns_album_items_with_links() -> None:
    returns, links = await _run([("artist_albums", {"artist_id": "ar-1"})], FakeMusicClient(folders=[FOLDER], artist=ARTIST))

    assert len(returns) == 1
    assert returns[0].content == [
        {"ref": "L1", "kind": "album", "id": "al-1", "name": "Kid A", "artist": "Radiohead", "track_count": 0},
        {"ref": "L2", "kind": "album", "id": "al-2", "name": "Amnesiac", "artist": "Radiohead", "track_count": 0},
        {"ref": "L3", "kind": "album", "id": "al-3", "name": "In Rainbows", "artist": "Radiohead", "track_count": 0},
    ]
    assert [item.ref for item in links] == ["L1", "L2", "L3"]
    assert all(item.link.kind == "album" for item in links)


@pytest.mark.asyncio
async def test_album_tracks_returns_the_album_and_its_tracks_with_context_links() -> None:
    returns, links = await _run([("album_tracks", {"album_id": "al-1"})], FakeMusicClient(folders=[FOLDER], album=FULL_ALBUM))

    assert len(returns) == 1
    content = returns[0].content
    assert isinstance(content, dict)
    assert content["album"] == {
        "ref": "L1",
        "kind": "album",
        "id": "al-1",
        "name": "Kid A",
        "artist": "Radiohead",
        "year": 2000,
        "track_count": 2,
    }
    assert [track["id"] for track in content["tracks"]] == ["tr-1", "tr-2"]
    # Track links open the album page: context_id is the album id (data-model.md).
    assert _link_dicts(links) == [
        {"ref": "L1", "kind": "album", "target_id": "al-1", "context_id": None, "label": "Kid A"},
        {"ref": "L2", "kind": "track", "target_id": "tr-1", "context_id": "al-1", "label": "Everything In Its Right Place"},
        {"ref": "L3", "kind": "track", "target_id": "tr-2", "context_id": "al-1", "label": "Treehorn"},
    ]


@pytest.mark.asyncio
async def test_list_playlists_returns_playlist_items_with_links() -> None:
    returns, links = await _run(
        [("list_playlists", {})], FakeMusicClient(folders=[FOLDER], playlists=[PLAYLIST, Playlist(id="pl-10", name="Morning Mix")])
    )

    assert len(returns) == 1
    assert returns[0].content == [
        {"ref": "L1", "kind": "playlist", "id": "pl-9", "name": "Road trip", "track_count": 1},
        {"ref": "L2", "kind": "playlist", "id": "pl-10", "name": "Morning Mix", "track_count": 0},
    ]
    assert _link_dicts(links) == [
        {"ref": "L1", "kind": "playlist", "target_id": "pl-9", "context_id": None, "label": "Road trip"},
        {"ref": "L2", "kind": "playlist", "target_id": "pl-10", "context_id": None, "label": "Morning Mix"},
    ]


@pytest.mark.asyncio
async def test_playlist_tracks_returns_the_playlist_and_its_tracks_with_links() -> None:
    returns, links = await _run([("playlist_tracks", {"playlist_id": "pl-9"})], FakeMusicClient(folders=[FOLDER], playlist=PLAYLIST))

    assert len(returns) == 1
    content = returns[0].content
    assert isinstance(content, dict)
    assert content["playlist"] == {"ref": "L1", "kind": "playlist", "id": "pl-9", "name": "Road trip", "track_count": 1}
    assert content["tracks"][0]["id"] == "tr-1"
    assert _link_dicts(links) == [
        {"ref": "L1", "kind": "playlist", "target_id": "pl-9", "context_id": None, "label": "Road trip"},
        {"ref": "L2", "kind": "track", "target_id": "tr-1", "context_id": "al-1", "label": "Everything In Its Right Place"},
    ]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "call",
    [
        ("search_music", {"query": "river"}),
        ("artist_albums", {"artist_id": "ar-1"}),
        ("album_tracks", {"album_id": "al-1"}),
        ("list_playlists", {}),
        ("playlist_tracks", {"playlist_id": "pl-9"}),
    ],
)
async def test_no_music_folder_gives_the_no_music_library_message(call: tuple[str, dict[str, Any]]) -> None:
    returns, links = await _run([call], FakeMusicClient())

    assert returns[0].content == "no music library is set up"
    assert len(links) == 0


@pytest.mark.asyncio
async def test_an_empty_library_gives_an_empty_result() -> None:
    returns, _ = await _run(
        [("search_music", {"query": "river"})], FakeMusicClient(folders=[FOLDER], search=SearchResult())
    )

    assert returns[0].content == {"artists": [], "albums": [], "tracks": []}


@pytest.mark.asyncio
async def test_a_missing_item_surfaces_as_not_found() -> None:
    returns, _ = await _run(
        [("album_tracks", {"album_id": "gone"})],
        FakeMusicClient(folders=[FOLDER], error=SubsonicNotFound()),
    )

    assert returns[0].content == "not found"


@pytest.mark.asyncio
async def test_the_tool_list_contains_no_playback_or_edit_tool() -> None:
    captured: list[AgentInfo] = []

    def respond(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
        del messages
        captured.append(info)
        return ModelResponse(parts=[TextPart("done")])

    chat_agent = _factory(FunctionModel(respond), FakeMusicClient(folders=[FOLDER]), with_files=True).create(
        "alice", [], session_id="session-1"
    )
    await chat_agent.agent.run("ask about music", deps=chat_agent.deps)

    names = {tool.name for tool in captured[0].function_tools}
    assert names == {
        "search_knowledge_base",
        "search_photos",
        "list_spaces",
        "list_folder",
        "search_files",
        "file_info",
        "read_file",
        "search_music",
        "artist_albums",
        "album_tracks",
        "list_playlists",
        "playlist_tracks",
    }
    forbidden = {"play_music", "queue", "scrobble", "star", "create_playlist", "update_playlist", "set_rating"}
    assert names.isdisjoint(forbidden)


def test_prompt_says_the_agent_cannot_control_playback_and_links_the_item_instead() -> None:
    assert "you cannot control playback" in DOCUMENT_CHAT_PROMPT
    assert "link the item instead" in DOCUMENT_CHAT_PROMPT
