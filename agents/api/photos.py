"""Typed photo query endpoint (T023): ``POST /api/v1/photos/query``.

The app posts one typed English sentence; the response is the resolved
Photo Query from ``specs/002-ask-your-photos/contracts/http.md``. Errors per
the same contract: 400 for an empty ``q``, 503 ``{"error":"ai-unavailable"}``
when the gallery AI is down, and 502 when the model fails or returns
unusable output. The app falls back to plain-text search on any non-200
(FR-015).
"""

from __future__ import annotations

import logging
from datetime import date
from typing import Annotated

from fastapi import APIRouter, Depends, HTTPException, status
from fastapi.responses import JSONResponse
from pydantic import BaseModel, ConfigDict, Field

from api.chat import get_agent_factory
from auth.current_user import AuthenticatedUser, get_current_user
from chat.agent_factory import AgentFactory
from chat.gallery_client import GalleryAiUnavailable
from chat.photo_query import PhotoQueryParser, ResolvedPhotoQuery

logger = logging.getLogger(__name__)
router = APIRouter(prefix="/api/v1/photos", tags=["photos"])

CurrentUser = Annotated[AuthenticatedUser, Depends(get_current_user)]


class PhotoQueryRequest(BaseModel):
    """Body of the query call; ``today`` and ``utcOffset`` are the device's."""

    model_config = ConfigDict(populate_by_name=True)

    q: str
    today: date | None = None
    utc_offset: int = Field(default=0, alias="utcOffset")


def get_photo_query_parser(
    factory: Annotated[AgentFactory, Depends(get_agent_factory)],
) -> PhotoQueryParser:
    parser = factory.photo_query_parser
    if parser is None:
        raise HTTPException(
            status_code=status.HTTP_503_SERVICE_UNAVAILABLE, detail="photo query is unavailable"
        )
    return parser


@router.post("/query", response_model=ResolvedPhotoQuery)
async def query_photos(
    payload: PhotoQueryRequest,
    user: CurrentUser,
    parser: Annotated[PhotoQueryParser, Depends(get_photo_query_parser)],
) -> ResolvedPhotoQuery | JSONResponse:
    q = payload.q.strip()
    if not q:
        raise HTTPException(status_code=status.HTTP_400_BAD_REQUEST, detail="q must not be empty")
    try:
        return await parser.parse(user.user_id, q, payload.today or date.today(), payload.utc_offset)
    except GalleryAiUnavailable:
        return JSONResponse(status_code=status.HTTP_503_SERVICE_UNAVAILABLE, content={"error": "ai-unavailable"})
    except Exception:
        logger.exception("photo query parse failed")
        return JSONResponse(status_code=status.HTTP_502_BAD_GATEWAY, content={"error": "query-parse-failed"})
