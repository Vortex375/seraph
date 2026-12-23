from dataclasses import dataclass
from pathlib import PurePosixPath
from typing import Any


@dataclass(frozen=True)
class SpaceScope:
    """A part of one Space the user may read, in two namespaces that must never be mixed up.

    ``space`` is the Space's ``spaceProviderId``: the user-visible name (e.g. "alice-files") that
    links, tools and the app use. ``provider_id`` is the PHYSICAL file provider's ``providerId``
    (e.g. "data") that indexed documents carry; many Spaces can map into one provider. ``path_prefix``
    is the physical path under that provider where the Space is mounted (e.g. "/alice").
    """

    space: str
    provider_id: str
    path_prefix: str


def _normalize_path(value: str) -> str:
    if not value:
        return "/"

    normalized = value if value.startswith("/") else f"/{value}"
    canonical_parts: list[str] = []
    for part in PurePosixPath(normalized).parts:
        if part in ("", "/"):
            continue
        if part == ".":
            continue
        if part == "..":
            raise ValueError("path escapes scope")
        canonical_parts.append(part)

    if not canonical_parts:
        return "/"

    return "/" + "/".join(canonical_parts)


def _path_allowed(path_prefix: str, path: str) -> bool:
    try:
        normalized_prefix = _normalize_path(path_prefix)
        normalized_path = _normalize_path(path)
    except ValueError:
        return False

    if normalized_prefix == "/":
        return True

    return normalized_path == normalized_prefix or normalized_path.startswith(normalized_prefix + "/")


def to_space_location(scopes: list[SpaceScope], provider_id: str, path: str) -> tuple[str, str] | None:
    """Translate a PHYSICAL location (provider_id, path) into ``(space, space-relative path)``.

    The first scope that contains the location wins, so the result is deterministic for a given
    ``scopes`` order. Returns ``None`` when no scope contains it, which drops the location.
    """
    try:
        normalized_path = _normalize_path(path)
    except ValueError:
        return None

    for scope in scopes:
        if scope.provider_id != provider_id or not _path_allowed(scope.path_prefix, normalized_path):
            continue
        prefix = _normalize_path(scope.path_prefix)
        relative = normalized_path if prefix == "/" else normalized_path[len(prefix) :] or "/"
        return scope.space, relative

    return None


def filter_allowed_documents(scopes: list[SpaceScope], documents: list[dict[str, Any]]) -> list[dict[str, Any]]:
    return [
        document
        for document in documents
        if any(
            scope.provider_id == document.get("provider_id")
            and _path_allowed(scope.path_prefix, str(document.get("path", "")))
            for scope in scopes
        )
    ]
