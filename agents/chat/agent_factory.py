from __future__ import annotations

from collections.abc import Sequence

from collections.abc import AsyncIterator, Callable
from dataclasses import dataclass, field
from datetime import datetime
from typing import Any

from pydantic import ValidationError
from pydantic_ai import (
    Agent,
    AgentRunResultEvent,
    FunctionToolCallEvent,
    ModelMessage,
    ModelMessagesTypeAdapter,
    PartDeltaEvent,
    PartStartEvent,
    TextPart,
    TextPartDelta,
)
from pydantic_ai.models import Model
from pydantic_ai.models.openai import OpenAIChatModel
from pydantic_ai.providers.openai import OpenAIProvider

from chat.file_access import AgentFileAccessService
from chat.image_tools import IMAGE_TOOLS
from chat.music_tools import MUSIC_TOOLS
from chat.photo_query import PhotoQueryParser, PhotoQueryResolver, PhotoSearchDirectory
from chat.prompts import (
    DOCUMENT_CHAT_PROMPT,
    IMAGE_GENERATION_DISABLED_PROMPT,
    IMAGE_GENERATION_PROMPT,
    TITLE_PROMPT,
    confirmed_proposal_instructions,
    current_datetime,
    source_image_instructions,
)
from chat.tools import BASE_TOOLS, FILE_TOOLS, ChatDeps
from images.client import ImageService, ImageServiceError
from images.references import ReferencePhotoPipeline
from images.store import ImageStore
from knowledge.seraph_knowledge import Retriever, ScopeProvider, SeraphKnowledgeBase
from music.client import MusicClient


DEFAULT_OPENAI_BASE_URL = "https://api.openai.com/v1"


def _server_utc_offset() -> int:
    """The server's UTC offset in seconds, for wall-day capture filters at search time."""
    offset = datetime.now().astimezone().utcoffset()
    return int(offset.total_seconds()) if offset is not None else 0


def build_chat_model(model_name: str, api_key: str | None, base_url: str | None) -> OpenAIChatModel:
    """Chat model on any OpenAI-compatible endpoint; a blank base URL means OpenAI itself."""
    provider = OpenAIProvider(base_url=(base_url or "").strip() or DEFAULT_OPENAI_BASE_URL, api_key=api_key or None)
    return OpenAIChatModel(model_name, provider=provider)


def load_history(raw_state: Any) -> list[ModelMessage] | None:
    """Parse a persisted message history; unreadable state (e.g. pre-Pydantic-AI) yields ``None``."""
    if not raw_state:
        return None
    try:
        return ModelMessagesTypeAdapter.validate_python(raw_state)
    except ValidationError:
        return None


def dump_history(history: list[ModelMessage]) -> Any:
    return ModelMessagesTypeAdapter.dump_python(history, mode="json")


@dataclass(frozen=True)
class ImageGenerationStarted:
    """The image tool is about to execute; the API turns this into a progress event."""


ChatStreamItem = str | ImageGenerationStarted


@dataclass
class ChatAgent:
    """One chat turn: the agent, its tool deps, and the session's message history (extended by ``stream``)."""

    agent: Agent[ChatDeps, str]
    deps: ChatDeps
    history: list[ModelMessage] = field(default_factory=list)

    async def stream(self, user_input: str, run_id: str) -> AsyncIterator[ChatStreamItem]:
        """Run the turn and yield text deltas and tool-progress markers; ``run_id`` tags added messages."""
        async with self.agent.run_stream_events(
            user_input, message_history=self.history, deps=self.deps, run_id=run_id
        ) as events:
            image_status_sent = False
            # Text parts from separate model responses (e.g. before and after a tool call) arrive without any
            # separator; a paragraph break keeps "…landscape." and "Here's…" from running together.
            text_sent = False
            pending_break = False

            def text(chunk: str) -> str:
                nonlocal text_sent, pending_break
                if pending_break:
                    pending_break = False
                    chunk = "\n\n" + chunk
                text_sent = True
                return chunk

            async for event in events:
                if (
                    isinstance(event, FunctionToolCallEvent)
                    and event.part.tool_name == "generate_image"
                    and event.args_valid is True
                    and not image_status_sent
                ):
                    image_status_sent = True
                    yield ImageGenerationStarted()
                elif isinstance(event, PartStartEvent) and isinstance(event.part, TextPart):
                    pending_break = text_sent
                    if event.part.content:
                        yield text(event.part.content)
                elif isinstance(event, PartDeltaEvent) and isinstance(event.delta, TextPartDelta):
                    if event.delta.content_delta:
                        yield text(event.delta.content_delta)
                elif isinstance(event, AgentRunResultEvent):
                    self.history = event.result.all_messages()


class AgentFactory:
    def __init__(
        self,
        model: Model,
        retrieval_service: Retriever,
        spaces_client: ScopeProvider,
        file_access_factory: Callable[[], AgentFileAccessService] | None = None,
        gallery: PhotoSearchDirectory | None = None,
        music: MusicClient | None = None,
        images: ImageService | None = None,
        image_store: ImageStore | None = None,
        references_factory: Callable[[AgentFileAccessService], ReferencePhotoPipeline] | None = None,
    ) -> None:
        self._model = model
        self._retrieval_service = retrieval_service
        self._spaces_client = spaces_client
        # Called once per turn: the file access service caches Space resolutions per instance,
        # so every turn gets a fresh one (its cache must not outlive the turn).
        self._file_access_factory = file_access_factory
        self._gallery = gallery
        self._music = music
        self._images = images
        self._image_store = image_store
        # Called once per turn with the turn's file access: the Reference Photo pipeline's
        # Space-resolution cache must live exactly one turn, like the file access service's.
        self._references_factory = references_factory
        self._title_agent = Agent(model, name="seraph-titles", instructions=TITLE_PROMPT)
        # Built once, like the title agent; None when no gallery client is configured.
        self._photo_query_parser: PhotoQueryParser | None = None
        if gallery is not None:
            self._photo_query_parser = PhotoQueryParser(model, PhotoQueryResolver(gallery))

    async def aclose(self) -> None:
        """Close provider resources owned by the configured image client, if any."""
        close = getattr(self._images, "aclose", None)
        if callable(close):
            await close()

    @property
    def photo_query_parser(self) -> PhotoQueryParser | None:
        """The typed photo query parser, or None when no gallery client is configured."""
        return self._photo_query_parser

    async def image_refinement_available(self) -> bool:
        """Whether an image model is configured and takes an input image (spec 010 research R6)."""
        if self._images is None or self._image_store is None:
            return False
        try:
            return (await self._images.capabilities()).input_references_max > 0
        except ImageServiceError:
            return False

    async def title(self, first_message: str) -> str:
        """A short title for a chat, from its first user message."""
        return (await self._title_agent.run(first_message)).output

    def create(
        self,
        user_id: str,
        history: list[ModelMessage],
        session_id: str,
        source_image_ids: Sequence[str] = (),
        confirmed_proposal_id: str | None = None,
    ) -> ChatAgent:
        file_access = self._file_access_factory() if self._file_access_factory is not None else None
        agent = Agent(
            self._model,
            name="seraph-documents",
            instructions=DOCUMENT_CHAT_PROMPT,
            deps_type=ChatDeps,
            tools=[
                *BASE_TOOLS,
                *(FILE_TOOLS if file_access is not None else []),
                *(MUSIC_TOOLS if self._music is not None else []),
                *(IMAGE_TOOLS if self._images is not None else []),
            ],
        )

        def image_generation_instructions() -> str:
            return IMAGE_GENERATION_PROMPT if self._images is not None else IMAGE_GENERATION_DISABLED_PROMPT

        agent.instructions(name="image_generation")(image_generation_instructions)
        if source_image_ids and self._images is not None:
            refinement = source_image_instructions(source_image_ids)
            agent.instructions(name="source_image")(lambda: refinement)
        if confirmed_proposal_id is not None and self._images is not None:
            confirmation = confirmed_proposal_instructions(confirmed_proposal_id)
            agent.instructions(name="confirmation")(lambda: confirmation)
        # Appended to history when it changes, so the time stays current without invalidating the cached prefix.
        agent.instructions(name="current_datetime", on_change="append")(current_datetime)
        knowledge = SeraphKnowledgeBase(self._retrieval_service, self._spaces_client, user_id)
        references = (
            self._references_factory(file_access)
            if self._references_factory is not None and file_access is not None
            else None
        )
        deps = ChatDeps(
            user_id=user_id,
            session_id=session_id,
            knowledge=knowledge,
            file_access=file_access,
            gallery=self._gallery,
            music=self._music,
            images=self._images,
            image_store=self._image_store,
            references=references,
            confirmed_proposal_id=confirmed_proposal_id,
            source_image_ids=tuple(source_image_ids),
            utc_offset=_server_utc_offset(),
        )
        return ChatAgent(agent=agent, deps=deps, history=history)
