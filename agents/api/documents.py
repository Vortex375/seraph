from typing import Annotated

from fastapi import APIRouter, Depends, Request
from sqlalchemy import or_, select
from sqlalchemy.ext.asyncio import AsyncSession

from api.models import DocumentStatusResponse
from auth.current_user import AuthenticatedUser, get_current_user
from db.session import get_db_session
from documents.models import IndexedDocument
from knowledge.seraph_knowledge import ScopeProvider
from retrieval.repository import scope_clause
from spaces.access import to_space_location

router = APIRouter(prefix="/api/v1/documents", tags=["documents"])


def get_spaces_client(request: Request) -> ScopeProvider:
    spaces_client: ScopeProvider = request.app.state.spaces_client
    return spaces_client


@router.get("/status", response_model=list[DocumentStatusResponse])
async def document_status(
    user: Annotated[AuthenticatedUser, Depends(get_current_user)],
    db: Annotated[AsyncSession, Depends(get_db_session)],
    spaces_client: Annotated[ScopeProvider, Depends(get_spaces_client)],
) -> list[DocumentStatusResponse]:
    scopes = await spaces_client.get_scopes_for_user(user.user_id)
    if not scopes:
        return []
    documents = (
        await db.scalars(
            select(IndexedDocument)
            .where(or_(*(scope_clause(scope.provider_id, scope.path_prefix) for scope in scopes)))
            .order_by(IndexedDocument.path.asc())
        )
    ).all()
    # Rows are PHYSICAL (provider_id, path); the response is in Space coordinates like every other
    # consumer, so a row that does not translate is dropped (defence in depth on top of the SQL filter).
    responses: list[DocumentStatusResponse] = []
    for document in documents:
        location = to_space_location(scopes, document.provider_id, document.path)
        if location is None:
            continue
        space, relative = location
        responses.append(
            DocumentStatusResponse(
                id=document.id,
                provider_id=space,
                path=relative,
                ingest_status=document.ingest_status,
                last_error=document.last_error,
            )
        )
    return responses
