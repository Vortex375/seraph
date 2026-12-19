"""Photo Query models and the deterministic name resolver (research R5).

A :class:`PhotoQueryDraft` holds the names a model (or the chat tool) parsed
out of a typed query; :class:`PhotoQueryResolver` turns them into the ids the
gallery search understands, matching case-insensitively (casefolded, with
collapsed whitespace) against what the user's own folders contain — people
from ``seraph.gallery.people`` and places from ``seraph.gallery.places``.
People match by full name or by whole words (research R5, 2026-12-19): an
exact full-name match wins, otherwise every typed word must equal a whole
word of the Person's name, in any order. Matches are grouped by full name
(the Person with the most photos represents the group); a name matching
more than one group adds every group as a required person and is listed in
``ResolvedPhotoQuery.ambiguous`` (FR-002). Unmatched names land in
``ResolvedPhotoQuery.unresolved``; a tag is kept only when the server knows
it. Wire formats: ``specs/002-ask-your-photos/contracts/http.md``.
"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from datetime import date
from typing import Any, Literal, Protocol

from pydantic import BaseModel, ConfigDict, Field, field_validator, model_validator
from pydantic_ai import Agent, RunContext
from pydantic_ai.models import Model

from chat.gallery_client import GalleryHit, GalleryPlace, GalleryPerson
from chat.prompts import PHOTO_QUERY_PROMPT

PlaceLevel = Literal["country", "admin1", "locality"]

# More specific levels win between candidates with the same photo count.
_LEVEL_RANK: dict[PlaceLevel, int] = {"country": 0, "admin1": 1, "locality": 2}


class PhotoQueryDraft(BaseModel):
    """A typed query before resolution: names, not ids."""

    text: str | None = None
    people: list[str] = Field(default_factory=list)
    place: str | None = None
    captured_from: date | None = None
    captured_to: date | None = None
    tag: str | None = None

    @field_validator("text", "place", "tag")
    @classmethod
    def _blank_to_none(cls, value: str | None) -> str | None:
        if value is None:
            return None
        return value.strip() or None

    @field_validator("people")
    @classmethod
    def _clean_people(cls, names: list[str]) -> list[str]:
        seen: set[str] = set()
        cleaned: list[str] = []
        for name in names:
            stripped = name.strip()
            if not stripped:
                continue
            folded = stripped.casefold()
            if folded in seen:
                continue
            seen.add(folded)
            cleaned.append(stripped)
        return cleaned

    @model_validator(mode="after")
    def _from_before_to(self) -> PhotoQueryDraft:
        if self.captured_from and self.captured_to and self.captured_from > self.captured_to:
            raise ValueError("captured_from must be on or before captured_to")
        return self


class PlaceFilter(BaseModel):
    """The app's ``GalleryPlaceFilter`` one-to-one, plus a display label.

    ``label`` (e.g. "Lisbon, Portugal") is response-only; the search request
    wire filter carries level, country code, admin1 code and locality id.
    """

    model_config = ConfigDict(populate_by_name=True)

    level: PlaceLevel
    country_code: str = Field(alias="countryCode")
    admin1_code: str | None = Field(default=None, alias="admin1Code")
    locality_id: int | None = Field(default=None, alias="localityId")
    label: str | None = None


class ResolvedPerson(BaseModel):
    """One resolved name: same-name Persons collapse to one entry."""

    id: str
    name: str


class UnresolvedNames(BaseModel):
    """Names the resolver could not match, reported back for the snackbar."""

    people: list[str] = Field(default_factory=list)
    place: str | None = None


class AmbiguousName(BaseModel):
    """A typed name that matched more than one Person (FR-002, data-model.md).

    ``persons`` holds every matched group (each also in
    :attr:`ResolvedPhotoQuery.persons`), so the app can warn and the agent
    can say so. A name matching exactly one Person, partially or exactly,
    is never listed.
    """

    name: str
    persons: list[ResolvedPerson]


class ResolvedPhotoQuery(BaseModel):
    """What the app searches with: ids and filters instead of names."""

    model_config = ConfigDict(populate_by_name=True)

    text: str | None = None
    tag: str | None = None
    persons: list[ResolvedPerson] = Field(default_factory=list)
    place: PlaceFilter | None = None
    captured_from: date | None = Field(default=None, alias="capturedFrom")
    captured_to: date | None = Field(default=None, alias="capturedTo")
    unresolved: UnresolvedNames = Field(default_factory=UnresolvedNames)
    ambiguous: list[AmbiguousName] = Field(default_factory=list)


class GalleryDirectory(Protocol):
    """The part of :class:`chat.gallery_client.GalleryClient` the photo query pipeline needs.

    The resolver uses ``people`` and ``places``; the parser's instruction uses
    ``tags`` (the server's content tags from ``seraph.gallery.analysis.status``).
    """

    async def people(self, user_id: str) -> list[GalleryPerson]: ...

    async def places(self, user_id: str) -> list[GalleryPlace]: ...

    async def tags(self, user_id: str) -> list[str]: ...


class PhotoSearchDirectory(GalleryDirectory, Protocol):
    """A :class:`GalleryDirectory` plus the photo search the chat tool needs."""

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
    ) -> list[GalleryHit]: ...


@dataclass(frozen=True)
class _PlaceCandidate:
    entry: GalleryPlace
    level: PlaceLevel
    # Deterministic tie-break: photo count first, then level specificity,
    # then names and codes, so equal candidates always resolve the same way.
    key: tuple[int, int, str, str, str, int]


def _normalize_name(name: str) -> str:
    """Casefolded with collapsed whitespace; a hyphenated name stays one word."""
    return " ".join(name.casefold().split())


def _split_place(raw: str) -> tuple[str, str | None]:
    """``"A, B"`` into ("A", "B"); a lone name into ("A", None)."""
    head, _, tail = raw.partition(",")
    return head.strip(), tail.strip() or None


def _place_candidates(places: Sequence[GalleryPlace], name: str, qualifier: str | None) -> list[_PlaceCandidate]:
    folded = name.casefold()
    folded_qualifier = qualifier.casefold() if qualifier else None
    candidates: list[_PlaceCandidate] = []
    for entry in places:
        # A place entry offers a candidate at each level it actually reaches.
        levels: list[tuple[PlaceLevel, str | None, Sequence[str | None]]] = []
        if entry.locality:
            levels.append(("locality", entry.locality, (entry.admin1, entry.country)))
        if entry.admin1:
            levels.append(("admin1", entry.admin1, (entry.country,)))
        levels.append(("country", entry.country, ()))
        for level, candidate_name, enclosing in levels:
            if not candidate_name or candidate_name.casefold() != folded:
                continue
            if folded_qualifier is not None:
                enclosing_folded = {part.casefold() for part in enclosing if part}
                if folded_qualifier not in enclosing_folded:
                    continue
            candidates.append(
                _PlaceCandidate(
                    entry=entry,
                    level=level,
                    key=(
                        -entry.count,
                        -_LEVEL_RANK[level],
                        candidate_name.casefold(),
                        entry.country_code,
                        entry.admin1_code or "",
                        entry.locality_id or 0,
                    ),
                )
            )
    return candidates


def _to_place_filter(candidate: _PlaceCandidate) -> PlaceFilter:
    entry = candidate.entry
    level = candidate.level
    label = entry.country if level == "country" else f"{entry.locality or entry.admin1}, {entry.country}"
    return PlaceFilter(
        level=level,
        country_code=entry.country_code,
        admin1_code=entry.admin1_code if level in ("admin1", "locality") else None,
        locality_id=entry.locality_id if level == "locality" else None,
        label=label,
    )


class PhotoQueryResolver:
    """Resolves a draft's names against the user's own People and Places."""

    def __init__(self, gallery_client: GalleryDirectory) -> None:
        self._gallery = gallery_client

    @property
    def gallery(self) -> GalleryDirectory:
        """The directory behind the resolver; the parser reads the tag list through it."""
        return self._gallery

    async def resolve(
        self, user_id: str, draft: PhotoQueryDraft, tags: Sequence[str] | None = None
    ) -> ResolvedPhotoQuery:
        people = await self._gallery.people(user_id)
        places = await self._gallery.places(user_id)
        persons, ambiguous, unresolved_people = self._match_people(people, draft.people)
        place, unresolved_place = self._match_place(places, draft.place)
        return ResolvedPhotoQuery(
            text=draft.text,
            tag=self._match_tag(draft.tag, tags or ()),
            persons=persons,
            place=place,
            captured_from=draft.captured_from,
            captured_to=draft.captured_to,
            unresolved=UnresolvedNames(people=unresolved_people, place=unresolved_place),
            ambiguous=ambiguous,
        )

    @staticmethod
    def _match_people(
        people: Sequence[GalleryPerson], names: Sequence[str]
    ) -> tuple[list[ResolvedPerson], list[AmbiguousName], list[str]]:
        # Dedupe by id: a Person reached by two typed names appears once.
        persons: dict[str, ResolvedPerson] = {}
        ambiguous: list[AmbiguousName] = []
        unresolved: list[str] = []
        for name in names:
            typed_words = _normalize_name(name).split()
            # Exact full-name matches win; otherwise a Person matches when
            # every typed word equals a whole word of its name (R5).
            matches = [person for person in people if _normalize_name(person.name) == " ".join(typed_words)]
            if not matches:
                matches = [
                    person
                    for person in people
                    if all(word in _normalize_name(person.name).split() for word in typed_words)
                ]
            if not matches:
                unresolved.append(name)
                continue
            # Matches group by full name; the Person with the most photos
            # represents the group (same-name Persons are one person, R4).
            groups: dict[str, GalleryPerson] = {}
            for person in matches:
                key = _normalize_name(person.name)
                current = groups.get(key)
                if current is None or (person.photo_count, person.id) > (current.photo_count, current.id):
                    groups[key] = person
            for person in groups.values():
                persons.setdefault(person.id, ResolvedPerson(id=person.id, name=person.name))
            if len(groups) > 1:
                ambiguous.append(
                    AmbiguousName(
                        name=name,
                        persons=[ResolvedPerson(id=p.id, name=p.name) for p in groups.values()],
                    )
                )
        return list(persons.values()), ambiguous, unresolved

    @staticmethod
    def _match_place(places: Sequence[GalleryPlace], raw: str | None) -> tuple[PlaceFilter | None, str | None]:
        if not raw:
            return None, None
        name, qualifier = _split_place(raw)
        candidates = _place_candidates(places, name, qualifier)
        if not candidates:
            return None, raw
        winner = min(candidates, key=lambda candidate: candidate.key)
        return _to_place_filter(winner), None

    @staticmethod
    def _match_tag(tag: str | None, tags: Sequence[str]) -> str | None:
        if not tag:
            return None
        folded = tag.casefold()
        for candidate in tags:
            if candidate.casefold() == folded:
                return candidate
        return None


@dataclass(frozen=True)
class _QueryContext:
    """The per-call facts the model needs: the device's today and the server's tags."""

    today: date
    tags: list[str]


def _photo_query_context(ctx: RunContext[_QueryContext]) -> str:
    tags = ", ".join(ctx.deps.tags) if ctx.deps.tags else "(none)"
    return f"Today is {ctx.deps.today.isoformat()}; resolve every relative date against it. Allowed tags: {tags}."


class PhotoQueryParser:
    """Turns one typed English query into a resolved Photo Query (research R1).

    A small Pydantic AI agent produces a :class:`PhotoQueryDraft` under
    ``PHOTO_QUERY_PROMPT``; a dynamic instruction carries today and the server's
    tag list, and the deterministic resolver turns the names into ids.
    """

    def __init__(self, model: Model, resolver: PhotoQueryResolver) -> None:
        self._resolver = resolver
        self._agent = Agent(
            model,
            name="seraph-photo-query",
            deps_type=_QueryContext,
            output_type=PhotoQueryDraft,
            instructions=PHOTO_QUERY_PROMPT,
        )
        self._agent.instructions(_photo_query_context)

    async def parse(self, user_id: str, q: str, today: date, utc_offset: int = 0) -> ResolvedPhotoQuery:
        """Parse one typed query and resolve it against the user's own People and Places.

        ``utc_offset`` is the device's offset in seconds; a draft carries no
        offset (capture wall days are applied server-side at search time), so
        it is accepted for symmetry with the search call and stays unused.
        """
        del utc_offset
        tags = await self._resolver.gallery.tags(user_id)
        draft = await self._run(q, today, tags)
        return await self._resolver.resolve(user_id, draft, tags=tags)

    async def draft(self, user_id: str, q: str, today: date) -> PhotoQueryDraft:
        """The model's draft before resolution; the offline eval (T029) compares drafts."""
        tags = await self._resolver.gallery.tags(user_id)
        return await self._run(q, today, tags)

    async def _run(self, q: str, today: date, tags: list[str]) -> PhotoQueryDraft:
        result = await self._agent.run(q, deps=_QueryContext(today=today, tags=tags))
        return result.output
