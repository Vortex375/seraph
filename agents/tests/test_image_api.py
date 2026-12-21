import asyncio
import json
from collections.abc import AsyncIterator
from typing import Any

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from pydantic_ai import ModelMessage, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, FunctionModel
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from api import chat as chat_api
from chat.agent_factory import AgentFactory
from images.client import ImageCapabilities, ImageResult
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
