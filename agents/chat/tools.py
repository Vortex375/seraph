from __future__ import annotations

import functools
import logging
from collections.abc import Awaitable, Callable
from dataclasses import dataclass, field
from typing import Any

from pydantic import ValidationError
from pydantic_ai import ModelRetry, RunContext, ToolFailed

from chat.file_access import AgentFileAccessService
from chat.gallery_client import GalleryAiUnavailable
from chat.links import AgentLink, LinkCollector
from chat.photo_query import PhotoQueryDraft, PhotoQueryResolver, PhotoSearchDirectory
from documents.models import GeneratedImage, ReferenceProposal
from images.client import ImageService
from images.references import ReferencePhotoPipeline
from images.store import ImageStore
from knowledge.seraph_knowledge import SeraphKnowledgeBase, SeraphKnowledgeDocument
from music.client import MusicClient

logger = logging.getLogger(__name__)


# The most photos one tool result shows and cites; the contract caps it at 50.
MAX_PHOTO_CITATIONS = 50
# Ask for up to gallery-ai's MaxSearchLimit so "count" can say how many matched beyond the 50 shown (FR-021).
MAX_PHOTO_SEARCH_COUNT = 1000


@dataclass
class ChatDeps:
    """Per-turn dependencies shared by the chat tools; tools add the Agent Links they surface to ``links``."""

    user_id: str
    session_id: str
    knowledge: SeraphKnowledgeBase
    file_access: AgentFileAccessService | None = None
    gallery: PhotoSearchDirectory | None = None
    music: MusicClient | None = None
    utc_offset: int = 0
    images: ImageService | None = None
    image_store: ImageStore | None = None
    # The turn's Reference Photo pipeline (check and safe Thumbnail load); None when file access
    # is not configured, which makes the image tools fail with an explicit reason.
    references: ReferencePhotoPipeline | None = None
    # The proposal whose button press started this turn; the only one whose photos may be sent.
    confirmed_proposal_id: str | None = None
    # This chat's Source Images in picture order.
    source_image_ids: tuple[str, ...] = ()
    photo_search_used: bool = False
    generation_attempted: bool = False
    # Set before the first await of `propose_reference_photos`, so parallel calls in one turn
    # cannot both pass the guard (the same pattern as `generation_attempted`).
    proposal_attempted: bool = False
    generated_image: GeneratedImage | None = None
    proposal: ReferenceProposal | None = None
    links: LinkCollector = field(default_factory=LinkCollector)

    def files(self) -> AgentFileAccessService:
        if self.file_access is None:
            raise RuntimeError("file tools are not configured")
        return self.file_access

    def photo_search(self) -> PhotoSearchDirectory:
        if self.gallery is None:
            raise RuntimeError("photo search is not configured")
        return self.gallery

    def music_library(self) -> MusicClient:
        if self.music is None:
            raise RuntimeError("music tools are not configured")
        return self.music


def _hit_value(hit: Any, name: str) -> Any:
    return hit.get(name) if isinstance(hit, dict) else getattr(hit, name, None)


def _link_from_hit(hit: Any) -> AgentLink | None:
    """The file link a tool hit points to, or ``None`` when the hit carries no usable location."""
    provider_id = _hit_value(hit, "provider_id")
    path = _hit_value(hit, "path")
    label = _hit_value(hit, "label")
    if not isinstance(provider_id, str) or not provider_id:
        return None
    if not isinstance(path, str) or not path:
        return None
    return AgentLink(
        kind="file",
        provider_id=provider_id,
        path=path,
        label=label if isinstance(label, str) and label else path,
    )


def _add_links_from_hits(collector: LinkCollector, hits: list[Any]) -> list[str | None]:
    """Add the file links of the tool's own hits and return each hit's ref (None if it has no link)."""
    links = [_link_from_hit(hit) for hit in hits]
    return [collector.add(link) if link is not None else None for link in links]


def _space_link(collector: LinkCollector, space: str, path: str, is_dir: bool, label: str) -> str:
    """Add one Space-coordinate link (a folder for ``is_dir``, else a file) and return its ref."""
    return collector.add(
        AgentLink(
            kind="folder" if is_dir else "file",
            provider_id=space,
            path=path,
            label=label,
        )
    )


async def list_spaces(ctx: RunContext[ChatDeps]) -> Any:
    """List the Spaces (top-level file providers) the user has, as the file browser shows them.

    Use when the user asks which Spaces exist, or to start walking from the top when the location is unknown.
    Do not use for questions about document content; use search_knowledge_base.
    """
    spaces = await ctx.deps.files().list_spaces(user_id=ctx.deps.user_id)
    return [
        {
            "space": space,
            "ref": _space_link(ctx.deps.links, space, "/", True, space),
        }
        for space in spaces
    ]


async def list_folder(ctx: RunContext[ChatDeps], space: str, path: str = "/", page: int = 1) -> Any:
    """List one page of a folder in a Space: folders first, then by name, at most 200 entries.

    Use to walk from a Space's top level towards a file, or to answer what a folder contains.
    Do not use to find a file when its location is unknown; use search_files.

    Args:
        space: The Space's name, as list_spaces shows it.
        path: Space-relative folder path; "/" is the Space's top.
        page: 1-based page number when the listing has more entries.
    """
    listing = await ctx.deps.files().list_folder(
        user_id=ctx.deps.user_id, space=space, path=path, page=page
    )
    entries = [
        {
            "name": entry["name"],
            "is_dir": entry["is_dir"],
            "size": entry["size"],
            "modified": entry["modified"],
            "ref": _space_link(ctx.deps.links, space, entry["path"], entry["is_dir"], entry["path"]),
        }
        for entry in listing["entries"]
    ]
    return {
        "space": space,
        "entries": entries,
        "page": listing["page"],
        "total": listing["total"],
        "has_more": listing["has_more"],
    }


async def search_files(ctx: RunContext[ChatDeps], query: str) -> Any:
    """Search files and folders with the same search the file browser uses; returns locations, not content.

    Use to find a file or folder by name or words from its name.
    Do not use for questions about what documents say; use search_knowledge_base.

    Args:
        query: Words from the file or folder name.
    """
    hits = await ctx.deps.files().search_files(user_id=ctx.deps.user_id, query=query)
    return [
        {
            "space": hit["space"],
            "path": hit["path"],
            "is_dir": hit["is_dir"],
            "ref": _space_link(ctx.deps.links, hit["space"], hit["path"], hit["is_dir"], hit["path"]),
        }
        for hit in hits
    ]


async def file_info(ctx: RunContext[ChatDeps], space: str, path: str) -> Any:
    """Get a file's or folder's details in a Space: size, modification time, and whether it is a folder.

    Use for questions about size, age, or existence of a known path.
    Do not use to read content; use read_file.

    Args:
        space: The Space's name, as list_spaces shows it.
        path: Space-relative file or folder path.
    """
    info = await ctx.deps.files().file_info(user_id=ctx.deps.user_id, space=space, path=path)
    # The service normalized the model-supplied path; the link and the answer carry that, so a
    # relative "taxes/report.txt" dedups against the "/taxes/report.txt" link of the same file.
    normalized = info["path"]
    ref = _space_link(ctx.deps.links, space, normalized, info["is_dir"], normalized)
    return {
        "space": space,
        "path": normalized,
        "is_dir": info["is_dir"],
        "size": info["size"],
        "modified": info["modified"],
        "ref": ref,
    }


async def read_file(
    ctx: RunContext[ChatDeps],
    space: str,
    path: str,
    start_line: int = 1,
    max_lines: int = 80,
) -> Any:
    """Read lines of text from a file in a Space at a known path.

    Use when you need a file's exact wording, or a file that search_knowledge_base does not cover.
    Do not use for folders (use list_folder) or binary files (use file_info), and not to search documents; use search_knowledge_base.

    Args:
        space: The Space's name, as list_spaces shows it.
        path: Space-relative file path.
        start_line: First line to include (1-based).
        max_lines: Maximum number of lines to read.
    """
    excerpt = await ctx.deps.files().read_file(
        user_id=ctx.deps.user_id,
        space=space,
        path=path,
        start_line=start_line,
        max_lines=max_lines,
    )
    # The service normalized the model-supplied path; see file_info.
    normalized = excerpt["path"]
    ref = _space_link(ctx.deps.links, space, normalized, False, normalized)
    return {
        "text": excerpt["text"],
        "start_line": excerpt["start_line"],
        "end_line": excerpt["end_line"],
        "truncated": excerpt["truncated"],
        "ref": ref,
    }


async def search_knowledge_base(
    ctx: RunContext[ChatDeps], query: str, limit: int = 5, min_score: float = 0.0
) -> list[dict[str, Any]]:
    """Semantic search over the content of the user's indexed documents; returns matching passages.

    Use when the answer depends on what the user's documents say.
    Do not use for greetings, small talk, general knowledge, or finding files by name; use search_files.

    Args:
        query: Search query in natural language.
        limit: Maximum number of chunks to retrieve.
        min_score: Minimum relevance score (0..1). Lower values return more results.
    """
    documents = await ctx.deps.knowledge.search(query=query, limit=limit, min_score=min_score)
    hits = [_document_to_hit(doc) for doc in documents]
    for hit, ref in zip(hits, _add_links_from_hits(ctx.deps.links, hits)):
        hit["ref"] = ref
    return hits


def _document_to_hit(document: SeraphKnowledgeDocument) -> dict[str, Any]:
    return {
        "provider_id": document.provenance.provider_id,
        "path": document.provenance.path,
        "label": document.provenance.path,
        "chunk_index": document.chunk_index,
        "total_chunks": document.total_chunks,
        "content": document.content,
        "score": document.score,
    }


async def search_photos(
    ctx: RunContext[ChatDeps],
    text: str | None = None,
    people: list[str] | None = None,
    place: str | None = None,
    captured_from: str | None = None,
    captured_to: str | None = None,
    tag: str | None = None,
) -> dict[str, Any]:
    """Find the user's photos by what they show, who is in them, where and when they were taken.

    Use when the user asks for photos or pictures, or refines an earlier photo search.
    Do not use for questions about document content (use search_knowledge_base) or file names (use search_files).

    Args:
        text: Visual description in English; no person names, place names or dates.
        people: Person names; every named person must appear; a name matching several Persons searches all of them and lists them in "ambiguous".
        place: Place name, like "Lisbon" or "Paris, France".
        captured_from: First capture day, YYYY-MM-DD, inclusive.
        captured_to: Last capture day, YYYY-MM-DD, inclusive.
        tag: One content tag.
    """
    # Set this before validation or the first await: every search attempt, including an empty or failed one,
    # blocks image generation for the rest of this turn. ChatDeps is fresh for the next turn.
    ctx.deps.photo_search_used = True
    if not any([text, people, place, captured_from, captured_to, tag]):
        raise ModelRetry("give at least one of text, people, place, captured_from, captured_to or tag")
    try:
        draft = PhotoQueryDraft(
            text=text,
            people=people or [],
            place=place,
            captured_from=captured_from,
            captured_to=captured_to,
            tag=tag,
        )
    except ValidationError as exc:
        raise ModelRetry(f"invalid arguments: {exc.errors()}") from exc
    try:
        gallery = ctx.deps.photo_search()
        tags = await gallery.tags(user_id=ctx.deps.user_id)
        resolved = await PhotoQueryResolver(gallery).resolve(ctx.deps.user_id, draft, tags=tags)
        hits = await gallery.search(
            ctx.deps.user_id,
            text=resolved.text or "",
            tag=resolved.tag or "",
            person_ids=[person.id for person in resolved.persons],
            place=resolved.place.model_dump(by_alias=True, exclude={"label"}, exclude_none=True)
            if resolved.place
            else None,
            captured_from=resolved.captured_from.isoformat() if resolved.captured_from else None,
            captured_to=resolved.captured_to.isoformat() if resolved.captured_to else None,
            utc_offset=ctx.deps.utc_offset,
            limit=MAX_PHOTO_SEARCH_COUNT,
        )
    except GalleryAiUnavailable:
        raise ToolFailed("photo search is not available") from None
    shown = hits[:MAX_PHOTO_CITATIONS]
    refs = _add_links_from_hits(ctx.deps.links, shown)
    return {
        "count": len(hits),
        "shown": len(shown),
        "photos": [
            {"provider_id": hit.provider_id, "path": hit.path, "ref": ref} for hit, ref in zip(shown, refs)
        ],
        "unresolved": resolved.unresolved.model_dump(),
        "ambiguous": [
            {"name": entry.name, "matched": [person.name for person in entry.persons]}
            for entry in resolved.ambiguous
        ],
    }


def _errors_to_model(tool: Callable[..., Awaitable[Any]]) -> Callable[..., Awaitable[Any]]:
    """Report a tool's exception to the model as a failed tool call, so it can explain it instead of the turn aborting."""

    @functools.wraps(tool)
    async def wrapper(*args: Any, **kwargs: Any) -> Any:
        try:
            return await tool(*args, **kwargs)
        except (ToolFailed, ModelRetry):
            raise
        except Exception as exc:
            logger.warning("tool %s failed: %s", tool.__name__, exc)
            raise ToolFailed(str(exc)) from exc

    return wrapper


BASE_TOOLS: list[Callable[..., Any]] = [_errors_to_model(search_knowledge_base), _errors_to_model(search_photos)]
FILE_TOOLS: list[Callable[..., Any]] = [
    _errors_to_model(tool)
    for tool in (list_spaces, list_folder, search_files, file_info, read_file)
]
