from dataclasses import dataclass, field, replace
from datetime import datetime, timezone
from typing import Any

from pydantic_ai import ModelMessage, ModelRequest, TextPart, UserPromptPart
from sqlalchemy import delete, select
from sqlalchemy.ext.asyncio import AsyncSession
from sqlalchemy.orm import defer

from chat.agent_factory import load_history
from documents.models import (
    ChatSession,
    ChatTurnFailure,
    ChatTurnSource,
    ChatTurnState,
    GeneratedImage,
    ReferenceProposal,
    SourceImage,
)


@dataclass(frozen=True)
class ChatHistoryMessage:
    id: str
    role: str
    content: str
    created_at: datetime
    citations: list[dict[str, Any]]
    status: str = "finished"
    error: str | None = None
    images: list[dict[str, Any]] = field(default_factory=list)
    proposal: dict[str, Any] | None = None
    source_image: dict[str, Any] | None = None
    source_images: list[dict[str, Any]] = field(default_factory=list)


@dataclass(frozen=True)
class ChatSessionSummary:
    id: str
    user_id: str
    title: str
    headline: str
    preview: str
    status: str
    created_at: datetime
    updated_at: datetime
    last_message_at: datetime


DEFAULT_SESSION_TITLE = "New conversation"
# Titles a session starts with before it is named after its first turn ("New chat" is what the Flutter app sends).
PLACEHOLDER_TITLES = {DEFAULT_SESSION_TITLE.lower(), "new chat"}


def _message_text_preview(content: object) -> str:
    if isinstance(content, str):
        text = content
    elif isinstance(content, list):
        text = "".join(
            block.get("text", "") for block in content if isinstance(block, dict) and block.get("type") == "text"
        )
    else:
        text = str(content)

    lines = [line.strip() for line in text.splitlines() if line.strip()]
    return lines[-1] if lines else text.strip()


def _normalize_created_at(created_at: datetime) -> datetime:
    if created_at.tzinfo is None:
        return created_at.replace(tzinfo=timezone.utc)
    return created_at.astimezone(timezone.utc)


def proposal_metadata(proposal: ReferenceProposal) -> dict[str, Any]:
    """The public Reference Proposal metadata; only coordinates, never Reference Photo bytes."""
    return {
        "id": proposal.id,
        "status": proposal.status,
        "photos": list(proposal.photos or []),
    }


def source_image_metadata(source: SourceImage) -> dict[str, Any]:
    return {
        "id": source.id,
        "media_type": source.media_type,
        "created_at": _normalize_created_at(source.created_at).isoformat().replace("+00:00", "Z"),
    }


def session_summary(chat_session: ChatSession) -> ChatSessionSummary:
    """The summary of a chat that has no turns yet."""
    return ChatSessionSummary(
        id=chat_session.id,
        user_id=chat_session.user_id,
        title=chat_session.title,
        headline=chat_session.title,
        preview="",
        status="finished",
        created_at=chat_session.created_at,
        updated_at=chat_session.updated_at,
        last_message_at=chat_session.last_message_at,
    )


def image_metadata(image: GeneratedImage) -> dict[str, Any]:
    """The public Generated Image metadata; deliberately excludes the prompt and deferred byte column."""
    return {
        "id": image.id,
        "media_type": image.media_type,
        "created_at": _normalize_created_at(image.created_at).isoformat().replace("+00:00", "Z"),
        "based_on_id": image.based_on_id,
        "reference_photos": list(image.reference_photos or []),
    }


class SessionService:
    def __init__(self, session: AsyncSession) -> None:
        self._session = session

    async def create_session(self, user_id: str, title: str) -> ChatSessionSummary:
        normalized_title = title.strip() or DEFAULT_SESSION_TITLE
        chat_session = ChatSession(user_id=user_id, title=normalized_title)
        self._session.add(chat_session)
        await self._session.commit()
        await self._session.refresh(chat_session)
        return session_summary(chat_session)

    async def list_sessions(self, user_id: str) -> list[ChatSessionSummary]:
        result = await self._session.execute(
            select(ChatSession).where(ChatSession.user_id == user_id).order_by(ChatSession.last_message_at.desc())
        )
        sessions = list(result.scalars().all())
        if not sessions:
            return []

        session_ids = [session.id for session in sessions]

        turn_state_rows = await self._session.execute(
            select(ChatTurnState.session_id, ChatTurnState.status, ChatTurnState.content)
            .where(ChatTurnState.user_id == user_id, ChatTurnState.session_id.in_(session_ids))
            .order_by(ChatTurnState.created_at.desc())
        )
        preview_by_session: dict[str, str] = {}
        running_session_ids: set[str] = set()
        for session_id, status, content in turn_state_rows.all():
            if status == "running":
                running_session_ids.add(session_id)
            if session_id not in preview_by_session:
                preview = _message_text_preview(content)
                if preview:
                    preview_by_session[session_id] = preview

        return [
            ChatSessionSummary(
                id=session.id,
                user_id=session.user_id,
                title=session.title,
                headline=session.title,
                preview=preview_by_session.get(session.id, ""),
                status="running" if session.id in running_session_ids else "finished",
                created_at=session.created_at,
                updated_at=session.updated_at,
                last_message_at=session.last_message_at,
            )
            for session in sessions
        ]

    async def get_session(self, user_id: str, session_id: str) -> ChatSession | None:
        result = await self._session.execute(
            select(ChatSession).where(ChatSession.id == session_id, ChatSession.user_id == user_id)
        )
        return result.scalar_one_or_none()

    async def delete_session(self, user_id: str, session_id: str) -> bool:
        session = await self.get_session(user_id, session_id)
        if session is None:
            return False

        await self._session.execute(delete(ReferenceProposal).where(ReferenceProposal.session_id == session_id))
        await self._session.execute(delete(GeneratedImage).where(GeneratedImage.session_id == session_id))
        await self._session.execute(delete(SourceImage).where(SourceImage.session_id == session_id))
        await self._session.execute(delete(ChatTurnSource).where(ChatTurnSource.session_id == session_id))
        await self._session.execute(delete(ChatTurnFailure).where(ChatTurnFailure.session_id == session_id))
        await self._session.execute(delete(ChatTurnState).where(ChatTurnState.session_id == session_id))
        await self._session.delete(session)
        await self._session.commit()
        return True

    async def list_messages(self, user_id: str, session_id: str) -> list[ChatHistoryMessage]:
        session_row = await self._get_session_with_state(user_id, session_id)
        if session_row is None:
            return []

        history = session_row[1] or []

        citations_by_message = await self._citations_by_message(session_id)
        states_by_message = await self._states_by_message(user_id, session_id)
        images_by_message = await self._images_by_message(session_id)
        proposals_by_message = await self._proposals_by_message(session_id)

        messages: list[ChatHistoryMessage] = []
        # One run per turn; its run_id is the assistant message id that turn state and citations are keyed by.
        assistant_by_run: dict[str, tuple[datetime, str]] = {}
        for msg in history:
            run_id = msg.run_id or ""
            if isinstance(msg, ModelRequest):
                for part in msg.parts:
                    if isinstance(part, UserPromptPart) and isinstance(part.content, str):
                        messages.append(
                            ChatHistoryMessage(
                                id=f"{run_id}-user",
                                role="user",
                                content=part.content,
                                created_at=_normalize_created_at(part.timestamp),
                                citations=[],
                            )
                        )
                continue
            text = "".join(part.content for part in msg.parts if isinstance(part, TextPart))
            if text:
                created_at, prior = assistant_by_run.get(run_id, (_normalize_created_at(msg.timestamp), ""))
                assistant_by_run[run_id] = (created_at, prior + text)

        for run_id, (created_at, text) in assistant_by_run.items():
            state = states_by_message.get(run_id)
            messages.append(
                ChatHistoryMessage(
                    id=run_id,
                    role="assistant",
                    content=str(state["content"]) if state and state.get("content") else text,
                    created_at=created_at,
                    citations=citations_by_message.get(run_id, []),
                    status=state["status"] if state else "finished",
                    error=state.get("error") if state else None,
                    images=images_by_message.get(run_id, []),
                    proposal=proposals_by_message.get(run_id),
                )
            )

        known_ids = {message.id for message in messages}
        for assistant_message_id, state in states_by_message.items():
            if assistant_message_id in known_ids:
                continue
            messages.append(
                ChatHistoryMessage(
                    id=assistant_message_id,
                    role="assistant",
                    content=str(state.get("content") or ""),
                    created_at=_normalize_created_at(state["created_at"]),
                    citations=citations_by_message.get(assistant_message_id, []),
                    status=state.get("status") or "finished",
                    error=state.get("error"),
                    images=images_by_message.get(assistant_message_id, []),
                    proposal=proposals_by_message.get(assistant_message_id),
                )
            )

        messages.sort(key=lambda message: _normalize_created_at(message.created_at))
        sources = [
            source_image_metadata(source)
            for source in await self._session.scalars(
                select(SourceImage).where(SourceImage.session_id == session_id).order_by(SourceImage.position)
            )
        ]
        first_user = next((i for i, message in enumerate(messages) if message.role == "user"), None)
        if sources and first_user is not None:
            messages[first_user] = replace(messages[first_user], source_image=sources[0], source_images=sources)
        return messages

    async def _get_session_with_state(
        self, user_id: str, session_id: str
    ) -> tuple[ChatSession, list[ModelMessage] | None] | None:
        result = await self._session.execute(
            select(ChatSession).where(ChatSession.id == session_id, ChatSession.user_id == user_id)
        )
        chat_session = result.scalar_one_or_none()
        if chat_session is None:
            return None
        return chat_session, load_history(chat_session.agent_state)

    async def _citations_by_message(self, session_id: str) -> dict[str, list[dict[str, Any]]]:
        history_rows = await self._session.execute(
            select(
                ChatTurnSource.assistant_message_id,
                ChatTurnSource.provider_id,
                ChatTurnSource.path,
                ChatTurnSource.kind,
                ChatTurnSource.target_id,
                ChatTurnSource.context_id,
                ChatTurnSource.label,
                ChatTurnSource.ref,
            ).where(ChatTurnSource.session_id == session_id)
        )
        citations_by_message: dict[str, list[dict[str, Any]]] = {}
        for assistant_message_id, provider_id, path, kind, target_id, context_id, label, ref in history_rows.all():
            citations_by_message.setdefault(assistant_message_id, [])
            # A row written before the feature (kind NULL) reads back as a file link, labelled with its
            # path (FR-011); the app treats a missing kind the same way.
            citation = {
                "provider_id": provider_id,
                "path": path,
                "label": label or path,
                "kind": kind,
                "target_id": target_id,
                "context_id": context_id,
                "ref": ref,
            }
            if citation not in citations_by_message[assistant_message_id]:
                citations_by_message[assistant_message_id].append(citation)
        return citations_by_message

    async def _images_by_message(self, session_id: str) -> dict[str, list[dict[str, Any]]]:
        result = await self._session.execute(
            select(GeneratedImage)
            .where(GeneratedImage.session_id == session_id)
            .options(defer(GeneratedImage.data))
            .order_by(GeneratedImage.created_at, GeneratedImage.id)
        )
        grouped: dict[str, list[dict[str, Any]]] = {}
        for image in result.scalars():
            grouped.setdefault(image.assistant_message_id, []).append(image_metadata(image))
        return grouped

    async def _proposals_by_message(self, session_id: str) -> dict[str, dict[str, Any]]:
        result = await self._session.execute(
            select(ReferenceProposal)
            .where(ReferenceProposal.session_id == session_id)
            .order_by(ReferenceProposal.created_at, ReferenceProposal.id)
        )
        return {proposal.assistant_message_id: proposal_metadata(proposal) for proposal in result.scalars()}

    async def _states_by_message(self, user_id: str, session_id: str) -> dict[str, dict[str, Any]]:
        turn_state_rows = await self._session.execute(
            select(
                ChatTurnState.assistant_message_id,
                ChatTurnState.status,
                ChatTurnState.content,
                ChatTurnState.error,
                ChatTurnState.created_at,
            )
            .where(ChatTurnState.session_id == session_id, ChatTurnState.user_id == user_id)
            .order_by(ChatTurnState.created_at.asc())
        )
        return {
            assistant_message_id: {
                "status": status,
                "content": content,
                "error": error,
                "created_at": created_at,
            }
            for assistant_message_id, status, content, error, created_at in turn_state_rows.all()
        }
