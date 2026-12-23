from __future__ import annotations

import asyncio
import logging
from collections.abc import AsyncIterator
from typing import Annotated

from fastapi import APIRouter, Depends, HTTPException, Request, Response, UploadFile, status
from fastapi.responses import StreamingResponse
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from api.models import (
    ChatCapabilitiesResponse,
    ChatMessageResponse,
    MessageCreateRequest,
    RefinementResponse,
    SessionCreateRequest,
    SessionResponse,
    SourceImageResponse,
)
from auth.current_user import AuthenticatedUser, get_current_user
from chat.agent_factory import AgentFactory
from chat.session_service import SessionService, session_summary, source_image_metadata
from chat.turns import TurnEvent, run_turn
from db.session import get_db_session, get_session_factory
from images.source import SourceImageError, sanitize
from images.store import ImageStore

logger = logging.getLogger(__name__)
router = APIRouter(prefix="/api/v1/chat", tags=["chat"])
KEEP_ALIVE_SECONDS = 15.0
MAX_UPLOAD_BYTES = 40 * 1024 * 1024
# A guard against accidental bulk uploads, not the image model's limit (spec 011 research R3).
MAX_UPLOAD_IMAGES = 32


def get_agent_factory(request: Request) -> AgentFactory:
    factory: AgentFactory = request.app.state.agent_factory
    return factory


CurrentUser = Annotated[AuthenticatedUser, Depends(get_current_user)]
Db = Annotated[AsyncSession, Depends(get_db_session)]

# Turns run as tasks detached from the request, so a reply finishes and is saved even if the client goes away.
# Holding a reference keeps a running task from being garbage-collected.
_running_turns: set[asyncio.Task[None]] = set()


async def _require_session(db: AsyncSession, user_id: str, session_id: str) -> None:
    if await SessionService(db).get_session(user_id, session_id) is None:
        raise HTTPException(status_code=status.HTTP_404_NOT_FOUND, detail="chat session not found")


@router.get("/capabilities", response_model=ChatCapabilitiesResponse)
async def get_capabilities(
    user: CurrentUser, factory: Annotated[AgentFactory, Depends(get_agent_factory)]
) -> ChatCapabilitiesResponse:
    del user  # signed-in users only, as for the other routes
    return ChatCapabilitiesResponse(image_refinement=await factory.image_refinement_available())


@router.post("/refinements", response_model=RefinementResponse, status_code=status.HTTP_201_CREATED)
async def create_refinement(
    image: list[UploadFile],
    user: CurrentUser,
    factory: Annotated[AgentFactory, Depends(get_agent_factory)],
    session_factory: Annotated[async_sessionmaker[AsyncSession], Depends(get_session_factory)],
) -> RefinementResponse:
    """Start a chat from uploaded images, in picture order; the app then sends the prompt as its first message."""
    if not await factory.image_refinement_available():
        raise HTTPException(status_code=status.HTTP_409_CONFLICT, detail="image refinement is unavailable")
    if len(image) > MAX_UPLOAD_IMAGES:
        raise HTTPException(status_code=413, detail={"limit": MAX_UPLOAD_IMAGES})
    sanitized: list[tuple[str, bytes]] = []
    for picture, upload in enumerate(image, start=1):
        data = await upload.read(MAX_UPLOAD_BYTES + 1)
        if len(data) > MAX_UPLOAD_BYTES:
            raise HTTPException(status_code=413, detail={"picture": picture})
        try:
            sanitized.append(await asyncio.to_thread(sanitize, data))
        except SourceImageError:
            raise HTTPException(
                status_code=status.HTTP_415_UNSUPPORTED_MEDIA_TYPE, detail={"picture": picture}
            ) from None
    chat_session, sources = await ImageStore(session_factory).create_source_chat(user.user_id, sanitized)
    metadata = [SourceImageResponse.model_validate(source_image_metadata(source)) for source in sources]
    return RefinementResponse(
        session=SessionResponse.model_validate(session_summary(chat_session)),
        source_image=metadata[0],
        source_images=metadata,
    )


@router.get("/sessions", response_model=list[SessionResponse])
async def list_sessions(user: CurrentUser, db: Db) -> list[SessionResponse]:
    sessions = await SessionService(db).list_sessions(user.user_id)
    return [SessionResponse.model_validate(session) for session in sessions]


@router.post("/sessions", response_model=SessionResponse, status_code=status.HTTP_201_CREATED)
async def create_session(payload: SessionCreateRequest, user: CurrentUser, db: Db) -> SessionResponse:
    return SessionResponse.model_validate(await SessionService(db).create_session(user.user_id, payload.title))


@router.delete("/sessions/{session_id}", status_code=status.HTTP_204_NO_CONTENT)
async def delete_session(session_id: str, user: CurrentUser, db: Db) -> Response:
    if not await SessionService(db).delete_session(user.user_id, session_id):
        raise HTTPException(status_code=status.HTTP_404_NOT_FOUND, detail="chat session not found")
    return Response(status_code=status.HTTP_204_NO_CONTENT)


@router.get("/sessions/{session_id}/messages", response_model=list[ChatMessageResponse])
async def list_messages(session_id: str, user: CurrentUser, db: Db) -> list[ChatMessageResponse]:
    await _require_session(db, user.user_id, session_id)
    messages = await SessionService(db).list_messages(user.user_id, session_id)
    return [ChatMessageResponse.model_validate(message) for message in messages]


@router.get("/sessions/{session_id}/images/{image_id}")
async def get_generated_image(
    session_id: str,
    image_id: str,
    user: CurrentUser,
    session_factory: Annotated[async_sessionmaker[AsyncSession], Depends(get_session_factory)],
) -> Response:
    store = ImageStore(session_factory)
    image = await store.get_image(user.user_id, session_id, image_id) or await store.get_source_image(
        user.user_id, session_id, image_id
    )
    if image is None:
        # Missing chats, missing images, wrong sessions and wrong owners are deliberately indistinguishable.
        raise HTTPException(status_code=status.HTTP_404_NOT_FOUND, detail="chat session or image not found")
    return Response(
        content=image.data,
        media_type=image.media_type,
        headers={"Cache-Control": "private, no-store", "X-Content-Type-Options": "nosniff"},
    )


@router.post("/sessions/{session_id}/messages/stream")
async def create_message_and_stream(
    session_id: str,
    payload: MessageCreateRequest,
    user: CurrentUser,
    db: Db,
    factory: Annotated[AgentFactory, Depends(get_agent_factory)],
    session_factory: Annotated[async_sessionmaker[AsyncSession], Depends(get_session_factory)],
) -> StreamingResponse:
    if payload.confirm_proposal_id is not None:
        # Confirmation is deliberately completed before creating the turn task. The store's single
        # conditional UPDATE checks owner, session and open state; every loser gets 409 and no turn.
        confirmed = await ImageStore(session_factory).confirm_proposal(
            user.user_id, session_id, payload.confirm_proposal_id
        )
        if confirmed is None:
            raise HTTPException(
                status_code=status.HTTP_409_CONFLICT,
                detail="reference proposal is not open for this chat",
            )
    else:
        await _require_session(db, user.user_id, session_id)
    queue: asyncio.Queue[TurnEvent | None] = asyncio.Queue()
    task = asyncio.create_task(
        _publish_turn(
            queue,
            session_factory,
            factory,
            session_id=session_id,
            user_id=user.user_id,
            message=payload.message,
            # Set only when the conditional update above succeeded: this turn is the button press.
            confirmed_proposal_id=payload.confirm_proposal_id,
        )
    )
    _running_turns.add(task)
    task.add_done_callback(_running_turns.discard)
    return StreamingResponse(_sse(queue), media_type="text/event-stream")


async def _publish_turn(
    queue: asyncio.Queue[TurnEvent | None],
    session_factory: async_sessionmaker[AsyncSession],
    factory: AgentFactory,
    *,
    session_id: str,
    user_id: str,
    message: str,
    confirmed_proposal_id: str | None,
) -> None:
    try:
        async with session_factory() as db:
            async for event in run_turn(
                db,
                factory,
                session_id=session_id,
                user_id=user_id,
                message=message,
                confirmed_proposal_id=confirmed_proposal_id,
            ):
                await queue.put(event)
    except Exception:
        logger.exception("chat turn for session %s failed", session_id)
    finally:
        await queue.put(None)


async def _sse(queue: asyncio.Queue[TurnEvent | None]) -> AsyncIterator[str]:
    while True:
        try:
            event = await asyncio.wait_for(queue.get(), timeout=KEEP_ALIVE_SECONDS)
        except TimeoutError:
            yield ": keep-alive\n\n"
            continue
        if event is None:
            return
        yield event.sse()
