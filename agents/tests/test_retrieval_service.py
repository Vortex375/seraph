import json
import sys
from pathlib import Path
from typing import cast

import pytest

sys.path.append(str(Path(__file__).resolve().parents[1]))

from nats.aio.client import Client as NatsClient

from retrieval.repository import RetrievalResult
from retrieval.service import RetrievalService
from spaces.client import SpacesClient
from spaces.access import SpaceScope


class StubEmbedder:
    async def __call__(self, values: list[str]):
        assert values == ["project plan"]
        return type("EmbeddingResponse", (), {"embeddings": [[0.1, 0.2, 0.3]]})()


class StubRepository:
    async def search(self, embedding: list[float], scopes: list[tuple[str, str]], limit: int):
        assert embedding == [0.1, 0.2, 0.3]
        assert scopes == [("provider-a", "/team/docs")]
        assert limit == 5
        return [
            RetrievalResult(
                document_id="doc-1",
                chunk_id="chunk-1",
                chunk_index=2,
                total_chunks=4,
                provider_id="provider-a",
                path="/team/docs/plan.md",
                content="project plan body",
                score=0.91,
            )
        ]


@pytest.mark.asyncio
async def test_retrieval_only_returns_chunks_inside_visible_spaces() -> None:
    service = RetrievalService(embedder=StubEmbedder(), repo=StubRepository())

    results = await service.retrieve(
        query="project plan",
        scopes=[SpaceScope(space="team-files", provider_id="provider-a", path_prefix="/team/docs")],
        limit=5,
    )

    assert all(result.provider_id == "provider-a" for result in results)
    assert all(result.path.startswith("/team/docs") for result in results)
    assert results[0].chunk_index == 2
    assert results[0].total_chunks == 4


class EmptyEmbeddingResponse:
    embeddings: list[list[float]] = []


class EmptyEmbedder:
    async def __call__(self, values: list[str]):
        assert values == ["project plan"]
        return EmptyEmbeddingResponse()


@pytest.mark.asyncio
async def test_retrieve_rejects_missing_embeddings() -> None:
    service = RetrievalService(embedder=EmptyEmbedder(), repo=StubRepository())

    with pytest.raises(ValueError, match="missing query embedding"):
        await service.retrieve(
            query="project plan",
            scopes=[SpaceScope(space="team-files", provider_id="provider-a", path_prefix="/team/docs")],
            limit=5,
        )


def test_spaces_client_maps_space_to_physical_provider_and_root_path() -> None:
    scope = SpacesClient._scope_from_provider({"spaceProviderId": "alice-files", "providerId": "data", "path": ""})

    assert scope == SpaceScope(space="alice-files", provider_id="data", path_prefix="/")


def test_spaces_client_never_falls_back_between_space_and_provider_ids() -> None:
    # Only one of the two names present: the scope is skipped, not built from the other name.
    assert SpacesClient._scope_from_provider({"providerId": "data", "path": "/alice"}) is None
    assert SpacesClient._scope_from_provider({"spaceProviderId": "alice-files", "path": "/alice"}) is None
    assert SpacesClient._scope_from_provider({"spaceProviderId": " ", "providerId": "data", "path": "/a"}) is None


def test_spaces_client_rejects_none_or_invalid_path() -> None:
    assert SpacesClient._scope_from_provider({"spaceProviderId": "s", "providerId": "p", "path": None}) is None
    assert SpacesClient._scope_from_provider({"spaceProviderId": "s", "providerId": "p", "path": "/a/../../b"}) is None


class _Reply:
    def __init__(self, payload: dict) -> None:
        self.data = json.dumps(payload).encode("utf-8")


class _SpaceCrudNats:
    def __init__(self, payload: dict) -> None:
        self._payload = payload

    async def request(self, topic: str, data: bytes, timeout: float):
        return _Reply(self._payload)


@pytest.mark.asyncio
async def test_get_scopes_for_user_skips_bad_entries_and_keeps_space_in_dedupe_key() -> None:
    payload = {
        "space": [
            {
                "fileProviders": [
                    {"spaceProviderId": "alice-files", "providerId": "data", "path": "/alice"},
                    {"spaceProviderId": "alice-files", "providerId": "data", "path": "/alice/../x"},
                    {"spaceProviderId": "alice-files", "providerId": "data", "path": "/alice"},
                    {"spaceProviderId": "data", "providerId": "physical-b", "path": "/"},
                    {"providerId": "data", "path": "/no-space"},
                ]
            }
        ]
    }

    scopes = await SpacesClient(cast(NatsClient, _SpaceCrudNats(payload))).get_scopes_for_user("alice")

    assert scopes == [
        SpaceScope(space="alice-files", provider_id="data", path_prefix="/alice"),
        SpaceScope(space="data", provider_id="physical-b", path_prefix="/"),
    ]


@pytest.mark.asyncio
async def test_list_space_names_uses_only_space_provider_ids() -> None:
    payload = {
        "space": [
            {
                "fileProviders": [
                    {"spaceProviderId": "alice-files", "providerId": "data", "path": "/alice"},
                    {"providerId": "orphan", "path": "/"},
                ]
            }
        ]
    }

    assert await SpacesClient(cast(NatsClient, _SpaceCrudNats(payload))).list_space_names("alice") == ["alice-files"]


def test_scope_clause_escapes_like_wildcards_at_segment_boundary() -> None:
    from sqlalchemy.dialects import postgresql

    from retrieval.repository import scope_clause

    sql = str(
        scope_clause("data", "/my_docs").compile(
            dialect=postgresql.dialect(), compile_kwargs={"literal_binds": True}
        )
    )

    # The underscore is escaped with the ESCAPE character, so "/myXdocs/..." cannot match.
    assert "ESCAPE '/'" in sql
    assert "/_docs/" in sql
    assert "LIKE '//my/_docs//' || '%%'" in sql
