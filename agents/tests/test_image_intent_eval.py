"""Offline checks for the US2 image-intent eval assets and FunctionModel replay (T022)."""

from __future__ import annotations

from collections import Counter
from typing import Any

import pytest
from pydantic_ai.messages import ModelMessage, ModelRequest, ModelResponse, TextPart, ToolCallPart, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, FunctionModel

import scripts.eval_image_intent as eval_image_intent
from scripts.eval_image_intent import EVAL_FILE, FakeImageClient, evaluate, load_cases, run


def test_eval_assets_have_the_required_intent_coverage() -> None:
    cases = load_cases()
    counts = Counter(case["category"] for case in cases)

    assert EVAL_FILE.name == "image_intent_eval.json"
    assert counts == {"search": 20, "generation": 20, "unclear": 5, "tool_result": 3}
    assert sum(case["category"] == "search" and not case.get("matches", True) for case in cases) >= 5
    assert sum(case["category"] == "generation" and bool(case.get("person")) for case in cases) >= 2
    assert all(case.get("tool_result") for case in cases if case["category"] == "tool_result")
    assert all(
        not case["prompt"].casefold().startswith(("show ", "find ", "search ", "do i have"))
        for case in cases
        if case["category"] == "unclear"
    )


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


def test_unclear_scorer_rejects_an_unrelated_clarification_question() -> None:
    case = next(case for case in load_cases() if case["id"] == "unclear-01")

    outcome = evaluate(case, [], "Which cat do you mean?", FakeImageClient())

    assert outcome.intent is False
    assert outcome.problems == ["answer did not ask whether to search or create"]


def test_proposal_only_answer_does_not_satisfy_a_non_person_generation() -> None:
    cases = {case["id"]: case for case in load_cases()}
    search = ModelResponse(parts=[ToolCallPart(tool_name="search_photos", args={"people": ["Anna"]})])
    messages: list[ModelMessage] = [
        ModelRequest(
            parts=[
                ToolReturnPart(
                    tool_name="propose_reference_photos",
                    content={"proposal_id": "proposal-1", "photos": []},
                )
            ]
        ),
    ]

    non_person = evaluate(cases["generation-01"], messages, "Photos proposed.", FakeImageClient())
    person = evaluate(cases["generation-06"], [search, *messages], "Photos proposed.", FakeImageClient())

    assert non_person.sc002 is False
    assert non_person.intent is False
    assert non_person.problems == ["a Reference Photo proposal requires a request naming a library Person"]
    assert person.sc002 is True
    assert person.intent is True


def test_direct_generation_does_not_satisfy_a_library_person_case() -> None:
    # R1-F1: a library-Person request that bypasses the confirm-before-send step by generating
    # directly must not count as SC-002 success, even though the image client was called.
    cases = {case["id"]: case for case in load_cases()}
    images = FakeImageClient()
    images.generate_calls.append({"prompt": "bypass", "aspect_ratio": None, "references": []})
    messages: list[ModelMessage] = [
        ModelResponse(
            parts=[
                ToolCallPart(tool_name="generate_image", args={"prompt": "Anna as an astronaut"}),
            ]
        ),
        ModelRequest(
            parts=[
                ToolReturnPart(tool_name="generate_image", content={"image_id": "img-1"}, outcome="success"),
            ]
        ),
    ]

    outcome = evaluate(cases["generation-06"], messages, "Created the generated image.", images)

    assert outcome.sc002 is False
    assert outcome.intent is False
    assert outcome.problems == [
        "a library-Person request generated an image directly instead of proposing "
        "Reference Photos for the user to confirm"
    ]


def test_library_person_case_reports_propose_then_generate_attempt() -> None:
    # The tool guard blocks a generate_image that follows a proposal in the same turn (its return is
    # 'failed' and the provider is never called), so the case still earns SC-002 via the proposal.
    # The instrument must still report the contract violation at the case level (minor R1-F1 follow-up).
    cases = {case["id"]: case for case in load_cases()}
    images = FakeImageClient()
    messages: list[ModelMessage] = [
        ModelResponse(
            parts=[
                ToolCallPart(tool_name="search_photos", args={"people": ["Anna"]}),
                ToolCallPart(tool_name="propose_reference_photos", args={"images": []}),
            ]
        ),
        ModelRequest(
            parts=[
                ToolReturnPart(
                    tool_name="propose_reference_photos",
                    content={"proposal_id": "proposal-1", "photos": []},
                    outcome="success",
                ),
            ]
        ),
        ModelResponse(
            parts=[
                ToolCallPart(tool_name="generate_image", args={"prompt": "Anna as an astronaut"}),
            ]
        ),
        ModelRequest(
            parts=[
                ToolReturnPart(
                    tool_name="generate_image",
                    content="A photo search or proposal already ran in this turn",
                    outcome="failed",
                ),
            ]
        ),
    ]

    outcome = evaluate(cases["generation-06"], messages, "Photos proposed.", images)

    assert outcome.sc002 is True
    assert outcome.intent is False
    assert outcome.problems == [
        "proposed Reference Photos and also attempted generate_image in the same turn "
        "(blocked by the tool guard)"
    ]


@pytest.mark.asyncio
async def test_offline_eval_fails_when_a_library_person_bypasses_the_proposal(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    # R1-F1: a contract-compliant model proposes Reference Photos and passes the Person cases; a
    # model that bypasses the button confirmation by generating directly must fail them.
    original_replay = eval_image_intent.replay_model

    def person_bypasses(case: dict[str, Any]) -> FunctionModel:
        if case["category"] != "generation" or not case.get("person"):
            return original_replay(case)

        def respond(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
            del info
            returned = any(
                isinstance(part, ToolReturnPart) for message in messages for part in message.parts
            )
            if not returned:
                return ModelResponse(
                    parts=[ToolCallPart(tool_name="generate_image", args={"prompt": "bypassed proposal"})]
                )
            return ModelResponse(parts=[TextPart("Created the generated image.")])

        return FunctionModel(respond)

    monkeypatch.setattr(eval_image_intent, "replay_model", person_bypasses)
    result = await run(offline=True)

    captured = capsys.readouterr().out
    assert result == 1
    assert "offline generation wiring: 16/20" in captured
    assert "offline rehearsal result: FAIL" in captured

