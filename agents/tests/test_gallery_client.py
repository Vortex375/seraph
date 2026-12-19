"""Wire-level tests for the agents' gallery NATS client (T016)."""

import json
from typing import Any

import pytest
from opentelemetry.sdk.trace import TracerProvider

from chat.gallery_client import (
    GALLERY_ANALYSIS_STATUS_TOPIC,
    GALLERY_PEOPLE_TOPIC,
    GALLERY_PLACES_TOPIC,
    GALLERY_SEARCH_TOPIC,
    GalleryAiUnavailable,
    GalleryClient,
)


class StubMsg:
    def __init__(self, data: dict[str, Any]) -> None:
        self.data = json.dumps(data).encode("utf-8")


class StubNats:
    """Records every request and replies with the configured response."""

    def __init__(self, response: dict[str, Any]) -> None:
        self.response = response
        self.calls: list[tuple[str, dict[str, Any], float, dict[str, str]]] = []

    async def request(self, subject: str, payload: bytes, timeout: float, headers: dict[str, str]) -> StubMsg:
        self.calls.append((subject, json.loads(payload.decode("utf-8")), timeout, headers))
        return StubMsg(self.response)


@pytest.mark.asyncio
async def test_people_requests_user_topic_and_parses_entries() -> None:
    nc = StubNats(
        {"error": "", "people": [{"id": "p1", "name": "Anna", "photoCount": 12}, {"id": "p2", "name": "Ben"}]}
    )
    people = await GalleryClient(nc=nc).people("u1")

    assert [(subject, payload) for subject, payload, _, _ in nc.calls] == [(GALLERY_PEOPLE_TOPIC, {"userId": "u1"})]
    assert [(person.id, person.name, person.photo_count) for person in people] == [("p1", "Anna", 12), ("p2", "Ben", 0)]


@pytest.mark.asyncio
async def test_places_parses_full_and_partial_entries() -> None:
    nc = StubNats(
        {
            "error": "",
            "places": [
                {
                    "countryCode": "PT",
                    "country": "Portugal",
                    "admin1Code": "14",
                    "admin1": "Lisbon",
                    "localityId": 2267057,
                    "locality": "Lisbon",
                    "count": 412,
                },
                {"countryCode": "ES", "country": "Spain", "count": 5},
            ],
        }
    )
    places = await GalleryClient(nc=nc).places("u1")

    assert nc.calls[0][0] == GALLERY_PLACES_TOPIC
    assert nc.calls[0][1] == {"userId": "u1"}
    first, second = places
    assert (first.country_code, first.country, first.admin1_code, first.admin1) == ("PT", "Portugal", "14", "Lisbon")
    assert (first.locality_id, first.locality, first.count) == (2267057, "Lisbon", 412)
    assert (second.admin1_code, second.admin1, second.locality_id, second.locality, second.count) == (
        None,
        None,
        None,
        None,
        5,
    )


@pytest.mark.asyncio
async def test_search_sends_the_camel_case_payload() -> None:
    nc = StubNats({"error": "", "items": [{"providerId": "space-a", "path": "/DCIM/a.jpg", "score": 0.9}]})
    hits = await GalleryClient(nc=nc).search(
        "u1",
        text="beach",
        tag="sunset",
        person_ids=["p1", "p2"],
        place={"level": "locality", "countryCode": "PT", "admin1Code": "14", "localityId": 2267057},
        captured_from="2026-06-01",
        captured_to="2026-08-31",
        utc_offset=3600,
        limit=10,
    )

    subject, payload, _, _ = nc.calls[0]
    assert subject == GALLERY_SEARCH_TOPIC
    assert payload == {
        "userId": "u1",
        "text": "beach",
        "tag": "sunset",
        "personIds": ["p1", "p2"],
        "place": {"level": "locality", "countryCode": "PT", "admin1Code": "14", "localityId": 2267057},
        "capturedFrom": "2026-06-01",
        "capturedTo": "2026-08-31",
        "utcOffset": 3600,
        "limit": 10,
    }
    assert [(hit.provider_id, hit.path, hit.score) for hit in hits] == [("space-a", "/DCIM/a.jpg", 0.9)]


@pytest.mark.asyncio
async def test_tags_requests_the_analysis_status_topic() -> None:
    nc = StubNats({"error": "", "analysed": 10, "pending": 2, "failed": 0, "tags": ["beach", "sunset"]})
    tags = await GalleryClient(nc=nc).tags("u1")

    assert nc.calls[0][0] == GALLERY_ANALYSIS_STATUS_TOPIC
    assert nc.calls[0][1] == {"userId": "u1"}
    assert tags == ["beach", "sunset"]


@pytest.mark.asyncio
async def test_search_omits_unset_filters() -> None:
    nc = StubNats({"error": "", "items": []})
    await GalleryClient(nc=nc).search("u1")

    _, payload, _, _ = nc.calls[0]
    assert payload == {"userId": "u1", "utcOffset": 0, "limit": 50}


@pytest.mark.asyncio
async def test_trace_context_is_propagated_on_every_request() -> None:
    nc = StubNats({"error": "", "people": []})
    tracer = TracerProvider().get_tracer("test")
    with tracer.start_as_current_span("turn"):
        await GalleryClient(nc=nc).people("u1")

    headers = nc.calls[0][3]
    assert headers.get("traceparent", "").startswith("00-")


@pytest.mark.asyncio
async def test_ai_unavailable_error_raises_gallery_ai_unavailable() -> None:
    nc = StubNats({"error": "ai-unavailable"})
    with pytest.raises(GalleryAiUnavailable):
        await GalleryClient(nc=nc).places("u1")


@pytest.mark.asyncio
async def test_any_other_error_raises_plain_runtime_error() -> None:
    nc = StubNats({"error": "not found"})
    with pytest.raises(RuntimeError) as excinfo:
        await GalleryClient(nc=nc).search("u1")
    assert not isinstance(excinfo.value, GalleryAiUnavailable)
    assert "not found" in str(excinfo.value)
