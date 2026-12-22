"""Reference Photo selection and safe Thumbnail loading (US3, T025)."""

from __future__ import annotations

import hashlib
import json
from collections.abc import Mapping, Sequence
from io import BytesIO
from pathlib import Path
from typing import Any, cast

import pytest
from fastavro import parse_schema, schemaless_reader, schemaless_writer
from opentelemetry.sdk.trace import TracerProvider

from chat.file_access import AgentFileAccessService
from chat.gallery_client import GalleryAiUnavailable, GalleryHit, GalleryPerson, GalleryPlace
from images.references import ReferencePhoto, ReferencePhotoError, ReferencePhotoPipeline
from spaces.client import ResolvedSpace
from tests.support import StubFile, StubSpaces, make_file_info

REPO_ROOT = Path(__file__).resolve().parents[2]
SCHEMA_DOCUMENTS = json.loads((REPO_ROOT / "thumbnailer/thumbnailer/messages_schema.avsc").read_text())
REQUEST_SCHEMA = parse_schema(SCHEMA_DOCUMENTS[0])
RESPONSE_SCHEMA = parse_schema(SCHEMA_DOCUMENTS[1])
PORTRAIT_SEARCH = "portrait photo of one person, face clearly visible"


def _encode(schema: Any, payload: dict[str, Any]) -> bytes:
    buffer = BytesIO()
    schemaless_writer(buffer, schema, payload)
    return buffer.getvalue()


def _decode(schema: Any, payload: bytes) -> dict[str, Any]:
    return cast(dict[str, Any], schemaless_reader(BytesIO(payload), schema, None))


def _hit(path: str, space: str = "space-a") -> GalleryHit:
    return GalleryHit(provider_id=space, path=path)


def _thumbnail_path(provider_id: str, path: str) -> str:
    digest = hashlib.sha256(f"{provider_id}:{path}".encode()).hexdigest()[:16]
    return f"/thumbnails/{digest}.jpg"


class GalleryDouble:
    def __init__(self, people: list[GalleryPerson], error: Exception | None = None) -> None:
        self.people_result = people
        self.error = error
        self.responses: dict[tuple[str, str], list[GalleryHit]] = {}
        self.search_calls: list[dict[str, Any]] = []

    async def people(self, user_id: str) -> list[GalleryPerson]:
        del user_id
        if self.error is not None:
            raise self.error
        return self.people_result

    async def places(self, user_id: str) -> list[GalleryPlace]:
        del user_id
        if self.error is not None:
            raise self.error
        return []

    async def tags(self, user_id: str) -> list[str]:
        del user_id
        if self.error is not None:
            raise self.error
        return []

    async def search(
        self,
        user_id: str,
        *,
        text: str = "",
        tag: str = "",
        person_ids: Sequence[str] | None = None,
        place: Mapping[str, Any] | None = None,
        captured_from: str | None = None,
        captured_to: str | None = None,
        utc_offset: int = 0,
        limit: int = 50,
    ) -> list[GalleryHit]:
        del user_id, tag, place, captured_from, captured_to, utc_offset
        if self.error is not None:
            raise self.error
        person_id = (person_ids or [""])[0]
        self.search_calls.append({"person_id": person_id, "text": text, "limit": limit})
        return self.responses.get((person_id, text), [])[:limit]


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
    def __init__(self, gallery: GalleryDouble) -> None:
        self.gallery = gallery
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
            gallery=gallery,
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


@pytest.mark.asyncio
async def test_pick_takes_at_most_three_photos_per_person() -> None:
    gallery = GalleryDouble([GalleryPerson(id="anna-id", name="Anna")])
    gallery.responses[("anna-id", PORTRAIT_SEARCH)] = [_hit(f"/{number}.jpg") for number in range(5)]
    harness = Harness(gallery)
    for number in range(5):
        harness.add_photo(f"/{number}.jpg")

    photos = await harness.pipeline.pick("alice", ["Anna"], [], 3)

    assert [(photo.person, photo.provider_id, photo.path) for photo in photos] == [
        ("Anna", "space-a", f"/{number}.jpg") for number in range(3)
    ]
    assert [call["text"] for call in gallery.search_calls] == [PORTRAIT_SEARCH]
    assert len(harness.nc.calls) == 3


@pytest.mark.asyncio
async def test_pick_fills_a_short_portrait_search_without_text() -> None:
    gallery = GalleryDouble([GalleryPerson(id="anna-id", name="Anna")])
    gallery.responses[("anna-id", PORTRAIT_SEARCH)] = [_hit("/first.jpg"), _hit("/second.jpg")]
    gallery.responses[("anna-id", "")] = [_hit("/first.jpg"), _hit("/second.jpg"), _hit("/third.jpg")]
    harness = Harness(gallery)
    for name in ("first", "second", "third"):
        harness.add_photo(f"/{name}.jpg")

    photos = await harness.pipeline.pick("alice", ["Anna"], [], 3)

    assert [photo.path for photo in photos] == ["/first.jpg", "/second.jpg", "/third.jpg"]
    assert [call["text"] for call in gallery.search_calls] == [PORTRAIT_SEARCH, ""]
    # The duplicate hits in the fill search are not requested or returned twice.
    assert len(harness.nc.calls) == 3


@pytest.mark.asyncio
async def test_pick_respects_excluded_photo_keys() -> None:
    gallery = GalleryDouble([GalleryPerson(id="anna-id", name="Anna")])
    gallery.responses[("anna-id", PORTRAIT_SEARCH)] = [_hit(f"/{number}.jpg") for number in range(4)]
    harness = Harness(gallery)
    for number in range(4):
        harness.add_photo(f"/{number}.jpg")

    photos = await harness.pipeline.pick("alice", ["Anna"], ["space-a:/1.jpg"], 3)

    assert [photo.path for photo in photos] == ["/0.jpg", "/2.jpg", "/3.jpg"]
    assert all(call["request"]["path"] != "/mount-a/1.jpg" for call in harness.nc.calls)


@pytest.mark.asyncio
async def test_pick_skips_photos_without_a_thumbnail_and_fills_their_places() -> None:
    gallery = GalleryDouble([GalleryPerson(id="anna-id", name="Anna")])
    gallery.responses[("anna-id", PORTRAIT_SEARCH)] = [_hit("/broken.jpg"), _hit("/good.jpg")]
    gallery.responses[("anna-id", "")] = [_hit("/broken.jpg"), _hit("/good.jpg"), _hit("/fill.jpg")]
    harness = Harness(gallery)
    for name in ("broken", "good", "fill"):
        harness.add_photo(f"/{name}.jpg")
    harness.nc.failures.add("/mount-a/broken.jpg")

    photos = await harness.pipeline.pick("alice", ["Anna"], [], 3)

    assert [photo.path for photo in photos] == ["/good.jpg", "/fill.jpg"]
    assert [call["text"] for call in gallery.search_calls] == [PORTRAIT_SEARCH, ""]


@pytest.mark.asyncio
async def test_pick_covers_two_people_and_shares_a_small_model_limit() -> None:
    gallery = GalleryDouble(
        [GalleryPerson(id="anna-id", name="Anna"), GalleryPerson(id="ben-id", name="Ben")]
    )
    for person_id in ("anna-id", "ben-id"):
        gallery.responses[(person_id, PORTRAIT_SEARCH)] = [_hit(f"/{person_id}-{number}.jpg") for number in range(3)]
    harness = Harness(gallery)
    for person_id in ("anna-id", "ben-id"):
        for number in range(3):
            harness.add_photo(f"/{person_id}-{number}.jpg")

    photos = await harness.pipeline.pick("alice", ["Anna", "Ben"], [], 4)

    assert [(photo.person, photo.path) for photo in photos] == [
        ("Anna", "/anna-id-0.jpg"),
        ("Anna", "/anna-id-1.jpg"),
        ("Ben", "/ben-id-0.jpg"),
        ("Ben", "/ben-id-1.jpg"),
    ]


@pytest.mark.asyncio
async def test_pick_skips_a_gallery_hit_that_is_no_longer_accessible() -> None:
    gallery = GalleryDouble([GalleryPerson(id="anna-id", name="Anna")])
    gallery.responses[("anna-id", PORTRAIT_SEARCH)] = [
        _hit("/secret.jpg", space="other-space"),
        _hit("/good.jpg"),
    ]
    harness = Harness(gallery)
    harness.add_photo("/good.jpg")

    photos = await harness.pipeline.pick("alice", ["Anna"], [], 1)

    assert [photo.path for photo in photos] == ["/good.jpg"]


@pytest.mark.asyncio
async def test_pick_rejects_an_ambiguous_name_with_the_matched_people() -> None:
    gallery = GalleryDouble(
        [
            GalleryPerson(id="anna-smith", name="Anna Smith"),
            GalleryPerson(id="anna-jones", name="Anna Jones"),
        ]
    )
    harness = Harness(gallery)

    with pytest.raises(ReferencePhotoError, match="ambiguous") as error:
        await harness.pipeline.pick("alice", ["Anna"], [], 3)

    assert "Anna Smith" in str(error.value)
    assert "Anna Jones" in str(error.value)
    assert gallery.search_calls == []


@pytest.mark.asyncio
async def test_pick_rejects_an_unknown_name() -> None:
    harness = Harness(GalleryDouble([GalleryPerson(id="anna-id", name="Anna")]))

    with pytest.raises(ReferencePhotoError, match="Zoe"):
        await harness.pipeline.pick("alice", ["Zoe"], [], 3)


@pytest.mark.asyncio
async def test_pick_rejects_a_person_with_no_usable_photos() -> None:
    gallery = GalleryDouble([GalleryPerson(id="zoe-id", name="Zoe")])
    harness = Harness(gallery)

    with pytest.raises(ReferencePhotoError, match="No usable photos.*Zoe"):
        await harness.pipeline.pick("alice", ["Zoe"], [], 3)

    assert [call["text"] for call in gallery.search_calls] == [PORTRAIT_SEARCH, ""]


@pytest.mark.asyncio
async def test_pick_rejects_a_model_limit_below_the_number_of_people() -> None:
    gallery = GalleryDouble(
        [GalleryPerson(id="anna-id", name="Anna"), GalleryPerson(id="ben-id", name="Ben")]
    )
    harness = Harness(gallery)

    with pytest.raises(ReferencePhotoError, match="limit is 1") as error:
        await harness.pipeline.pick("alice", ["Anna", "Ben"], [], 1)

    assert "2 named people" in str(error.value)
    assert gallery.search_calls == []


@pytest.mark.asyncio
async def test_load_rechecks_user_access_and_reads_the_returned_thumbnail_provider() -> None:
    harness = Harness(GalleryDouble([]))
    harness.add_photo("/anna.jpg")
    harness.add_thumbnail("real-a", "/mount-a/anna.jpg", b"\xff\xd8sanitized\xff\xd9")
    photo = ReferencePhoto(person="Anna", provider_id="space-a", path="/anna.jpg")
    tracer = TracerProvider().get_tracer("reference-test")

    with tracer.start_as_current_span("turn"):
        loaded = await harness.pipeline.load("alice", [photo])

    assert len(loaded) == 1
    assert loaded[0].person == "Anna"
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
    harness = Harness(GalleryDouble([]))
    harness.add_photo("/good.jpg")
    harness.add_thumbnail("real-a", "/mount-a/good.jpg", b"good")
    photos = [
        ReferencePhoto(person="Anna", provider_id="space-a", path="/good.jpg"),
        ReferencePhoto(person="Anna", provider_id="space-a", path="/missing.jpg"),
    ]

    with pytest.raises(ReferencePhotoError, match="missing or inaccessible"):
        await harness.pipeline.load("alice", photos)

    assert harness.nc.calls == []
    assert harness.providers["thumbs"].open_calls == []


@pytest.mark.asyncio
async def test_load_accepts_the_stored_photo_mapping() -> None:
    harness = Harness(GalleryDouble([]))
    harness.add_photo("/anna.jpg")
    harness.add_thumbnail("real-a", "/mount-a/anna.jpg", b"jpeg")

    loaded = await harness.pipeline.load(
        "alice",
        [{"person": "Anna", "provider_id": "space-a", "path": "/anna.jpg"}],
    )

    assert [photo.data for photo in loaded] == [b"jpeg"]


@pytest.mark.asyncio
async def test_load_with_one_inaccessible_photo_returns_none_and_requests_no_thumbnails() -> None:
    harness = Harness(GalleryDouble([]))
    harness.add_photo("/good.jpg")
    photos = [
        ReferencePhoto(person="Anna", provider_id="space-a", path="/good.jpg"),
        ReferencePhoto(person="Anna", provider_id="other-space", path="/secret.jpg"),
    ]

    with pytest.raises(ReferencePhotoError, match="missing or inaccessible"):
        await harness.pipeline.load("alice", photos)

    assert harness.nc.calls == []
    assert harness.providers["thumbs"].open_calls == []


@pytest.mark.asyncio
async def test_load_with_one_unrenderable_photo_returns_no_partial_set() -> None:
    harness = Harness(GalleryDouble([]))
    photos = [
        ReferencePhoto(person="Anna", provider_id="space-a", path="/good.jpg"),
        ReferencePhoto(person="Anna", provider_id="space-a", path="/broken.jpg"),
    ]
    for photo in photos:
        harness.add_photo(photo.path)
    harness.add_thumbnail("real-a", "/mount-a/good.jpg", b"good")
    harness.nc.failures.add("/mount-a/broken.jpg")

    with pytest.raises(ReferencePhotoError, match="No Thumbnail.*broken.jpg"):
        await harness.pipeline.load("alice", photos)


@pytest.mark.asyncio
async def test_load_resolves_space_access_again_after_pick() -> None:
    gallery = GalleryDouble([GalleryPerson(id="anna-id", name="Anna")])
    gallery.responses[("anna-id", PORTRAIT_SEARCH)] = [_hit("/anna.jpg")]
    harness = Harness(gallery)
    harness.add_photo("/anna.jpg")
    harness.add_thumbnail("real-a", "/mount-a/anna.jpg", b"jpeg")
    picked = await harness.pipeline.pick("alice", ["Anna"], [], 1)
    assert harness.spaces.resolve_calls == [("alice", "space-a")]

    await harness.pipeline.load("alice", picked)

    assert harness.spaces.resolve_calls == [("alice", "space-a"), ("alice", "space-a")]


@pytest.mark.asyncio
async def test_pick_reports_that_photo_search_is_unavailable() -> None:
    gallery = GalleryDouble([], error=GalleryAiUnavailable("ai-unavailable"))
    harness = Harness(gallery)

    with pytest.raises(ReferencePhotoError, match="Photo search is unavailable"):
        await harness.pipeline.pick("alice", ["Anna"], [], 3)


@pytest.mark.asyncio
async def test_load_recheck_does_not_accept_a_stale_cached_stat() -> None:
    harness = Harness(GalleryDouble([]))
    provider = CachingProviderDouble()
    harness.providers["real-a"] = provider
    harness.add_photo("/deleted.jpg")
    photo = ReferencePhoto(person="Anna", provider_id="space-a", path="/deleted.jpg")
    await harness.file_access.resolve_file(user_id="alice", space="space-a", path=photo.path)
    provider.paths.clear()  # the source is deleted after the first stat cached it

    with pytest.raises(ReferencePhotoError, match="Reference Photo.*missing or inaccessible"):
        await harness.pipeline.load("alice", [photo])

    assert harness.nc.calls == []
