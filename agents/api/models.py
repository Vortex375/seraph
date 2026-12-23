from datetime import datetime

from pydantic import BaseModel, ConfigDict, Field


class SessionCreateRequest(BaseModel):
    title: str


class MessageCreateRequest(BaseModel):
    message: str
    confirm_proposal_id: str | None = None


class SessionResponse(BaseModel):
    model_config = ConfigDict(from_attributes=True)

    id: str
    user_id: str
    title: str
    headline: str
    preview: str
    status: str
    created_at: datetime
    updated_at: datetime
    last_message_at: datetime


class FileCitationResponse(BaseModel):
    """One Agent Link as the app receives it; the fields added for Agent Links may be absent (legacy rows,
    FR-011), and the app then treats the link as a file link (contracts/app.md)."""

    provider_id: str
    path: str
    label: str
    kind: str | None = None
    target_id: str | None = None
    context_id: str | None = None
    ref: str | None = None


class ReferencePhotoResponse(BaseModel):
    provider_id: str
    path: str


class ChatImageResponse(BaseModel):
    id: str
    media_type: str
    created_at: datetime
    based_on_id: str | None = None
    reference_photos: list[ReferencePhotoResponse] = Field(default_factory=list)


class ChatReferenceProposalResponse(BaseModel):
    id: str
    status: str
    photos: list[ReferencePhotoResponse] = Field(default_factory=list)


class SourceImageResponse(BaseModel):
    id: str
    media_type: str
    created_at: datetime


class ChatCapabilitiesResponse(BaseModel):
    image_refinement: bool


class RefinementResponse(BaseModel):
    session: SessionResponse
    source_image: SourceImageResponse  # the first one, for apps older than spec 011
    source_images: list[SourceImageResponse]


class ChatMessageResponse(BaseModel):
    model_config = ConfigDict(from_attributes=True)

    id: str
    role: str
    content: str
    created_at: datetime
    citations: list[FileCitationResponse]
    status: str = "finished"
    error: str | None = None
    images: list[ChatImageResponse] = Field(default_factory=list)
    proposal: ChatReferenceProposalResponse | None = None
    source_image: SourceImageResponse | None = None
    source_images: list[SourceImageResponse] = Field(default_factory=list)


class DocumentStatusResponse(BaseModel):
    model_config = ConfigDict(from_attributes=True)

    id: str
    provider_id: str
    path: str
    ingest_status: str
    last_error: str | None = None
