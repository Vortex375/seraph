"""Reference Photo selection and metadata-free Thumbnail loading (research R7/R8)."""

from __future__ import annotations

import os
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from io import BytesIO
from typing import Any, cast

from fastavro import parse_schema, schemaless_reader, schemaless_writer

from chat.file_access import AgentFileAccessService, ResolvedFile
from chat.gallery_client import GalleryHit
from chat.photo_query import PhotoQueryDraft, PhotoQueryResolver, PhotoSearchDirectory
from fileprovider.trace_context import inject_trace_context
from spaces.client import NoSpaceAccess

THUMBNAIL_REQUEST_TOPIC = "seraph.thumbnail.request"
THUMBNAIL_SIZE = 1024
DEFAULT_TIMEOUT = 30.0
PORTRAIT_SEARCH = "portrait photo of one person, face clearly visible"
MAX_PHOTOS_PER_PERSON = 3

# Keep in sync with thumbnailer/thumbnailer/messages_schema.avsc. The agents
# container receives only agents/, so the contract is embedded like the file
# provider protocol schemas rather than read from the Go module at runtime.
THUMBNAIL_REQUEST_SCHEMA = parse_schema(
    {
        "type": "record",
        "name": "ThumbnailRequest",
        "namespace": "seraph.thumbnailer",
        "fields": [
            {"name": "providerId", "type": "string"},
            {"name": "path", "type": "string"},
            {"name": "width", "type": "int"},
            {"name": "height", "type": "int"},
        ],
    }
)
THUMBNAIL_RESPONSE_SCHEMA = parse_schema(
    {
        "type": "record",
        "name": "ThumbnailResponse",
        "namespace": "seraph.thumbnailer",
        "fields": [
            {"name": "error", "type": "string"},
            {"name": "errorClass", "type": "string", "default": ""},
            {"name": "providerId", "type": "string"},
            {"name": "path", "type": "string"},
        ],
    }
)


class ReferencePhotoError(RuntimeError):
    """A safe, explicit Reference Photo failure for the chat model to explain."""


@dataclass(frozen=True)
class ReferencePhoto:
    """One proposed Reference Photo in Space coordinates."""

    person: str
    provider_id: str
    path: str

    @property
    def key(self) -> str:
        """The opaque string a later ``exclude`` argument uses for this photo."""
        return f"{self.provider_id}:{self.path}"

    def to_dict(self) -> dict[str, str]:
        return {"person": self.person, "provider_id": self.provider_id, "path": self.path}


@dataclass(frozen=True)
class LoadedReferencePhoto:
    """A Reference Photo's original coordinates and sanitized JPEG bytes."""

    person: str
    provider_id: str
    path: str
    data: bytes
    media_type: str = "image/jpeg"


def _encode(schema: Any, payload: dict[str, Any]) -> bytes:
    buffer = BytesIO()
    schemaless_writer(buffer, schema, payload)
    return buffer.getvalue()


def _decode(schema: Any, payload: bytes) -> dict[str, Any]:
    return cast(dict[str, Any], schemaless_reader(BytesIO(payload), schema, None))


class ReferencePhotoPipeline:
    """Pick Reference Photos and load their sanitized Thumbnails for one chat turn."""

    def __init__(
        self,
        *,
        gallery: PhotoSearchDirectory | None,
        file_access: AgentFileAccessService,
        nc: Any,
        file_provider_factory: Callable[[str], Any],
        timeout: float = DEFAULT_TIMEOUT,
    ) -> None:
        self._gallery = gallery
        self._file_access = file_access
        self._nc = nc
        self._file_provider_factory = file_provider_factory
        self._timeout = timeout

    async def pick(
        self,
        user_id: str,
        people: Sequence[str],
        exclude: Sequence[str],
        limit: int,
    ) -> list[ReferencePhoto]:
        """Pick up to three usable photos per named Person, within the model's total limit."""
        draft = PhotoQueryDraft(people=list(people))
        if not draft.people:
            raise ReferencePhotoError("Name at least one Person from the photo library.")
        if limit < len(draft.people):
            raise ReferencePhotoError(
                f"The image model's reference limit is {limit}, below the {len(draft.people)} named people; "
                "at least one photo per person is required."
            )

        gallery = self._gallery
        if gallery is None:
            raise ReferencePhotoError("Photo search is not configured on this server.")
        try:
            resolved = await PhotoQueryResolver(gallery).resolve(user_id, draft)
        except Exception:
            raise ReferencePhotoError("Photo search is unavailable; no Reference Photos were proposed.") from None
        if resolved.ambiguous:
            ambiguity = resolved.ambiguous[0]
            names = ", ".join(person.name for person in ambiguity.persons)
            raise ReferencePhotoError(
                f"'{ambiguity.name}' is ambiguous; it matches {names}. Ask which Person is meant."
            )
        if resolved.unresolved.people:
            names = ", ".join(resolved.unresolved.people)
            raise ReferencePhotoError(f"No Person named {names} was found in the user's photo library.")

        per_person = min(MAX_PHOTOS_PER_PERSON, limit // len(resolved.persons))
        excluded = set(exclude)
        picked: list[ReferencePhoto] = []
        for person in resolved.persons:
            person_picks = 0
            seen: set[str] = set()
            for text in (PORTRAIT_SEARCH, ""):
                if person_picks == per_person:
                    break
                try:
                    hits = await gallery.search(
                        user_id,
                        text=text,
                        person_ids=[person.id],
                        limit=50,
                    )
                except Exception:
                    raise ReferencePhotoError(
                        "Photo search is unavailable; no Reference Photos were proposed."
                    ) from None
                for hit in hits:
                    candidate = ReferencePhoto(person=person.name, provider_id=hit.provider_id, path=hit.path)
                    if candidate.key in seen:
                        continue
                    seen.add(candidate.key)
                    if candidate.key in excluded:
                        continue
                    try:
                        thumbnail = await self._thumbnail(user_id, hit)
                    except (FileNotFoundError, PermissionError, NoSpaceAccess):
                        # Gallery hits can be stale or can outlive a Space assignment.
                        continue
                    if thumbnail is None:
                        continue
                    picked.append(candidate)
                    person_picks += 1
                    if person_picks == per_person:
                        break
            if person_picks == 0:
                raise ReferencePhotoError(f"No usable photos were found for '{person.name}'.")
        return picked

    async def load(
        self,
        user_id: str,
        photos: Sequence[ReferencePhoto | Mapping[str, str]],
    ) -> list[LoadedReferencePhoto]:
        """Load every photo's sanitized Thumbnail, or fail without returning a partial set."""
        normalized = [self._photo(value) for value in photos]
        resolved_photos: list[tuple[ReferencePhoto, ResolvedFile]] = []
        # Authorize and stat the whole set first. A stale proposal must not
        # cause thumbnail work for the photos that happen to remain accessible.
        for photo in normalized:
            try:
                resolved = await self._file_access.resolve_file(
                    user_id=user_id,
                    space=photo.provider_id,
                    path=photo.path,
                    recheck=True,
                )
            except (FileNotFoundError, PermissionError, NoSpaceAccess, ValueError):
                raise ReferencePhotoError(
                    f"Reference Photo '{photo.key}' is missing or inaccessible; propose a new set."
                ) from None
            if resolved.info.is_dir:
                raise ReferencePhotoError(
                    f"Reference Photo '{photo.key}' is missing or inaccessible; propose a new set."
                )
            resolved_photos.append((photo, resolved))

        loaded: list[LoadedReferencePhoto] = []
        for photo, resolved in resolved_photos:
            response = await self._request_thumbnail(resolved)
            if response is None:
                raise ReferencePhotoError(f"No Thumbnail is available for '{photo.key}'; propose a new set.")
            try:
                data = await self._read_thumbnail(response)
            except ReferencePhotoError:
                raise
            except (FileNotFoundError, PermissionError, OSError):
                raise ReferencePhotoError(
                    f"The Thumbnail for '{photo.key}' is missing or inaccessible; propose a new set."
                ) from None
            loaded.append(
                LoadedReferencePhoto(
                    person=photo.person,
                    provider_id=photo.provider_id,
                    path=photo.path,
                    data=data,
                )
            )
        return loaded

    @staticmethod
    def _photo(value: ReferencePhoto | Mapping[str, str]) -> ReferencePhoto:
        if isinstance(value, ReferencePhoto):
            return value
        person = value.get("person", "")
        provider_id = value.get("provider_id", "")
        path = value.get("path", "")
        if not person or not provider_id or not path:
            raise ReferencePhotoError("A Reference Photo needs a person, provider_id and path.")
        return ReferencePhoto(person=person, provider_id=provider_id, path=path)

    async def _read_thumbnail(self, response: dict[str, Any]) -> bytes:
        provider_id = str(response.get("providerId") or "")
        path = str(response.get("path") or "")
        if not provider_id or not path:
            raise ReferencePhotoError("The thumbnailer returned no readable Thumbnail location.")
        client = self._file_provider_factory(provider_id)
        handle = await client.open_file(path, os.O_RDONLY, 0)
        chunks: list[bytes] = []
        try:
            while True:
                try:
                    chunk = await handle.read(256 * 1024)
                except EOFError:
                    break
                if not chunk:
                    break
                chunks.append(chunk)
        finally:
            await handle.close()
        data = b"".join(chunks)
        if not data:
            raise ReferencePhotoError("The thumbnailer returned an empty Thumbnail.")
        return data

    async def _thumbnail(self, user_id: str, hit: GalleryHit) -> dict[str, Any] | None:
        """Resolve a hit as this user and request its 1024 px Thumbnail."""
        resolved = await self._file_access.resolve_file(
            user_id=user_id,
            space=hit.provider_id,
            path=hit.path,
        )
        return await self._request_thumbnail(resolved)

    async def _request_thumbnail(self, resolved: ResolvedFile) -> dict[str, Any] | None:
        request = {
            "providerId": resolved.provider_id,
            "path": resolved.path,
            "width": THUMBNAIL_SIZE,
            "height": THUMBNAIL_SIZE,
        }
        message = await self._nc.request(
            THUMBNAIL_REQUEST_TOPIC,
            _encode(THUMBNAIL_REQUEST_SCHEMA, request),
            timeout=self._timeout,
            headers=inject_trace_context({}),
        )
        response = _decode(THUMBNAIL_RESPONSE_SCHEMA, message.data)
        if response.get("error"):
            return None
        return response
