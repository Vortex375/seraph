from collections.abc import AsyncIterator
from datetime import datetime
from typing import Any

import pytest
from pydantic_ai.messages import ModelMessage, ModelResponse, TextPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, DeltaToolCalls, FunctionModel

from chat.agent_factory import AgentFactory, build_chat_model
from chat.prompts import DOCUMENT_CHAT_PROMPT, current_datetime
from music.client import MusicFolder
from tests.support import FakeMusicClient, StubRetrieval, StubSpaces


async def _agent_info(factory: AgentFactory) -> AgentInfo:
    """Run one turn and return what the model was offered."""
    captured: list[AgentInfo] = []

    def respond(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
        del messages
        captured.append(info)
        return ModelResponse(parts=[TextPart("ok")])

    chat_agent = factory.create("alice", [], session_id="session-1")
    with chat_agent.agent.override(model=FunctionModel(respond)):
        await chat_agent.agent.run("hi", deps=chat_agent.deps)
    return captured[0]


def _factory(file_access_factory: Any = None, music: Any = None) -> AgentFactory:
    return AgentFactory(
        model=FunctionModel(lambda messages, info: ModelResponse(parts=[TextPart("ok")])),
        retrieval_service=StubRetrieval(),
        spaces_client=StubSpaces(),
        file_access_factory=file_access_factory,
        music=music,
    )


@pytest.mark.parametrize("base_url", [None, "", "   "])
def test_build_chat_model_defaults_blank_base_url_to_openai(base_url: str | None) -> None:
    model = build_chat_model("gpt-5.4", "test-key", base_url)

    assert model.model_name == "gpt-5.4"
    assert str(model.client.base_url) == "https://api.openai.com/v1/"
    assert model.client.api_key == "test-key"


def test_build_chat_model_uses_custom_base_url() -> None:
    model = build_chat_model("google/gemma", "test-key", " https://openrouter.ai/api/v1 ")

    assert str(model.client.base_url) == "https://openrouter.ai/api/v1/"


@pytest.mark.asyncio
async def test_agent_factory_registers_file_tools_only_with_file_access() -> None:
    without_files = await _agent_info(_factory())
    with_files = await _agent_info(_factory(file_access_factory=lambda: object()))

    assert {tool.name for tool in without_files.function_tools} == {"search_knowledge_base", "search_photos"}
    assert {tool.name for tool in with_files.function_tools} == {
        "search_knowledge_base",
        "search_photos",
        "list_spaces",
        "list_folder",
        "search_files",
        "file_info",
        "read_file",
    }


@pytest.mark.asyncio
async def test_agent_factory_sends_the_prompt_and_current_time(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr("chat.agent_factory.current_datetime", lambda: "Current date/time: 2026-06-14T12:00+00:00")

    info = await _agent_info(_factory())

    assert info.instructions is not None
    assert info.instructions.startswith(DOCUMENT_CHAT_PROMPT.strip())
    assert "Current date/time: 2026-06-14T12:00+00:00" in info.instructions


def test_agent_factory_scopes_per_turn_state_to_the_chat_session() -> None:
    first = _factory().create("alice", [], session_id="session-1")
    second = _factory().create("alice", [], session_id="session-2")

    assert first.deps.session_id == "session-1"
    assert second.deps.session_id == "session-2"
    assert first.deps.images is None
    assert first.deps.generated_image is None
    assert first.deps.proposal is None
    assert first.deps.photo_search_used is False
    assert first.deps.generation_attempted is False

    first.deps.photo_search_used = True
    first.deps.generation_attempted = True
    assert second.deps.photo_search_used is False
    assert second.deps.generation_attempted is False


def test_current_datetime_has_minute_precision_and_offset() -> None:
    value = current_datetime().removeprefix("Current date/time: ")

    assert datetime.fromisoformat(value).utcoffset() is not None
    assert len(value) == len("2026-06-14T12:00+00:00")


@pytest.mark.asyncio
async def test_every_tool_says_what_it_does_when_to_use_it_and_when_not() -> None:
    info = await _agent_info(
        _factory(file_access_factory=lambda: object(), music=FakeMusicClient(folders=[MusicFolder(id="mf-1")]))
    )

    for tool in info.function_tools:
        description = tool.description or ""
        assert "Use " in description and "Do not use" in description, tool.name


@pytest.mark.asyncio
async def test_text_before_and_after_a_tool_call_streams_as_separate_paragraphs() -> None:
    async def stream(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str | DeltaToolCalls]:
        del info
        if len(messages) == 1:
            yield "I'll look that up."
            yield {0: DeltaToolCall(name="search_knowledge_base", json_args='{"query": "lighthouse"}')}
        else:
            yield "Here's "
            yield "what I found."

    chat_agent = _factory().create("alice", [], session_id="session-1")
    with chat_agent.agent.override(model=FunctionModel(stream_function=stream)):
        chunks = [item async for item in chat_agent.stream("hi", run_id="run-1") if isinstance(item, str)]

    assert "".join(chunks) == "I'll look that up.\n\nHere's what I found."
