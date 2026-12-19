"""Resolver tests for the Photo Query (research R5), task T017."""

from datetime import date

import pytest
from pydantic import ValidationError

from chat.gallery_client import GalleryAiUnavailable, GalleryPerson, GalleryPlace
from chat.photo_query import (
    AmbiguousName,
    PhotoQueryDraft,
    PhotoQueryResolver,
    ResolvedPhotoQuery,
)
from tests.support import FakeGalleryClient


LISBON = GalleryPlace(
    country_code="PT",
    country="Portugal",
    admin1_code="14",
    admin1="Lisbon",
    locality_id=2267057,
    locality="Lisbon",
    count=412,
)
ALGARVE = GalleryPlace(
    country_code="PT",
    country="Portugal",
    admin1_code="09",
    admin1="Algarve",
    locality_id=None,
    locality=None,
    count=30,
)
PORTUGAL = GalleryPlace(
    country_code="PT",
    country="Portugal",
    admin1_code=None,
    admin1=None,
    locality_id=None,
    locality=None,
    count=3,
)
PARIS_FR = GalleryPlace(
    country_code="FR",
    country="France",
    admin1_code="IDF",
    admin1="Ile-de-France",
    locality_id=2988137,
    locality="Paris",
    count=10,
)
PARIS_US = GalleryPlace(
    country_code="US",
    country="United States",
    admin1_code="TX",
    admin1="Texas",
    locality_id=4701923,
    locality="Paris",
    count=5,
)

ANNA = GalleryPerson(id="6f1c", name="Anna", photo_count=40)
BEN = GalleryPerson(id="a90e", name="Ben", photo_count=12)
ANNETTE = GalleryPerson(id="c3d4", name="Annette", photo_count=2)
ANNA_SMITH = GalleryPerson(id="6f1c", name="Anna Smith", photo_count=40)
ANNA_JONES = GalleryPerson(id="c3d2", name="Anna Jones", photo_count=10)


def make_resolver(
    people: list[GalleryPerson], places: list[GalleryPlace]
) -> tuple[PhotoQueryResolver, FakeGalleryClient]:
    client = FakeGalleryClient(people=people, places=places)
    return PhotoQueryResolver(client), client


@pytest.mark.asyncio
async def test_person_matching_is_case_insensitive_and_exact() -> None:
    resolver, client = make_resolver([ANNA, BEN, ANNETTE], [])
    resolved = await resolver.resolve("u1", PhotoQueryDraft(people=["ANNA", "ben"]), tags=[])

    assert [(person.id, person.name) for person in resolved.persons] == [("6f1c", "Anna"), ("a90e", "Ben")]
    assert resolved.unresolved.people == []
    # The people and places lists are fetched once per call, scoped to the turn's user.
    assert client.people_calls == ["u1"]
    assert client.places_calls == ["u1"]


@pytest.mark.asyncio
async def test_same_name_persons_collapse_to_one_entry() -> None:
    other_ann = GalleryPerson(id="other", name="Anna", photo_count=7)
    resolver, _ = make_resolver([ANNA, other_ann], [])
    resolved = await resolver.resolve("u1", PhotoQueryDraft(people=["Anna"]), tags=[])

    assert len(resolved.persons) == 1
    assert resolved.persons[0].name == "Anna"


@pytest.mark.asyncio
async def test_place_matches_at_each_level() -> None:
    resolver, _ = make_resolver([], [LISBON, ALGARVE, PORTUGAL])

    locality = (await resolver.resolve("u1", PhotoQueryDraft(place="lisbon"), tags=[])).place
    assert locality is not None
    assert locality.level == "locality"
    assert locality.country_code == "PT"
    assert locality.admin1_code == "14"
    assert locality.locality_id == 2267057
    assert locality.label == "Lisbon, Portugal"

    admin1 = (await resolver.resolve("u1", PhotoQueryDraft(place="ALGARVE"), tags=[])).place
    assert admin1 is not None
    assert admin1.level == "admin1"
    assert admin1.country_code == "PT"
    assert admin1.admin1_code == "09"
    assert admin1.locality_id is None

    country = (await resolver.resolve("u1", PhotoQueryDraft(place="Portugal"), tags=[])).place
    assert country is not None
    assert country.level == "country"
    assert country.country_code == "PT"
    assert country.admin1_code is None
    assert country.locality_id is None


@pytest.mark.asyncio
async def test_qualified_place_matches_admin1_or_country_name() -> None:
    resolver, _ = make_resolver([], [LISBON, ALGARVE, PARIS_FR, PARIS_US])

    qualified = (await resolver.resolve("u1", PhotoQueryDraft(place="Lisbon, Portugal"), tags=[])).place
    assert qualified is not None
    assert qualified.level == "locality"
    assert qualified.country_code == "PT"
    assert qualified.locality_id == 2267057

    admin1_qualified = (await resolver.resolve("u1", PhotoQueryDraft(place="Algarve, Portugal"), tags=[])).place
    assert admin1_qualified is not None
    assert admin1_qualified.level == "admin1"
    assert admin1_qualified.admin1_code == "09"

    # A qualifier that is not an enclosing admin1 or country name does not match.
    resolved = await resolver.resolve("u1", PhotoQueryDraft(place="Lisbon, Spain"), tags=[])
    assert resolved.place is None
    assert resolved.unresolved.place == "Lisbon, Spain"


@pytest.mark.asyncio
async def test_most_photos_wins_between_candidates() -> None:
    resolver, _ = make_resolver([], [PARIS_US, PARIS_FR])
    resolved = await resolver.resolve("u1", PhotoQueryDraft(place="Paris"), tags=[])

    assert resolved.place is not None
    assert resolved.place.country_code == "FR"
    assert resolved.place.label == "Paris, France"


@pytest.mark.asyncio
async def test_unknown_names_land_in_unresolved() -> None:
    resolver, _ = make_resolver([ANNA], [LISBON])
    resolved = await resolver.resolve("u1", PhotoQueryDraft(people=["Zoe", "Anna"], place="Atlantis"), tags=[])

    assert [person.name for person in resolved.persons] == ["Anna"]
    assert resolved.unresolved.people == ["Zoe"]
    assert resolved.unresolved.place == "Atlantis"


@pytest.mark.asyncio
async def test_tag_not_in_server_tags_is_dropped() -> None:
    resolver, _ = make_resolver([], [])

    kept = await resolver.resolve("u1", PhotoQueryDraft(tag="beach"), tags=["Beach", "sunset"])
    assert kept.tag == "Beach"

    dropped = await resolver.resolve("u1", PhotoQueryDraft(tag="mountain"), tags=["Beach", "sunset"])
    assert dropped.tag is None


@pytest.mark.asyncio
async def test_text_and_dates_pass_through() -> None:
    resolver, _ = make_resolver([], [])
    resolved = await resolver.resolve(
        "u1",
        PhotoQueryDraft(text="beach", captured_from=date(2026, 6, 1), captured_to=date(2026, 8, 31)),
        tags=[],
    )

    assert resolved.text == "beach"
    assert resolved.captured_from == date(2026, 6, 1)
    assert resolved.captured_to == date(2026, 8, 31)


@pytest.mark.asyncio
async def test_ai_unavailable_propagates() -> None:
    client = FakeGalleryClient(error=GalleryAiUnavailable("gallery AI is unavailable"))
    resolver = PhotoQueryResolver(client)

    with pytest.raises(GalleryAiUnavailable):
        await resolver.resolve("u1", PhotoQueryDraft(text="beach"), tags=[])


@pytest.mark.asyncio
async def test_whole_word_partial_names_match_case_insensitively() -> None:
    # R5 (2026-12-19): every typed word must equal a whole word of the name,
    # in any order; comparisons are casefolded with collapsed whitespace.
    resolver, _ = make_resolver([ANNA_SMITH, ANNETTE], [])
    resolved = await resolver.resolve(
        "u1", PhotoQueryDraft(people=["anna", "smith anna", "  ANNA   SMITH "]), tags=[]
    )

    assert [(person.id, person.name) for person in resolved.persons] == [("6f1c", "Anna Smith")]
    assert resolved.unresolved.people == []
    # A single matching group is never ambiguous.
    assert resolved.ambiguous == []


@pytest.mark.asyncio
async def test_partial_word_is_not_a_whole_word_match() -> None:
    # "an" is not a whole word of "Anna Smith".
    resolver, _ = make_resolver([ANNA_SMITH], [])
    resolved = await resolver.resolve("u1", PhotoQueryDraft(people=["an"]), tags=[])

    assert resolved.persons == []
    assert resolved.unresolved.people == ["an"]
    assert resolved.ambiguous == []


@pytest.mark.asyncio
async def test_exact_full_name_beats_whole_word_matches() -> None:
    resolver, _ = make_resolver([ANNA, ANNA_SMITH], [])
    resolved = await resolver.resolve("u1", PhotoQueryDraft(people=["Anna"]), tags=[])

    assert [(person.id, person.name) for person in resolved.persons] == [("6f1c", "Anna")]
    assert resolved.ambiguous == []


@pytest.mark.asyncio
async def test_name_matching_several_groups_reports_ambiguous() -> None:
    resolver, _ = make_resolver([ANNA_SMITH, ANNA_JONES], [])
    resolved = await resolver.resolve("u1", PhotoQueryDraft(people=["Anna"]), tags=[])

    assert {person.id for person in resolved.persons} == {"6f1c", "c3d2"}
    # Every ambiguous person is also in persons; one entry per typed name.
    assert resolved.ambiguous == [
        AmbiguousName(
            name="Anna",
            persons=[
                {"id": "6f1c", "name": "Anna Smith"},
                {"id": "c3d2", "name": "Anna Jones"},
            ],
        )
    ]


@pytest.mark.asyncio
async def test_same_name_groups_collapse_without_ambiguity() -> None:
    # Two same-name Persons are one person even when reached by a partial name;
    # the one with the most photos represents the group.
    twin = GalleryPerson(id="twin", name="Anna Smith", photo_count=5)
    resolver, _ = make_resolver([ANNA_SMITH, twin], [])
    resolved = await resolver.resolve("u1", PhotoQueryDraft(people=["anna"]), tags=[])

    assert [(person.id, person.name) for person in resolved.persons] == [("6f1c", "Anna Smith")]
    assert resolved.ambiguous == []


@pytest.mark.asyncio
async def test_person_reached_by_two_typed_names_appears_once() -> None:
    resolver, _ = make_resolver([ANNA_SMITH], [])
    resolved = await resolver.resolve("u1", PhotoQueryDraft(people=["Anna Smith", "smith anna"]), tags=[])

    assert [(person.id, person.name) for person in resolved.persons] == [("6f1c", "Anna Smith")]
    assert resolved.ambiguous == []


@pytest.mark.asyncio
async def test_hyphenated_name_is_one_word() -> None:
    anna_maria = GalleryPerson(id="am1", name="Anna-Maria Silva", photo_count=3)
    resolver, _ = make_resolver([anna_maria], [])

    matched = await resolver.resolve("u1", PhotoQueryDraft(people=["anna-maria"]), tags=[])
    assert [(person.id, person.name) for person in matched.persons] == [("am1", "Anna-Maria Silva")]

    split = await resolver.resolve("u1", PhotoQueryDraft(people=["anna maria"]), tags=[])
    assert split.persons == []
    assert split.unresolved.people == ["anna maria"]


def test_draft_validators() -> None:
    draft = PhotoQueryDraft(text="   ", people=["Anna", "anna ", "", "Ben"], place="  ")
    assert draft.text is None
    assert draft.place is None
    assert draft.people == ["Anna", "Ben"]

    with pytest.raises(ValidationError):
        PhotoQueryDraft(captured_from=date(2026, 8, 1), captured_to=date(2026, 6, 1))


def test_resolved_query_serializes_with_camel_case_aliases() -> None:
    resolved = ResolvedPhotoQuery(
        text="beach",
        persons=[{"id": "6f1c", "name": "Anna"}],
        place={
            "level": "locality",
            "countryCode": "PT",
            "admin1Code": "14",
            "localityId": 2267057,
            "label": "Lisbon, Portugal",
        },
        captured_from=date(2026, 6, 1),
        captured_to=date(2026, 8, 31),
    )
    payload = resolved.model_dump(by_alias=True, mode="json")

    assert payload["capturedFrom"] == "2026-06-01"
    assert payload["capturedTo"] == "2026-08-31"
    assert payload["place"]["countryCode"] == "PT"
    assert payload["place"]["admin1Code"] == "14"
    assert payload["place"]["localityId"] == 2267057
    assert payload["unresolved"] == {"people": [], "place": None}


def test_ambiguous_serializes_per_contracts_http_md() -> None:
    resolved = ResolvedPhotoQuery(
        persons=[{"id": "6f1c", "name": "Anna Smith"}, {"id": "c3d2", "name": "Anna Jones"}],
        ambiguous=[
            {
                "name": "Anna",
                "persons": [
                    {"id": "6f1c", "name": "Anna Smith"},
                    {"id": "c3d2", "name": "Anna Jones"},
                ],
            }
        ],
    )
    payload = resolved.model_dump(by_alias=True, mode="json")

    assert payload["ambiguous"] == [
        {
            "name": "Anna",
            "persons": [
                {"id": "6f1c", "name": "Anna Smith"},
                {"id": "c3d2", "name": "Anna Jones"},
            ],
        }
    ]
    # Absent and [] mean the same; the default serializes as [].
    assert ResolvedPhotoQuery().model_dump(by_alias=True, mode="json")["ambiguous"] == []
