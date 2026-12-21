"""Tests for the five file tools (US1, contracts/agent-tools.md Files).

They run the real chat agent with a FunctionModel scripting the tool calls and a real
``AgentFileAccessService`` over test doubles, so no Postgres, NATS or model key is needed and
these tests never skip. Every returned item carries a ``ref`` and the same item is added to
``deps.links`` as an Agent Link (folder for ``is_dir``, else file).
"""

from __future__ import annotations

import json
from collections.abc import AsyncIterator, Sequence
from typing import Any

import pytest
from pydantic_ai.messages import ModelMessage, ModelResponse, TextPart, ToolCallPart, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, FunctionModel

from chat.agent_factory import AgentFactory
from chat.file_access import AgentFileAccessService
from spaces.client import ResolvedSpace
from tests.support import (
    StubFile,
    StubFileProvider,
    StubSearchClient,
    StubSpaces,
    StubRetrieval,
    make_file_info,
)

MOUNT = ResolvedSpace(provider_id="real-provider", path="/wallpaper", read_only=False)


def _spaces_double() -> StubSpaces:
    return StubSpaces(
        spaces={
            "documents": MOUNT,
            "photos": ResolvedSpace(provider_id="p-photos", path="/", read_only=False),
        }
    )


def _file_access(spaces: StubSpaces, provider: StubFileProvider, search: StubSearchClient) -> AgentFileAccessService:
    return AgentFileAccessService(
        spaces_client=spaces,
        file_provider_factory=lambda provider_id: provider,
        search_client=search,
    )


def _factory(script: FunctionModel, file_access: AgentFileAccessService) -> AgentFactory:
    return AgentFactory(
        model=script,
        retrieval_service=StubRetrieval(),
        spaces_client=StubSpaces(),
        file_access_factory=lambda: file_access,
    )


def tool_script(tools: Sequence[tuple[str, dict[str, Any]]]) -> FunctionModel:
    """Call the given tools in order (one per request), then answer "done"."""

    def returns_so_far(messages: list[ModelMessage]) -> int:
        return sum(
            1 for message in messages for part in message.parts if isinstance(part, ToolReturnPart)
        )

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


async def _run(tools: Sequence[tuple[str, dict[str, Any]]]) -> tuple[list[ToolReturnPart], list]:
    """Run one turn calling ``tools`` in order; return its tool returns and collected links."""
    spaces = _spaces_double()
    provider = StubFileProvider(
        paths={
            "/wallpaper/taxes": make_file_info("taxes", 0, 10, True),
            "/wallpaper/taxes/report.txt": make_file_info("report.txt", 12, 11, False),
            "/wallpaper/readme.md": make_file_info("readme.md", 20, 12, False),
        },
        dirs={
            "/wallpaper": [
                make_file_info("taxes", 0, 10, True),
                make_file_info("readme.md", 20, 12, False),
            ],
            "/wallpaper/taxes": [make_file_info("report.txt", 12, 11, False)],
        },
        files={"/wallpaper/readme.md": StubFile(b"# Docs\n"), "/wallpaper/taxes/report.txt": StubFile(b"taxes\n")},
    )
    search = StubSearchClient(
        hits=[
            type("Hit", (), {"provider_id": "documents", "path": "/taxes", "is_dir": True})(),
            type("Hit", (), {"provider_id": "documents", "path": "/taxes/report.txt", "is_dir": False})(),
        ]
    )
    chat_agent = _factory(tool_script(tools), _file_access(spaces, provider, search)).create(
        "alice", [], session_id="session-1"
    )
    result = await chat_agent.agent.run("walk the files", deps=chat_agent.deps)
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
            "provider_id": item.link.provider_id,
            "path": item.link.path,
            "label": item.link.label,
        }
        for item in collected
    ]


@pytest.mark.asyncio
async def test_list_spaces_returns_space_entries_with_folder_links() -> None:
    returns, links = await _run([("list_spaces", {})])

    assert len(returns) == 1
    assert returns[0].content == [
        {"space": "documents", "ref": "L1"},
        {"space": "photos", "ref": "L2"},
    ]
    assert _link_dicts(links) == [
        {"ref": "L1", "kind": "folder", "provider_id": "documents", "path": "/", "label": "documents"},
        {"ref": "L2", "kind": "folder", "provider_id": "photos", "path": "/", "label": "photos"},
    ]


@pytest.mark.asyncio
async def test_list_folder_returns_a_listing_page_with_one_link_per_entry() -> None:
    returns, links = await _run([("list_folder", {"space": "documents", "path": "/", "page": 1})])

    assert len(returns) == 1
    assert returns[0].content == {
        "space": "documents",
        "entries": [
            {"name": "taxes", "is_dir": True, "size": 0, "modified": 10, "ref": "L1"},
            {"name": "readme.md", "is_dir": False, "size": 20, "modified": 12, "ref": "L2"},
        ],
        "page": 1,
        "total": 2,
        "has_more": False,
    }
    assert _link_dicts(links) == [
        {"ref": "L1", "kind": "folder", "provider_id": "documents", "path": "/taxes", "label": "/taxes"},
        {"ref": "L2", "kind": "file", "provider_id": "documents", "path": "/readme.md", "label": "/readme.md"},
    ]


@pytest.mark.asyncio
async def test_search_files_returns_hits_with_links() -> None:
    returns, links = await _run([("search_files", {"query": "taxes"})])

    assert len(returns) == 1
    assert returns[0].content == [
        {"space": "documents", "path": "/taxes", "is_dir": True, "ref": "L1"},
        {"space": "documents", "path": "/taxes/report.txt", "is_dir": False, "ref": "L2"},
    ]
    assert _link_dicts(links) == [
        {"ref": "L1", "kind": "folder", "provider_id": "documents", "path": "/taxes", "label": "/taxes"},
        {"ref": "L2", "kind": "file", "provider_id": "documents", "path": "/taxes/report.txt", "label": "/taxes/report.txt"},
    ]


@pytest.mark.asyncio
async def test_file_info_returns_details_with_a_link() -> None:
    returns, links = await _run([("file_info", {"space": "documents", "path": "/taxes/report.txt"})])

    assert len(returns) == 1
    assert returns[0].content == {
        "space": "documents",
        "path": "/taxes/report.txt",
        "is_dir": False,
        "size": 12,
        "modified": 11,
        "ref": "L1",
    }
    assert _link_dicts(links) == [
        {"ref": "L1", "kind": "file", "provider_id": "documents", "path": "/taxes/report.txt", "label": "/taxes/report.txt"},
    ]


@pytest.mark.asyncio
async def test_read_file_returns_text_with_a_link() -> None:
    returns, links = await _run([("read_file", {"space": "documents", "path": "/readme.md"})])

    assert len(returns) == 1
    assert returns[0].content == {
        "text": "# Docs",
        "start_line": 1,
        "end_line": 1,
        "truncated": False,
        "ref": "L1",
    }
    assert _link_dicts(links) == [
        {"ref": "L1", "kind": "file", "provider_id": "documents", "path": "/readme.md", "label": "/readme.md"},
    ]


@pytest.mark.asyncio
async def test_refs_are_assigned_in_order_of_first_appearance_across_tools() -> None:
    returns, links = await _run(
        [
            ("list_spaces", {}),
            ("list_folder", {"space": "documents", "path": "/taxes"}),
            ("search_files", {"query": "report"}),
        ]
    )

    first, second = returns[0].content, returns[1].content
    assert isinstance(first, list) and isinstance(second, dict)
    assert first[0]["ref"] == "L1"  # documents folder link
    assert second["entries"][0]["ref"] == "L3"  # /taxes/report.txt file link
    # search re-uses the /taxes/report.txt link (L3) and adds the /taxes folder link as L4.
    assert [item.ref for item in links] == ["L1", "L2", "L3", "L4"]
    dedup = {(item.link.kind, item.link.provider_id, item.link.path) for item in links}
    assert len(dedup) == len(links)


@pytest.mark.asyncio
async def test_relative_model_supplied_paths_normalize_and_dedup_against_listing_links() -> None:
    """A relative path the model supplies must produce the same link (and ref) as the normalized one."""
    returns, links = await _run(
        [
            ("list_folder", {"space": "documents", "path": "/taxes"}),
            ("file_info", {"space": "documents", "path": "taxes/report.txt"}),
            ("read_file", {"space": "documents", "path": "taxes/report.txt"}),
        ]
    )

    # The listing linked /taxes/report.txt as L1; file_info and read_file reuse that ref.
    assert [item.ref for item in links] == ["L1"]
    assert links[0].link.path == "/taxes/report.txt"
    info_content, read_content = returns[1].content, returns[2].content
    assert isinstance(info_content, dict) and isinstance(read_content, dict)
    assert info_content["path"] == "/taxes/report.txt"
    assert read_content["ref"] == "L1"


@pytest.mark.asyncio
async def test_read_file_on_a_folder_fails_naming_list_folder() -> None:
    spaces = _spaces_double()
    provider = StubFileProvider(paths={"/wallpaper/taxes": make_file_info("taxes", 0, 10, True)})
    chat_agent = _factory(
        tool_script([("read_file", {"space": "documents", "path": "/taxes"})]),
        _file_access(spaces, provider, StubSearchClient()),
    ).create("alice", [], session_id="session-1")
    result = await chat_agent.agent.run("read the folder", deps=chat_agent.deps)

    failed = [
        part
        for message in result.all_messages()
        for part in message.parts
        if isinstance(part, ToolReturnPart) and part.tool_name == "read_file"
    ]
    assert len(failed) == 1
    assert failed[0].outcome == "failed"
    assert "list_folder" in str(failed[0].content)
    assert chat_agent.deps.links.collected == []


@pytest.mark.asyncio
async def test_read_file_on_a_binary_file_fails_naming_file_info() -> None:
    spaces = _spaces_double()

    class StubBinaryFile(StubFile):
        async def read(self, size: int) -> bytes:
            del size
            return b"\xff\xfe\x00\x01"

    provider = StubFileProvider(
        paths={"/wallpaper/img.bin": make_file_info("img.bin", 4, 1, False)},
        files={"/wallpaper/img.bin": StubBinaryFile()},
    )
    chat_agent = _factory(
        tool_script([("read_file", {"space": "documents", "path": "/img.bin"})]),
        _file_access(spaces, provider, StubSearchClient()),
    ).create("alice", [], session_id="session-1")
    result = await chat_agent.agent.run("read the image", deps=chat_agent.deps)

    failed = [
        part
        for message in result.all_messages()
        for part in message.parts
        if isinstance(part, ToolReturnPart) and part.tool_name == "read_file"
    ]
    assert len(failed) == 1
    assert failed[0].outcome == "failed"
    assert "file_info" in str(failed[0].content)


@pytest.mark.asyncio
async def test_unknown_space_fails_with_no_access_message() -> None:
    chat_agent = _factory(
        tool_script([("list_folder", {"space": "secrets", "path": "/"})]),
        _file_access(_spaces_double(), StubFileProvider(), StubSearchClient()),
    ).create("alice", [], session_id="session-1")
    result = await chat_agent.agent.run("list secrets", deps=chat_agent.deps)

    failed = [
        part
        for message in result.all_messages()
        for part in message.parts
        if isinstance(part, ToolReturnPart) and part.tool_name == "list_folder"
    ]
    assert len(failed) == 1
    assert failed[0].outcome == "failed"
    assert "no access to a space called 'secrets'" in str(failed[0].content)


@pytest.mark.asyncio
async def test_old_file_tool_names_are_gone_from_the_tool_list() -> None:
    captured: list[AgentInfo] = []

    def respond(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
        del messages
        captured.append(info)
        return ModelResponse(parts=[TextPart("ok")])

    spaces = _spaces_double()
    provider = StubFileProvider()
    factory = _factory(FunctionModel(respond), _file_access(spaces, provider, StubSearchClient()))
    chat_agent = factory.create("alice", [], session_id="session-1")
    with chat_agent.agent.override(model=FunctionModel(respond)):
        await chat_agent.agent.run("hi", deps=chat_agent.deps)

    names = {tool.name for tool in captured[0].function_tools}
    assert names == {
        "search_knowledge_base",
        "search_photos",
        "list_spaces",
        "list_folder",
        "search_files",
        "file_info",
        "read_file",
    }
    assert not names & {"list_directory", "stat_file", "read_file_excerpt"}