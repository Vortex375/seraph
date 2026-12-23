import asyncio
import base64
import hashlib
import json
import logging
from collections.abc import AsyncIterator
from io import BytesIO
from pathlib import Path
from typing import Any, cast

import pytest
from fastavro import schemaless_reader, schemaless_writer
from pydantic_ai import ModelMessage, ModelResponse, RunContext, TextPart, ToolFailed, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, FunctionModel
from pydantic_ai.usage import RunUsage
from sqlalchemy import select
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from app import main as main_module
from app.settings import Settings
from chat.agent_factory import AgentFactory
from chat.file_access import AgentFileAccessService
from chat.gallery_client import GalleryAiUnavailable, GalleryHit, GalleryPerson
from chat.image_tools import generate_image
from chat.turns import TurnEvent, run_turn
from documents.models import ChatSession, ChatTurnSource, GeneratedImage, ReferenceProposal
from images.client import ImageCapabilities, ImageResult, ImageServiceError
from images.references import THUMBNAIL_REQUEST_SCHEMA, THUMBNAIL_RESPONSE_SCHEMA, ReferencePhotoPipeline
from images.store import ImageStore
from spaces.client import ResolvedSpace
from tests.support import FakeGalleryClient, StubFile, StubRetrieval, StubSpaces, make_file_info

PROMPT = "A lighthouse in a storm, as a watercolour"
IMAGE_BYTES = b"\x89PNG\r\n\x1a\n\x00binary\xffpayload"
THUMB_BYTES = b"\xff\xd8thumbnail-bytes\xff\xd9"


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


def _thumb_path(provider_id: str, path: str) -> str:
    digest = hashlib.sha256(f"{provider_id}:{path}".encode()).hexdigest()[:16]
    return f"/thumbnails/{digest}.jpg"


class ThumbnailNatsDouble:
    """NATS double answering ``seraph.thumbnail.request`` like the real thumbnailer's contract."""

    def __init__(self) -> None:
        self.calls: list[dict[str, Any]] = []
        self.failures: set[str] = set()

    async def request(self, subject: str, payload: bytes, timeout: float, headers: dict[str, str]) -> Any:
        del subject, timeout, headers
        request = cast(dict[str, Any], schemaless_reader(BytesIO(payload), THUMBNAIL_REQUEST_SCHEMA, None))
        self.calls.append(request)
        error = "cannot render" if request["path"] in self.failures else ""
        response = {
            "error": error,
            "errorClass": "Corrupt" if error else "",
            "providerId": "" if error else "thumbs",
            "path": "" if error else _thumb_path(request["providerId"], request["path"]),
        }
        buffer = BytesIO()
        schemaless_writer(buffer, THUMBNAIL_RESPONSE_SCHEMA, response)
        return type("Message", (), {"data": buffer.getvalue()})()


class ThumbnailProviderDouble:
    """File provider double: ``paths`` for stat, ``file_data`` for Thumbnail bytes.

    ``open_file`` returns a fresh handle each time, like re-opening a real file: a test that
    reads the same Thumbnail in two turns must see its bytes twice.
    """

    def __init__(self) -> None:
        self.paths: dict[str, Any] = {}
        self.file_data: dict[str, bytes] = {}

    async def stat(self, path: str, *, use_cache: bool = True) -> Any:
        del use_cache
        try:
            return self.paths[path]
        except KeyError:
            raise FileNotFoundError(path) from None

    async def open_file(self, path: str, flag: int, perm: int) -> StubFile:
        del flag, perm
        try:
            return StubFile(self.file_data[path])
        except KeyError:
            raise FileNotFoundError(path) from None


class ReferenceHarness:
    """Gallery, Spaces, providers and thumbnailer doubles for the Reference Photo tools (T027)."""

    def __init__(self, people: list[GalleryPerson], hits: list[GalleryHit]) -> None:
        self.gallery = FakeGalleryClient(people=people, hits=hits)
        self.nc = ThumbnailNatsDouble()
        self.providers = {"real-a": ThumbnailProviderDouble(), "thumbs": ThumbnailProviderDouble()}
        self.spaces = StubSpaces(spaces={"space-a": ResolvedSpace(provider_id="real-a", path="/mount-a")})
        self.file_access = AgentFileAccessService(
            spaces_client=self.spaces,
            file_provider_factory=self.providers.__getitem__,
            search_client=None,
        )
        self.pipeline = ReferencePhotoPipeline(
            file_access=self.file_access,
            nc=self.nc,
            file_provider_factory=self.providers.__getitem__,
        )

    def add_photo(self, path: str, space: str = "space-a") -> None:
        resolved = self.spaces.spaces[space]
        self.providers[resolved.provider_id].paths[resolved.path.rstrip("/") + path] = make_file_info(
            Path(path).name, 100, 1, False
        )

    def add_thumbnail(self, source_path: str, data: bytes = THUMB_BYTES) -> None:
        self.providers["thumbs"].file_data[_thumb_path("real-a", f"/mount-a{source_path}")] = data


def _hit(path: str) -> GalleryHit:
    return GalleryHit(provider_id="space-a", path=path)


def _reference_urls(paths: list[str]) -> list[dict[str, Any]]:
    """The ``input_references`` entries the confirmed photos must produce, in order."""
    encoded = base64.b64encode(THUMB_BYTES).decode()
    return [
        {"type": "image_url", "image_url": {"url": f"data:image/jpeg;base64,{encoded}"}} for _ in paths
    ]


def _factory(
    stream_function: Any,
    client: FakeImageClient | None,
    store: ImageStore,
    *,
    gallery: FakeGalleryClient | None = None,
    references_factory: Any = None,
) -> AgentFactory:
    # The Reference Photo pipeline carries its own doubles; the factory only needs a per-turn
    # file access instance to build it from. Without a references factory the factory stays
    # exactly as the pre-US3 tests built it.
    extra: dict[str, Any] = {}
    if references_factory is not None:
        extra["file_access_factory"] = lambda: object()
        extra["references_factory"] = references_factory
    return AgentFactory(
        model=FunctionModel(stream_function=stream_function),
        retrieval_service=StubRetrieval(),
        spaces_client=StubSpaces(),
        gallery=gallery,
        images=client,
        image_store=store,
        **extra,
    )


async def _seed_session(session_factory: async_sessionmaker[AsyncSession]) -> None:
    async with session_factory() as db:
        db.add(ChatSession(id="session-1", user_id="alice", title="Inbox"))
        await db.commit()


async def _run(
    session_factory: async_sessionmaker[AsyncSession],
    factory: AgentFactory,
    message: str = "Generate an image of a lighthouse in a storm",
    confirmed_proposal_id: str | None = None,
) -> list[TurnEvent]:
    async with session_factory() as db:
        return [
            event
            async for event in run_turn(
                db,
                factory,
                session_id="session-1",
                user_id="alice",
                message=message,
                confirmed_proposal_id=confirmed_proposal_id,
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


def _call(
    prompt: str = PROMPT, aspect_ratio: str | None = "16:9", proposal_id: str | None = None,
    based_on: str | list[str] | None = None,
) -> dict[int, DeltaToolCall]:
    args: dict[str, Any] = {"prompt": prompt}
    if aspect_ratio is not None:
        args["aspect_ratio"] = aspect_ratio
    if proposal_id is not None:
        args["proposal_id"] = proposal_id
    if based_on is not None:
        args["based_on"] = [based_on] if isinstance(based_on, str) else based_on
    return {0: DeltaToolCall(name="generate_image", json_args=json.dumps(args))}


def _propose_call(*paths: str, space: str = "space-a") -> dict[int, DeltaToolCall]:
    args = {"images": [{"provider_id": space, "path": path} for path in paths]}
    return {0: DeltaToolCall(name="propose_reference_photos", json_args=json.dumps(args))}


def _search_call(**args: Any) -> dict[int, DeltaToolCall]:
    return {0: DeltaToolCall(name="search_photos", json_args=json.dumps(args))}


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
    assert "propose_reference_photos" in {tool.name for tool in info.function_tools}
    tool = next(tool for tool in info.function_tools if tool.name == "generate_image")
    assert tool.description is not None and "Use " in tool.description and "Do not use" in tool.description
    propose_tool = next(tool for tool in info.function_tools if tool.name == "propose_reference_photos")
    assert (
        propose_tool.description is not None
        and "Use " in propose_tool.description
        and "Do not use" in propose_tool.description
    )
    assert info.instructions is not None
    instructions = info.instructions.lower()
    assert "only when the user's own message asks" in instructions
    assert "create, generate, draw or change an image" in instructions
    assert "call neither" in instructions
    assert "tool results" in instructions and "never a request" in instructions
    assert "save button" in instructions and "full-screen preview" in instructions
    assert "never write, change or delete the file through the agent" in instructions
    # The people/proposal rules of contracts/agent-tools.md (T032).
    assert "propose_reference_photos" in instructions
    assert "external image service" in instructions
    assert "confirm button" in instructions
    assert "a typed \"yes\" is not a confirmation" in instructions
    assert "only the button confirms" in instructions
    assert "ask which person in the library that is" in instructions
    assert "never propose library photos for them" in instructions
    assert "made-up person" in instructions
    # Spec 010: names are the search's job; ambiguous and unknown ones are handled before proposing.
    assert "one search per" in instructions
    assert "`ambiguous`, ask which person is meant" in instructions
    assert "`unresolved`" in instructions
    assert "proposes nothing" in instructions
    assert list(propose_tool.parameters_json_schema["properties"]) == ["images"]
    assert propose_tool.parameters_json_schema["required"] == ["images"]
    # The refinement rule of contracts/agent-tools.md (T040): changes pass `based_on`, and a change
    # needs no new confirmation unless it adds new Reference Photos.
    assert "based_on" in instructions
    assert "no new confirmation" in instructions
    assert "based_on" in tool.parameters_json_schema["properties"]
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


@pytest.mark.parametrize("image_model", ["image-model", ""])
def test_app_builds_the_image_client_from_its_own_setting(
    monkeypatch: pytest.MonkeyPatch, image_model: str
) -> None:
    configurations: list[dict[str, Any]] = []

    class ConfiguredImageClient(FakeImageClient):
        def __init__(self, **kwargs: Any) -> None:
            super().__init__()
            configurations.append(kwargs)

    monkeypatch.setattr(main_module, "ImageClient", ConfiguredImageClient)
    settings = Settings(
        chat_model_name="chat-model",
        image_generation_model_name=image_model,
        openai_api_key="test-key",
        openai_base_url="https://openrouter.ai/api/v1",
    )

    factory = main_module.build_agent_factory(settings, cast(Any, object()))
    chat = factory.create("alice", [], session_id="session-1")

    if image_model:
        assert configurations == [
            {
                "model_name": "image-model",
                "api_key": "test-key",
                "base_url": "https://openrouter.ai/api/v1",
            }
        ]
        assert isinstance(chat.deps.images, ConfiguredImageClient)
        assert chat.deps.image_store is not None
        # The production wiring must reach the turn: without it, proposals and confirmed
        # generations would fail at runtime with "Photo search is unavailable".
        assert chat.deps.references is not None
    else:
        assert configurations == []
        assert chat.deps.images is None
        assert chat.deps.image_store is None
        assert chat.deps.references is None


# --- T027: FR-013 confirmation ownership for Reference Photos ------------------------------

ANNA = GalleryPerson(id="anna-id", name="Anna")


def _propose_factory(
    script: Any,
    client: FakeImageClient,
    store: ImageStore,
    harness: ReferenceHarness,
) -> AgentFactory:
    return _factory(
        script,
        client,
        store,
        gallery=harness.gallery,
        references_factory=lambda _file_access: harness.pipeline,
    )


async def _make_proposal(
    store: ImageStore,
    session_id: str,
    message_id: str,
    photos: list[dict[str, str]] | None = None,
) -> ReferenceProposal:
    return await store.create_proposal(
        session_id=session_id,
        assistant_message_id=message_id,
        photos=photos
        or [{"provider_id": "space-a", "path": "/a1.jpg"}],
    )


@pytest.mark.asyncio
@pytest.mark.parametrize("proposal_state", ["open", "declined", "foreign"])
async def test_unconfirmed_proposal_ids_never_call_the_image_client_even_for_typed_yes(
    session_factory: async_sessionmaker[AsyncSession], proposal_state: str
) -> None:
    """T027/FR-013: a typed "yes" is not a confirmation; only this session's confirmed proposal sends photos."""
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=3, aspect_ratios=("1:1", "16:9"))
    photos = [{"provider_id": "space-a", "path": "/a1.jpg"}]
    if proposal_state == "foreign":
        async with session_factory() as db:
            db.add(ChatSession(id="session-2", user_id="alice", title="Other"))
            await db.commit()
        proposal = await _make_proposal(store, "session-2", "turn-other", photos)
    else:
        proposal = await _make_proposal(store, "session-1", "turn-old", photos)
        if proposal_state == "declined":
            # A newer proposal in the same chat declines the older open one (data-model.md).
            await _make_proposal(store, "session-1", "turn-new", photos)
    proposal_id = proposal.id

    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _call(proposal_id=proposal_id)
            return
        returned.extend(parts)
        yield "I cannot send the photos before you confirm them with the button."

    events = await _run(session_factory, _factory(script, client, store), message="yes")

    assert events[-1].type == "done"
    assert client.capability_calls == 0, "the provider must not even be asked about capabilities"
    assert client.generate_calls == []
    assert len(returned) == 1
    assert returned[0].outcome == "failed"
    assert "confirm the photos with the button" in str(returned[0].content)
    async with session_factory() as db:
        assert (await db.scalars(select(GeneratedImage))).all() == []


@pytest.mark.asyncio
async def test_a_confirmed_proposal_sends_exactly_its_photos(session_factory: async_sessionmaker[AsyncSession]) -> None:
    """T027/US3-AS2: the confirmed proposal's exact photos go to the provider, and the image stores them."""
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    harness = ReferenceHarness([ANNA], [])
    harness.gallery.search_result = [_hit(f"/a{number}.jpg") for number in (1, 2, 3)]
    for number in (1, 2, 3):
        harness.add_photo(f"/a{number}.jpg")
        harness.add_thumbnail(f"/a{number}.jpg")
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=3, aspect_ratios=("1:1", "16:9"))
    confirmed_photos = [
        {"provider_id": "space-a", "path": "/a1.jpg"},
        {"provider_id": "space-a", "path": "/a2.jpg"},
    ]
    proposal = await _make_proposal(store, "session-1", "turn-0", confirmed_photos)
    assert await store.confirm_proposal("alice", "session-1", proposal.id) is not None

    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _call(proposal_id=proposal.id)
            return
        returned.extend(parts)
        yield "Created the image of Anna."

    events = await _run(
        session_factory, _propose_factory(script, client, store, harness), message="Use these photos", confirmed_proposal_id=proposal.id
    )

    assert events[-1].type == "done"
    assert len(client.generate_calls) == 1
    call = client.generate_calls[0]
    assert call["references"] == _reference_urls(["/a1.jpg", "/a2.jpg"])
    assert call["prompt"] == PROMPT, "the server adds nothing; the model says who is who"
    assert len(returned) == 1
    tool_result = _content(returned[0])
    assert tool_result["references"] == confirmed_photos

    stored = await ImageStore(session_factory).get_image("alice", "session-1", tool_result["image_id"])
    assert stored is not None
    # FR-013/FR-016: the exact confirmed coordinates, not anything the model could have chosen.
    assert stored.reference_photos == confirmed_photos


@pytest.mark.asyncio
async def test_a_proposal_in_the_same_turn_blocks_generation(session_factory: async_sessionmaker[AsyncSession]) -> None:
    """T027/R6: after a proposal, generate_image is refused for the rest of that turn."""
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    harness = ReferenceHarness([ANNA], [_hit("/a1.jpg")])
    harness.add_photo("/a1.jpg")
    harness.add_thumbnail("/a1.jpg")
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=3, aspect_ratios=("1:1", "16:9"))

    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        proposes = [part for part in parts if part.tool_name == "propose_reference_photos"]
        if not proposes:
            yield _propose_call("/a1.jpg")
            return
        if len(parts) == 1:
            yield _call(proposal_id=_content(proposes[0])["proposal_id"])
            return
        returned.extend(parts)
        yield "The proposal waits for the button; nothing was generated."

    events = await _run(
        session_factory, _propose_factory(script, client, store, harness),
        message="Generate an image of Anna on the moon",
    )

    assert events[-1].type == "done"
    assert client.generate_calls == []
    assert client.capability_calls == 1, "only the proposal's reference-limit read"
    assert len(returned) == 2
    assert returned[0].tool_name == "propose_reference_photos"
    assert returned[0].outcome == "success"
    assert returned[1].tool_name == "generate_image"
    assert returned[1].outcome == "failed"
    assert "photo search" in str(returned[1].content).lower()
    assert events[-1].proposal is not None
    assert events[-1].proposal["status"] == "open"
    async with session_factory() as db:
        proposals = (await db.scalars(select(ReferenceProposal))).all()
        assert len(proposals) == 1
        assert proposals[0].status == "open"
        assert (await db.scalars(select(GeneratedImage))).all() == []


@pytest.mark.asyncio
async def test_a_button_press_allows_one_turn_so_a_later_turn_cannot_send_the_photos_again(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    """One press, one send: afterwards even a confirmed proposal id sends nothing."""
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    harness = ReferenceHarness([ANNA], [])
    harness.add_photo("/a1.jpg")
    harness.add_thumbnail("/a1.jpg")
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=3, aspect_ratios=("1:1", "16:9"))
    photos = [{"provider_id": "space-a", "path": "/a1.jpg"}]
    proposal = await _make_proposal(store, "session-1", "turn-0", photos)
    assert await store.confirm_proposal("alice", "session-1", proposal.id) is not None

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        initial = str(getattr(messages[0].parts[0], "content", ""))
        parts = _returns(messages)
        if initial.startswith("Use these photos"):
            if not parts:
                yield _call(proposal_id=proposal.id)
                return
            yield "The image service did not answer, so no image was created."
            return
        if not parts:
            yield _call(proposal_id=proposal.id)
            return
        yield "Please confirm the photos again."

    factory = _propose_factory(script, client, store, harness)

    client.generate_error = ImageServiceError("The image service did not answer")
    first_turn = factory.create("alice", [], session_id="session-1", confirmed_proposal_id=proposal.id)
    first_items = [item async for item in first_turn.stream("Use these photos", run_id="turn-1")]
    assert "did not answer" in "".join(item for item in first_items if isinstance(item, str))
    first_returns = [
        part
        for message in first_turn.history
        for part in message.parts
        if isinstance(part, ToolReturnPart)
    ]
    assert len(first_returns) == 1
    assert first_returns[0].outcome == "failed"
    assert "did not answer" in str(first_returns[0].content)
    async with session_factory() as db:
        assert (await db.scalars(select(GeneratedImage))).all() == []

    client.generate_error = None
    second_turn = factory.create("alice", [], session_id="session-1")
    second_items = [item async for item in second_turn.stream("Try the same photos again", run_id="turn-2")]
    assert "Please confirm the photos again." in second_items
    assert len(client.generate_calls) == 1, "only the turn the press started reached the provider"
    async with session_factory() as db:
        assert (await db.scalars(select(GeneratedImage))).all() == []


@pytest.mark.asyncio
async def test_a_proposal_adds_no_agent_links(session_factory: async_sessionmaker[AsyncSession]) -> None:
    """T027/R7: a proposal never becomes a photo strip; only its card and the tool result exist."""
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    harness = ReferenceHarness([ANNA], [])
    harness.add_photo("/a1.jpg")
    harness.add_photo("/a2.jpg")
    harness.add_thumbnail("/a1.jpg")
    harness.add_thumbnail("/a2.jpg")
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=3, aspect_ratios=("1:1", "16:9"))

    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _propose_call("/a1.jpg", "/a2.jpg")
            return
        returned.extend(parts)
        yield "Please check the proposed photos and tap the button."

    events = await _run(
        session_factory, _propose_factory(script, client, store, harness),
        message="Generate an image of Anna on the moon",
    )

    assert events[-1].type == "done"
    assert all(event.citations == [] for event in events)
    assert len(returned) == 1
    tool_result = _content(returned[0])
    assert set(tool_result) == {"proposal_id", "photos"}
    assert tool_result["photos"] == [
        {"provider_id": "space-a", "path": "/a1.jpg"},
        {"provider_id": "space-a", "path": "/a2.jpg"},
    ]
    async with session_factory() as db:
        assert (await db.scalars(select(ChatTurnSource))).all() == []


@pytest.mark.asyncio
async def test_a_second_proposal_in_the_same_turn_fails(session_factory: async_sessionmaker[AsyncSession]) -> None:
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    harness = ReferenceHarness([ANNA], [_hit("/a1.jpg")])
    harness.add_photo("/a1.jpg")
    harness.add_thumbnail("/a1.jpg")
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=3, aspect_ratios=("1:1", "16:9"))

    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if len(parts) < 2:
            yield _propose_call("/a1.jpg")
            return
        returned.extend(parts)
        yield "One proposal per turn is the rule."

    events = await _run(
        session_factory, _propose_factory(script, client, store, harness),
        message="Generate an image of Anna on the moon",
    )

    assert events[-1].type == "done"
    assert len(returned) == 2
    assert returned[0].outcome == "success"
    assert returned[1].outcome == "failed"
    assert "one photo proposal" in str(returned[1].content).lower()
    async with session_factory() as db:
        assert len((await db.scalars(select(ReferenceProposal))).all()) == 1


@pytest.mark.asyncio
async def test_search_then_propose_in_one_turn_and_nothing_is_sent_without_the_button(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    """Spec 010 US3: the agent finds a photo and proposes it; typing "yes" afterwards sends nothing."""
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    harness = ReferenceHarness([ANNA], [_hit("/a1.jpg")])
    harness.add_photo("/a1.jpg")
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=3, aspect_ratios=("1:1", "16:9"))
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        prompts = [getattr(part, "content", None) for part in messages[-1].parts]
        if "yes" in prompts:
            proposal_id = _content(next(p for p in parts if p.tool_name == "propose_reference_photos"))["proposal_id"]
            yield _call(proposal_id=proposal_id)
        elif not parts:
            yield _search_call(people=["Anna"])
        elif len(parts) == 1:
            yield _propose_call(_content(parts[0])["photos"][0]["path"])
        else:
            returned[:] = parts
            yield "Please tap the button."

    factory = _propose_factory(script, client, store, harness)
    events = await _run(session_factory, factory, message="Anna on the moon, please generate it")

    assert [(part.tool_name, part.outcome) for part in returned] == [
        ("search_photos", "success"),
        ("propose_reference_photos", "success"),
    ]
    assert events[-1].proposal is not None
    assert events[-1].proposal["photos"] == [{"provider_id": "space-a", "path": "/a1.jpg"}]

    assert (await _run(session_factory, factory, message="yes"))[-1].type == "done"
    assert client.generate_calls == []


@pytest.mark.asyncio
@pytest.mark.parametrize(("path", "space"), [("/invented.jpg", "space-a"), ("/a1.jpg", "someone-elses-space")])
async def test_an_invented_or_foreign_image_is_refused_and_nothing_is_proposed(
    session_factory: async_sessionmaker[AsyncSession], path: str, space: str
) -> None:
    await _seed_session(session_factory)
    harness = ReferenceHarness([], [])
    harness.add_photo("/a1.jpg")
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=3)
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _propose_call(path, space=space)
            return
        returned.extend(parts)
        yield "I could not open that image."

    factory = _propose_factory(script, client, ImageStore(session_factory), harness)
    events = await _run(session_factory, factory, message="Change that picture")

    assert events[-1].type == "done"
    assert events[-1].proposal is None
    assert returned[0].outcome == "failed"
    assert "missing or inaccessible" in str(returned[0].content)
    async with session_factory() as db:
        assert (await db.scalars(select(ReferenceProposal))).all() == []


# --- T039: FR-006 refinement of a Generated Image (`based_on`, research.md R9) ---------------

EARLIER_BYTES = b"\x89PNG\r\n\x1a\nearlier-image-bytes"


def _image_url(data: bytes, media_type: str = "image/png") -> dict[str, Any]:
    """One ``references`` entry carrying exactly these bytes."""
    return {
        "type": "image_url",
        "image_url": {"url": f"data:{media_type};base64,{base64.b64encode(data).decode()}"},
    }


async def _seed_image(
    store: ImageStore,
    *,
    session_id: str = "session-1",
    message_id: str = "turn-0",
    reference_photos: list[dict[str, str]] | None = None,
    data: bytes = EARLIER_BYTES,
) -> GeneratedImage:
    return await store.save_image(
        session_id=session_id,
        assistant_message_id=message_id,
        prompt="An earlier lighthouse",
        media_type="image/png",
        data=data,
        reference_photos=reference_photos or [],
    )


@pytest.mark.asyncio
async def test_based_on_sends_the_earlier_image_first_and_keeps_its_row(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    """US5-AS1/FR-006: a change sends the earlier Generated Image as the first reference; both rows stay."""
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    earlier = await _seed_image(store)
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=1, aspect_ratios=("1:1", "16:9"))
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _call(prompt="Make it night-time", based_on=earlier.id)
            return
        returned.extend(parts)
        yield "Created the night-time version."

    events = await _run(session_factory, _factory(script, client, store), message="Make it night-time")

    assert events[-1].type == "done"
    assert len(client.generate_calls) == 1
    call = client.generate_calls[0]
    assert call["references"] == [_image_url(EARLIER_BYTES)], "the earlier image must be the only reference"
    assert call["prompt"].startswith("Make it night-time")
    assert len(returned) == 1
    assert returned[0].outcome == "success"
    tool_result = _content(returned[0])
    assert tool_result["references"] == []

    new_image = await store.get_image("alice", "session-1", tool_result["image_id"])
    assert new_image is not None
    assert new_image.based_on_id == earlier.id
    assert new_image.reference_photos == []
    # The earlier row is kept, untouched, with its own bytes (FR-006).
    kept = await store.get_image("alice", "session-1", earlier.id)
    assert kept is not None
    assert kept.assistant_message_id == "turn-0"
    assert kept.data == EARLIER_BYTES
    async with session_factory() as db:
        assert len((await db.scalars(select(GeneratedImage))).all()) == 2


@pytest.mark.asyncio
@pytest.mark.parametrize("origin", ["foreign", "unknown"])
async def test_a_based_on_id_outside_this_session_is_refused_without_sending_anything(
    session_factory: async_sessionmaker[AsyncSession], origin: str
) -> None:
    """T039: contract check 4 — an id from another session or an unknown id never reaches the provider."""
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    if origin == "foreign":
        async with session_factory() as db:
            db.add(ChatSession(id="session-2", user_id="alice", title="Other"))
            await db.commit()
        earlier = await _seed_image(store, session_id="session-2", message_id="turn-other")
        based_on = earlier.id
    else:
        based_on = "00000000-0000-0000-0000-000000000000"
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=3, aspect_ratios=("1:1", "16:9"))
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _call(prompt="Make it night-time", based_on=based_on)
            return
        returned.extend(parts)
        yield "I could not find that image in this chat."

    events = await _run(session_factory, _factory(script, client, store), message="Make it night-time")

    assert events[-1].type == "done", "FR-025: a refusal must not end or damage the chat"
    assert client.capability_calls == 0, "the refusal happens before the provider is even asked"
    assert client.generate_calls == []
    assert len(returned) == 1
    assert returned[0].outcome == "failed"
    assert "not in this chat" in str(returned[0].content)
    async with session_factory() as db:
        images = (await db.scalars(select(GeneratedImage))).all()
        assert len(images) == (1 if origin == "foreign" else 0), "only the pre-existing row remains"


@pytest.mark.asyncio
async def test_based_on_carries_reference_photos_forward_without_resending_them(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    """US5-AS2/FR-013/FR-016: the confirmed photos stay listed but are not sent again; no new confirmation."""
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    harness = ReferenceHarness([ANNA], [])
    harness.add_photo("/a1.jpg")
    harness.add_thumbnail("/a1.jpg")
    anna = {"provider_id": "space-a", "path": "/a1.jpg"}
    earlier = await _seed_image(store, reference_photos=[anna])
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=1, aspect_ratios=("1:1", "16:9"))
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _call(prompt="Same, but in portrait format", based_on=earlier.id)
            return
        returned.extend(parts)
        yield "Created the portrait version."

    events = await _run(
        session_factory, _propose_factory(script, client, store, harness), message="Same, but in portrait format"
    )

    assert events[-1].type == "done"
    assert len(client.generate_calls) == 1
    call = client.generate_calls[0]
    assert call["references"] == [_image_url(EARLIER_BYTES)], "only the earlier image is sent"
    assert call["references"] != _reference_urls(["/a1.jpg"]), "Anna's Thumbnail must not be sent again"
    assert len(returned) == 1
    assert returned[0].outcome == "success", "a change needs no new confirmation (FR-013 version chain)"
    tool_result = _content(returned[0])
    assert tool_result["references"] == [anna], "FR-016: the answer still shows the photos it is based on"
    stored = await store.get_image("alice", "session-1", tool_result["image_id"])
    assert stored is not None
    assert stored.reference_photos == [anna], "the earlier Reference Photos are carried into the new row"
    assert stored.based_on_id == earlier.id
    async with session_factory() as db:
        assert (await db.scalars(select(ReferenceProposal))).all() == [], "no proposal was needed or created"


@pytest.mark.asyncio
async def test_based_on_with_a_new_proposal_appends_its_photos_after_the_earlier_image(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    """US5-AS3 at the tool level: a newly confirmed proposal is sent after the earlier image."""
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    harness = ReferenceHarness([ANNA], [])
    harness.add_photo("/b1.jpg")
    harness.add_thumbnail("/b1.jpg")
    anna = {"provider_id": "space-a", "path": "/a1.jpg"}
    earlier = await _seed_image(store, reference_photos=[anna])
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=2, aspect_ratios=("1:1", "16:9"))
    ben_photos = [{"provider_id": "space-a", "path": "/b1.jpg"}]
    proposal = await _make_proposal(store, "session-1", "turn-1", ben_photos)
    assert await store.confirm_proposal("alice", "session-1", proposal.id) is not None
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _call(prompt="Add Ben next to her", based_on=earlier.id, proposal_id=proposal.id)
            return
        returned.extend(parts)
        yield "Created the version with Ben."

    events = await _run(
        session_factory, _propose_factory(script, client, store, harness), message="Add Ben next to her", confirmed_proposal_id=proposal.id
    )

    assert events[-1].type == "done"
    assert len(client.generate_calls) == 1
    call = client.generate_calls[0]
    assert call["references"] == [_image_url(EARLIER_BYTES)] + _reference_urls(["/b1.jpg"]), (
        "the earlier image stays first; only the new photos are appended"
    )
    tool_result = _content(returned[0])
    assert tool_result["references"] == [anna, ben_photos[0]]
    stored = await store.get_image("alice", "session-1", tool_result["image_id"])
    assert stored is not None
    assert stored.reference_photos == [anna, ben_photos[0]], "earlier photos plus the new confirmed ones"
    assert stored.based_on_id == earlier.id


@pytest.mark.asyncio
async def test_a_new_proposal_repeating_an_earlier_photo_is_listed_only_once(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    """T039: the combined reference_photos list is deduplicated by photo coordinates."""
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    harness = ReferenceHarness([ANNA], [])
    harness.add_photo("/a1.jpg")
    harness.add_thumbnail("/a1.jpg")
    anna = {"provider_id": "space-a", "path": "/a1.jpg"}
    earlier = await _seed_image(store, reference_photos=[anna])
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=2, aspect_ratios=("1:1", "16:9"))
    proposal = await _make_proposal(store, "session-1", "turn-1", [anna])
    assert await store.confirm_proposal("alice", "session-1", proposal.id) is not None
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _call(prompt="Make it night-time", based_on=earlier.id, proposal_id=proposal.id)
            return
        returned.extend(parts)
        yield "Created the night-time version."

    events = await _run(
        session_factory, _propose_factory(script, client, store, harness), message="Make it night-time", confirmed_proposal_id=proposal.id
    )

    assert events[-1].type == "done"
    assert returned[0].outcome == "success"
    call = client.generate_calls[0]
    assert call["references"] == [_image_url(EARLIER_BYTES)] + _reference_urls(["/a1.jpg"])
    tool_result = _content(returned[0])
    stored = await store.get_image("alice", "session-1", tool_result["image_id"])
    assert stored is not None
    assert stored.reference_photos == [anna], "the repeated photo is listed once"


@pytest.mark.asyncio
async def test_the_earlier_image_counts_towards_the_models_reference_limit(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    """T040: earlier image plus new photos together must fit the model's reference limit."""
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    harness = ReferenceHarness([ANNA], [])
    harness.add_photo("/b1.jpg")
    harness.add_thumbnail("/b1.jpg")
    earlier = await _seed_image(store)
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=1, aspect_ratios=("1:1", "16:9"))
    proposal = await _make_proposal(
        store, "session-1", "turn-1", [{"provider_id": "space-a", "path": "/b1.jpg"}]
    )
    assert await store.confirm_proposal("alice", "session-1", proposal.id) is not None
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _call(prompt="Add Ben next to her", based_on=earlier.id, proposal_id=proposal.id)
            return
        returned.extend(parts)
        yield "I could not make that change with this model."

    events = await _run(
        session_factory, _propose_factory(script, client, store, harness), message="Add Ben next to her", confirmed_proposal_id=proposal.id
    )

    assert events[-1].type == "done"
    assert client.generate_calls == []
    assert len(returned) == 1
    assert returned[0].outcome == "failed"
    assert "at most 1" in str(returned[0].content), "the refusal must name the model's limit"
    async with session_factory() as db:
        images = (await db.scalars(select(GeneratedImage))).all()
        assert len(images) == 1, "only the earlier image remains"


@pytest.mark.asyncio
async def test_a_text_only_model_cannot_change_a_generated_image_and_says_so(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    """T039: a model with no image input fails the change with an explanation, never silently."""
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    earlier = await _seed_image(store)
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=0, aspect_ratios=("1:1", "16:9"))
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _call(prompt="Make it night-time", based_on=earlier.id)
            return
        returned.extend(parts)
        yield "This image model cannot change an existing image."

    events = await _run(session_factory, _factory(script, client, store), message="Make it night-time")

    assert events[-1].type == "done", "FR-025: the chat stays usable"
    assert client.generate_calls == []
    assert len(returned) == 1
    assert returned[0].outcome == "failed"
    assert "takes no input images" in str(returned[0].content)
    async with session_factory() as db:
        images = (await db.scalars(select(GeneratedImage))).all()
        assert len(images) == 1, "the earlier image is kept and nothing new is stored"


# --- spec 010: the Source Image ----------------------------------------------------------


@pytest.mark.asyncio
async def test_the_instruction_names_the_source_image_and_based_on_sends_its_bytes_first(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    store = ImageStore(session_factory)
    chat_session, (source,) = await store.create_source_chat("alice", [("image/jpeg", EARLIER_BYTES)])
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=1)
    instructions: list[str] = []
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        instructions.append(info.instructions or "")
        parts = _returns(messages)
        if not parts:
            yield _call(prompt="Make the sky warmer", based_on=source.id)
            return
        returned.extend(parts)
        yield "Done."

    async with session_factory() as db:
        events = [
            event
            async for event in run_turn(
                db,
                _factory(script, client, store),
                session_id=chat_session.id,
                user_id="alice",
                message="Make the sky warmer",
            )
        ]

    assert events[-1].type == "done"
    assert f"picture 1 = `{source.id}`" in instructions[0]
    assert "keep everything the message does not ask to change" in instructions[0]
    assert "ask for no confirmation" in instructions[0]
    assert "create no image" in instructions[0]
    assert client.generate_calls[0]["references"] == [_image_url(EARLIER_BYTES, "image/jpeg")]
    stored = await store.get_image("alice", chat_session.id, _content(returned[0])["image_id"])
    assert stored is not None
    assert (stored.based_on_id, stored.reference_photos) == (source.id, [])


@pytest.mark.asyncio
async def test_another_chats_source_image_is_refused_and_named_in_no_instruction(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory)
    store = ImageStore(session_factory)
    _, (source,) = await store.create_source_chat("alice", [("image/jpeg", EARLIER_BYTES)])
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=1)
    instructions: list[str] = []
    returned: list[ToolReturnPart] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        instructions.append(info.instructions or "")
        parts = _returns(messages)
        if not parts:
            yield _call(prompt="Make it night-time", based_on=source.id)
            return
        returned.extend(parts)
        yield "That image is not in this chat."

    await _run(session_factory, _factory(script, client, store), message="Make it night-time")

    assert source.id not in instructions[0]
    assert returned[0].outcome == "failed"
    assert "not in this chat" in str(returned[0].content)
    assert client.generate_calls == []


@pytest.mark.asyncio
async def test_several_pictures_are_sent_in_the_asked_order_and_labelled(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    """Spec 011 US1/US2: all pictures first; later the result plus picture 3, without any button."""
    store = ImageStore(session_factory)
    chat_session, (cat, lake, dog) = await store.create_source_chat(
        "alice", [("image/jpeg", b"cat"), ("image/jpeg", b"lake"), ("image/jpeg", b"dog")]
    )
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=3)
    returned: list[ToolReturnPart] = []
    instructions: list[str] = []

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        instructions.append(info.instructions or "")
        parts = _returns(messages)
        if isinstance(messages[-1].parts[0], ToolReturnPart):
            returned.append(parts[-1])
            yield "Done."
        elif not parts:
            yield _call(prompt="Combine", based_on=[cat.id, lake.id, cat.id])
        else:
            yield _call(prompt="Use the dog", based_on=[_content(parts[-1])["image_id"], dog.id])

    factory = _factory(script, client, store)
    for message in ("combine", "use the dog from picture 3"):
        async with session_factory() as db:
            async for _ in run_turn(db, factory, session_id=chat_session.id, user_id="alice", message=message):
                pass

    assert f"picture 1 = `{cat.id}`\npicture 2 = `{lake.id}`\npicture 3 = `{dog.id}`" in instructions[0]
    first, second = client.generate_calls
    assert first["references"] == [_image_url(b"cat", "image/jpeg"), _image_url(b"lake", "image/jpeg")]
    assert first["prompt"] == "Combine\n\nReference 1 is picture 1. Reference 2 is picture 2."
    assert second["references"][1] == _image_url(b"dog", "image/jpeg")
    assert second["prompt"] == "Use the dog\n\nReference 1 is an earlier result. Reference 2 is picture 3."


@pytest.mark.asyncio
@pytest.mark.parametrize(("limit", "foreign", "expected"), [(1, False, "at most 1"), (3, True, "not in this chat")])
async def test_too_many_or_foreign_pictures_send_nothing(
    session_factory: async_sessionmaker[AsyncSession], limit: int, foreign: bool, expected: str
) -> None:
    store = ImageStore(session_factory)
    pictures = [("image/jpeg", b"cat"), ("image/jpeg", b"lake")]
    chat_session, sources = await store.create_source_chat("alice", pictures)
    _, (other, _) = await store.create_source_chat("alice", pictures)
    client = FakeImageClient()
    client.capabilities_result = ImageCapabilities(input_references_max=limit)
    returned: list[ToolReturnPart] = []
    based_on = [sources[0].id, other.id if foreign else sources[1].id]

    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        parts = _returns(messages)
        if not parts:
            yield _call(based_on=based_on)
            return
        returned.extend(parts)
        yield "No."

    async with session_factory() as db:
        async for _ in run_turn(
            db, _factory(script, client, store), session_id=chat_session.id, user_id="alice", message="combine"
        ):
            pass

    assert client.generate_calls == []
    assert expected in str(returned[0].content)
