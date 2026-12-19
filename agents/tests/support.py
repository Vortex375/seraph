"""Test doubles shared by the chat tests."""

from collections.abc import AsyncIterator, Mapping, Sequence
from typing import Any

from pydantic_ai import ModelMessage, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall

from chat.gallery_client import GalleryHit, GalleryPerson, GalleryPlace
from retrieval.repository import RetrievalResult
from spaces.access import SpaceScope


SPEC_CITATION = {
    "provider_id": "space-a",
    "path": "/team/spec.md",
    "label": "/team/spec.md",
    "kind": "file",
    "target_id": None,
    "context_id": None,
    "ref": "L1",
}


async def search_then_answer(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
    """Call the knowledge tool once, then answer in two chunks."""
    del info
    if not any(isinstance(part, ToolReturnPart) for message in messages for part in message.parts):
        yield {0: DeltaToolCall(name="search_knowledge_base", json_args='{"query": "launch"}')}
        return
    yield "July "
    yield "first"


class StubRetrieval:
    """Returns one fixed chunk for every query; ``results`` can be replaced per test."""

    def __init__(self) -> None:
        self.results = [
            RetrievalResult(
                chunk_id="chunk-1",
                document_id="doc-1",
                provider_id="space-a",
                path="/team/spec.md",
                content="The launch date is 2026-07-01.",
                score=0.9,
                chunk_index=0,
                total_chunks=1,
            )
        ]

    async def retrieve(self, query: str, scopes: list[SpaceScope], limit: int = 5) -> list[RetrievalResult]:
        return self.results


class StubSpaces:
    def __init__(self, scopes: list[SpaceScope] | None = None) -> None:
        self.scopes = scopes or [SpaceScope(provider_id="space-a", path_prefix="/")]

    async def get_scopes_for_user(self, user_id: str) -> list[SpaceScope]:
        return self.scopes


class FakeGalleryClient:
    """Stand-in for :class:`chat.gallery_client.GalleryClient`.

        Returns the configured people, places, tags and search hits and records
    every call; set ``error`` to make every method raise it (e.g.
        ``GalleryAiUnavailable``).
    """

    def __init__(
        self,
        people: list[GalleryPerson] | None = None,
        places: list[GalleryPlace] | None = None,
        hits: list[GalleryHit] | None = None,
        tags: list[str] | None = None,
        error: Exception | None = None,
    ) -> None:
        self.people_result = list(people or [])
        self.places_result = list(places or [])
        self.search_result = list(hits or [])
        self.tags_result = list(tags or [])
        self.error = error
        self.people_calls: list[str] = []
        self.places_calls: list[str] = []
        self.tags_calls: list[str] = []
        self.search_calls: list[dict[str, Any]] = []

    async def people(self, user_id: str) -> list[GalleryPerson]:
        self.people_calls.append(user_id)
        if self.error is not None:
            raise self.error
        return self.people_result

    async def places(self, user_id: str) -> list[GalleryPlace]:
        self.places_calls.append(user_id)
        if self.error is not None:
            raise self.error
        return self.places_result

    async def tags(self, user_id: str) -> list[str]:
        self.tags_calls.append(user_id)
        if self.error is not None:
            raise self.error
        return self.tags_result

    async def search(
        self,
        user_id: str,
        *,
        text: str = "",
        tag: str = "",
        person_ids: Sequence[str] | None = None,
        place: Mapping[str, Any] | None = None,
        captured_from: str | None = None,
        captured_to: str | None = None,
        utc_offset: int = 0,
        limit: int = 50,
    ) -> list[GalleryHit]:
        self.search_calls.append(
            {
                "user_id": user_id,
                "text": text,
                "tag": tag,
                "person_ids": list(person_ids or []),
                "place": dict(place) if place is not None else None,
                "captured_from": captured_from,
                "captured_to": captured_to,
                "utc_offset": utc_offset,
                "limit": limit,
            }
        )
        if self.error is not None:
            raise self.error
        return self.search_result
