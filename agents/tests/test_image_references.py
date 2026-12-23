"""Reference Photo checks and safe Thumbnail loading (spec 010 US3)."""

from __future__ import annotations

import hashlib
import json
from io import BytesIO
from pathlib import Path
from typing import Any, cast

import pytest
from fastavro import parse_schema, schemaless_reader, schemaless_writer
from opentelemetry.sdk.trace import TracerProvider

from chat.file_access import AgentFileAccessService
from images.references import ReferencePhoto, ReferencePhotoError, ReferencePhotoPipeline
from spaces.client import ResolvedSpace
from tests.support import StubFile, StubSpaces, make_file_info

REPO_ROOT = Path(__file__).resolve().parents[2]
SCHEMA_DOCUMENTS = json.loads((REPO_ROOT / "thumbnailer/thumbnailer/messages_schema.avsc").read_text())
REQUEST_SCHEMA = parse_schema(SCHEMA_DOCUMENTS[0])
RESPONSE_SCHEMA = parse_schema(SCHEMA_DOCUMENTS[1])


def _encode(schema: Any, payload: dict[str, Any]) -> bytes:
    buffer = BytesIO()
    schemaless_writer(buffer, schema, payload)
    return buffer.getvalue()


def _decode(schema: Any, payload: bytes) -> dict[str, Any]:
    return cast(dict[str, Any], schemaless_reader(BytesIO(payload), schema, None))


def _thumbnail_path(provider_id: str, path: str) -> str:
    digest = hashlib.sha256(f"{provider_id}:{path}".encode()).hexdigest()[:16]
    return f"/thumbnails/{digest}.jpg"


class ThumbnailNatsDouble:
    def __init__(self) -> None:
        self.calls: list[dict[str, Any]] = []
        self.failures: set[str] = set()

    async def request(self, subject: str, payload: bytes, timeout: float, headers: dict[str, str]) -> Any:
        request = _decode(REQUEST_SCHEMA, payload)
        self.calls.append(
            {"subject": subject, "request": request, "timeout": timeout, "headers": headers}
        )
        source_path = request["path"]
        error = "cannot render" if source_path in self.failures else ""
        response = {
            "error": error,
            "errorClass": "Corrupt" if error else "",
            "providerId": "" if error else "thumbs",
            "path": "" if error else _thumbnail_path(request["providerId"], source_path),
        }
        return type("Message", (), {"data": _encode(RESPONSE_SCHEMA, response)})()


class ProviderDouble:
    def __init__(self) -> None:
        self.paths: dict[str, Any] = {}
        self.files: dict[str, StubFile] = {}
        self.stat_calls: list[str] = []
        self.open_calls: list[str] = []

    async def stat(self, path: str, *, use_cache: bool = True) -> Any:
        del use_cache
        self.stat_calls.append(path)
        try:
            return self.paths[path]
        except KeyError:
            raise FileNotFoundError(path) from None

    async def open_file(self, path: str, flag: int, perm: int) -> StubFile:
        del flag, perm
        self.open_calls.append(path)
        try:
            return self.files[path]
        except KeyError:
            raise FileNotFoundError(path) from None


class CachingProviderDouble(ProviderDouble):
    def __init__(self) -> None:
        super().__init__()
        self.cached: Any = None

    async def stat(self, path: str, *, use_cache: bool = True) -> Any:
        if use_cache and self.cached is not None:
            self.stat_calls.append(path)
            return self.cached
        info = await super().stat(path, use_cache=use_cache)
        self.cached = info
        return info


class Harness:
    def __init__(self) -> None:
        self.nc = ThumbnailNatsDouble()
        self.providers = {
            "real-a": ProviderDouble(),
            "real-b": ProviderDouble(),
            "thumbs": ProviderDouble(),
        }
        self.spaces = StubSpaces(
            spaces={
                "space-a": ResolvedSpace(provider_id="real-a", path="/mount-a"),
                "space-b": ResolvedSpace(provider_id="real-b", path="/mount-b"),
            }
        )
        self.file_access = AgentFileAccessService(
            spaces_client=self.spaces,
            file_provider_factory=self.providers.__getitem__,
            search_client=None,
        )
        self.pipeline = ReferencePhotoPipeline(
            file_access=self.file_access,
            nc=self.nc,
            file_provider_factory=self.providers.__getitem__,
        )

    def add_photo(self, path: str, space: str = "space-a") -> None:
        resolved = self.spaces.spaces[space]
        provider = self.providers[resolved.provider_id]
        provider_path = resolved.path.rstrip("/") + path
        provider.paths[provider_path] = make_file_info(Path(path).name, 100, 1, False)

    def add_thumbnail(self, provider_id: str, source_path: str, data: bytes) -> None:
        self.providers["thumbs"].files[_thumbnail_path(provider_id, source_path)] = StubFile(data)


def _image(path: str, space: str = "space-a") -> dict[str, str]:
    return {"provider_id": space, "path": path}


@pytest.mark.asyncio
async def test_check_dedupes_and_keeps_the_given_order() -> None:
    harness = Harness()
    harness.add_photo("/b.jpg")
    harness.add_photo("/a.PNG")

    photos = await harness.pipeline.check("alice", [_image("/b.jpg"), _image("/a.PNG"), _image("b.jpg")], 2)

    assert [photo.to_dict() for photo in photos] == [_image("/b.jpg"), _image("/a.PNG")]
    assert [call["request"]["path"] for call in harness.nc.calls] == ["/mount-a/b.jpg", "/mount-a/a.PNG"]
    assert harness.providers["thumbs"].open_calls == [], "checking sends and reads nothing"


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("images", "limit", "expected"),
    [
        ([], 3, "at least one"),
        ([_image("/good.jpg")], 0, "takes no input images"),
        ([_image("/good.jpg"), _image("/other.jpg")], 1, "at most 1"),
        ([_image("/good.jpg"), _image("/folder.jpg")], 3, "folder"),
        ([_image("/good.jpg"), _image("/invented.jpg")], 3, "missing or inaccessible"),
        ([_image("/good.jpg"), _image("/secret.jpg", "other-space")], 3, "missing or inaccessible"),
        ([_image("/good.jpg"), _image("/../escape.jpg")], 3, "missing or inaccessible"),
        ([_image("/good.jpg"), _image("/song.mp3")], 3, "not an image"),
        ([_image("/good.jpg"), _image("/clip.mp4")], 3, "not an image"),
        ([_image("/good.jpg"), _image("/broken.jpg")], 3, "No Thumbnail"),
    ],
)
async def test_check_refuses_the_whole_set(images: list[dict[str, str]], limit: int, expected: str) -> None:
    harness = Harness()
    for name in ("good.jpg", "other.jpg", "song.mp3", "clip.mp4", "broken.jpg"):
        harness.add_photo(f"/{name}")
    harness.providers["real-a"].paths["/mount-a/folder.jpg"] = make_file_info("folder.jpg", 0, 1, True)
    harness.nc.failures.add("/mount-a/broken.jpg")

    with pytest.raises(ReferencePhotoError, match=expected):
        await harness.pipeline.check("alice", images, limit)


@pytest.mark.asyncio
async def test_load_rechecks_user_access_and_reads_the_returned_thumbnail_provider() -> None:
    harness = Harness()
    harness.add_photo("/anna.jpg")
    harness.add_thumbnail("real-a", "/mount-a/anna.jpg", b"\xff\xd8sanitized\xff\xd9")
    photo = ReferencePhoto(provider_id="space-a", path="/anna.jpg")
    tracer = TracerProvider().get_tracer("reference-test")

    with tracer.start_as_current_span("turn"):
        loaded = await harness.pipeline.load("alice", [photo])

    assert len(loaded) == 1
    assert loaded[0].provider_id == "space-a"
    assert loaded[0].path == "/anna.jpg"
    assert loaded[0].media_type == "image/jpeg"
    assert loaded[0].data == b"\xff\xd8sanitized\xff\xd9"
    assert harness.spaces.resolve_calls == [("alice", "space-a")]
    assert harness.providers["real-a"].stat_calls == ["/mount-a/anna.jpg"]

    assert len(harness.nc.calls) == 1
    call = harness.nc.calls[0]
    assert call["subject"] == "seraph.thumbnail.request"
    assert call["request"] == {
        "providerId": "real-a",
        "path": "/mount-a/anna.jpg",
        "width": 1024,
        "height": 1024,
    }
    assert call["headers"].get("traceparent", "").startswith("00-")
    assert harness.providers["thumbs"].open_calls == [
        _thumbnail_path("real-a", "/mount-a/anna.jpg")
    ]


@pytest.mark.asyncio
async def test_load_with_one_missing_photo_returns_none_and_requests_no_thumbnails() -> None:
    harness = Harness()
    harness.add_photo("/good.jpg")
    harness.add_thumbnail("real-a", "/mount-a/good.jpg", b"good")
    photos = [
        ReferencePhoto(provider_id="space-a", path="/good.jpg"),
        ReferencePhoto(provider_id="space-a", path="/missing.jpg"),
    ]

    with pytest.raises(ReferencePhotoError, match="missing or inaccessible"):
        await harness.pipeline.load("alice", photos)

    assert harness.nc.calls == []
    assert harness.providers["thumbs"].open_calls == []


@pytest.mark.asyncio
async def test_load_accepts_the_stored_photo_mapping_including_an_old_person_key() -> None:
    harness = Harness()
    harness.add_photo("/anna.jpg")
    harness.add_thumbnail("real-a", "/mount-a/anna.jpg", b"jpeg")

    loaded = await harness.pipeline.load(
        "alice",
        [{"person": "Anna", "provider_id": "space-a", "path": "/anna.jpg"}],
    )

    assert [photo.data for photo in loaded] == [b"jpeg"]


@pytest.mark.asyncio
async def test_load_with_one_inaccessible_photo_returns_none_and_requests_no_thumbnails() -> None:
    harness = Harness()
    harness.add_photo("/good.jpg")
    photos = [
        ReferencePhoto(provider_id="space-a", path="/good.jpg"),
        ReferencePhoto(provider_id="other-space", path="/secret.jpg"),
    ]

    with pytest.raises(ReferencePhotoError, match="missing or inaccessible"):
        await harness.pipeline.load("alice", photos)

    assert harness.nc.calls == []
    assert harness.providers["thumbs"].open_calls == []


@pytest.mark.asyncio
async def test_load_with_one_unrenderable_photo_returns_no_partial_set() -> None:
    harness = Harness()
    photos = [
        ReferencePhoto(provider_id="space-a", path="/good.jpg"),
        ReferencePhoto(provider_id="space-a", path="/broken.jpg"),
    ]
    for photo in photos:
        harness.add_photo(photo.path)
    harness.add_thumbnail("real-a", "/mount-a/good.jpg", b"good")
    harness.nc.failures.add("/mount-a/broken.jpg")

    with pytest.raises(ReferencePhotoError, match="No Thumbnail.*broken.jpg"):
        await harness.pipeline.load("alice", photos)


@pytest.mark.asyncio
async def test_load_resolves_space_access_again_after_the_check() -> None:
    harness = Harness()
    harness.add_photo("/anna.jpg")
    harness.add_thumbnail("real-a", "/mount-a/anna.jpg", b"jpeg")
    checked = await harness.pipeline.check("alice", [_image("/anna.jpg")], 1)
    assert harness.spaces.resolve_calls == [("alice", "space-a")]

    await harness.pipeline.load("alice", checked)

    assert harness.spaces.resolve_calls == [("alice", "space-a"), ("alice", "space-a")]


@pytest.mark.asyncio
async def test_load_recheck_does_not_accept_a_stale_cached_stat() -> None:
    harness = Harness()
    provider = CachingProviderDouble()
    harness.providers["real-a"] = provider
    harness.add_photo("/deleted.jpg")
    photo = ReferencePhoto(provider_id="space-a", path="/deleted.jpg")
    await harness.file_access.resolve_file(user_id="alice", space="space-a", path=photo.path)
    provider.paths.clear()  # the source is deleted after the first stat cached it

    with pytest.raises(ReferencePhotoError, match="Reference Photo.*missing or inaccessible"):
        await harness.pipeline.load("alice", [photo])

    assert harness.nc.calls == []
