from __future__ import annotations

import asyncio
import json
import logging
from collections.abc import AsyncIterator
from dataclasses import dataclass, field
from datetime import datetime, timezone
from typing import Any, Literal
from uuid import uuid4

from pydantic_ai import ModelAuthenticationError
from sqlalchemy import select
from sqlalchemy.ext.asyncio import AsyncSession

from chat.agent_factory import AgentFactory, ChatAgent, ImageGenerationStarted, dump_history, load_history
from chat.links import LinkCollector
from chat.session_service import PLACEHOLDER_TITLES, image_metadata, proposal_metadata
from documents.models import ChatSession, ChatTurnFailure, ChatTurnSource, ChatTurnState, SourceImage

logger = logging.getLogger(__name__)

MISSING_CREDENTIALS_MESSAGE = "Chat streaming is unavailable until OPENAI_API_KEY is configured for agents-api."


@dataclass(frozen=True)
class TurnEvent:
    """One step of a running turn; ``citations`` is the turn's cumulative, de-duplicated Agent Links."""

    type: Literal["delta", "done", "error", "status"]
    id: str
    content: str | None = None
    citations: list[dict[str, Any]] = field(default_factory=list)
    activity: str | None = None
    images: list[dict[str, Any]] = field(default_factory=list)
    proposal: dict[str, Any] | None = None

    def sse(self) -> str:
        payload: dict[str, object] = {"id": self.id, "role": "assistant", "type": self.type}
        if self.content is not None:
            payload["content"] = self.content
        payload["citations"] = self.citations
        if self.activity is not None:
            payload["activity"] = self.activity
        if self.type != "status":
            payload["images"] = self.images
            payload["proposal"] = self.proposal
        return f"data: {json.dumps(payload, ensure_ascii=False)}\n\n"


async def run_turn(
    db: AsyncSession,
    factory: AgentFactory,
    *,
    session_id: str,
    user_id: str,
    message: str,
    confirmed_proposal_id: str | None = None,
) -> AsyncIterator[TurnEvent]:
    """Run one chat turn and persist it as it streams.

    Progress is committed after every delta, so the session list and history show the turn even if the client
    disconnects. The assistant message id is the Pydantic AI ``run_id``, which links the saved history to the
    ``ChatTurnState`` and ``ChatTurnSource`` rows. After a session's first successful turn, the session is named
    (see ``_title_new_session``); the ``done`` event is sent before that, so naming never delays the reply.
    """
    turn_id = str(uuid4())
    content = ""
    citations: list[dict[str, Any]] = []
    chat_session = await db.get(ChatSession, session_id)
    if chat_session is None or chat_session.user_id != user_id:
        yield TurnEvent("error", turn_id, "chat session not found")
        return
    history = load_history(chat_session.agent_state) or []
    finished = False
    agent: ChatAgent | None = None
    images: list[dict[str, Any]] = []
    proposal: dict[str, Any] | None = None
    try:
        turn = ChatTurnState(session_id=session_id, user_id=user_id, assistant_message_id=turn_id, content="")
        db.add(turn)
        _touch(chat_session)
        await db.commit()

        source_image_ids = list(
            await db.scalars(
                select(SourceImage.id).where(SourceImage.session_id == session_id).order_by(SourceImage.position)
            )
        )
        agent = factory.create(user_id, history, session_id, source_image_ids, confirmed_proposal_id)
        async for item in agent.stream(message, run_id=turn_id):
            images = _current_images(agent, images)
            proposal = _current_proposal(agent, proposal)
            if isinstance(item, ImageGenerationStarted):
                yield TurnEvent(
                    "status",
                    turn_id,
                    citations=list(citations),
                    activity="generating_image",
                )
                continue
            content += item
            turn.content = content
            _persist_new_links(db, session_id, turn_id, citations, agent.deps.links)
            await db.commit()
            yield TurnEvent(
                "delta", turn_id, item, list(citations), images=list(images), proposal=proposal
            )

        images = _current_images(agent, images)
        proposal = _current_proposal(agent, proposal)
        _persist_new_links(db, session_id, turn_id, citations, agent.deps.links)
        turn.status = "finished"
        chat_session.agent_state = dump_history(agent.history)
        _touch(chat_session)
        await db.commit()
        finished = True
        yield TurnEvent("done", turn_id, citations=list(citations), images=list(images), proposal=proposal)
    except asyncio.CancelledError:
        await _record_failure(db, session_id, user_id, turn_id, content, error="turn cancelled")
        raise
    except Exception as exc:
        error = MISSING_CREDENTIALS_MESSAGE if isinstance(exc, ModelAuthenticationError) else str(exc)
        if agent is not None:
            images = _current_images(agent, images)
            proposal = _current_proposal(agent, proposal)
        await _record_failure(db, session_id, user_id, turn_id, content, error=error, cause=str(exc))
        yield TurnEvent("error", turn_id, error, list(citations), images=list(images), proposal=proposal)

    if finished and not history:
        await _title_new_session(db, factory, chat_session, message)


def _current_proposal(agent: ChatAgent, current: dict[str, Any] | None) -> dict[str, Any] | None:
    proposal = agent.deps.proposal
    if proposal is None or current is not None:
        return current
    return proposal_metadata(proposal)


def _current_images(agent: ChatAgent, current: list[dict[str, Any]]) -> list[dict[str, Any]]:
    image = agent.deps.generated_image
    if image is None or current:
        return current
    return [image_metadata(image)]


async def _title_new_session(db: AsyncSession, factory: AgentFactory, chat_session: ChatSession, message: str) -> None:
    """Replace a placeholder title with one generated from the first message; on failure the placeholder stays."""
    if chat_session.title.strip().lower() not in PLACEHOLDER_TITLES:
        return
    try:
        title = _clean_title(await factory.title(message))
    except Exception:
        logger.warning("could not title chat session %s", chat_session.id, exc_info=True)
        return
    if title:
        chat_session.title = title
        await db.commit()


def _clean_title(raw: str) -> str:
    title = " ".join(raw.split()).strip("\"'`“”‘’*#").rstrip(".!?:;,").strip()
    return title[:80].rstrip()


def _touch(chat_session: ChatSession) -> None:
    chat_session.updated_at = chat_session.last_message_at = datetime.now(timezone.utc)


def _persist_new_links(
    db: AsyncSession,
    session_id: str,
    turn_id: str,
    citations: list[dict[str, Any]],
    links: LinkCollector,
) -> None:
    """Add the turn's links the stream has not shown or stored yet, and persist each as a ``ChatTurnSource``."""
    known = {
        (citation["kind"], citation["provider_id"], citation["path"], citation["target_id"] or "")
        for citation in citations
    }
    for collected in links.collected:
        key = collected.link.dedup_key
        if key in known:
            continue
        known.add(key)
        citations.append(collected.link.to_dict(collected.ref))
        link = collected.link
        db.add(
            ChatTurnSource(
                session_id=session_id,
                assistant_message_id=turn_id,
                provider_id=link.provider_id,
                path=link.path,
                kind=link.kind,
                target_id=link.target_id,
                context_id=link.context_id,
                label=link.label,
                ref=collected.ref,
            )
        )


async def _record_failure(
    db: AsyncSession,
    session_id: str,
    user_id: str,
    turn_id: str,
    content: str,
    *,
    error: str,
    cause: str | None = None,
) -> None:
    """Mark the turn failed (creating its row if it never got one) and log the underlying cause."""
    await db.rollback()
    turn = await db.scalar(select(ChatTurnState).where(ChatTurnState.assistant_message_id == turn_id))
    if turn is None:
        turn = ChatTurnState(session_id=session_id, user_id=user_id, assistant_message_id=turn_id)
        db.add(turn)
    turn.status = "failed"
    turn.content = content
    turn.error = error
    db.add(ChatTurnFailure(session_id=session_id, assistant_message_id=turn_id, error=cause or error))
    await db.commit()
