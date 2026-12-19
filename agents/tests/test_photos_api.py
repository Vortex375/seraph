"""Parse-endpoint tests for typed photo queries (T019, US1).

They run against the conftest ``app``/``client`` fixtures with a FunctionModel
returning fixed drafts and a FakeGalleryClient, so no Postgres, NATS or model
key is needed and these tests never skip. Wire shapes:
``specs/002-ask-your-photos/contracts/http.md``.
"""

from __future__ import annotations

from typing import Any

from fastapi import FastAPI
from fastapi.testclient import TestClient
from pydantic_ai.messages import ModelResponse, ToolCallPart
from pydantic_ai.models.function import AgentInfo, FunctionModel

from api.photos import get_photo_query_parser
from chat.gallery_client import GalleryAiUnavailable, GalleryPerson, GalleryPlace
from chat.photo_query import PhotoQueryParser, PhotoQueryResolver
from tests.support import FakeGalleryClient

TODAY = "2026-12-19"
QUERY_URL = "/api/v1/photos/query"

ANNA = GalleryPerson(id="6f1c", name="Anna", photo_count=40)
BEN = GalleryPerson(id="a90e", name="Ben", photo_count=12)
ANNA_SMITH = GalleryPerson(id="6f1c", name="Anna Smith", photo_count=40)
ANNA_JONES = GalleryPerson(id="c3d2", name="Anna Jones", photo_count=10)
LISBON = GalleryPlace(
    country_code="PT",
    country="Portugal",
    admin1_code="14",
    admin1="Lisbon",
    locality_id=2267057,
    locality="Lisbon",
    count=412,
)
TAGS = ["beach", "sunset"]


def make_gallery() -> FakeGalleryClient:
    return FakeGalleryClient(people=[ANNA, BEN], places=[LISBON], tags=TAGS)


def draft_model(draft: dict[str, Any]) -> FunctionModel:
    """A FunctionModel whose every response is the ``final_result`` call with ``draft``."""

    def respond(messages: list[Any], info: AgentInfo) -> ModelResponse:
        del messages
        return ModelResponse(parts=[ToolCallPart(tool_name=info.output_tools[0].name, args=draft)])

    return FunctionModel(respond)


def failing_model(error: Exception) -> FunctionModel:
    def respond(messages: list[Any], info: AgentInfo) -> ModelResponse:
        del messages, info
        raise error

    return FunctionModel(respond)


def use_parser(app: FastAPI, parser: PhotoQueryParser) -> None:
    app.dependency_overrides[get_photo_query_parser] = lambda: parser


def test_query_returns_the_resolved_shape(app: FastAPI, client: TestClient) -> None:
    gallery = make_gallery()
    use_parser(
        app,
        PhotoQueryParser(
            draft_model(
                {
                    "text": "beach",
                    "people": ["Anna", "Ben"],
                    "place": "Lisbon",
                    "captured_from": "2026-06-01",
                    "captured_to": "2026-08-31",
                }
            ),
            PhotoQueryResolver(gallery),
        ),
    )

    response = client.post(
        QUERY_URL,
        json={"q": "Anna and Ben at the beach in Lisbon last summer", "today": TODAY, "utcOffset": 3600},
    )

    assert response.status_code == 200
    assert response.json() == {
        "text": "beach",
        "tag": None,
        "persons": [{"id": "6f1c", "name": "Anna"}, {"id": "a90e", "name": "Ben"}],
        "place": {
            "level": "locality",
            "countryCode": "PT",
            "admin1Code": "14",
            "localityId": 2267057,
            "label": "Lisbon, Portugal",
        },
        "capturedFrom": "2026-06-01",
        "capturedTo": "2026-08-31",
        "unresolved": {"people": [], "place": None},
        "ambiguous": [],
    }
    # Resolution is scoped to the authenticated user's own folders.
    assert gallery.people_calls == ["alice"]
    assert gallery.places_calls == ["alice"]


def test_query_reports_ambiguous_names(app: FastAPI, client: TestClient) -> None:
    # FR-002: a typed name matching more than one Person adds all of them and
    # is listed in `ambiguous` in the contracts/http.md shape (Constitution IV).
    gallery = FakeGalleryClient(people=[ANNA_SMITH, ANNA_JONES], places=[LISBON], tags=TAGS)
    use_parser(app, PhotoQueryParser(draft_model({"people": ["Anna"]}), PhotoQueryResolver(gallery)))

    response = client.post(QUERY_URL, json={"q": "photos of Anna", "today": TODAY})

    assert response.status_code == 200
    body = response.json()
    assert body["persons"] == [
        {"id": "6f1c", "name": "Anna Smith"},
        {"id": "c3d2", "name": "Anna Jones"},
    ]
    assert body["ambiguous"] == [
        {
            "name": "Anna",
            "persons": [
                {"id": "6f1c", "name": "Anna Smith"},
                {"id": "c3d2", "name": "Anna Jones"},
            ],
        }
    ]
    assert body["unresolved"] == {"people": [], "place": None}


def test_empty_q_gives_400(app: FastAPI, client: TestClient) -> None:
    use_parser(app, PhotoQueryParser(draft_model({}), PhotoQueryResolver(make_gallery())))

    for q in ("", "   "):
        response = client.post(QUERY_URL, json={"q": q, "today": TODAY})
        assert response.status_code == 400, q


def test_ai_unavailable_gives_503(app: FastAPI, client: TestClient) -> None:
    gallery = FakeGalleryClient(error=GalleryAiUnavailable("gallery-ai is down"), tags=TAGS)
    use_parser(app, PhotoQueryParser(draft_model({}), PhotoQueryResolver(gallery)))

    response = client.post(QUERY_URL, json={"q": "dog in the snow", "today": TODAY})

    assert response.status_code == 503
    assert response.json() == {"error": "ai-unavailable"}


def test_unusable_model_output_gives_502(app: FastAPI, client: TestClient) -> None:
    # The draft fails validation (captured_from after captured_to).
    use_parser(
        app,
        PhotoQueryParser(
            draft_model({"captured_from": "2026-08-31", "captured_to": "2026-06-01"}),
            PhotoQueryResolver(make_gallery()),
        ),
    )
    response = client.post(QUERY_URL, json={"q": "beach", "today": TODAY})
    assert response.status_code == 502

    # The model itself fails.
    use_parser(app, PhotoQueryParser(failing_model(RuntimeError("model exploded")), PhotoQueryResolver(make_gallery())))
    response = client.post(QUERY_URL, json={"q": "beach", "today": TODAY})
    assert response.status_code == 502


def test_prompt_contains_today_and_the_server_tag_list(app: FastAPI, client: TestClient) -> None:
    seen: list[str | None] = []

    def respond(messages: list[Any], info: AgentInfo) -> ModelResponse:
        del messages
        seen.append(info.instructions)
        return ModelResponse(parts=[ToolCallPart(tool_name=info.output_tools[0].name, args={"text": "beach"})])

    use_parser(app, PhotoQueryParser(FunctionModel(respond), PhotoQueryResolver(make_gallery())))

    response = client.post(QUERY_URL, json={"q": "beach photos", "today": TODAY})

    assert response.status_code == 200
    prompt = seen[0] or ""
    assert TODAY in prompt
    for tag in TAGS:
        assert tag in prompt
