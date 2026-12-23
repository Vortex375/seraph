import asyncio
import json
from io import BytesIO
from collections.abc import AsyncIterator, Sequence
from typing import Any, cast

import pytest
import httpx
from PIL import Image
from fastapi import FastAPI
from fastapi.testclient import TestClient
from pydantic_ai import (
    ModelMessage,
    ModelMessagesTypeAdapter,
    ModelRequest,
    ModelResponse,
    TextPart,
    ToolReturnPart,
    UserPromptPart,
)
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, FunctionModel
from sqlalchemy import select
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from api import chat as chat_api
from chat.agent_factory import AgentFactory, ChatAgent
from documents.models import ChatSession, ChatTurnState, ReferenceProposal, SourceImage
from images.client import ImageCapabilities, ImageResult, ImageServiceError
from images.store import ImageStore
from tests.support import StubRetrieval, StubSpaces

IMAGE_BYTES = b"\x89PNG\r\n\x1a\n\x00binary\xffpayload"
PROMPT = "A lighthouse in a storm"


class FakeImageClient:
    async def capabilities(self) -> ImageCapabilities:
        return ImageCapabilities(input_references_max=0, aspect_ratios=("1:1", "16:9"))

    async def generate(
        self,
        prompt: str,
        aspect_ratio: str | None = None,
        references: list[dict[str, Any]] | None = None,
    ) -> ImageResult:
        assert prompt == PROMPT
        assert aspect_ratio == "16:9"
        assert references == []
        return ImageResult(media_type="image/png", data=IMAGE_BYTES)


def _events(body: str) -> list[dict[str, Any]]:
    return [json.loads(line.removeprefix("data: ")) for line in body.splitlines() if line.startswith("data: ")]


def _create_session(client: TestClient, title: str = "Inbox", user: str = "alice") -> str:
    response = client.post("/api/v1/chat/sessions", json={"title": title}, headers={"X-Seraph-User": user})
    assert response.status_code == 201
    return response.json()["id"]


def _image_factory(session_factory: async_sessionmaker[AsyncSession], stream_function: Any) -> AgentFactory:
    return AgentFactory(
        model=FunctionModel(stream_function=stream_function),
        retrieval_service=StubRetrieval(),
        spaces_client=StubSpaces(),
        images=FakeImageClient(),
        image_store=ImageStore(session_factory),
    )


class _CountingFactory(AgentFactory):
    """A FunctionModel-backed factory that makes turn starts observable without a paid model."""

    def __init__(self, stream_function: Any, proposal: ReferenceProposal | None = None) -> None:
        super().__init__(
            model=FunctionModel(stream_function=stream_function),
            retrieval_service=StubRetrieval(),
            spaces_client=StubSpaces(),
        )
        self.create_calls = 0
        self.proposal = proposal

    def create(
        self, user_id: str, history: list[ModelMessage], session_id: str, source_image_ids: Sequence[str] = (),
        confirmed_proposal_id: str | None = None,
    ) -> ChatAgent:
        self.create_calls += 1
        chat = super().create(user_id, history, session_id, source_image_ids, confirmed_proposal_id)
        chat.deps.proposal = self.proposal
        return chat


async def _create_proposal(
    store: ImageStore,
    session_id: str,
    assistant_message_id: str = "proposal-message",
) -> ReferenceProposal:
    return await store.create_proposal(
        session_id=session_id,
        assistant_message_id=assistant_message_id,
        photos=[{"provider_id": "photos", "path": "/2026/anna.jpg"}],
    )


async def _turn_count(session_factory: async_sessionmaker[AsyncSession]) -> int:
    async with session_factory() as db:
        return len((await db.scalars(select(ChatTurnState))).all())


def _returns(messages: list[ModelMessage]) -> list[ToolReturnPart]:
    return [part for message in messages for part in message.parts if isinstance(part, ToolReturnPart)]


@pytest.mark.asyncio
async def test_stream_sends_status_before_the_image_and_cumulative_images_on_following_events(
    app: FastAPI,
    client: TestClient,
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        if not _returns(messages):
            yield {
                0: DeltaToolCall(
                    name="generate_image",
                    json_args=json.dumps({"prompt": PROMPT, "aspect_ratio": "16:9"}),
                )
            }
            return
        yield "Created the image."

    app.state.factory = _image_factory(session_factory, script)
    session_id = _create_session(client)

    response = client.post(
        f"/api/v1/chat/sessions/{session_id}/messages/stream",
        json={"message": "Generate an image of a lighthouse in a storm"},
    )

    assert response.status_code == 200
    events = _events(response.text)
    assert [event["type"] for event in events] == ["status", "delta", "done"]
    assert events[0]["activity"] == "generating_image"
    assert events[0]["citations"] == []
    assert "images" not in events[0]
    image = events[1]["images"][0]
    assert image["media_type"] == "image/png"
    assert image["based_on_id"] is None
    assert image["reference_photos"] == []
    assert image["created_at"]
    assert all(event["images"] == [image] for event in events[1:])
    assert all(event["id"] == events[0]["id"] for event in events)

    messages = client.get(f"/api/v1/chat/sessions/{session_id}/messages").json()
    assert [message["images"] for message in messages] == [[], [image]]


@pytest.mark.asyncio
async def test_messages_keep_an_image_when_the_turn_fails_after_it_was_stored(
    app: FastAPI,
    client: TestClient,
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    async def script(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        if not _returns(messages):
            yield {
                0: DeltaToolCall(
                    name="generate_image",
                    json_args=json.dumps({"prompt": PROMPT, "aspect_ratio": "16:9"}),
                )
            }
            return
        raise RuntimeError("chat model failed after storing the image")
        yield ""

    app.state.factory = _image_factory(session_factory, script)
    session_id = _create_session(client)

    response = client.post(
        f"/api/v1/chat/sessions/{session_id}/messages/stream", json={"message": "Generate this image"}
    )
    events = _events(response.text)

    assert [event["type"] for event in events] == ["status", "error"]
    assert len(events[-1]["images"]) == 1
    messages = client.get(f"/api/v1/chat/sessions/{session_id}/messages").json()
    assert len(messages) == 1
    assert messages[0]["status"] == "failed"
    assert messages[0]["error"] == "chat model failed after storing the image"
    assert messages[0]["images"] == events[-1]["images"]


@pytest.mark.asyncio
async def test_old_messages_have_an_empty_images_list(app: FastAPI, client: TestClient) -> None:
    session_id = _create_session(client)

    response = client.post(f"/api/v1/chat/sessions/{session_id}/messages/stream", json={"message": "hello"})
    assert response.status_code == 200

    messages = client.get(f"/api/v1/chat/sessions/{session_id}/messages").json()
    assert len(messages) == 2
    assert all(message["images"] == [] for message in messages)
    assert all("data" not in message and "b64_json" not in message for message in messages)


@pytest.mark.asyncio
async def test_image_endpoint_returns_bytes_with_documented_headers_and_indistinguishable_404s(
    client: TestClient,
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    session_id = _create_session(client)
    other_session_id = _create_session(client)
    store = ImageStore(session_factory)
    saved = await store.save_image(
        session_id=session_id,
        assistant_message_id="message-1",
        prompt=PROMPT,
        media_type="image/png",
        data=IMAGE_BYTES,
        reference_photos=[],
    )

    response = client.get(f"/api/v1/chat/sessions/{session_id}/images/{saved.id}")

    assert response.status_code == 200
    assert response.content == IMAGE_BYTES
    assert response.headers["Content-Type"] == "image/png"
    assert response.headers["Cache-Control"] == "private, no-store"
    assert response.headers["X-Content-Type-Options"] == "nosniff"

    missing = client.get(f"/api/v1/chat/sessions/{session_id}/images/missing")
    wrong_session = client.get(f"/api/v1/chat/sessions/{other_session_id}/images/{saved.id}")
    wrong_user = client.get(
        f"/api/v1/chat/sessions/{session_id}/images/{saved.id}", headers={"X-Seraph-User": "bob"}
    )
    missing_session = client.get(f"/api/v1/chat/sessions/missing/images/{saved.id}")

    assert missing.status_code == wrong_session.status_code == wrong_user.status_code == missing_session.status_code == 404
    assert missing.content == wrong_session.content == wrong_user.content == missing_session.content


@pytest.mark.asyncio
async def test_an_idle_sse_stream_sends_a_keep_alive_comment(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(chat_api, "KEEP_ALIVE_SECONDS", 0.01)
    queue: asyncio.Queue[Any] = asyncio.Queue()
    stream = chat_api._sse(queue)

    assert await asyncio.wait_for(anext(stream), timeout=1) == ": keep-alive\n\n"
    await queue.put(None)
    with pytest.raises(StopAsyncIteration):
        await anext(stream)


@pytest.mark.asyncio
async def test_confirmation_conflicts_return_409_and_start_no_turn(
    app: FastAPI,
    client: TestClient,
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        del messages, info
        yield "ok"

    factory = _CountingFactory(reply)
    app.state.factory = factory
    session_id = _create_session(client)
    other_session_id = _create_session(client)
    store = ImageStore(session_factory)
    proposal = await _create_proposal(store, session_id)
    url = f"/api/v1/chat/sessions/{session_id}/messages/stream"

    cross_user = client.post(
        url,
        json={"message": "Use these photos", "confirm_proposal_id": proposal.id},
        headers={"X-Seraph-User": "bob"},
    )
    cross_session = client.post(
        f"/api/v1/chat/sessions/{other_session_id}/messages/stream",
        json={"message": "Use these photos", "confirm_proposal_id": proposal.id},
    )
    unknown = client.post(
        url,
        json={"message": "Use these photos", "confirm_proposal_id": "missing"},
    )
    assert cross_user.status_code == cross_session.status_code == unknown.status_code == 409

    assert await store.confirm_proposal("alice", session_id, proposal.id) is not None
    duplicate = client.post(
        url,
        json={"message": "Use these photos", "confirm_proposal_id": proposal.id},
    )
    assert duplicate.status_code == 409

    declined = await _create_proposal(store, session_id, "declined-message")
    await _create_proposal(store, session_id, "newer-message")
    declined_response = client.post(
        url,
        json={"message": "Use these photos", "confirm_proposal_id": declined.id},
    )
    assert declined_response.status_code == 409

    assert factory.create_calls == 0, "a rejected confirmation must not create an agent turn"
    assert await _turn_count(session_factory) == 0


@pytest.mark.asyncio
async def test_simultaneous_http_confirmations_have_one_winner_and_no_turn_for_the_conflict(
    app: FastAPI,
    client: TestClient,
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        del messages, info
        yield "ok"

    factory = _CountingFactory(reply)
    app.state.factory = factory
    session_id = _create_session(client)
    proposal = await _create_proposal(ImageStore(session_factory), session_id)
    url = f"/api/v1/chat/sessions/{session_id}/messages/stream"
    payload = {"message": "Use these photos", "confirm_proposal_id": proposal.id}

    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=app), base_url="http://testserver"
    ) as async_client:
        responses = await asyncio.gather(
            async_client.post(url, json=payload, headers={"X-Seraph-User": "alice"}),
            async_client.post(url, json=payload, headers={"X-Seraph-User": "alice"}),
        )

    assert sorted(response.status_code for response in responses) == [200, 409]
    assert factory.create_calls == 1, "only the winning confirmation may start a turn"
    assert await _turn_count(session_factory) == 1


@pytest.mark.asyncio
async def test_messages_include_the_proposal_and_old_messages_default_to_null(
    client: TestClient,
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    session_id = _create_session(client)
    store = ImageStore(session_factory)
    proposal = await _create_proposal(store, session_id, "message-1")
    history: list[ModelRequest | ModelResponse] = [
        ModelRequest(parts=[UserPromptPart("Show Anna")], run_id="message-1"),
        ModelResponse(parts=[TextPart("Check these photos")], run_id="message-1"),
    ]
    async with session_factory() as db:
        chat_session = await db.get(ChatSession, session_id)
        assert chat_session is not None
        chat_session.agent_state = ModelMessagesTypeAdapter.dump_python(history, mode="json")
        db.add(
            ChatTurnState(
                session_id=session_id,
                user_id="alice",
                assistant_message_id="message-1",
                status="finished",
                content="Check these photos",
            )
        )
        await db.commit()

    response = client.get(f"/api/v1/chat/sessions/{session_id}/messages")

    assert response.status_code == 200
    messages = response.json()
    assistant = next(message for message in messages if message["role"] == "assistant")
    user = next(message for message in messages if message["role"] == "user")
    assert assistant["proposal"] == {
        "id": proposal.id,
        "status": "open",
        "photos": [{"provider_id": "photos", "path": "/2026/anna.jpg"}],
    }
    assert user["proposal"] is None
    assert all("images" in message for message in messages)


@pytest.mark.asyncio
async def test_a_message_without_confirmation_leaves_the_proposal_open(
    app: FastAPI,
    client: TestClient,
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        del messages, info
        yield "ok"

    factory = _CountingFactory(reply)
    app.state.factory = factory
    session_id = _create_session(client)
    store = ImageStore(session_factory)
    proposal = await _create_proposal(store, session_id)

    response = client.post(
        f"/api/v1/chat/sessions/{session_id}/messages/stream", json={"message": "Use these photos"}
    )

    assert response.status_code == 200
    assert factory.create_calls == 1
    async with session_factory() as db:
        row = await db.get(ReferenceProposal, proposal.id)
        assert row is not None and row.status == "open"
    assert await store.load_confirmed_proposal("alice", session_id, proposal.id) is None


@pytest.mark.asyncio
async def test_stream_events_carry_the_turn_proposal_cumulatively(
    app: FastAPI,
    client: TestClient,
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        del messages, info
        yield "Check "
        yield "these photos."

    session_id = _create_session(client)
    proposal = await _create_proposal(ImageStore(session_factory), session_id)
    app.state.factory = _CountingFactory(reply, proposal)

    response = client.post(
        f"/api/v1/chat/sessions/{session_id}/messages/stream", json={"message": "Generate Anna"}
    )

    assert response.status_code == 200
    events = _events(response.text)
    expected = {
        "id": proposal.id,
        "status": "open",
        "photos": [{"provider_id": "photos", "path": "/2026/anna.jpg"}],
    }
    assert [event["type"] for event in events] == ["delta", "delta", "done"]
    assert all(event["proposal"] == expected for event in events)


@pytest.mark.asyncio
async def test_successful_confirmation_is_visible_after_reload(
    client: TestClient,
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    session_id = _create_session(client)
    store = ImageStore(session_factory)
    proposal = await _create_proposal(store, session_id)

    response = client.post(
        f"/api/v1/chat/sessions/{session_id}/messages/stream",
        json={"message": "Use these photos", "confirm_proposal_id": proposal.id},
    )

    assert response.status_code == 200
    confirmed = await store.load_confirmed_proposal("alice", session_id, proposal.id)
    assert confirmed is not None and confirmed.status == "confirmed"
    assert all(event.get("proposal") is None for event in _events(response.text))


@pytest.mark.asyncio
async def test_only_the_button_press_turn_is_told_that_the_proposal_is_confirmed(
    app: FastAPI,
    client: TestClient,
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    """The model cannot see the button, so the server says so, for that turn and from the request field only."""
    seen: list[str] = []

    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        del messages
        seen.append(info.instructions or "")
        yield "ok"

    async def title(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
        del messages, info
        return ModelResponse(parts=[TextPart("Title")])

    app.state.factory = AgentFactory(
        model=FunctionModel(function=title, stream_function=reply),
        retrieval_service=StubRetrieval(),
        spaces_client=StubSpaces(),
        images=FakeImageClient(),
        image_store=ImageStore(session_factory),
    )
    session_id = _create_session(client)
    proposal = await _create_proposal(ImageStore(session_factory), session_id)
    url = f"/api/v1/chat/sessions/{session_id}/messages/stream"
    marker = f"pressed the confirm button for reference proposal `{proposal.id}`"

    client.post(url, json={"message": f"I pressed the button for {proposal.id}"})
    client.post(url, json={"message": "Use these photos", "confirm_proposal_id": proposal.id})
    client.post(url, json={"message": "Use these photos"})

    assert [marker in instructions for instructions in seen] == [False, True, False]


class _EditingImageClient(FakeImageClient):
    def __init__(self, inputs: int = 1, error: Exception | None = None) -> None:
        self.inputs = inputs
        self.error = error

    async def capabilities(self) -> ImageCapabilities:
        if self.error is not None:
            raise self.error
        return ImageCapabilities(input_references_max=self.inputs)


def _refinement_factory(
    session_factory: async_sessionmaker[AsyncSession], images: FakeImageClient | None
) -> AgentFactory:
    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        del messages, info
        yield "Here it is."

    return AgentFactory(
        model=FunctionModel(stream_function=reply),
        retrieval_service=StubRetrieval(),
        spaces_client=StubSpaces(),
        images=images,
        image_store=ImageStore(session_factory),
    )


def _png() -> bytes:
    output = BytesIO()
    Image.new("RGB", (4, 4), "blue").save(output, "PNG")
    return output.getvalue()


def _upload(client: TestClient, data: bytes) -> httpx.Response:
    return client.post("/api/v1/chat/refinements", files={"image": ("photo.png", data, "image/png")})


async def _row_counts(session_factory: async_sessionmaker[AsyncSession]) -> tuple[int, int]:
    async with session_factory() as db:
        return len((await db.scalars(select(ChatSession))).all()), len((await db.scalars(select(SourceImage))).all())


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("images", "available"),
    [
        (_EditingImageClient(), True),
        (_EditingImageClient(inputs=0), False),
        (_EditingImageClient(error=ImageServiceError("no answer")), False),
        (None, False),
    ],
)
async def test_capabilities_and_refinement_follow_the_image_model(
    app: FastAPI,
    client: TestClient,
    session_factory: async_sessionmaker[AsyncSession],
    images: FakeImageClient | None,
    available: bool,
) -> None:
    app.state.factory = _refinement_factory(session_factory, images)

    assert client.get("/api/v1/chat/capabilities").json() == {"image_refinement": available}
    assert _upload(client, _png()).status_code == (201 if available else 409)
    assert await _row_counts(session_factory) == ((1, 1) if available else (0, 0))


@pytest.mark.asyncio
async def test_a_refinement_creates_a_chat_that_shows_its_source_image_to_its_owner(
    app: FastAPI, client: TestClient, session_factory: async_sessionmaker[AsyncSession]
) -> None:
    app.state.factory = _refinement_factory(session_factory, _EditingImageClient())

    created = _upload(client, _png())

    assert created.status_code == 201
    session_id = created.json()["session"]["id"]
    source = created.json()["source_image"]
    assert created.json()["session"]["title"] == "New chat"
    assert source["media_type"] == "image/jpeg"
    url = f"/api/v1/chat/sessions/{session_id}/images/{source['id']}"
    served = client.get(url)
    assert served.status_code == 200
    assert served.headers["Content-Type"] == "image/jpeg"
    assert served.headers["Cache-Control"] == "private, no-store"
    assert client.get(url, headers={"X-Seraph-User": "bob"}).status_code == 404

    for message in ("make it warmer", "thanks"):
        stream = client.post(f"/api/v1/chat/sessions/{session_id}/messages/stream", json={"message": message})
        assert stream.status_code == 200
    messages = client.get(f"/api/v1/chat/sessions/{session_id}/messages").json()
    assert [message["source_image"] for message in messages] == [source, None, None, None]

    assert client.delete(f"/api/v1/chat/sessions/{session_id}").status_code == 204
    assert client.get(url).status_code == 404
    assert await _row_counts(session_factory) == (0, 0)


def _upload_many(client: TestClient, *images: bytes) -> httpx.Response:
    files = [("image", (f"{number}.png", data, "image/png")) for number, data in enumerate(images)]
    return client.post("/api/v1/chat/refinements", files=files)


def _png_of(color: str) -> bytes:
    output = BytesIO()
    Image.new("RGB", (4, 4), color).save(output, "PNG")
    return output.getvalue()


@pytest.mark.asyncio
async def test_several_pictures_keep_their_order_in_the_chat_and_its_history(
    app: FastAPI, client: TestClient, session_factory: async_sessionmaker[AsyncSession]
) -> None:
    app.state.factory = _refinement_factory(session_factory, _EditingImageClient())

    created = _upload_many(client, _png_of("red"), _png_of("blue"))

    assert created.status_code == 201
    session_id = created.json()["session"]["id"]
    sources = created.json()["source_images"]
    assert len(sources) == 2 and created.json()["source_image"] == sources[0]
    reds = []
    for source in sources:
        served = client.get(f"/api/v1/chat/sessions/{session_id}/images/{source['id']}")
        reds.append(cast(tuple[int, ...], Image.open(BytesIO(served.content)).getpixel((0, 0)))[0] > 128)
    assert reds == [True, False]
    client.post(f"/api/v1/chat/sessions/{session_id}/messages/stream", json={"message": "combine them"})
    messages = client.get(f"/api/v1/chat/sessions/{session_id}/messages").json()
    assert [message["source_images"] for message in messages] == [sources, []]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("second", "status_code", "detail"),
    [(b"not an image", 415, {"picture": 2}), (b"x" * 1001, 413, {"picture": 2}), (None, 413, {"limit": 32})],
)
async def test_one_bad_picture_or_too_many_leaves_no_chat(
    app: FastAPI,
    client: TestClient,
    session_factory: async_sessionmaker[AsyncSession],
    monkeypatch: pytest.MonkeyPatch,
    second: bytes | None,
    status_code: int,
    detail: dict[str, int],
) -> None:
    app.state.factory = _refinement_factory(session_factory, _EditingImageClient())
    monkeypatch.setattr(chat_api, "MAX_UPLOAD_BYTES", 1000)
    images = [_png()] * 33 if second is None else [_png(), second]

    response = _upload_many(client, *images)

    assert (response.status_code, response.json()["detail"]) == (status_code, detail)
    assert await _row_counts(session_factory) == (0, 0)


@pytest.mark.asyncio
@pytest.mark.parametrize(("data", "status_code"), [(b"not an image", 415), (b"x" * 101, 413)])
async def test_a_refused_upload_creates_nothing(
    app: FastAPI,
    client: TestClient,
    session_factory: async_sessionmaker[AsyncSession],
    monkeypatch: pytest.MonkeyPatch,
    data: bytes,
    status_code: int,
) -> None:
    app.state.factory = _refinement_factory(session_factory, _EditingImageClient())
    monkeypatch.setattr(chat_api, "MAX_UPLOAD_BYTES", 100)

    assert _upload(client, data).status_code == status_code
    assert await _row_counts(session_factory) == (0, 0)
