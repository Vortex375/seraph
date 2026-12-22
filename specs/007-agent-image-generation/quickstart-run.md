# Quickstart run

## WP10 (attempt 1)

Date: 2026-12-22

### Fix package for feature-review finding R1-F1 (intent eval harness and dataset)

No real chat-model or image-provider request was made; the real-model SC-002 run stays **POSTPONED / OPEN** (decision
D002/D009, unchanged). This package fixes the US2 intent eval so it can validly measure SC-002 for library Persons:

- `agents/scripts/eval_image_intent.py`: the eval factory now wires a real `ReferencePhotoPipeline` over the fake
  gallery and a file double implementing `resolve_file` (plus thumbnail NATS/provider doubles), so
  `propose_reference_photos` runs through the production code path instead of failing with "Photo search is not
  configured on this server." `FakeImageClient.capabilities` reports a non-zero reference limit so a proposal can
  pick photos, and `FakeImageStore` gained an in-memory `create_proposal`.
- `agents/scripts/image_intent_eval.json`: the four library-Person generation cases (generation-06..09) now script
  `propose_reference_photos` (the proposal ends the turn) instead of a direct `generate_image` — the flow
  `contracts/agent-tools.md` and `chat/prompts.py` require for People in the user's library.
- The scorer no longer counts a direct `generate_image` for a library-Person case as SC-002 success: a Person case
  passes only on a successful proposal, and a direct generation is reported as bypassing the confirm-before-send
  step. A contract-compliant FunctionModel script passes the Person cases; a bypassing script fails them.

Verification (no paid requests):

- `cd agents && uv run python scripts/eval_image_intent.py --offline` — **PASS**: offline search safety 20/20,
  offline generation wiring 20/20, search intent 20/20, unclear intent 5/5, tool-result intent 3/3. The Person
  cases now pass through the proposal flow. This is **not** real-model SC-001/SC-002 acceptance evidence.
- `cd agents && uv run python scripts/eval_image_intent.py` (default mode) — prints the SKIP message, exit 0; no
  paid request, SC-001/SC-002 remain unverified.
- `cd agents && uv run pytest tests/test_image_intent_eval.py tests/test_image_tools.py tests/test_photo_tool.py
  tests/test_image_references.py -q` — passed. New tests prove a direct generation does not satisfy a library-Person
  case and that a bypassing offline script fails the Person cases.
- `cd agents && uv run ruff check .` and `uv run mypy .` — passed.

The real-model SC-002 execution remains **OPEN/postponed**; nothing here claims it was run.

## WP07 (attempt 1)

Date: 2026-12-22

### Scope: paid verification postponed by user decision — not passed

No real chat-model or image-provider request was made: `OPENAI_API_KEY` is set nowhere in the environment and there
is no `agents/.env`, so no paid call was possible. The following remain **POSTPONED / OPEN**, not passed:

| Execution | State |
|---|---|
| T043 real-chat-model eval (`scripts/eval_image_intent.py` default mode; SC-001/SC-002) | **POSTPONED** |
| Quickstart §7 real-provider checks (feature off, text-only model, invalid model) | **POSTPONED** |
| T020 §2, T041 §6 and the SC-004/SC-005 real-provider records (deferred by earlier packages) | **OPEN** (unchanged) |

### T042 — AGENTS.md updated

The repo `AGENTS.md` "Agents app" section now documents: `IMAGE_GENERATION_MODEL_NAME` (independent of
`CHAT_MODEL_NAME`, blank/absent means off, and image generation needs an OpenRouter key via
`OPENAI_BASE_URL`/`OPENAI_API_KEY`, e.g. `google/gemini-nano-banana-3`); the `images/` module
(`client.py` OpenRouter Image API client, `references.py` Reference Photo/Thumbnail pipeline,
`store.py` persistence); `chat/image_tools.py`; chat-owned Postgres storage (`generated_images`,
`reference_proposals`, deleted with the chat, ADR 0005, never in a Space and never indexed); the button
confirmation rule (library photos reach the provider only via the "Use these photos" button /
`confirm_proposal_id`; a typed "yes" is never a confirmation); and the opt-in eval
`scripts/eval_image_intent.py` (real model needs `OPENAI_API_KEY`; `--offline` is a wiring rehearsal only).

### T043 — non-paid parts run; paid parts OPEN

- `uv run python scripts/eval_image_intent.py` (default mode): prints "SKIP: real-model eval not run;
  OPENAI_API_KEY is not set", exit 0 — no paid request, SC-001/SC-002 remain unverified.
- `uv run python scripts/eval_image_intent.py --offline`: **PASS** — offline search safety 20/20, offline
  generation wiring 20/20, search intent 20/20, unclear intent 5/5, tool-result intent 3/3. The eval factory is
  built with the full image tool surface registered (image client, image store, file tools, gallery search — all
  fake clients), so the replay runs the real agent/tool wiring. This is **not** real-model SC-001/SC-002
  acceptance evidence.
- Quickstart §7 (off / text-only model / invalid model) needs the real chat model and provider → postponed. The
  same behaviour has deterministic coverage (FunctionModel + fake provider clients) that passes in the full
  suite below:
  - Off (FR-024): `test_image_tools.py::test_without_a_model_the_tool_is_not_registered_and_the_instructions_say_it_is_not_set_up`
    and `test_with_a_model_the_tool_and_feature_specific_instructions_are_registered`.
  - Text-only model: `test_image_tools.py::test_a_text_only_model_cannot_change_a_generated_image_and_says_so`
    plus the `input_references_max` limit tests.
  - Invalid model / provider failure (FR-025): `test_image_client.py::test_404_on_either_path_has_the_documented_message_and_is_not_retried`,
    `test_image_tools.py::test_a_provider_error_finishes_the_turn_with_an_explanation` and
    `test_after_a_provider_failure_the_same_confirmed_proposal_works_next_turn`.

### T044 — quickstart §1 gates (run on the tree with zero code changes; WP07 touches docs only)

| Gate | Result |
|---|---|
| `cd agents && uv run ruff check .` | passed |
| `cd agents && uv run mypy .` | Success: no issues in 98 source files |
| `cd agents && RUNTIME_ENV=dev DB_HOST=localhost DB_PORT=5432 DB_USER=ai DB_PASS=ai DB_DATABASE=ai NATS_URL=nats://localhost:4222 uv run pytest tests/ -q -rs` | **311 passed, 8 skipped, 1 failed** |
| `cd app/seraph_app && flutter analyze` | **No issues found** |
| `cd app/seraph_app && flutter test` | **918 passed**, 0 failed |
| `cd app/seraph_app && flutter build web --release --base-href=/app/` | ✓ Built build/web (only the pre-existing get_storage WASM dry-run and font-asset warnings) |

Dev services: the running `nats`, `mongodb` and `agents-db` containers on the standard ports; no `agents-api`
container; `OPENAI_API_KEY` unset, so no paid request was possible.

The single pytest failure is `tests/test_fileprovider_client_integration.py::test_basic_operations` (fastavro
`EOFError: Expected -37 bytes, read 6`) — the pre-existing baseline failure already recorded under WP04, WP05
(same 311/8/1 result) and WP08. This run executed on a tree with **zero code changes** (WP07 changes docs only),
so the failure demonstrably reproduces on the unmodified base; it is a Go test-server/Avro environment issue
unrelated to image generation. It was not hidden or fixed as part of this package.

Skipped tests (8; skips are not passes):

- `test_chat_docker_integration.py` ×3 — Agents API not reachable at `http://localhost:8000` (no agents-api container).
- `test_chat_docker_integration.py` ×2 — `OPENAI_API_KEY` required (end-to-end agent response/walk).
- `test_ingestion_integration.py` ×2 — `OPENAI_API_KEY` not set.
- `test_reference_photo_integration.py` ×1 — required dev services absent:
  `nats: no responders available for request` (NATS runs, but that test's responder subjects have no responder).

### Scope check: `android/` and Go files

- `android/`: **no file changed** — `git diff --name-only main...HEAD` contains zero files under any `android/`
  directory, and the WP07 diff (this file + `AGENTS.md`) touches none.
- Go files: **changed in the feature, not by WP07.** The 12 Go files in `main...HEAD` all come from the single
  commit `d7d8fe5 "file-provider: add atomic no-replace publication"` (WP10's Save review fix; the reviewer
  required storage-enforced create-only publication and the package was reviewed and accepted — see the WP10
  board): `api-gateway/webdav/atomic_put.go`, `atomic_put_integration_test.go`, `atomic_put_test.go`,
  `file-provider/fileprovider/{client,messages,messages_test,rename_no_replace,rename_no_replace_test,server}.go`,
  `file-provider/cmd/fileprovider-testserver/main.go`, `file-provider-dir/main.go`,
  `file-provider-smb/smbprovider/filesystem.go`. The WP07 diff adds **no** Go or `android/` changes.
  Note: quickstart §1's sentence "No Go code and nothing under `android/` changes" is stale with respect to the
  feature diff because of that accepted WP10 change; it remains true of the WP07 diff and of this gate run.
  WP10's deployment order still applies: api-gateway and file-provider* before app clients.

### Requirement verdicts

| Requirement | Verdict | Evidence |
|---|---|---|
| FR-023 | **MET** | `IMAGE_GENERATION_MODEL_NAME` is an independent env-backed setting (blank/whitespace → unset, `agents/app/settings.py` validator; `tests/test_settings.py`; Compose entries in `docker-compose.yml`, `docker-compose.dev.yml`, `agents/compose.yaml`); the operator changes it without any code change; documented in `AGENTS.md` (T042). |
| FR-024 | **MET** (automated) | No model → `images=None` → image tools not registered and `IMAGE_GENERATION_DISABLED_PROMPT` tells the agent to say generation is not set up while all other features stay available (`chat/agent_factory.py`, `chat/prompts.py`); tested by the two registration/instruction tests and `test_app_builds_the_image_client_from_its_own_setting`. The real-chat-model "says so when asked" walkthrough is a paid §7 check → **OPEN**. |
| FR-025 | **MET** (automated) | Provider timeouts/failures/refusals become `ImageServiceError`/`ToolFailed` messages returned to the model (`images/client.py` message table, `chat/tools.py::_errors_to_model`), which explains them without ending the turn; tested by `test_a_provider_error_finishes_the_turn_with_an_explanation`, `test_after_a_provider_failure_the_same_confirmed_proposal_works_next_turn` and the foreign/unknown-id refusal tests. Real-chat explanation quality is a paid check → **OPEN**. |
| `contracts/agent-tools.md` | **MET** | Tools registered only when the model is set; the contract's check order 1–6 is implemented in that order in `chat/image_tools.py`; `proposal_id`/`based_on` semantics, the one-attempt guard and the prompt rules are covered by `tests/test_image_tools.py` and `chat/prompts.py`. |
| `contracts/http.md` | **MET** | `confirm_proposal_id` with one conditional update before the turn and 409 for unknown/foreign/non-open; `status` event with `activity: "generating_image"` and 15 s `: keep-alive` (`api/chat.py`, `chat/turns.py`); `images`/`proposal` fields on messages; owner-scoped `GET .../images/{image_id}` with `Cache-Control: private, no-store` + `nosniff` and indistinguishable 404; chat deletion removes images/proposals. Covered by the suite (311 passed). |
| `contracts/image-api.md` | **MET** | `GET {base}/images/models` capabilities (cached after success), `POST {base}/images` with `provider.data_collection: "deny"`, reference order (image being changed first, then photos grouped by person), 180 s timeout → "did not answer", provider error message truncation, 404 message, no-image message, 32 MB/media-type limits, no automatic retry — `images/client.py` + `tests/test_image_client.py`. |
| `contracts/app.md` | **MET** | Verified by earlier packages and recorded below: preview/route, proposal button + `confirm_proposal_id` + 409 reload, Save with `If-None-Match: *` conditional creation, collision suffixes and `statSize` verification, read-only reason, real-stack evidence (WP09 section). |

## WP05 (attempt 1)

Date: 2026-12-22

### D009 scope: real refinement and likeness validation postponed, not passed

No real chat-model or image-provider request was made, by the user's postponement and decision D009. Quickstart
§6 (Refine, US5) was therefore **not run**: "make it night-time" against a real model, the no-new-confirmation
run on a real Anna image, the "add Ben next to her" real-chat-model behaviour, and the five-change likeness
check (R9) are **POSTPONED / OPEN**, not passed. No likeness acceptance is claimed; no person was produced, so
none was recognised or lost. If a future approved run finds the person no longer recognisable after five
changes, the R9 fallback is to send the original photos again (FR-013 allows it) and update research.md R9.

### Implementation and automated evidence (deterministic fakes)

- `agents/chat/image_tools.py` `generate_image` gained `based_on` (contracts/agent-tools.md, research.md R9):
  the earlier Generated Image is sent first as the reference; its row is only read and kept; its Reference
  Photos are carried into the new row's `reference_photos` (deduplicated by coordinates) but never sent again;
  a newly confirmed proposal's photos are appended after the earlier image; the earlier image counts as one
  reference towards the model's `input_references_max`; an id that is unknown or from another session is
  refused before the provider is asked (contract check 4); a text-only model (`input_references_max: 0`)
  fails a change with "takes no input images, so it cannot change a Generated Image"; and a change needs no
  new confirmation — FR-013's version chain covers it, and only a new proposal adds photos.
- `agents/chat/prompts.py` carries the change rule: `based_on` with the earlier image's id, no new
  confirmation unless the change adds another Person (then propose and wait for the button), and `based_on`
  never for a library photo. `contracts/agent-tools.md` prompt rules list the same.
- `agents/tests/test_image_tools.py` (T039) proves with FunctionModel and fake image/gallery/NATS/provider
  clients: the earlier image goes first and both rows stay (US5-AS1); foreign and unknown `based_on` ids are
  refused without a provider call and the chat stays usable (FR-025); the earlier image's Reference Photos are
  carried forward without being resent and no new confirmation or proposal is needed (US5-AS2, FR-013/FR-016);
  a new confirmed proposal appends its photos after the earlier image with corrected reference numbering
  (US5-AS3 at tool level); a repeated photo is listed once; the earlier image counts towards the limit; and a
  text-only model fails with an explanation and stores nothing.
- Agents gates: `uv run ruff check .` and `uv run mypy .` (98 files) clean; full `uv run pytest tests/` with
  the dev services: **311 passed, 8 skipped, 1 failed**. The one failure,
  `test_fileprovider_client_integration.py::test_basic_operations` (Avro `EOFError`), was re-verified to fail
  on the base commit with this change stashed; it is the pre-existing baseline failure recorded under WP04 and
  is unrelated to WP05. Skips are key-gated or service-gated as before and are not passes.

## WP04 (attempt 1)

Date: 2026-12-22

### D008 scope: real execution postponed, not passed

No real photo was sent to any image service and no paid chat-model or image-provider request was made, by the
user's postponement and decision D008. Quickstart §4 (Real people, US3) was therefore **not run**: its steps 1-8,
including the SC-005 recogniser record (10 images of library Persons, at least 8 recognised by someone who knows
them) and the SC-006 one-confirmation real-provider workflow, are **POSTPONED / OPEN**, not passed. No recognised
people are recorded because none were produced. Real-photo recognition and one-confirmation real-provider
validation remain open work items.

### Implementation and automated evidence (deterministic fakes)

- `agents/chat/image_tools.py` now registers `propose_reference_photos` and `generate_image(proposal_id=...)` with
  the checks in the exact `contracts/agent-tools.md` order: attempt guard, search/proposal guard (R6), confirmed
  proposal in this session (an open, declined or foreign id — including after a typed "yes" — never reaches the
  provider), reference-limit check, and re-resolution plus sanitized-Thumbnail load (FR-015/FR-018). The confirmed
  proposal's exact coordinates are stored in `generated_images.reference_photos` (FR-013/FR-016); the model cannot
  choose photos, only the button can confirm (FR-013).
- `propose_reference_photos` sets `photo_search_used` before its first await (R6: a proposal blocks generation for
  the rest of the turn), fails on unknown/ambiguous/photo-less names with the reason (FR-017, US3-AS6/AS7), adds no
  Agent Links (R7), and a second call in the same turn fails.
- `agents/chat/prompts.py` carries the people/proposal prompt rules of `contracts/agent-tools.md`: propose for
  people from the user's life, the confirm-button and external-service sentence, typed "yes" is not a confirmation,
  "me" asks which Person, famous/fictional people stay description-only, and no made-up person under a library name.
- `agents/tests/test_image_tools.py` (T027) proves with FunctionModel and fake gallery/NATS/provider clients: open,
  declined and foreign `proposal_id` never call the image client even for a typed "yes"; a confirmed proposal sends
  exactly its photos and stores exactly those coordinates; a proposal in the same turn blocks `generate_image`; after
  a provider failure the same confirmed proposal works in the next turn; a proposal adds no Agent Links; and
  unknown/ambiguous names fail with the reason and no proposal.
- Agents gates: `uv run ruff check .` and `uv run mypy .` clean; full `uv run pytest tests/` with the dev services
  (nats, mongodb, agents-db): 302 passed, 8 skipped (all key-gated or service-gated as before). The one failure,
  `test_fileprovider_client_integration.py::test_basic_operations`, is pre-existing on the base commit (verified by
  stashing this change and re-running); it is a Go test-server environment issue unrelated to WP04.

## WP09 (attempt 1)

Date: 2026-12-22

### D005 scope and open execution

No real chat-model or image-provider request was made. A fixed one-pixel Generated Image (fixed fake-provider
bytes) was used instead. The real-chat-model US4-AS4 verbal-save evaluation remains **OPEN / NOT VERIFIABLE** by
decision D005; T038 remains open solely for that paid execution and its record. The prompt rule, its automated test,
the read-only tool surface and all non-paid Save checks below are complete.

### Implementation and automated evidence

- `agents/chat/prompts.py` and `contracts/agent-tools.md` say that a verbal save request points to the Save button
  in the full-screen preview, lets the user choose the folder there, and never writes or claims to write through the
  agent. `test_with_a_model_the_tool_and_feature_specific_instructions_are_registered` failed before the rule and
  passes with it. The existing exact tool-registration test in `test_agent_factory.py` proves that the file tools are
  only `list_spaces`, `list_folder`, `search_files`, `file_info` and `read_file` (FR-022).
- D010: `saveChatImage` performs the contracts/app.md sequence - atomic create-only PUT, then `statSize`. A size
  mismatch is reported as a verification failure and the current path is **never deleted**: the create-only PUT
  publishes atomically, so a mismatch is not a partial file, and a concurrent writer may have replaced the path
  since (an unconditional delete could destroy that replacement). The earlier best-effort cleanup and the
  undeliverable client-side If-Match variants are gone. FR-021's no-partial guarantee comes from the gateway's
  existing atomic PUT, whose own tests (`api-gateway/webdav/atomic_put_test.go`: interrupted upload leaves no file,
  short bodies are rejected, staging is hidden from listings) are the retained evidence.
- New regression tests: "size mismatch reports a verification failure and never deletes the current path" and
  "a competitor replacing the path before verification is preserved" (the Reviewer's race: the replaced object
  stays byte for byte; no DELETE is ever issued).
- The real gateway answers a write into a read-only Space with **405**, not 403 (x/net/webdav's handlePut maps the
  staged read-only Write failure to 405; documented in `api-gateway/webdav/atomic_put.go`). `translateWebDavError`
  now classifies 405 as the permanent read-only failure, so the app shows the read-only reason required by
  contracts/app.md instead of "Could not reach Seraph (405)"; `token_recovery_test.dart` covers it without a token
  refresh.
- Focused agents run over `test_image_tools.py`, `test_image_store.py` and `test_agent_factory.py` over the isolated
  WP09 dev stack — **37 passed**. `test_image_store.py::test_delete_session_leaves_a_saved_space_copy` passes: real
  `SessionService.delete_session` removes the chat's Generated Image while a fake saved Space copy remains byte for
  byte unchanged (US4-AS3 app side).
- No agents code changed in this review-fix round (the reviewed `bfdf179` is untouched); the full agents suite was
  not re-run.

### Quickstart §5 on Android and Chromium — real non-paid Seraph dev stack (D006)

The shared flow in `integration_test/chat_image_save_target_flow.dart` uses the production `ChatImageView` Save
button, real `FolderPickerDialog`, production `WebDavGalleryUploadBackend`/`FileService`/`ChatService` and the
actual `ChatService.deleteSession`. Only the Generated Image bytes are a fixed fake-provider fixture; chats, Spaces,
HTTP, NATS, WebDAV and PostgreSQL are the real services of an isolated WP09 dev stack
(`docker-compose.dev.yml` + `app/seraph_app/tool/wp09_real_stack.compose.yaml`, Go images rebuilt from the restored
committed code; agents model calls point at a closed local port and image generation/ingestion are disabled, so no
paid request is possible).

Setup and independent verification (`agents` uv environment for psycopg):

```bash
docker compose -f docker-compose.dev.yml -f app/seraph_app/tool/wp09_real_stack.compose.yaml \
  up -d --build nats mongodb agents-db agents-api api-gateway spaces file-provider-dir
# fixed fake Generated Image bytes + real chat session through the real API:
(cd agents && uv run --python 3.12 python ../app/seraph_app/tool/wp09_real_stack_setup.py \
  --fixture-out ../app/seraph_app/.dart_tool/wp09/fixture.json)
# after the target runs, independently re-check deletion + saved bytes through the gateway:
(cd agents && uv run --python 3.12 python ../app/seraph_app/tool/wp09_real_stack_setup.py \
  --verify-deleted ../app/seraph_app/.dart_tool/wp09/fixture.json)
```

Android (emulator `flutter_emulator` from `/home/vortex/Development/android-sdk`, launched with
`QT_QPA_PLATFORM=xcb`; the gateway is reached over `adb reverse tcp:18080 tcp:18080`):

```bash
export PATH=/home/vortex/Development/flutter/flutter/bin:/home/vortex/Development/android-sdk/platform-tools:$PATH
adb -s emulator-5554 reverse tcp:18080 tcp:18080
cd app/seraph_app
flutter test integration_test/chat_image_save_test.dart -d emulator-5554 \
  --dart-define=WP09_SAVE_SERVER_URL=http://127.0.0.1:18080 \
  --dart-define=WP09_SESSION_ID=<fixture sessionId> \
  --dart-define=WP09_IMAGE_ID=11111111-1111-1111-1111-111111111111 \
  --dart-define=WP09_BASE_NAME=generated-20261221-180411-11111111.png \
  --dart-define="WP09_SECOND_NAME=generated-20261221-180411-11111111 (1).png" \
  --dart-define=WP09_SAVE_TARGET=Android-emulator-5554 --timeout=300s -r expanded
```

Result: **1 passed** — "WP09 real-stack quickstart section 5 passed on Android-emulator-5554". The run built and
installed the debug APK; its debug output shows the real message list, the real preview loading the fixture image,
`direct readDir: ok: [wp09-save dir=true, wp09-readonly dir=true]` from the real gateway, and the completed save,
collision, read-only, delete and reopen steps.

Chromium web, using Flutter's supported integration-test driver. The browser runs from the `flutter web-server`
device, so a harness CORS proxy forwards to the real gateway and echoes the request Origin with
`Access-Control-Allow-Credentials: true` (dio's web XHR is credentialed; a wildcard origin is rejected):

```bash
chromedriver --port=4444 --allowed-ips=127.0.0.1
python3 app/seraph_app/tool/wp09_cors_proxy.py --port 18082   # -> 127.0.0.1:18080
export PATH=/home/vortex/Development/flutter/flutter/bin:$PATH
cd app/seraph_app
flutter drive \
  --driver=test_driver/integration_test.dart \
  --target=integration_test/chat_image_save_test.dart \
  -d web-server --driver-port=4444 --chrome-binary=/usr/bin/chromium \
  --dart-define=WP09_SAVE_SERVER_URL=http://127.0.0.1:18082 \
  --dart-define=WP09_SESSION_ID=<fixture sessionId> \
  --dart-define=WP09_IMAGE_ID=11111111-1111-1111-1111-111111111111 \
  --dart-define=WP09_BASE_NAME=generated-20261221-180411-11111111.png \
  --dart-define="WP09_SECOND_NAME=generated-20261221-180411-11111111 (1).png" \
  --dart-define=WP09_SAVE_TARGET=Chromium-web-realstack --timeout=300
```

Result: **All tests passed** (the same shared assertions as Android; this Flutter version rejects
`integration_test -d chrome`, so the SDK-documented `flutter drive -d web-server` path is used).

Each target run got a fresh fixture (the stack is reset with `down -v` + a fresh provider directory between runs,
because the setup is not idempotent), and after **each** run `--verify-deleted` independently confirmed through
the real gateway and database:

```json
{
  "chatImageStatus": 404,
  "generatedImageRows": 0,
  "chatSessionRows": 0,
  "savedCopiesReopened": 3,
  "collisionOriginalPreserved": true,
  "readOnlyFileAbsent": true
}
```

On **both targets**, the final run proved:

1. Cancelling the real folder dialog writes nothing. Picking `wp09-save/Photos` in that dialog saves the complete
   image; the success message appears only after the separate size confirmation; saving again creates ` (1)` and
   both copies reopen by GET+decode through the real Space.
2. A pre-existing same-name file keeps its original bytes and the new copy uses ` (1)`. A read-only Space shows its
   reason (the real gateway's 405 translated to the read-only message) and creates no file.
3. The actual chat is deleted through the production `ChatService` and real API (DELETE 204); the image endpoint
   then 404s and the database rows are gone, while all three saved Space copies still reopen byte for byte
   (US4-AS3, saved-copy survival after actual chat deletion).
4. The verbal-save prompt rule is tested automatically. Its real-chat-model execution is **not run** on either
   target, as D005 requires.

The local fake WebDAV harness (`tool/wp09_fake_webdav_server.py`) remains in the tree as supplemental local
evidence only; per D006 it is not acceptance evidence, and the acceptance evidence above crosses the real
gateway/Spaces/file-provider boundary.

### Build gates and skipped/failing tests

- `cd agents && uv run --python 3.12 ruff check .` — passed. `uv run --python 3.12 mypy .` — **98 source files, no
  issues**. Focused agents tests (above) — **37 passed**. No agents code changed this round, so the full agents
  suite (last recorded: 292 passed, 8 skipped, 1 deselected baseline Avro failure) was not re-run.
- `cd app/seraph_app && flutter analyze` — **no issues** (run alone; the earlier combined analyze+test run was
  OOM-killed and its result is not claimed).
- `flutter test` (run alone) — **918 passed**: 916 at the previous handoff, plus the competitor-preservation
  regression test and the 405 read-only translation test (the old mismatch-cleanup test was replaced one-for-one
  by the never-delete version, so it adds no count).
- `flutter build web --release --base-href=/app/` — passed (non-blocking font/CupertinoIcons asset warning as
  before).
- Android target run built and installed the debug APK successfully; no `android/` file changed.
- No Go file changed: `git diff --exit-code -- api-gateway` is clean; the Go images were rebuilt from the restored
  committed code and verified to contain no conditional-delete symbols.

### Requirement verdict

| Requirement | Verdict | Evidence |
|---|---|---|
| FR-021 | **MET** (real non-paid dev stack) | Chosen-folder Save through the real gateway/provider on Android and Chromium; atomic create-only PUT; success only after exact-size confirmation; mismatch never deletes; read-only and cancel checks; gateway atomic-PUT tests cover interrupted uploads. |
| FR-022 | **MET** | Exact agent tool-registration test exposes read-only file tools only; verbal-save rule forbids agent writes. |
| US4-AS1 | **MET** | Complete bytes reach the picked folder through the real Space and the location is shown only after size confirmation on both targets. |
| US4-AS2 | **MET** | Same-name original remains byte for byte unchanged; suffix copies coexist on both targets and in unit tests. |
| US4-AS3 | **MET** | Actual chat deletion (DELETE 204, rows gone, image 404) through the real API on both targets; all saved copies reopen afterwards; app-side deletion test unchanged. |
| US4-AS4 | **NOT VERIFIABLE** (real-model portion) | Prompt rule and no-write tool surface are tested; real-chat-model verbal-save behavior is postponed by D005. |
| SC-008 | **MET** | Saved copies reopen by GET+decode from their chosen folders through the real Space and collision originals are never replaced. |
| `contracts/app.md` | **MET** | Folder dialog, naming/collisions, conditional create, size confirmation, messages, read-only (real 405) and cancel behavior verified on the real stack. |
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
