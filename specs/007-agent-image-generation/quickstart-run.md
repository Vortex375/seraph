# Quickstart run

## WP09 (attempt 1)

Date: 2026-12-22

### D005 scope and open execution

No real chat-model or image-provider request was made. A fixed one-pixel Generated Image and a local fake WebDAV
Space were used instead. The real-chat-model US4-AS4 verbal-save evaluation remains **OPEN / NOT VERIFIABLE** by
decision D005; T038 remains open solely for that paid execution and its record. The prompt rule, its automated test,
the read-only tool surface and all non-paid Save checks below are complete.

### Implementation and automated evidence

- `agents/chat/prompts.py` and `contracts/agent-tools.md` now say that a verbal save request points to the Save button
  in the full-screen preview, lets the user choose the folder there, and never writes or claims to write through the
  agent. `test_with_a_model_the_tool_and_feature_specific_instructions_are_registered` failed before the rule and
  passes with it. The existing exact tool-registration test in `test_agent_factory.py` proves that the file tools are
  only `list_spaces`, `list_folder`, `search_files`, `file_info` and `read_file` (FR-022).
- `saveChatImage` now removes the path it just created when `statSize` does not confirm the uploaded byte count, so a
  failed verification leaves no unverified/partial copy and never reports success. The new regression test failed
  before this cleanup and passes after it.
- Focused agents run over `test_image_tools.py`, `test_image_store.py` and `test_agent_factory.py` — **37 passed**.
- `cd app/seraph_app && flutter test test/chat/chat_image_save_test.dart -r expanded` — **17 passed**. Coverage
  includes all three media-type names, same-size and conditional-PUT collisions, repeated copies, exact-size
  confirmation and cleanup, read-only failure, real-dialog cancellation, disabled Save during upload, direct-link
  metadata, and decoding the saved copy after the chat source is removed.
- `agents/tests/test_image_store.py::test_delete_session_leaves_a_saved_space_copy` passes: real
  `SessionService.delete_session` removes the chat's Generated Image while a fake saved Space copy remains byte for
  byte unchanged (US4-AS3).

### Quickstart §5 on Android and Chromium

The shared flow in `test/chat/chat_image_save_target_flow.dart` uses the real `ChatImageView` Save button, real
`FolderPickerDialog`, production `WebDavGalleryUploadBackend` and `FileService`. The Generated Image bytes, folder
listing and Space server are faked. The local server in `tool/wp09_fake_webdav_server.py` provides atomic conditional
PUT, PROPFIND sizes, GET, DELETE, a pre-existing collision, a read-only Space and a wrong-size Space. Saved files are
reopened through `FileService` GET and decoded with `precacheImage` on each target.

Start the non-paid server in one shell:

```bash
cd app/seraph_app
python3 tool/wp09_fake_webdav_server.py --host 0.0.0.0 --port 18080
```

Android (the emulator was launched with `QT_QPA_PLATFORM=xcb`):

```bash
export PATH=/home/vortex/Development/flutter/flutter/bin:/opt/android-sdk/platform-tools:$PATH
export QT_QPA_PLATFORM=xcb
adb -s emulator-5554 reverse tcp:18080 tcp:18080
cd app/seraph_app
flutter test integration_test/chat_image_save_test.dart -d emulator-5554 \
  --dart-define=WP09_SAVE_SERVER_URL=http://127.0.0.1:18080 \
  --dart-define=WP09_SAVE_TARGET=Android-emulator-5554 -r expanded
```

Result: **1 passed**. The run also built and installed `app-debug.apk` successfully.

Chromium web:

```bash
export PATH=/home/vortex/Development/flutter/flutter/bin:$PATH
export CHROME_EXECUTABLE=/usr/bin/chromium
cd app/seraph_app
flutter test --platform chrome test/chat/chat_image_save_web.dart \
  --dart-define=WP09_SAVE_SERVER_URL=http://127.0.0.1:18080 \
  --dart-define=WP09_SAVE_TARGET=Chromium-web --timeout 90s -r expanded
```

Result: **1 passed**. This Flutter version rejects `integration_test -d chrome`, so the web entry point uses the same
integration binding and the exact same shared flow from `test/`; it is not a reduced or separate assertion set.

On **both targets**, the final run proved:

1. Cancel in the real folder dialog does nothing. Picking `space-a/Photos` in that dialog saves the complete image;
   saving again creates ` (1)` and both copies reopen by GET+decode.
2. A pre-existing same-name file keeps its original bytes and the new copy uses ` (1)`. A wrong `statSize` shows no
   success and removes the unverified file. A read-only Space shows its reason and creates no file.
3. After the fake chat source is made unavailable, both saved copies still reopen. The separate real
   `SessionService.delete_session` test above covers actual chat-row deletion with a fake saved copy. No dev-stack UI
   chat-deletion walkthrough was run.
4. The verbal-save prompt rule is tested automatically. Its real-chat-model execution is **not run** on either target,
   as D005 requires.

This is target-specific evidence against a local fake WebDAV Space, not a claim that the full paid dev-stack
quickstart was run.

### Build gates and skipped/failing tests

- `cd agents && uv run --python 3.12 ruff check .` — passed. `uv run --python 3.12 mypy .` — **98 source files, no
  issues**.
- Full agents suite used isolated PostgreSQL/NATS/MongoDB containers on ports 55432/54222/57017, no agents-api and no
  `OPENAI_API_KEY`. Unfiltered: **292 passed, 8 skipped, 1 failed**. The failure is the base-identical Avro `EOFError`
  in `tests/test_fileprovider_client_integration.py::test_basic_operations`, also recorded in WP08; no file-provider
  code changed in WP09. With only that test deselected: **292 passed, 8 skipped, 1 deselected**.
- The eight skips are three docker API tests because `127.0.0.1:58000` intentionally has no agents-api; two docker
  end-to-end tests and two ingestion tests because `OPENAI_API_KEY` is intentionally unset; and one reference-photo
  integration test because the required Spaces responders are absent. These skips are not passes.
- `cd app/seraph_app && flutter analyze` — **no issues**. `flutter test` — **916 passed**.
  `flutter build web --release --base-href=/app/` — passed. The build emitted a non-blocking Wasm dry-run warning for
  `get_storage`'s `dart:html` import; the requested JavaScript release build succeeded.
- No Go file and nothing under `android/` changed.

### Requirement verdict

| Requirement | Verdict | Evidence |
|---|---|---|
| FR-021 | **MET** (non-paid prescribed method) | Real Save button/backend on Android and Chromium; chosen folder, exact-size confirmation, no-overwrite, cleanup, read-only and cancel checks. |
| FR-022 | **MET** | Exact agent tool-registration test exposes read-only file tools only; verbal-save rule forbids agent writes. |
| US4-AS1 | **MET** | Complete bytes saved to the picked folder and location shown only after size confirmation on both targets. |
| US4-AS2 | **MET** | Same-name original remains byte for byte unchanged; suffix copies coexist on both targets and in unit tests. |
| US4-AS3 | **MET** (prescribed fake-copy method) | Real chat deletion leaves the fake saved copy unchanged; saved copies reopen after source removal on both targets. |
| US4-AS4 | **NOT VERIFIABLE** (real-model portion) | Prompt rule and no-write tool surface are tested; real-chat-model verbal-save behavior is postponed by D005. |
| SC-008 | **MET** (prescribed fake-backend/target method) | Saved copies reopen by GET+decode from their chosen folders and collision originals are never replaced. |
| `contracts/app.md` | **MET** (non-paid checks) | Folder dialog, naming/collisions, conditional create, size confirmation, messages, read-only and cancel behavior covered. |
| `contracts/agent-tools.md` | **MET** for rule/wiring; real-model behavior **OPEN** | Contract and prompt updated and tested; no paid verbal-save evaluation claimed. |

## WP08 (attempt 1)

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
