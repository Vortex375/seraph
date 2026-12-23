"""Reference Photo checks and metadata-free Thumbnail loading (spec 010 research R9)."""

from __future__ import annotations

import mimetypes
import os
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from io import BytesIO
from typing import Any, cast

from fastavro import parse_schema, schemaless_reader, schemaless_writer

from chat.file_access import AgentFileAccessService, ResolvedFile
from fileprovider.trace_context import inject_trace_context
from spaces.access import _normalize_path
from spaces.client import NoSpaceAccess

THUMBNAIL_REQUEST_TOPIC = "seraph.thumbnail.request"
THUMBNAIL_SIZE = 1024
DEFAULT_TIMEOUT = 30.0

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

    provider_id: str
    path: str

    @property
    def key(self) -> str:
        """How error messages name this photo."""
        return f"{self.provider_id}:{self.path}"

    def to_dict(self) -> dict[str, str]:
        return {"provider_id": self.provider_id, "path": self.path}


@dataclass(frozen=True)
class LoadedReferencePhoto:
    """A Reference Photo's original coordinates and sanitized JPEG bytes."""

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
    """Check chosen Reference Photos and load their sanitized Thumbnails for one chat turn."""

    def __init__(
        self,
        *,
        file_access: AgentFileAccessService,
        nc: Any,
        file_provider_factory: Callable[[str], Any],
        timeout: float = DEFAULT_TIMEOUT,
    ) -> None:
        self._file_access = file_access
        self._nc = nc
        self._file_provider_factory = file_provider_factory
        self._timeout = timeout

    async def check(self, user_id: str, images: Sequence[Mapping[str, str]], limit: int) -> list[ReferencePhoto]:
        """The given images, deduplicated in order, if every one can be used as a reference; else nothing."""
        unique: dict[ReferencePhoto, None] = {}
        for image in images:
            photo = self._photo(image)
            try:
                path = _normalize_path(photo.path)
            except ValueError:
                raise ReferencePhotoError(f"'{photo.key}' is missing or inaccessible.") from None
            unique[ReferencePhoto(photo.provider_id, path)] = None
        photos = list(unique)
        if not photos:
            raise ReferencePhotoError("Choose at least one image.")
        if limit == 0:
            raise ReferencePhotoError("The image model takes no input images; generate from the description only.")
        if len(photos) > limit:
            raise ReferencePhotoError(
                f"The image model accepts at most {limit} input images, but {len(photos)} were chosen; "
                "ask which to keep."
            )
        for photo in photos:
            # By file type: the thumbnailer also answers for audio files (their album art).
            if not (mimetypes.guess_type(photo.path)[0] or "").startswith("image/"):
                raise ReferencePhotoError(f"'{photo.key}' is not an image.")
            try:
                resolved = await self._file_access.resolve_file(
                    user_id=user_id, space=photo.provider_id, path=photo.path
                )
            except (FileNotFoundError, PermissionError, NoSpaceAccess, ValueError):
                raise ReferencePhotoError(f"'{photo.key}' is missing or inaccessible.") from None
            if resolved.info.is_dir:
                raise ReferencePhotoError(f"'{photo.key}' is a folder, not an image.")
            if await self._request_thumbnail(resolved) is None:
                raise ReferencePhotoError(f"No Thumbnail is available for '{photo.key}'.")
        return photos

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
        # Rows written before spec 010 also carry a "person" key; it is ignored.
        provider_id = value.get("provider_id", "")
        path = value.get("path", "")
        if not provider_id or not path:
            raise ReferencePhotoError("A Reference Photo needs a provider_id and path.")
        return ReferencePhoto(provider_id=provider_id, path=path)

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
