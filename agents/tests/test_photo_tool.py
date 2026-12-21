"""Tests for the ``search_photos`` chat tool (T032, US3).

They run the real chat agent with a FunctionModel and a FakeGalleryClient, so no
Postgres, NATS or model key is needed and these tests never skip. Contract:
``specs/002-ask-your-photos/contracts/agent-tool.md``.
"""

from __future__ import annotations

import json
from collections.abc import AsyncIterator
from typing import Any

import pytest
from pydantic_ai.messages import ModelMessage, ModelResponse, TextPart, ToolCallPart, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, FunctionModel
from sqlalchemy import select
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from chat.agent_factory import AgentFactory
from chat.gallery_client import GalleryAiUnavailable, GalleryHit, GalleryPerson, GalleryPlace
from chat.tools import ChatDeps
from chat.turns import run_turn
from documents.models import ChatSession, ChatTurnSource
from tests.support import FakeGalleryClient, StubRetrieval, StubSpaces

ANNA = GalleryPerson(id="6f1c", name="Anna", photo_count=40)
BEN = GalleryPerson(id="a90e", name="Ben", photo_count=12)
ANNA_SMITH = GalleryPerson(id="c440", name="Anna Smith", photo_count=40)
ANNA_JONES = GalleryPerson(id="b210", name="Anna Jones", photo_count=12)
LISBON = GalleryPlace(
    country_code="PT",
    country="Portugal",
    admin1_code="14",
    admin1="Lisbon",
    locality_id=2267057,
    locality="Lisbon",
    count=412,
)
LISBON_FILTER = {"level": "locality", "countryCode": "PT", "admin1Code": "14", "localityId": 2267057}
HIT_A = GalleryHit(provider_id="space-a", path="/Photos/2026/a.jpg", score=0.9)
HIT_B = GalleryHit(provider_id="space-b", path="/Photos/2026/b.jpg", score=0.8)


def tool_then_answer(args: dict[str, Any] | None = None) -> FunctionModel:
    """Call ``search_photos`` once with ``args``, then answer."""

    def called_tool(message: ModelMessage) -> bool:
        return any(isinstance(part, ToolReturnPart) for part in message.parts)

    def respond(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
        del info
        if not any(called_tool(message) for message in messages):
            return ModelResponse(parts=[ToolCallPart("search_photos", {} if args is None else args)])
        return ModelResponse(parts=[TextPart("ok")])

    async def stream(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        if not any(called_tool(message) for message in messages):
            yield {0: DeltaToolCall(name="search_photos", json_args=json.dumps({} if args is None else args))}
            return
        yield "ok"

    return FunctionModel(function=respond, stream_function=stream)


def _factory(gallery: FakeGalleryClient, script: FunctionModel) -> AgentFactory:
    return AgentFactory(
        model=script,
        retrieval_service=StubRetrieval(),
        spaces_client=StubSpaces(),
        gallery=gallery,
    )


async def _run_tool(gallery: FakeGalleryClient, args: dict[str, Any] | None = None) -> tuple[ToolReturnPart, ChatDeps]:
    chat_agent = _factory(gallery, tool_then_answer(args)).create("alice", [], session_id="session-1")
    result = await chat_agent.agent.run("show me beach photos", deps=chat_agent.deps)
    returns = [
        part
        for message in result.all_messages()
        for part in message.parts
        if isinstance(part, ToolReturnPart) and part.tool_name == "search_photos"
    ]
    assert len(returns) == 1
    return returns[0], chat_agent.deps


def _citation(hit: GalleryHit, ref: str) -> dict[str, Any]:
    return {
        "provider_id": hit.provider_id,
        "path": hit.path,
        "label": hit.path,
        "kind": "file",
        "target_id": None,
        "context_id": None,
        "ref": ref,
    }


@pytest.mark.asyncio
async def test_search_photos_resolves_names_and_calls_search_with_user_id() -> None:
    gallery = FakeGalleryClient(people=[ANNA, BEN], places=[LISBON], hits=[HIT_A, HIT_B])

    part, deps = await _run_tool(gallery, {"text": "beach", "people": ["Anna", "Ben"], "place": "Lisbon"})

    assert gallery.people_calls == ["alice"]
    assert gallery.places_calls == ["alice"]
    assert gallery.search_calls[0]["user_id"] == "alice"
    call = gallery.search_calls[0]
    assert call["text"] == "beach"
    assert call["person_ids"] == ["6f1c", "a90e"]
    assert call["place"] == LISBON_FILTER
    assert call["utc_offset"] == deps.utc_offset
    assert part.content == {
        "count": 2,
        "shown": 2,
        "photos": [
            {"provider_id": "space-a", "path": "/Photos/2026/a.jpg", "ref": "L1"},
            {"provider_id": "space-b", "path": "/Photos/2026/b.jpg", "ref": "L2"},
        ],
        "unresolved": {"people": [], "place": None},
        "ambiguous": [],
    }
    assert deps.links.to_dicts() == [_citation(HIT_A, "L1"), _citation(HIT_B, "L2")]


@pytest.mark.asyncio
async def test_result_reports_unresolved_people_and_place() -> None:
    gallery = FakeGalleryClient(people=[ANNA], places=[LISBON], hits=[HIT_A])

    part, _deps = await _run_tool(gallery, {"text": "sunset", "people": ["Anna", "Zoe"], "place": "Nowhere"})

    content: Any = part.content
    assert content["unresolved"] == {"people": ["Zoe"], "place": "Nowhere"}
    call = gallery.search_calls[0]
    assert call["person_ids"] == ["6f1c"]
    assert call["place"] is None


@pytest.mark.asyncio
async def test_ambiguous_name_searches_every_match_and_reports_them() -> None:
    """FR-018a: "Anna" with Anna Smith and Anna Jones searches both ids and lists them."""
    gallery = FakeGalleryClient(people=[ANNA_SMITH, ANNA_JONES], places=[LISBON], hits=[HIT_A])

    part, _deps = await _run_tool(gallery, {"people": ["Anna"]})

    content: Any = part.content
    assert gallery.search_calls[0]["person_ids"] == ["c440", "b210"]
    assert content["ambiguous"] == [{"name": "Anna", "matched": ["Anna Smith", "Anna Jones"]}]


@pytest.mark.asyncio
async def test_single_person_match_is_not_ambiguous() -> None:
    """FR-018a: one matching group is never ambiguous, even when another Person shares the name."""
    gallery = FakeGalleryClient(people=[ANNA_SMITH, ANNA_JONES], places=[LISBON], hits=[HIT_A])

    part, _deps = await _run_tool(gallery, {"people": ["Anna Smith"]})

    content: Any = part.content
    assert gallery.search_calls[0]["person_ids"] == ["c440"]
    assert content["ambiguous"] == []


@pytest.mark.asyncio
async def test_links_capped_at_fifty_in_result_order() -> None:
    hits = [GalleryHit(provider_id=f"space-{index // 10}", path=f"/Photos/{index:03d}.jpg") for index in range(60)]
    gallery = FakeGalleryClient(hits=hits)

    part, deps = await _run_tool(gallery, {"text": "beach"})

    content: Any = part.content
    assert gallery.search_calls[0]["limit"] > 50
    assert content["count"] == 60
    assert content["shown"] == 50
    assert content["photos"] == [
        {"provider_id": hit.provider_id, "path": hit.path, "ref": f"L{index + 1}"}
        for index, hit in enumerate(hits[:50])
    ]
    assert deps.links.to_dicts() == [_citation(hit, f"L{index + 1}") for index, hit in enumerate(hits[:50])]


@pytest.mark.asyncio
async def test_no_arguments_raises_model_retry() -> None:
    gallery = FakeGalleryClient(people=[ANNA], places=[LISBON], hits=[HIT_A])

    part, _deps = await _run_tool(gallery, None)

    assert part.outcome == "retried"
    assert "at least one" in str(part.content)
    assert gallery.search_calls == []


@pytest.mark.asyncio
async def test_gallery_unavailable_gives_failed_tool_result() -> None:
    gallery = FakeGalleryClient(error=GalleryAiUnavailable("gallery AI is unavailable"))

    part, deps = await _run_tool(gallery, {"text": "beach"})

    assert part.outcome == "failed"
    assert part.content == "photo search is not available"
    assert deps.links.to_dicts() == []


@pytest.mark.asyncio
async def test_persisted_turn_links_come_only_from_tool_hits(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    async with session_factory() as db:
        db.add(ChatSession(id="session-1", user_id="alice", title="Inbox"))
        await db.commit()

    gallery = FakeGalleryClient(hits=[HIT_A, HIT_B])
    factory = _factory(gallery, tool_then_answer({"text": "beach"}))
    async with session_factory() as db:
        events = [
            event
            async for event in run_turn(
                db, factory, session_id="session-1", user_id="alice", message="show me beach photos"
            )
        ]

    done = [event for event in events if event.type == "done"]
    assert done and done[0].citations == [_citation(HIT_A, "L1"), _citation(HIT_B, "L2")]
    async with session_factory() as db:
        sources = (await db.scalars(select(ChatTurnSource))).all()
    turn_id = events[0].id
    assert [
        (source.assistant_message_id, source.provider_id, source.path, source.kind, source.ref) for source in sources
    ] == [
        (turn_id, "space-a", "/Photos/2026/a.jpg", "file", "L1"),
        (turn_id, "space-b", "/Photos/2026/b.jpg", "file", "L2"),
    ]
