"""Async NATS client for the gallery service: people, places and photo search.

The agents always talk to ``seraph.gallery.people``, ``seraph.gallery.places``
and ``seraph.gallery.search`` with the turn's ``userId`` and never to
gallery-ai directly, so access stays scoped to the user's own folders
(FR-010). Wire shapes are in ``specs/002-ask-your-photos/contracts/nats.md``;
trace context is propagated on every hop like ``fileprovider/trace_context.py``
does for the file provider protocol.
"""

from __future__ import annotations

import json
import logging
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from typing import Any

from fileprovider.trace_context import inject_trace_context

GALLERY_PEOPLE_TOPIC = "seraph.gallery.people"
GALLERY_PLACES_TOPIC = "seraph.gallery.places"
GALLERY_SEARCH_TOPIC = "seraph.gallery.search"
GALLERY_ANALYSIS_STATUS_TOPIC = "seraph.gallery.analysis.status"

# The Error of every gallery response when gallery-ai does not answer;
# other gallery-ai errors are passed through as-is.
ERROR_AI_UNAVAILABLE = "ai-unavailable"

DEFAULT_TIMEOUT = 30.0
DEFAULT_SEARCH_LIMIT = 50


class GalleryAiUnavailable(RuntimeError):
    """The gallery reports that its AI analysis backend is unavailable."""


@dataclass(frozen=True)
class GalleryPerson:
    """One named Person from ``seraph.gallery.people``."""

    id: str
    name: str
    photo_count: int = 0


@dataclass(frozen=True)
class GalleryPlace:
    """One distinct Place with its photo count from ``seraph.gallery.places``.

    One entry per distinct locality, or per admin1/country for photos
    resolved only that far: ``locality``/``locality_id`` are None on
    admin1-level entries, and ``admin1``/``admin1_code`` are None on
    country-level entries.
    """

    country_code: str
    country: str
    admin1_code: str | None
    admin1: str | None
    locality_id: int | None
    locality: str | None
    count: int


@dataclass(frozen=True)
class GalleryHit:
    """One search hit, in SPACE coordinates, best match first."""

    provider_id: str
    path: str
    score: float = 0.0


def _optional_text(value: Any) -> str | None:
    if value is None:
        return None
    text = str(value).strip()
    return text or None


def _optional_int(value: Any) -> int | None:
    if value is None:
        return None
    return int(value)


def _parse_person(entry: Mapping[str, Any]) -> GalleryPerson:
    return GalleryPerson(
        id=str(entry.get("id", "")),
        name=str(entry.get("name", "")),
        photo_count=int(entry.get("photoCount", 0)),
    )


def _parse_place(entry: Mapping[str, Any]) -> GalleryPlace:
    return GalleryPlace(
        country_code=str(entry.get("countryCode") or ""),
        country=str(entry.get("country") or ""),
        admin1_code=_optional_text(entry.get("admin1Code")),
        admin1=_optional_text(entry.get("admin1")),
        locality_id=_optional_int(entry.get("localityId")),
        locality=_optional_text(entry.get("locality")),
        count=int(entry.get("count", 0)),
    )


def _parse_hit(entry: Mapping[str, Any]) -> GalleryHit:
    # By contract "providerId" here carries the Space name (SPACE coordinates), not the physical provider.
    return GalleryHit(
        provider_id=str(entry.get("providerId", "")),
        path=str(entry.get("path", "")),
        score=float(entry.get("score", 0.0)),
    )


class GalleryClient:
    """JSON request/reply client for the user-scoped gallery topics."""

    def __init__(self, nc: Any, logger: logging.Logger | None = None, timeout: float = DEFAULT_TIMEOUT) -> None:
        self._nc = nc
        self._log = logger or logging.getLogger("chat.gallery_client")
        self._timeout = timeout

    async def _request(self, topic: str, payload: Mapping[str, Any]) -> dict[str, Any]:
        headers = inject_trace_context({})
        msg = await self._nc.request(
            topic,
            json.dumps(payload).encode("utf-8"),
            timeout=self._timeout,
            headers=headers,
        )
        response: dict[str, Any] = json.loads(msg.data.decode("utf-8"))
        error = str(response.get("error") or "")
        if error == ERROR_AI_UNAVAILABLE:
            self._log.warning("gallery AI unavailable on %s", topic)
            raise GalleryAiUnavailable(f"gallery AI is unavailable ({topic})")
        if error:
            self._log.error("gallery request failed", extra={"topic": topic, "error": error})
            raise RuntimeError(f"gallery request to {topic} failed: {error}")
        return response

    async def people(self, user_id: str) -> list[GalleryPerson]:
        """The user's named Persons, scoped to their own folders."""
        response = await self._request(GALLERY_PEOPLE_TOPIC, {"userId": user_id})
        return [_parse_person(entry) for entry in response.get("people") or []]

    async def places(self, user_id: str) -> list[GalleryPlace]:
        """The distinct Places of the user's photos, with photo counts."""
        response = await self._request(GALLERY_PLACES_TOPIC, {"userId": user_id})
        return [_parse_place(entry) for entry in response.get("places") or []]

    async def tags(self, user_id: str) -> list[str]:
        """The server's content tags, from the gallery's analysis status."""
        response = await self._request(GALLERY_ANALYSIS_STATUS_TOPIC, {"userId": user_id})
        return [str(tag) for tag in response.get("tags") or []]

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
        limit: int = DEFAULT_SEARCH_LIMIT,
    ) -> list[GalleryHit]:
        """Search the user's photos; every filter is optional and combinable.

        ``place`` is the camelCase wire filter from contracts/nats.md
        (``{"level", "countryCode", "admin1Code", "localityId"}``), and
        ``captured_from``/``captured_to`` are ``YYYY-MM-DD`` strings.
        """
        payload: dict[str, Any] = {"userId": user_id, "utcOffset": utc_offset, "limit": limit}
        if text:
            payload["text"] = text
        if tag:
            payload["tag"] = tag
        if person_ids:
            payload["personIds"] = list(person_ids)
        if place is not None:
            payload["place"] = dict(place)
        if captured_from:
            payload["capturedFrom"] = captured_from
        if captured_to:
            payload["capturedTo"] = captured_to
        response = await self._request(GALLERY_SEARCH_TOPIC, payload)
        return [_parse_hit(entry) for entry in response.get("items") or []]
