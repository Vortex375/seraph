#!/usr/bin/env python3
"""Eval for the photo query parser (T029, SC-002): the pass rate over
``photo_query_eval.json``.

Opt-in and not part of pytest. It runs the real ``PhotoQueryParser`` on every
case with the fixed ``today`` from the JSON file and prints the pass rate of
the model's draft against the expected draft.

Two modes:

- ``--offline``: every case replays its expected draft through a
  ``FunctionModel``, so the parser wiring runs without ``OPENAI_API_KEY``.
- default: the real chat model runs and ``OPENAI_API_KEY`` is required;
  without it the script prints a skip message and does nothing.

Run from ``agents/``::

    uv run python scripts/eval_photo_query.py            # real model, needs OPENAI_API_KEY
    uv run python scripts/eval_photo_query.py --offline  # FunctionModel replay, no key
"""

from __future__ import annotations

import argparse
import asyncio
import json
import sys
from datetime import date
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import pydantic_ai
from pydantic_ai.messages import ModelResponse, ToolCallPart
from pydantic_ai.models.function import AgentInfo, FunctionModel

pydantic_ai.BANNER_ENABLED = False

from app.settings import Settings  # noqa: E402
from chat.agent_factory import build_chat_model  # noqa: E402
from chat.gallery_client import GalleryPerson, GalleryPlace  # noqa: E402
from chat.photo_query import PhotoQueryDraft, PhotoQueryParser, PhotoQueryResolver  # noqa: E402

EVAL_FILE = Path(__file__).with_name("photo_query_eval.json")
USER_ID = "eval"


class OfflineGallery:
    """The gallery surface the parser needs; the eval fixes the tag list and has no People or Places."""

    def __init__(self, tags: list[str]) -> None:
        self._tags = tags

    async def people(self, user_id: str) -> list[GalleryPerson]:
        return []

    async def places(self, user_id: str) -> list[GalleryPlace]:
        return []

    async def tags(self, user_id: str) -> list[str]:
        return list(self._tags)


def replay_model(expected: PhotoQueryDraft) -> FunctionModel:
    """A FunctionModel whose every response is the expected draft; exercises the parser offline."""

    def respond(messages: list[Any], info: AgentInfo) -> ModelResponse:
        del messages
        return ModelResponse(
            parts=[ToolCallPart(tool_name=info.output_tools[0].name, args=expected.model_dump(mode="json"))]
        )

    return FunctionModel(respond)


def differences(actual: PhotoQueryDraft, expected: PhotoQueryDraft) -> list[str]:
    """The fields where the model's draft differs from the expected one."""
    problems: list[str] = []
    if actual.text != expected.text:
        problems.append(f"text {actual.text!r} != {expected.text!r}")
    if sorted(name.casefold() for name in actual.people) != sorted(name.casefold() for name in expected.people):
        problems.append(f"people {actual.people!r} != {expected.people!r}")
    if (actual.place or "").casefold() != (expected.place or "").casefold():
        problems.append(f"place {actual.place!r} != {expected.place!r}")
    if actual.captured_from != expected.captured_from:
        problems.append(f"captured_from {actual.captured_from!r} != {expected.captured_from!r}")
    if actual.captured_to != expected.captured_to:
        problems.append(f"captured_to {actual.captured_to!r} != {expected.captured_to!r}")
    if (actual.tag or "").casefold() != (expected.tag or "").casefold():
        problems.append(f"tag {actual.tag!r} != {expected.tag!r}")
    return problems


async def run(offline: bool) -> int:
    data = json.loads(EVAL_FILE.read_text(encoding="utf-8"))
    today = date.fromisoformat(data["today"])
    tags = list(data["tags"])
    cases: list[dict[str, Any]] = data["cases"]
    expected_drafts = [PhotoQueryDraft.model_validate(case["expected"]) for case in cases]

    if offline:
        parsers = [
            PhotoQueryParser(replay_model(expected), PhotoQueryResolver(OfflineGallery(tags)))
            for expected in expected_drafts
        ]
    else:
        settings = Settings()
        if not (settings.openai_api_key or "").strip():
            print("SKIP: OPENAI_API_KEY is not set; this eval needs a real model.")
            print("Set OPENAI_API_KEY (and optionally OPENAI_BASE_URL / CHAT_MODEL_NAME) and re-run,")
            print("or pass --offline to exercise the parser against a FunctionModel.")
            return 0
        model = build_chat_model(settings.chat_model_name, settings.openai_api_key, settings.openai_base_url)
        parser = PhotoQueryParser(model, PhotoQueryResolver(OfflineGallery(tags)))
        parsers = [parser] * len(cases)

    passed = 0
    for case, expected, parser in zip(cases, expected_drafts, parsers):
        draft = await parser.draft(USER_ID, case["query"], today)
        problems = differences(draft, expected)
        if problems:
            print(f"FAIL {case['query']!r}: " + "; ".join(problems))
        else:
            passed += 1

    total = len(cases)
    print(f"pass rate: {passed}/{total} ({100.0 * passed / total:.1f}%)")
    return 0 if passed == total else 1


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument(
        "--offline",
        action="store_true",
        help="replay the expected drafts through a FunctionModel; no OPENAI_API_KEY needed",
    )
    args = parser.parse_args()
    raise SystemExit(asyncio.run(run(args.offline)))


if __name__ == "__main__":
    main()
