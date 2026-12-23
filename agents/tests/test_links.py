"""Tests for the Agent Link model: refs, de-duplication, persistence and the additive migration.

Spec: ``specs/003-helpful-chat-agent/`` — data-model.md "Agent Link", FR-007, FR-010, FR-011;
contracts/app.md. The migration test needs Postgres (``docker compose -f docker-compose.dev.yml
up -d agents-db`` and the ``DB_*`` env vars from AGENTS.md); a skip is not a pass.
"""

from __future__ import annotations

import asyncio
import json
from collections.abc import AsyncIterator, Sequence
from typing import Any

import pytest
from pydantic_ai import ModelMessage, ModelResponse, RunContext, TextPart, ToolCallPart, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCall, FunctionModel
from sqlalchemy import create_engine, select, text
from sqlalchemy.exc import IntegrityError
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker, create_async_engine

from chat.agent_factory import AgentFactory, ChatAgent
from chat.links import AgentLink, LinkCollector
from chat.prompts import DOCUMENT_CHAT_PROMPT
from chat.session_service import SessionService
from chat.tools import ChatDeps
from db import db_url
from db.migrations import apply_migrations
from db.session import _build_async_db_url
from documents.models import Base, ChatSession, ChatTurnSource, ChatTurnState
from knowledge.seraph_knowledge import SeraphKnowledgeBase
from tests.support import StubRetrieval, StubSpaces

ALBUM = {
    "provider_id": "",
    "path": "",
    "label": "Kid A",
    "kind": "album",
    "target_id": "al-42",
    "context_id": None,
    "ref": "L1",
}
TRACK = {
    "provider_id": "",
    "path": "",
    "label": "Everything In Its Right Place",
    "kind": "track",
    "target_id": "tr-7",
    "context_id": "al-42",
    "ref": "L2",
}
PLAYLIST = {
    "provider_id": "",
    "path": "",
    "label": "Morning Mix",
    "kind": "playlist",
    "target_id": "pl-9",
    "context_id": None,
    "ref": "L3",
}


def test_link_collector_assigns_refs_in_order_of_first_appearance() -> None:
    collector = LinkCollector()

    assert collector.add(AgentLink(kind="file", provider_id="space-a", path="/team/spec.md")) == "L1"
    assert collector.add(AgentLink(kind="album", target_id="al-42", label="Kid A")) == "L2"
    assert collector.add(AgentLink(kind="track", target_id="tr-7", context_id="al-42", label="Right Place")) == "L3"
    assert [entry["ref"] for entry in collector.to_dicts()] == ["L1", "L2", "L3"]


def test_link_collector_dedups_by_kind_provider_path_and_target_id() -> None:
    collector = LinkCollector()
    file = AgentLink(kind="file", provider_id="space-a", path="/team/spec.md")

    assert collector.add(file) == "L1"
    # The same item added twice keeps one entry and one ref.
    assert collector.add(file) == "L1"
    # Same provider and path but a different kind is a different link.
    assert collector.add(AgentLink(kind="folder", provider_id="space-a", path="/team/spec.md")) == "L2"
    # Music links share the empty provider and path; the target id tells them apart.
    assert collector.add(AgentLink(kind="playlist", target_id="pl-9", label="Morning Mix")) == "L3"
    assert collector.add(AgentLink(kind="playlist", target_id="pl-10", label="Other Mix")) == "L4"

    assert len(collector) == 4
    assert collector.to_dicts()[0] == {
        "provider_id": "space-a",
        "path": "/team/spec.md",
        "label": "/team/spec.md",
        "kind": "file",
        "target_id": None,
        "context_id": None,
        "ref": "L1",
    }


def test_chat_deps_starts_with_an_empty_link_collector() -> None:
    deps = ChatDeps(
        user_id="alice", session_id="session-1", knowledge=SeraphKnowledgeBase(StubRetrieval(), StubSpaces(), "alice")
    )

    assert isinstance(deps.links, LinkCollector)
    assert len(deps.links) == 0


def _can_connect_db() -> bool:
    try:
        engine = create_engine(db_url)
        with engine.connect() as conn:
            conn.execute(text("SELECT 1"))
        return True
    except Exception:
        return False


class MusicLinksFactory(AgentFactory):
    """Adds a demo tool registering album, track and playlist links, standing in for US3's music tools."""

    def create(
        self, user_id: str, history: list[ModelMessage], session_id: str, source_image_ids: Sequence[str] = (),
        confirmed_proposal_id: str | None = None,
    ) -> ChatAgent:
        chat_agent = super().create(user_id, history, session_id, source_image_ids, confirmed_proposal_id)

        @chat_agent.agent.tool
        async def add_music_links(ctx: RunContext[ChatDeps]) -> str:
            """Register the demo album, track and playlist links, including a duplicate.

            Use to store music Agent Links in a turn.
            Do not use for anything else.
            """
            collector = ctx.deps.links
            collector.add(AgentLink(kind="album", target_id="al-42", label="Kid A"))
            collector.add(
                AgentLink(kind="track", target_id="tr-7", context_id="al-42", label="Everything In Its Right Place")
            )
            collector.add(AgentLink(kind="playlist", target_id="pl-9", label="Morning Mix"))
            collector.add(AgentLink(kind="album", target_id="al-42", label="Kid A"))
            return "3 links"

        return chat_agent


def _music_links_model() -> FunctionModel:
    def called_tool(message: ModelMessage) -> bool:
        return any(isinstance(part, ToolReturnPart) for part in message.parts)

    def respond(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
        del info
        if not any(called_tool(message) for message in messages):
            return ModelResponse(parts=[ToolCallPart("add_music_links", {})])
        return ModelResponse(parts=[TextPart("Three links, one answer.")])

    async def stream(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        if not any(called_tool(message) for message in messages):
            yield {0: DeltaToolCall(name="add_music_links", json_args="{}")}
            return
        yield "Three links, one answer."

    return FunctionModel(function=respond, stream_function=stream)


def test_persisted_turn_stores_link_fields_and_the_session_api_reads_them_back(
    app: Any, client: Any, session_factory: async_sessionmaker[AsyncSession]
) -> None:
    app.state.factory = MusicLinksFactory(
        model=_music_links_model(), retrieval_service=StubRetrieval(), spaces_client=StubSpaces()
    )
    created = client.post("/api/v1/chat/sessions", json={"title": "Music"}).json()
    session_id = created["id"]

    with client.stream(
        "POST", f"/api/v1/chat/sessions/{session_id}/messages/stream", json={"message": "play Kid A"}
    ) as response:
        body = response.read().decode()
    events = [json.loads(line.removeprefix("data: ")) for line in body.splitlines() if line.startswith("data: ")]

    done = [event for event in events if event["type"] == "done"]
    assert done and done[0]["citations"] == [ALBUM, TRACK, PLAYLIST]
    turn_id = done[0]["id"]

    messages = client.get(f"/api/v1/chat/sessions/{session_id}/messages").json()
    assistant = [message for message in messages if message["role"] == "assistant"]
    assert [message["citations"] for message in assistant] == [[ALBUM, TRACK, PLAYLIST]]

    async def _rows() -> list[tuple[str, str, str, str, str, str | None]]:
        async with session_factory() as db:
            sources = (await db.scalars(select(ChatTurnSource).where(ChatTurnSource.session_id == session_id))).all()
            return [
                (
                    source.assistant_message_id,
                    source.kind or "",
                    source.provider_id,
                    source.path,
                    source.target_id or "",
                    source.label,
                )
                for source in sources
            ]

    assert asyncio.run(_rows()) == [
        (turn_id, "album", "", "", "al-42", "Kid A"),
        (turn_id, "track", "", "", "tr-7", "Everything In Its Right Place"),
        (turn_id, "playlist", "", "", "pl-9", "Morning Mix"),
    ]


class AlbumRefToolFactory(AgentFactory):
    """Registers one album link from a tool whose result carries the ref, as US3's music tools do."""

    def create(
        self, user_id: str, history: list[ModelMessage], session_id: str, source_image_ids: Sequence[str] = (),
        confirmed_proposal_id: str | None = None,
    ) -> ChatAgent:
        chat_agent = super().create(user_id, history, session_id, source_image_ids, confirmed_proposal_id)

        @chat_agent.agent.tool
        async def find_album(ctx: RunContext[ChatDeps]) -> dict[str, Any]:
            """Find Kid A as an album whose result carries the link ref.

            Use to store the album link with the ref its tool result returns.
            Do not use for anything else.
            """
            ref = ctx.deps.links.add(AgentLink(kind="album", target_id="al-42", label="Kid A"))
            return {"results": [{"name": "Kid A", "ref": ref}]}

        return chat_agent


def _album_ref_model(seen_refs: list[str]) -> FunctionModel:
    """Call the demo tool once, then answer with the ref its tool result returned, inline."""

    def tool_returns(messages: list[ModelMessage]) -> list[ToolReturnPart]:
        return [
            part
            for message in messages
            for part in message.parts
            if isinstance(part, ToolReturnPart) and part.tool_name == "find_album"
        ]

    def respond(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
        del info
        returns = tool_returns(messages)
        if not returns:
            return ModelResponse(parts=[ToolCallPart("find_album", {})])
        [last] = returns
        content: Any = last.content
        seen_refs.extend(item["ref"] for item in content["results"])
        return ModelResponse(parts=[TextPart("Listen to [Kid A](ref:L1).")])

    async def stream(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Any]:
        del info
        returns = tool_returns(messages)
        if not returns:
            yield {0: DeltaToolCall(name="find_album", json_args="{}")}
            return
        [last] = returns
        content: Any = last.content
        seen_refs.extend(item["ref"] for item in content["results"])
        yield "Listen to [Kid A](ref:L1)."

    return FunctionModel(function=respond, stream_function=stream)


def test_prompt_links_tool_results_by_ref_and_never_writes_paths_or_urls_as_links() -> None:
    assert "`[text](ref:Ln)`" in DOCUMENT_CHAT_PROMPT
    assert "never write paths or URLs as links" in DOCUMENT_CHAT_PROMPT


def test_the_refs_in_a_tool_result_match_the_persisted_links(
    app: Any, client: Any, session_factory: async_sessionmaker[AsyncSession]
) -> None:
    seen_refs: list[str] = []
    app.state.factory = AlbumRefToolFactory(
        model=_album_ref_model(seen_refs), retrieval_service=StubRetrieval(), spaces_client=StubSpaces()
    )
    created = client.post("/api/v1/chat/sessions", json={"title": "Music"}).json()
    session_id = created["id"]

    with client.stream(
        "POST", f"/api/v1/chat/sessions/{session_id}/messages/stream", json={"message": "do I have Kid A?"}
    ) as response:
        body = response.read().decode()
    events = [json.loads(line.removeprefix("data: ")) for line in body.splitlines() if line.startswith("data: ")]

    done = [event for event in events if event["type"] == "done"]
    assert done
    citations = done[0]["citations"]
    # The refs the tool result returned are exactly the refs persisted with the answer.
    assert seen_refs == ["L1"]
    assert citations == [ALBUM]
    assert [citation["ref"] for citation in citations] == seen_refs

    messages = client.get(f"/api/v1/chat/sessions/{session_id}/messages").json()
    assistant = [message for message in messages if message["role"] == "assistant"]
    assert [message["citations"] for message in assistant] == [[ALBUM]]


LEGACY_CITATION = {
    "provider_id": "space-a",
    "path": "/team/old.md",
    "label": "/team/old.md",
    "kind": None,
    "target_id": None,
    "context_id": None,
    "ref": None,
}


async def _seed_legacy_rows(session_factory: async_sessionmaker[AsyncSession]) -> None:
    async with session_factory() as db:
        db.add(ChatSession(id="session-legacy", user_id="alice", title="Old chat"))
        db.add(
            ChatTurnState(
                session_id="session-legacy",
                user_id="alice",
                assistant_message_id="msg-legacy",
                status="finished",
                content="An answer from before the feature.",
            )
        )
        # A row as it was written before the feature: kind and label NULL.
        db.add(
            ChatTurnSource(
                id="source-legacy",
                session_id="session-legacy",
                assistant_message_id="msg-legacy",
                provider_id="space-a",
                path="/team/old.md",
            )
        )
        await db.commit()


def test_legacy_row_reads_back_as_a_file_link_labelled_with_its_path(
    client: Any, session_factory: async_sessionmaker[AsyncSession]
) -> None:
    asyncio.run(_seed_legacy_rows(session_factory))

    messages = client.get("/api/v1/chat/sessions/session-legacy/messages").json()
    [assistant] = [message for message in messages if message["role"] == "assistant"]
    assert assistant["content"] == "An answer from before the feature."
    assert assistant["citations"] == [LEGACY_CITATION]


@pytest.mark.asyncio
async def test_legacy_row_reads_back_as_a_file_link_through_the_session_service(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_legacy_rows(session_factory)

    async with session_factory() as db:
        listed = await SessionService(db).list_messages("alice", "session-legacy")

    [(assistant_message,)] = [(message,) for message in listed if message.role == "assistant"]
    assert assistant_message.citations == [LEGACY_CITATION]


_LEGACY_TABLE_DDL = """
CREATE TABLE chat_turn_sources (
    id VARCHAR(36) NOT NULL PRIMARY KEY,
    session_id VARCHAR(36) NOT NULL,
    assistant_message_id VARCHAR(255) NOT NULL,
    provider_id VARCHAR(255) NOT NULL,
    path TEXT NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE,
    CONSTRAINT uq_chat_turn_sources_message_provider_path UNIQUE (session_id, assistant_message_id, provider_id, path)
)
"""


@pytest.mark.asyncio
async def test_migration_adds_link_columns_to_an_existing_table_and_widens_the_unique_constraint() -> None:
    if not _can_connect_db():
        pytest.skip("Postgres not available for the migration test")

    async_engine = create_async_engine(_build_async_db_url(db_url))
    try:
        with create_engine(db_url).connect() as sync_conn:
            sync_conn.execute(text("CREATE EXTENSION IF NOT EXISTS vector"))

        async with async_engine.begin() as conn:
            # Recreate the table exactly as it looked before this feature.
            await conn.execute(text("DROP TABLE IF EXISTS chat_turn_sources"))
            await conn.execute(text(_LEGACY_TABLE_DDL))
            await conn.run_sync(Base.metadata.create_all)
            await conn.execute(
                text(
                    "INSERT INTO chat_turn_sources (id, session_id, assistant_message_id, provider_id, path) "
                    "VALUES ('source-legacy', 'session-1', 'msg-1', 'space-a', '/team/old.md')"
                )
            )
            await apply_migrations(conn)

        async with async_engine.connect() as conn:
            columns = {
                row[0]
                for row in (
                    await conn.execute(
                        text(
                            "SELECT column_name FROM information_schema.columns WHERE table_name = 'chat_turn_sources'"
                        )
                    )
                ).all()
            }
            assert {"kind", "target_id", "context_id", "label", "ref"} <= columns

            constraints = {
                row[0]
                for row in (
                    await conn.execute(
                        text("SELECT conname FROM pg_constraint WHERE conrelid = 'chat_turn_sources'::regclass")
                    )
                ).all()
            }
            assert "uq_chat_turn_sources_message_provider_path" not in constraints
            assert "uq_chat_turn_sources_message_link" in constraints

            legacy_row = (
                await conn.execute(
                    text(
                        "SELECT kind, target_id, context_id, label, ref FROM chat_turn_sources "
                        "WHERE id = 'source-legacy'"
                    )
                )
            ).one()
            assert tuple(legacy_row) == (None, None, None, None, None)

        # The widened constraint lets an album and a playlist, both with the empty path, coexist.
        async with async_engine.begin() as conn:
            await conn.execute(
                text(
                    "INSERT INTO chat_turn_sources (id, session_id, assistant_message_id, provider_id, path, kind, target_id) "
                    "VALUES ('source-album', 'session-1', 'msg-2', '', '', 'album', 'al-42')"
                )
            )
            await conn.execute(
                text(
                    "INSERT INTO chat_turn_sources (id, session_id, assistant_message_id, provider_id, path, kind, target_id) "
                    "VALUES ('source-playlist', 'session-1', 'msg-2', '', '', 'playlist', 'pl-9')"
                )
            )

        # The same file link (target_id NULL) twice in one message is rejected too.
        async with async_engine.begin() as conn:
            await conn.execute(
                text(
                    "INSERT INTO chat_turn_sources (id, session_id, assistant_message_id, provider_id, path, kind) "
                    "VALUES ('source-file', 'session-1', 'msg-3', 'space-a', '/a.md', 'file')"
                )
            )
        with pytest.raises(IntegrityError):
            async with async_engine.begin() as conn:
                await conn.execute(
                    text(
                        "INSERT INTO chat_turn_sources (id, session_id, assistant_message_id, provider_id, path, kind) "
                        "VALUES ('source-file-2', 'session-1', 'msg-3', 'space-a', '/a.md', 'file')"
                    )
                )

        # The same link twice in one message is still rejected.
        with pytest.raises(IntegrityError):
            async with async_engine.begin() as conn:
                await conn.execute(
                    text(
                        "INSERT INTO chat_turn_sources (id, session_id, assistant_message_id, provider_id, path, kind, target_id) "
                        "VALUES ('source-album-2', 'session-1', 'msg-2', '', '', 'album', 'al-42')"
                    )
                )
    finally:
        # Leave the shared dev database usable: restore the table with the current schema, since this
        # test dropped and recreated it.
        async with async_engine.begin() as conn:
            await conn.run_sync(Base.metadata.create_all)
        await async_engine.dispose()
