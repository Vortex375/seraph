import asyncio
import json
import logging
from collections.abc import AsyncIterator
from typing import Any, cast

import pytest
from pydantic_ai import ModelMessage, ModelResponse, RunContext, TextPart, ToolFailed, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, FunctionModel
from pydantic_ai.usage import RunUsage
from sqlalchemy import select
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from app import main as main_module
from app.settings import Settings
from chat.agent_factory import AgentFactory
from chat.gallery_client import GalleryAiUnavailable, GalleryHit
from chat.image_tools import generate_image
from chat.turns import TurnEvent, run_turn
from documents.models import ChatSession, GeneratedImage
from images.client import ImageCapabilities, ImageResult, ImageServiceError
from images.store import ImageStore
from tests.support import FakeGalleryClient, StubRetrieval, StubSpaces

PROMPT = "A lighthouse in a storm, as a watercolour"
IMAGE_BYTES = b"\x89PNG\r\n\x1a\n\x00binary\xffpayload"


class FakeImageClient:
    def __init__(self) -> None:
        self.capabilities_result = ImageCapabilities(input_references_max=0, aspect_ratios=("1:1", "16:9"))
        self.capabilities_error: Exception | None = None
        self.generate_error: Exception | None = None
        self.capability_calls = 0
        self.generate_calls: list[dict[str, Any]] = []
        self.active_generations = 0
        self.max_active_generations = 0
        self.on_capabilities: Any = None

    async def capabilities(self) -> ImageCapabilities:
        self.capability_calls += 1
        if self.on_capabilities is not None:
            self.on_capabilities()
        await asyncio.sleep(0)
        if self.capabilities_error is not None:
            raise self.capabilities_error
        return self.capabilities_result

    async def generate(
        self,
        prompt: str,
        aspect_ratio: str | None = None,
        references: list[dict[str, Any]] | None = None,
    ) -> ImageResult:
        self.generate_calls.append({"prompt": prompt, "aspect_ratio": aspect_ratio, "references": references})
        self.active_generations += 1
        self.max_active_generations = max(self.max_active_generations, self.active_generations)
        await asyncio.sleep(0.01)
        self.active_generations -= 1
        if self.generate_error is not None:
            raise self.generate_error
        return ImageResult(media_type="image/png", data=IMAGE_BYTES)


def _factory(
    stream_function: Any,
    client: FakeImageClient | None,
    store: ImageStore,
    *,
    gallery: FakeGalleryClient | None = None,
) -> AgentFactory:
    return AgentFactory(
        model=FunctionModel(stream_function=stream_function),
        retrieval_service=StubRetrieval(),
        spaces_client=StubSpaces(),
        gallery=gallery,
        images=client,
        image_store=store,
    )


async def _seed_session(session_factory: async_sessionmaker[AsyncSession]) -> None:
    async with session_factory() as db:
        db.add(ChatSession(id="session-1", user_id="alice", title="Inbox"))
        await db.commit()


async def _run(session_factory: async_sessionmaker[AsyncSession], factory: AgentFactory) -> list[TurnEvent]:
    async with session_factory() as db:
        return [
            event
            async for event in run_turn(
                db,
                factory,
                session_id="session-1",
                user_id="alice",
                message="Generate an image of a lighthouse in a storm",
            )
        ]


def _returns(messages: list[ModelMessage]) -> list[ToolReturnPart]:
    return [part for message in messages for part in message.parts if isinstance(part, ToolReturnPart)]


def _content(part: ToolReturnPart) -> dict[str, Any]:
    content = part.content
    if isinstance(content, str):
        return json.loads(content)
    assert isinstance(content, dict)
    return content


def _call(prompt: str = PROMPT, aspect_ratio: str | None = "16:9") -> dict[int, DeltaToolCall]:
    args = {"prompt": prompt}
    if aspect_ratio is not None:
        args["aspect_ratio"] = aspect_ratio
    return {0: DeltaToolCall(name="generate_image", json_args=json.dumps(args))}


@pytest.mark.asyncio
async def test_generate_image_stores_bytes_and_returns_only_metadata(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory)
    client = FakeImageClient()
    returned: list[ToolReturnPart] = []
    observed_attempt_flag: list[bool] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _call()
            return
        returned.extend(parts)
        yield "Created the image."

    factory = _factory(script, client, ImageStore(session_factory))
    chat = factory.create("alice", [], session_id="session-1")
    client.on_capabilities = lambda: observed_attempt_flag.append(chat.deps.generation_attempted)

    items = [item async for item in chat.stream("Generate the image", run_id="turn-1")]

    assert [item for item in items if isinstance(item, str)] == ["Created the image."]
    assert observed_attempt_flag == [True], "the attempt guard must be set before the client's first await"
    assert client.generate_calls == [{"prompt": PROMPT, "aspect_ratio": "16:9", "references": []}]
    assert len(returned) == 1
    tool_result = _content(returned[0])
    assert set(tool_result) == {"image_id", "references", "aspect_ratio_applied"}
    assert tool_result["references"] == []
    assert tool_result["aspect_ratio_applied"] is True
    assert "data" not in tool_result and "b64_json" not in tool_result and "prompt" not in tool_result

    stored = await ImageStore(session_factory).get_image("alice", "session-1", tool_result["image_id"])
    assert stored is not None
    stored_data = stored.data
    assert stored.id == tool_result["image_id"]
    assert stored.assistant_message_id == "turn-1"
    assert stored.session_id == "session-1"
    assert stored.prompt == PROMPT
    assert stored.media_type == "image/png"
    assert stored_data == IMAGE_BYTES
    assert chat.deps.generated_image is not None and chat.deps.generated_image.id == stored.id
    assert chat.deps.generation_attempted is True


@pytest.mark.asyncio
@pytest.mark.parametrize("first_fails", [False, True])
async def test_a_second_call_in_the_same_turn_is_refused_even_when_the_first_failed(
    session_factory: async_sessionmaker[AsyncSession], first_fails: bool
) -> None:
    await _seed_session(session_factory)
    client = FakeImageClient()
    if first_fails:
        client.generate_error = ImageServiceError("The image service did not answer")
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if len(parts) < 2:
            yield _call()
            return
        returned.extend(parts)
        yield "Only one image can be attempted in this turn."

    events = await _run(session_factory, _factory(script, client, ImageStore(session_factory)))

    assert events[-1].type == "done"
    assert len(client.generate_calls) == 1
    assert len(returned) == 2
    assert returned[0].outcome == ("failed" if first_fails else "success")
    assert returned[1].outcome == "failed"
    assert "one image" in str(returned[1].content).lower()


@pytest.mark.asyncio
async def test_parallel_calls_in_the_same_turn_still_make_only_one_provider_request(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory)
    client = FakeImageClient()
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield {**_call(), 1: DeltaToolCall(name="generate_image", json_args=json.dumps({"prompt": "Another image"}))}
            return
        returned.extend(parts)
        yield "One image was created; the other call was refused."

    events = await _run(session_factory, _factory(script, client, ImageStore(session_factory)))

    assert events[-1].type == "done"
    assert len(client.generate_calls) == 1
    assert client.max_active_generations == 1
    assert sum(event.type == "status" for event in events) == 1
    assert len(returned) == 2
    assert sorted(part.outcome for part in returned) == ["failed", "success"]


@pytest.mark.asyncio
@pytest.mark.parametrize("search_result", ["hits", "no_hits", "error"])
async def test_photo_search_blocks_generation_for_that_turn_only(
    session_factory: async_sessionmaker[AsyncSession], search_result: str
) -> None:
    """T021: hits, an empty result and a search error all consume only the current turn's permission."""
    await _seed_session(session_factory)
    client = FakeImageClient()
    store = ImageStore(session_factory)
    gallery = FakeGalleryClient(
        hits=[GalleryHit(provider_id="space-a", path="/Photos/beach.jpg")] if search_result == "hits" else [],
        error=GalleryAiUnavailable("gallery AI is unavailable") if search_result == "error" else None,
    )

    async def script_for_both_turns(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        initial_prompt = str(getattr(messages[0].parts[0], "content", ""))
        parts = _returns(messages)
        if initial_prompt.startswith("Show me"):
            if not parts:
                yield {0: DeltaToolCall(name="search_photos", json_args='{"text": "beach"}')}
                return
            if len(parts) == 1:
                yield _call()
                return
            yield "The search and the refused generation have both finished."
            return
        if not parts:
            yield _call(prompt="A lighthouse in a storm")
            return
        yield "Created the image in the new turn."

    # Production run_turn reuses one AgentFactory and calls create for every turn; do the same here.
    factory = _factory(script_for_both_turns, client, store, gallery=gallery)
    first_turn = factory.create("alice", [], session_id="session-1")
    first_items = [item async for item in first_turn.stream("Show me beach photos", run_id="turn-search")]

    first_returns = [
        part
        for message in first_turn.history
        for part in message.parts
        if isinstance(part, ToolReturnPart)
    ]
    assert len(first_returns) == 2
    assert first_returns[0].tool_name == "search_photos"
    assert first_returns[0].outcome == ("failed" if search_result == "error" else "success")
    assert first_returns[1].tool_name == "generate_image"
    assert first_returns[1].outcome == "failed"
    assert "photo search" in str(first_returns[1].content).lower()
    assert first_turn.deps.photo_search_used is True
    assert client.capability_calls == 0
    assert client.generate_calls == []
    assert not any(isinstance(item, str) and "Created the image" in item for item in first_items)

    second_turn = factory.create("alice", [], session_id="session-1")
    assert second_turn.deps.photo_search_used is False
    second_items = [item async for item in second_turn.stream("Generate a lighthouse", run_id="turn-generate")]

    assert "Created the image in the new turn." in second_items
    assert second_turn.deps.photo_search_used is False
    assert client.capability_calls == 1
    assert client.generate_calls == [
        {"prompt": "A lighthouse in a storm", "aspect_ratio": "16:9", "references": []}
    ]


@pytest.mark.asyncio
async def test_an_unsupported_ratio_is_omitted_and_reported(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory)
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=0, aspect_ratios=("1:1",))
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _call(aspect_ratio="16:9")
            return
        returned.extend(parts)
        yield "Created it without the unsupported ratio."

    events = await _run(session_factory, _factory(script, client, ImageStore(session_factory)))

    assert events[-1].type == "done"
    assert client.generate_calls[0]["aspect_ratio"] is None
    assert _content(returned[0])["aspect_ratio_applied"] is False


@pytest.mark.asyncio
async def test_a_provider_error_finishes_the_turn_with_an_explanation(
    session_factory: async_sessionmaker[AsyncSession],
    caplog: pytest.LogCaptureFixture,
) -> None:
    await _seed_session(session_factory)
    client = FakeImageClient()
    client.generate_error = ImageServiceError(f"The image service did not answer; provider echoed: {PROMPT}")
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _call()
            return
        returned.extend(parts)
        yield "The image service did not answer, so no image was created."

    with caplog.at_level(logging.INFO):
        events = await _run(session_factory, _factory(script, client, ImageStore(session_factory)))

    assert [event.type for event in events] == ["status", "delta", "done"]
    assert events[1].content == "The image service did not answer, so no image was created."
    assert returned[0].outcome == "failed"
    assert "did not answer" in str(returned[0].content)
    assert PROMPT not in caplog.text
    assert repr(IMAGE_BYTES) not in caplog.text
    async with session_factory() as db:
        assert (await db.scalars(select(GeneratedImage))).all() == []


@pytest.mark.asyncio
async def test_without_a_model_the_tool_is_not_registered_and_the_instructions_say_it_is_not_set_up() -> None:
    captured: list[AgentInfo] = []

    def respond(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
        del messages
        captured.append(info)
        return ModelResponse(parts=[TextPart("ok")])

    factory = AgentFactory(
        model=FunctionModel(respond),
        retrieval_service=StubRetrieval(),
        spaces_client=StubSpaces(),
    )
    chat = factory.create("alice", [], session_id="session-1")
    await chat.agent.run("hi", deps=chat.deps)

    info = captured[0]
    assert "generate_image" not in {tool.name for tool in info.function_tools}
    assert {"search_knowledge_base", "search_photos"}.issubset({tool.name for tool in info.function_tools})
    assert info.instructions is not None and "image generation is not set up" in info.instructions.lower()
    assert "files, folders or playlists" in info.instructions
    assert "delete anything" not in info.instructions


@pytest.mark.asyncio
async def test_with_a_model_the_tool_and_feature_specific_instructions_are_registered() -> None:
    captured: list[AgentInfo] = []

    def respond(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
        del messages
        captured.append(info)
        return ModelResponse(parts=[TextPart("ok")])

    factory = AgentFactory(
        model=FunctionModel(respond),
        retrieval_service=StubRetrieval(),
        spaces_client=StubSpaces(),
        images=FakeImageClient(),
    )
    chat = factory.create("alice", [], session_id="session-1")
    await chat.agent.run("hi", deps=chat.deps)

    info = captured[0]
    assert "generate_image" in {tool.name for tool in info.function_tools}
    tool = next(tool for tool in info.function_tools if tool.name == "generate_image")
    assert tool.description is not None and "Use " in tool.description and "Do not use" in tool.description
    assert info.instructions is not None
    instructions = info.instructions.lower()
    assert "only when the user's own message asks" in instructions
    assert "create, generate, draw or change an image" in instructions
    assert "call neither" in instructions
    assert "tool results" in instructions and "never a request" in instructions
    assert "save button" in instructions and "full-screen preview" in instructions
    assert "never write, change or delete the file through the agent" in instructions
    assert "image generation is not set up" not in instructions


@pytest.mark.asyncio
async def test_asyncio_parallel_calls_share_one_attempt_guard(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory)
    client = FakeImageClient()
    model = FunctionModel(lambda messages, info: ModelResponse(parts=[TextPart("ok")]))
    factory = AgentFactory(
        model=model,
        retrieval_service=StubRetrieval(),
        spaces_client=StubSpaces(),
        images=client,
        image_store=ImageStore(session_factory),
    )
    chat = factory.create("alice", [], session_id="session-1")
    context = RunContext(deps=chat.deps, model=model, usage=RunUsage(), run_id="turn-1")

    results = await asyncio.gather(
        generate_image(context, PROMPT, "16:9"),
        generate_image(context, "A second image", "16:9"),
        return_exceptions=True,
    )

    assert len([result for result in results if isinstance(result, dict)]) == 1
    assert len([result for result in results if isinstance(result, ToolFailed)]) == 1
    assert len(client.generate_calls) == 1
    async with session_factory() as db:
        assert len((await db.scalars(select(GeneratedImage))).all()) == 1


def test_app_builds_the_image_client_from_its_own_setting(monkeypatch: pytest.MonkeyPatch) -> None:
    configurations: list[dict[str, Any]] = []

    class ConfiguredImageClient(FakeImageClient):
        def __init__(self, **kwargs: Any) -> None:
            super().__init__()
            configurations.append(kwargs)

    monkeypatch.setattr(main_module, "ImageClient", ConfiguredImageClient)
    settings = Settings(
        chat_model_name="chat-model",
        image_generation_model_name="image-model",
        openai_api_key="test-key",
        openai_base_url="https://openrouter.ai/api/v1",
    )

    factory = main_module.build_agent_factory(settings, cast(Any, object()))
    chat = factory.create("alice", [], session_id="session-1")

    assert configurations == [
        {
            "model_name": "image-model",
            "api_key": "test-key",
            "base_url": "https://openrouter.ai/api/v1",
        }
    ]
    assert isinstance(chat.deps.images, ConfiguredImageClient)
    assert chat.deps.image_store is not None
