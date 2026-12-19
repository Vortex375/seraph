"""Docker-based integration tests for the agents chat API.

These tests exercise the real API deployed through ``docker-compose.dev.yml``.
They require the ``agents-api`` container (and its dependencies) to be running.

Environment variables:

* ``AGENTS_API_URL`` - Base URL of the running agents API
  (default: ``http://localhost:8000``).
* ``OPENAI_API_KEY`` - Required for the end-to-end agent response test.
  When missing, that test is skipped.

Run with::

    uv run pytest tests/test_chat_docker_integration.py -v
"""

from __future__ import annotations

import asyncio
import json
import os
import uuid
from collections.abc import Generator
from urllib.parse import urljoin

import pytest
import requests
from nats.aio.client import Client as NatsClient

AGENTS_API_URL = os.getenv("AGENTS_API_URL", "http://localhost:8000")
CHAT_API_URL = urljoin(AGENTS_API_URL.rstrip("/") + "/", "api/v1/chat")
HEALTHZ_URL = urljoin(AGENTS_API_URL.rstrip("/") + "/", "healthz")
NATS_URL = os.getenv("NATS_URL", "nats://localhost:4222")
# The dev stack's file-provider-dir service (docker-compose.dev.yml), mounting the host's test data.
SPACE_PROVIDER_ID = "dirtest"


def _api_is_reachable() -> bool:
    try:
        response = requests.get(HEALTHZ_URL, timeout=5)
        return response.status_code == 200 and response.json().get("status") == "ok"
    except Exception:  # noqa: BLE001
        return False


pytestmark = pytest.mark.skipif(
    not _api_is_reachable(),
    reason=f"Agents API is not reachable at {AGENTS_API_URL}",
)


@pytest.fixture
def api_client() -> requests.Session:
    return requests.Session()


@pytest.fixture
def user_id() -> str:
    return f"docker-integration-{uuid.uuid4()}"


@pytest.fixture
def session(api_client: requests.Session, user_id: str) -> Generator[dict, None, None]:
    """Create a chat session and clean it up after the test."""
    headers = {"X-Seraph-User": user_id}
    response = api_client.post(
        f"{CHAT_API_URL}/sessions",
        json={"title": "Docker integration test session"},
        headers=headers,
    )
    assert response.status_code == 201, response.text
    session = response.json()
    yield session
    api_client.delete(
        f"{CHAT_API_URL}/sessions/{session['id']}",
        headers=headers,
    )


def test_healthz() -> None:
    response = requests.get(HEALTHZ_URL, timeout=5)
    assert response.status_code == 200
    assert response.json() == {"status": "ok"}


def test_create_list_and_delete_session(api_client: requests.Session, user_id: str) -> None:
    headers = {"X-Seraph-User": user_id}

    create_resp = api_client.post(
        f"{CHAT_API_URL}/sessions",
        json={"title": "CRUD test session"},
        headers=headers,
    )
    assert create_resp.status_code == 201
    session = create_resp.json()
    session_id = session["id"]
    assert session["user_id"] == user_id
    assert session["title"] == "CRUD test session"

    list_resp = api_client.get(f"{CHAT_API_URL}/sessions", headers=headers)
    assert list_resp.status_code == 200
    session_ids = {item["id"] for item in list_resp.json()}
    assert session_id in session_ids

    delete_resp = api_client.delete(
        f"{CHAT_API_URL}/sessions/{session_id}",
        headers=headers,
    )
    assert delete_resp.status_code == 204

    list_after_delete = api_client.get(f"{CHAT_API_URL}/sessions", headers=headers)
    assert session_id not in {item["id"] for item in list_after_delete.json()}


def _parse_sse_stream(response: requests.Response) -> list[dict]:
    """Parse ``data:`` lines from an SSE stream into JSON payloads."""
    payloads: list[dict] = []
    for line in response.iter_lines(decode_unicode=True):
        if not line or not line.startswith("data:"):
            continue
        text = line[len("data:") :].strip()
        if text in ("", "[DONE]"):
            continue
        try:
            payloads.append(json.loads(text))
        except json.JSONDecodeError:
            continue
    return payloads


def test_message_stream_returns_sse_events(api_client: requests.Session, session: dict) -> None:
    """The message stream endpoint returns a valid Server-Sent Events response."""
    headers = {"X-Seraph-User": session["user_id"]}
    response = api_client.post(
        f"{CHAT_API_URL}/sessions/{session['id']}/messages/stream",
        json={"message": "Hello from the integration test"},
        headers=headers,
        stream=True,
    )
    assert response.status_code == 200
    assert "text/event-stream" in response.headers.get("content-type", "")

    payloads = _parse_sse_stream(response)
    assert payloads, "Expected at least one SSE data payload"
    assert any(payload.get("type") == "done" for payload in payloads), (
        "Expected a termination 'done' event in the stream"
    )


@pytest.mark.skipif(
    not os.getenv("OPENAI_API_KEY"),
    reason="OPENAI_API_KEY is required for an end-to-end agent response",
)
def test_agent_replies_and_messages_are_persisted(
    api_client: requests.Session,
    session: dict,
) -> None:
    """A streamed conversation produces both a user and assistant message."""
    headers = {"X-Seraph-User": session["user_id"]}
    message = "Say exactly 'pong'"

    stream_resp = api_client.post(
        f"{CHAT_API_URL}/sessions/{session['id']}/messages/stream",
        json={"message": message},
        headers=headers,
        stream=True,
    )
    assert stream_resp.status_code == 200

    payloads = _parse_sse_stream(stream_resp)
    assistant_deltas = [
        payload.get("content", "")
        for payload in payloads
        if payload.get("role") == "assistant" and payload.get("type") == "delta"
    ]
    assistant_text = "".join(assistant_deltas)
    assert assistant_text, "Expected non-empty assistant reply"

    messages_resp = api_client.get(
        f"{CHAT_API_URL}/sessions/{session['id']}/messages",
        headers=headers,
    )
    assert messages_resp.status_code == 200
    messages = messages_resp.json()
    roles = [m["role"] for m in messages]
    assert "user" in roles
    assert "assistant" in roles

    user_message = next(m for m in messages if m["role"] == "user")
    assert user_message["content"] == message

    assistant_message = next(m for m in messages if m["role"] == "assistant")
    assert assistant_message["content"] == assistant_text
    assert assistant_message.get("status") == "finished"


# --- US1: browse files from the top (quickstart §2) -------------------------------------------


def _nats_request(subject: str, payload: dict) -> dict:
    """One NATS request/response over the dev stack's NATS, from the test process."""

    async def run() -> dict:
        nc = NatsClient()
        await nc.connect(NATS_URL)
        try:
            msg = await nc.request(subject, json.dumps(payload).encode("utf-8"), timeout=5.0)
            return json.loads(msg.data.decode("utf-8"))
        finally:
            await nc.close()

    return asyncio.run(run())


def _nats_reachable() -> bool:
    try:
        _nats_request("seraph.spaces.crud", {"operation": "READ", "space": {"users": ["nobody"]}})
        return True
    except Exception:  # noqa: BLE001
        return False


def _create_space(user_id: str, space_name: str, mount_path: str) -> str:
    """Create a Space for ``user_id`` over ``seraph.spaces.crud``; returns its id."""
    response = _nats_request(
        "seraph.spaces.crud",
        {
            "operation": "CREATE",
            "space": {
                "users": [user_id],
                "fileProviders": [
                    {"spaceProviderId": space_name, "providerId": SPACE_PROVIDER_ID, "path": mount_path}
                ],
            },
        },
    )
    assert not response.get("error"), response
    spaces = response.get("space", [])
    assert len(spaces) == 1, response
    return spaces[0]["Id"]


def _delete_space(space_id: str) -> None:
    _nats_request("seraph.spaces.crud", {"operation": "DELETE", "space": {"Id": space_id}})


def _seed_space_files(root: str) -> None:
    """Create ``<root>/inner/report.txt`` through the file provider, as the user's files would be."""
    from fileprovider.client import FileProviderClient

    async def run() -> None:
        nc = NatsClient()
        await nc.connect(NATS_URL)
        try:
            client = FileProviderClient(SPACE_PROVIDER_ID, nc)
            await client.mkdir(root, 0o755)
            await client.mkdir(f"{root}/inner", 0o755)
            handle = await client.open_file(f"{root}/inner/report.txt", os.O_CREAT | os.O_TRUNC | os.O_WRONLY, 0o644)
            await handle.write(b"The quarterly numbers are in.\n")
            await handle.close()
        finally:
            await nc.close()

    asyncio.run(run())


def _ask(session: requests.Session, chat_session: dict, message: str) -> list[dict]:
    """Send one message and return the stream's SSE payloads."""
    response = session.post(
        f"{CHAT_API_URL}/sessions/{chat_session['id']}/messages/stream",
        json={"message": message},
        headers={"X-Seraph-User": chat_session["user_id"]},
        stream=True,
    )
    assert response.status_code == 200, response.text
    return _parse_sse_stream(response)


def _done_citations(payloads: list[dict]) -> list[dict]:
    for payload in payloads:
        if payload.get("type") == "done":
            return payload.get("citations", [])
    return []


@pytest.mark.skipif(
    not os.getenv("OPENAI_API_KEY"),
    reason="OPENAI_API_KEY is required for an end-to-end agent walk",
)
def test_agent_walks_a_space_from_the_top(api_client: requests.Session, session: dict) -> None:
    """Quickstart §2: ask which Spaces exist, then walk into a nested folder and get its entries linked."""
    if not _nats_reachable():
        pytest.skip(f"NATS is not reachable at {NATS_URL}")

    suffix = uuid.uuid4().hex[:8]
    space_name = f"wp02-{suffix}"
    root = f"wp02-{suffix}"
    space_id = _create_space(session["user_id"], space_name, f"/{root}")
    _seed_space_files(root)
    try:
        # 1. The agent names exactly the Space the user has, linked as a folder.
        payloads = _ask(api_client, session, "Which spaces do I have? Answer with the space names exactly.")
        citations = _done_citations(payloads)
        assert any(
            citation.get("provider_id") == space_name and citation.get("kind") == "folder"
            for citation in citations
        ), f"the answer did not link the space {space_name}: {citations}"

        # 2. With no path given, the agent walks from the Space's top into <root>/inner.
        payloads = _ask(
            api_client,
            session,
            f"What is in the folder {root}/inner of my {space_name} space? "
            "Walk there from the space's top level and list what you find.",
        )
        citations = _done_citations(payloads)
        assert any(
            citation.get("provider_id") == space_name
            and citation.get("kind") == "file"
            and citation.get("path", "").endswith("report.txt")
            for citation in citations
        ), f"the walk did not link {root}/inner/report.txt: {citations}"
    finally:
        _cleanup_space(root, space_id)


def _cleanup_space(root: str, space_id: str) -> None:
    """Remove the seeded folder and the created Space, best effort."""
    from fileprovider.client import FileProviderClient

    async def run() -> None:
        nc = NatsClient()
        await nc.connect(NATS_URL)
        try:
            try:
                await FileProviderClient(SPACE_PROVIDER_ID, nc).remove_all(root)
            except Exception:  # noqa: BLE001
                pass
        finally:
            await nc.close()

    try:
        asyncio.run(run())
    finally:
        try:
            _delete_space(space_id)
        except Exception:  # noqa: BLE001
            pass
