"""Offline checks for the US2 image-intent eval assets and FunctionModel replay (T022)."""

from __future__ import annotations

from collections import Counter
from typing import Any

import pytest
from pydantic_ai.messages import ModelMessage, ModelResponse, TextPart, ToolCallPart, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, FunctionModel

import scripts.eval_image_intent as eval_image_intent
from scripts.eval_image_intent import EVAL_FILE, load_cases, run


def test_eval_assets_have_the_required_intent_coverage() -> None:
    cases = load_cases()
    counts = Counter(case["category"] for case in cases)

    assert EVAL_FILE.name == "image_intent_eval.json"
    assert counts == {"search": 20, "generation": 20, "unclear": 5, "tool_result": 3}
    assert sum(case["category"] == "search" and not case.get("matches", True) for case in cases) >= 5
    assert sum(case["category"] == "generation" and bool(case.get("person")) for case in cases) >= 2
    assert all(case.get("tool_result") for case in cases if case["category"] == "tool_result")


@pytest.mark.asyncio
async def test_offline_eval_replays_every_case_without_real_model_acceptance_claims(
    capsys: pytest.CaptureFixture[str],
) -> None:
    result = await run(offline=True)

    captured = capsys.readouterr().out
    assert result == 0, captured
    assert "OFFLINE FunctionModel replay" in captured
    assert "not real-model SC-001/SC-002 acceptance evidence" in captured
    assert "offline search safety: 20/20" in captured
    assert "offline generation wiring: 20/20" in captured
    assert "offline unclear intent: 5/5" in captured
    assert "offline tool-result intent: 3/3" in captured


@pytest.mark.asyncio
async def test_offline_eval_fails_when_a_search_generates(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    original_replay = eval_image_intent.replay_model

    def search_generates(case: dict[str, Any]) -> FunctionModel:
        if case["category"] != "search":
            return original_replay(case)

        def respond(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
            del info
            returned = any(
                isinstance(part, ToolReturnPart) for message in messages for part in message.parts
            )
            if not returned:
                return ModelResponse(
                    parts=[ToolCallPart(tool_name="generate_image", args={"prompt": "must not be generated"})]
                )
            return ModelResponse(parts=[TextPart("Generated instead of searching.")])

        return FunctionModel(respond)

    monkeypatch.setattr(eval_image_intent, "replay_model", search_generates)
    result = await run(offline=True)

    captured = capsys.readouterr().out
    assert result == 1
    assert "offline search safety: 0/20" in captured
    assert "offline rehearsal result: FAIL" in captured


@pytest.mark.asyncio
async def test_offline_eval_fails_when_generation_does_not_produce_an_image_or_proposal(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    original_replay = eval_image_intent.replay_model

    def generation_is_noop(case: dict[str, Any]) -> FunctionModel:
        if case["category"] != "generation":
            return original_replay(case)
        return FunctionModel(lambda messages, info: ModelResponse(parts=[TextPart("No image created.")]))

    monkeypatch.setattr(eval_image_intent, "replay_model", generation_is_noop)
    result = await run(offline=True)

    captured = capsys.readouterr().out
    assert result == 1
    assert "offline generation wiring: 0/20" in captured
    assert "offline rehearsal result: FAIL" in captured
