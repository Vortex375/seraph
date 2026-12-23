import sys
from pathlib import Path

import pytest

sys.path.append(str(Path(__file__).resolve().parents[1]))

from knowledge.seraph_knowledge import SeraphKnowledgeBase, SeraphKnowledgeDocument
from retrieval.repository import RetrievalResult
from spaces.access import SpaceScope


class StubSpacesClient:
    async def get_scopes_for_user(self, user_id: str):
        assert user_id == "alice"
        return [SpaceScope(space="alice-files", provider_id="data", path_prefix="/alice")]


class StubRetrievalService:
    def __init__(self, results: list[RetrievalResult] | None = None) -> None:
        self._results = results

    async def retrieve(self, query: str, scopes, limit: int = 5):
        assert query == "release notes"
        assert scopes == [SpaceScope(space="alice-files", provider_id="data", path_prefix="/alice")]
        assert limit == 3
        if self._results is not None:
            return self._results
        return [
            RetrievalResult(
                document_id="doc-1",
                chunk_id="chunk-1",
                chunk_index=2,
                total_chunks=4,
                provider_id="data",
                path="/alice/notes.md",
                content="release notes body",
                score=0.95,
            )
        ]


def _result(path: str, provider_id: str = "data") -> RetrievalResult:
    return RetrievalResult(
        document_id="doc-x",
        chunk_id="chunk-x",
        chunk_index=0,
        total_chunks=1,
        provider_id=provider_id,
        path=path,
        content="body",
        score=0.9,
    )


@pytest.mark.asyncio
async def test_seraph_knowledge_returns_documents_in_space_coordinates() -> None:
    knowledge = SeraphKnowledgeBase(
        retrieval_service=StubRetrievalService(),
        spaces_client=StubSpacesClient(),
        user_id="alice",
    )

    docs = await knowledge.search("release notes", limit=3)

    assert len(docs) == 1
    doc = docs[0]
    assert isinstance(doc, SeraphKnowledgeDocument)
    # The model sees the Space-relative path, never the physical "/alice" mount.
    assert doc.content == "Path: /notes.md\n\nrelease notes body"
    assert doc.document_id == "doc-1"
    assert doc.chunk_index == 2
    assert doc.total_chunks == 4
    assert doc.id == "chunk-1"
    assert doc.provenance.path == "/notes.md"
    assert doc.provenance.provider_id == "alice-files"


@pytest.mark.asyncio
async def test_seraph_knowledge_drops_sibling_prefix_and_other_provider_results() -> None:
    knowledge = SeraphKnowledgeBase(
        retrieval_service=StubRetrievalService(
            [_result("/alice2/secret.md"), _result("/alice/ok.md", provider_id="other"), _result("/alice/ok.md")]
        ),
        spaces_client=StubSpacesClient(),
        user_id="alice",
    )

    docs = await knowledge.search("release notes", limit=3)

    assert [(doc.provenance.provider_id, doc.provenance.path) for doc in docs] == [("alice-files", "/ok.md")]


@pytest.mark.asyncio
async def test_space_named_like_another_physical_provider_gets_no_documents_of_it() -> None:
    class CollidingSpacesClient:
        async def get_scopes_for_user(self, user_id: str):
            return [SpaceScope(space="data", provider_id="physical-b", path_prefix="/")]

    class PhysicalDataRetrieval:
        async def retrieve(self, query: str, scopes, limit: int = 5):
            # The physical provider "data" holds another Space's documents.
            return [_result("/secret.md", provider_id="data")]

    knowledge = SeraphKnowledgeBase(
        retrieval_service=PhysicalDataRetrieval(),
        spaces_client=CollidingSpacesClient(),
        user_id="alice",
    )

    assert await knowledge.search("release notes", limit=3) == []


@pytest.mark.asyncio
async def test_seraph_knowledge_preserves_root_scope_provenance() -> None:
    class RootSpacesClient:
        async def get_scopes_for_user(self, user_id: str):
            assert user_id == "alice"
            return [SpaceScope(space="docs-space", provider_id="data", path_prefix="/")]

    class RootRetrievalService:
        async def retrieve(self, query: str, scopes, limit: int = 5):
            assert query == "release notes"
            assert scopes == [SpaceScope(space="docs-space", provider_id="data", path_prefix="/")]
            assert limit == 3
            return [
                RetrievalResult(
                    document_id="doc-root",
                    chunk_id="chunk-root",
                    chunk_index=0,
                    total_chunks=1,
                    provider_id="data",
                    path="/release.md",
                    content="root release notes",
                    score=0.9,
                )
            ]

    knowledge = SeraphKnowledgeBase(
        retrieval_service=RootRetrievalService(),
        spaces_client=RootSpacesClient(),
        user_id="alice",
    )

    docs = await knowledge.search("release notes", limit=3)

    assert len(docs) == 1
    doc = docs[0]
    assert isinstance(doc, SeraphKnowledgeDocument)
    assert doc.provenance.path == "/release.md"
    assert doc.provenance.provider_id == "docs-space"


@pytest.mark.asyncio
async def test_seraph_knowledge_applies_score_threshold() -> None:
    knowledge = SeraphKnowledgeBase(
        retrieval_service=StubRetrievalService(),
        spaces_client=StubSpacesClient(),
        user_id="alice",
    )

    docs = await knowledge.search("release notes", limit=3, min_score=0.99)

    assert docs == []
