"""Agent Links: what the agent's answer points to, collected from tool results and stored with the answer.

See the "Agent Link" entry in CONTEXT.md and ``specs/003-helpful-chat-agent/data-model.md``. Links are
created only from what the agent's tools returned, never from the model's own text (FR-007).
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any, Literal

LinkKind = Literal["file", "folder", "album", "track", "playlist"]


@dataclass(frozen=True)
class AgentLink:
    """One link an answer points to.

    For files and folders ``provider_id`` is the space and ``path`` the space-relative path; for music
    those are empty and ``target_id`` names the album, track or playlist. ``context_id`` is a track's
    album — the page a track link opens. ``label`` is what the user sees; it falls back to ``path``.
    """

    kind: LinkKind
    provider_id: str = ""
    path: str = ""
    target_id: str | None = None
    context_id: str | None = None
    label: str | None = None

    @property
    def dedup_key(self) -> tuple[str, str, str, str]:
        """The per-message identity from data-model.md: ``(kind, provider_id, path, target_id)``."""
        return (self.kind, self.provider_id, self.path, self.target_id or "")

    def to_dict(self, ref: str) -> dict[str, Any]:
        """The wire format from ``specs/003-helpful-chat-agent/contracts/app.md``."""
        return {
            "provider_id": self.provider_id,
            "path": self.path,
            "label": self.label or self.path,
            "kind": self.kind,
            "target_id": self.target_id,
            "context_id": self.context_id,
            "ref": ref,
        }


@dataclass(frozen=True)
class CollectedLink:
    """An ``AgentLink`` with the ``ref`` the collector assigned it."""

    ref: str
    link: AgentLink


class LinkCollector:
    """Collects the links one turn produced, assigning ``ref``s (``L1``, ``L2``, …) in order of first
    appearance. An item whose :attr:`AgentLink.dedup_key` was already added keeps its single entry and
    ref; the second :meth:`add` returns the ref of the first.
    """

    def __init__(self) -> None:
        self._collected: list[CollectedLink] = []
        self._refs: dict[tuple[str, str, str, str], str] = {}

    def add(self, link: AgentLink) -> str:
        key = link.dedup_key
        existing = self._refs.get(key)
        if existing is not None:
            return existing
        ref = f"L{len(self._collected) + 1}"
        self._refs[key] = ref
        self._collected.append(CollectedLink(ref=ref, link=link))
        return ref

    @property
    def collected(self) -> list[CollectedLink]:
        """The links in order of first appearance, with their refs."""
        return list(self._collected)

    def to_dicts(self) -> list[dict[str, Any]]:
        """The links as wire-format dicts (``AgentLink.to_dict``), in order of first appearance."""
        return [item.link.to_dict(item.ref) for item in self._collected]

    def __len__(self) -> int:
        return len(self._collected)
