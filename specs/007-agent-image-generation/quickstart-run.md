# Quickstart run — WP08 (attempt 1)

Date: 2026-12-22

## Decision D002: paid verification postponed

No real chat-model or image-provider request was made in this package. The following executions remain **open**, not
passed:

| Execution | State | Evidence / reason |
|---|---|---|
| T020, quickstart §2 on the dev stack | **POSTPONED** | Paid real chat/image requests require the user's approval. No dev-stack generation, persistence, preview, orientation, ownership or deletion walkthrough was run. |
| T022, real-chat-model intent eval | **POSTPONED** | `agents/scripts/eval_image_intent.py` and its 48-case dataset are implemented, but the real-model execution was not run. |
| T024, real-model wording adjustment | **POSTPONED** | The explicit-request, unclear-request and tool-result rules are implemented. They were checked with FunctionModel only; no claim is made that real-model SC-001/SC-002 thresholds are met. |
| SC-001 (20 search requests) | **OPEN** | Real chat model not run. The offline rehearsal is wiring evidence only. |
| SC-002 (20 generation requests) | **OPEN** | Real chat model not run. The offline rehearsal is wiring evidence only. |
| SC-004 (90% within 60 seconds) | **OPEN** | No real image requests or latency measurements were made. |
| Paid US1/US2 quickstart acceptance | **OPEN** | The real-model portions of quickstart §2 and §3 were not executed. |

If the provider rejects `data_collection: deny` during a future approved T020 run, stop and let the user decide under
research.md R12.

## Non-paid checks run

- `cd agents && uv run --python 3.12 pytest tests/test_image_tools.py tests/test_image_intent_eval.py tests/test_photo_tool.py -v`
  — 27 passed. The T021 cases prove that search hits, no hits and a search error each refuse `generate_image` for that
  turn without calling the image client; a fresh turn can generate. Eval tests also prove that missed search-safety and
  generation intent make the offline eval exit non-zero.
- `cd agents && uv run --python 3.12 pytest tests/test_image_intent_eval.py -v` — 6 passed. The assets contain 20 search
  cases (8 without matches), 20 generation cases (4 naming a library Person), 5 genuinely unclear cases and 3 tool-result
  cases. Regression tests reject unrelated clarification questions and proposal-only answers to non-person requests.
- `cd agents && uv run --python 3.12 python scripts/eval_image_intent.py --offline` — offline rehearsal passed 20/20
  search-safety, 20/20 generation-wiring, 20/20 search-intent, 5/5 unclear-intent and 3/3 tool-result-intent checks.
  This is **not** real-model SC-001/SC-002 acceptance evidence.
- `cd agents && uv run --python 3.12 ruff check .` — passed. `uv run --python 3.12 mypy .` — 95 source files, no issues.
- `cd app/seraph_app && flutter test test/chat/chat_image_view_test.dart` — 5 passed, including a real two-pointer pinch
  that increases the transformation scale and a drag that changes translation while preserving scale (US1-AS6/FR-002a).
- `cd app/seraph_app && flutter analyze` — no issues. `flutter test` — **915 passed**.
  `flutter build web --release --base-href=/app/` — passed. Only the preview widget test changed; production app code did not.

Review cycle 1 also replaced the contract-contradictory unclear-02 prompt, required clarification to offer both search
and creation, limited proposal-only SC-002 credit to requests naming a library Person, and removed generation-10's
unrequested aspect ratio.

## Full agents suite and skipped tests

The full suite was run with isolated Postgres/NATS/MongoDB containers on alternate ports, no agents-api container and
no `OPENAI_API_KEY`, so no paid request was possible:

- Unfiltered: **259 passed, 7 skipped, 1 failed**.
- With only `tests/test_fileprovider_client_integration.py::test_basic_operations` deselected: **259 passed, 7 skipped,
  1 deselected**.
- The failure is an Avro `EOFError` in the base-identical file-provider integration test. It also fails in isolation on
  Python 3.12 and 3.13. No file-provider or Python Avro client file changed in WP08; this unrelated baseline failure was
  not hidden or fixed as part of this package.
- Skips: three docker API tests because `http://127.0.0.1:58000` intentionally has no agents-api; two docker end-to-end
  tests and two ingestion integration tests because `OPENAI_API_KEY` is intentionally unset. These skips are not passes.
