---

description: "Task list for Image Generation in the Seraph Agent"
---

# Tasks: Image Generation in the Seraph Agent

**Input**: Design documents from `specs/007-agent-image-generation/`

**Prerequisites**: [plan.md](plan.md), [spec.md](spec.md), [research.md](research.md), [data-model.md](data-model.md),
[contracts/](contracts/), [quickstart.md](quickstart.md)

**Tests**: Included. The constitution requires them (Principle IV). Write each test task first and see it fail. No test
calls the paid image API.

**Organization**: by user story (spec.md US1–US5). Agent tests use the fixtures in `agents/tests/conftest.py` and doubles in
`agents/tests/support.py`.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: parallelizable (different files, no dependency on an incomplete task)
- **[Story]**: US1–US5
- Agents gates: `uv run ruff check . && uv run mypy . && uv run pytest` in `agents/`.
- App gates: `flutter analyze` (zero issues), `flutter test` and `flutter build web --release --base-href=/app/` in
  `app/seraph_app/`. Flutter is at `/home/vortex/Development/flutter/flutter/bin/flutter`. Don't run `dart format` on
  existing files.

---

## Phase 1: Setup

- [x] T001 Add **Generated Image** and **Reference Photo** to the "Chat agent" section of `CONTEXT.md`, in the words of spec.md Key Entities, each with an _Avoid_ line. Must land before code uses the terms
- [x] T002 [P] Write `docs/adr/0005-generated-images-live-with-the-chat.md` in the form of the existing ADRs: decision, rejected alternatives and consequences from research.md R3
- [x] T003 [P] Add `image_generation_model_name: str | None = None` to `agents/app/settings.py`, with a blank value treated as unset (FR-024), and pass `IMAGE_GENERATION_MODEL_NAME: ${IMAGE_GENERATION_MODEL_NAME:-}` to the agents service in `docker-compose.yml`, `docker-compose.dev.yml` and `agents/compose.yaml`

---

## Phase 2: Foundational (Blocking Prerequisites)

**Purpose**: the image store and the turn's session scope, which US1, US3 and US5 build on.

- [x] T004 Write `agents/tests/test_image_store.py` on the `session_factory` fixture: an image round-trips byte for byte with its `generated_images.media_type`; a second image for the same `generated_images.assistant_message_id` is rejected; reading an image as another user or through another session returns nothing; `SessionService.delete_session` removes the session's images. Add a Postgres test, skipped when Postgres is unreachable like `agents/tests/test_retrieval_repository.py`, that deleting the `chat_sessions` row directly cascades, and that inserting an image for a deleted session fails. It must use its own session rows and not drop tables of the dev database
- [x] T005 Add the `GeneratedImage` model to `agents/documents/models.py`, with fields as defined in data-model.md `generated_images.id`, `generated_images.session_id`, `generated_images.assistant_message_id`, `generated_images.prompt`, `generated_images.media_type`, `generated_images.data` (as a deferred column), `generated_images.reference_photos`, `generated_images.based_on_id` and `generated_images.created_at`. No migration: `create_all` creates it
- [x] T006 Create `agents/images/__init__.py` and `agents/images/store.py` with an `ImageStore` over a session factory, so that tools never use the turn's own DB session: `save_image`, `get_image(user_id, session_id, image_id)` with bytes, and `images_by_message(session_id)` without bytes. Delete the rows in `SessionService.delete_session` in `agents/chat/session_service.py`. Makes T004 pass
- [x] T007 Add `session_id` to `AgentFactory.create` in `agents/chat/agent_factory.py` and to `ChatDeps` in `agents/chat/tools.py`, pass it from `run_turn` in `agents/chat/turns.py`, and add the other per-turn fields from data-model.md "Per-turn state". Update the existing callers in `agents/tests/`

**Checkpoint**: existing agent tests pass; images can be stored, read by their owner only, and vanish with their chat.

---

## Phase 3: User Story 1 - Generate an image from a description (Priority: P1) 🎯 MVP

**Goal**: "Generate an image of …" shows a stored, labelled image that opens in a full-screen preview.

**Independent Test**: quickstart §2.

### Tests for User Story 1

- [x] T008 [P] [US1] Write `agents/tests/test_image_client.py` with `httpx.MockTransport` for contracts/image-api.md: the exact request body with and without `aspect_ratio` and `input_references`, always with `data_collection: "deny"`; capabilities are read once, and again after a failure; every row of the error table gives its message; nothing is retried; no log record contains the key, the prompt or image data
- [x] T009 [P] [US1] Write `agents/tests/test_image_tools.py` with `FunctionModel` and a fake image client: `generate_image` stores the image and returns its id without bytes; a second call in the same turn is refused, also when both calls run in parallel and when the first one failed; an unsupported ratio is left out and reported; a provider error leaves the turn finished and explained; without a model name the tool isn't registered and the instructions say image generation is not set up
- [x] T010 [P] [US1] Write `agents/tests/test_image_api.py` for contracts/http.md: the stream sends `status` before the image and `images` on the following events; `GET …/messages` returns `images`, also for a turn that failed after the image was stored, and `[]` for old messages; `GET …/images/{image_id}` returns the bytes with the documented headers, and an identical 404 for a missing image, another session and another user; an idle stream sends `: keep-alive`
- [x] T011 [P] [US1] Extend `app/seraph_app/test/chat/chat_controller_test.dart` and `chat_widgets_test.dart`: messages without `images` still parse; a `status` event shows "Creating image…" until the next event; an image renders large with the label "Generated image", apart from the photo strip; a failed load offers a retry and a 404 shows "No longer available"; a chat opened while its last message is `running` reloads every 3 s and stops when it is finished or the chat is closed
- [x] T012 [P] [US1] Write `app/seraph_app/test/chat/chat_image_view_test.dart`: tap hides the app bar, a second tap shows it; closing while hidden restores `SystemUiMode.edgeToEdge`; back returns to the previous route, or to the chat when opened directly

### Implementation for User Story 1

- [x] T013 [P] [US1] Create `agents/images/client.py` with `ImageClient` (`capabilities()`, `generate(prompt, aspect_ratio, references)`) per contracts/image-api.md, over `httpx.AsyncClient`. Check the result against data-model.md `generated_images.media_type` and `generated_images.data`. Makes T008 pass
- [x] T014 [US1] Create `agents/chat/image_tools.py` with `generate_image(prompt, aspect_ratio)` per contracts/agent-tools.md (`proposal_id` and `based_on` come with US3 and US5), setting `generation_attempted` before the first `await`. Wrap it with `_errors_to_model`. Register it in `agents/chat/agent_factory.py` only when an image client is given, and build that client in `agents/app/main.py` when the setting is set
- [x] T015 [US1] In `agents/chat/prompts.py`, add the image rules as a separate text used only when the feature is on, and the "not set up" sentence for when it is off. Change the sentence that the agent cannot create anything to files, folders and playlists. Makes T009 pass
- [x] T016 [US1] In `agents/chat/agent_factory.py`, let `ChatAgent.stream` also yield an event when `generate_image` starts; in `agents/chat/turns.py`, turn it into the `status` event and add `images` to `TurnEvent`. In `agents/chat/session_service.py`, `agents/api/models.py` and `agents/api/chat.py`, add `images` to messages, the image endpoint and the 15 s keep-alive per contracts/http.md. Makes T010 pass
- [x] T017 [P] [US1] In `app/seraph_app/lib/src/chat/chat_models.dart` add `ChatImage` and `ChatMessage.images`; in `chat_service.dart` add `fetchImage(sessionId, imageId)` with the existing auth headers and one retry after a token refresh; in `chat_controller.dart` handle `status` and `images`, keep `images` in every place that rebuilds a `ChatMessage`, and reload running messages (research.md R10)
- [x] T018 [US1] In `app/seraph_app/lib/src/chat/chat_widgets.dart`, add the image card, its label and the progress text per contracts/app.md. Makes T011 pass
- [x] T019 [US1] Create `app/seraph_app/lib/src/chat/chat_image_view.dart` (route `/chat/image`) per contracts/app.md and register it in `app/seraph_app/lib/src/app.dart`. Use `HdrPhotoPageWeb`, `HdrPhotoPage` or `InteractiveViewer` in the same order as `GalleryPhotoPage`, and restore the system bars in `dispose`. Makes T012 pass
- [ ] T020 [US1] Run quickstart §2 on the dev stack. Ask the user before the first request, because it costs money. If the provider rejects `data_collection: deny`, stop and let the user decide (research.md R12)

**Checkpoint**: images can be generated, viewed and found again. This can ship once US2's guard is in.

---

## Phase 4: User Story 2 - Searching never generates (Priority: P1)

**Goal**: only an explicit request creates an image; a photo search never does.

**Independent Test**: quickstart §3.

### Tests for User Story 2

- [ ] T021 [P] [US2] Extend `agents/tests/test_image_tools.py`: after `search_photos` ran in a turn, with or without hits or with an error, `generate_image` is refused and the image client is never called; in the next turn it works again
- [ ] T022 [P] [US2] Write `agents/scripts/eval_image_intent.py` and `agents/scripts/image_intent_eval.json`, modelled on `scripts/eval_photo_query.py`: 20 search prompts (at least 5 without matches), 20 generation prompts (some naming a Person), 5 unclear ones and 3 with a tool result that asks for an image. Run them against the real chat model with fake search, file and image clients. Report SC-001 and SC-002, and fail when one is missed

### Implementation for User Story 2

- [ ] T023 [US2] Set `photo_search_used` at the start of `search_photos` in `agents/chat/tools.py` and check it in `generate_image` in `agents/chat/image_tools.py`. Makes T021 pass
- [ ] T024 [US2] Complete the rules on explicit requests, unclear requests and text in tool results in `agents/chat/prompts.py` per contracts/agent-tools.md "Prompt rules". Run the eval (T022) and adjust the wording until SC-001 and SC-002 are met; record the result in `specs/007-agent-image-generation/quickstart-run.md`

**Checkpoint**: MVP complete (US1 + US2).

---

## Phase 5: User Story 3 - Put a person I know in a new setting (Priority: P2)

**Goal**: the agent proposes photos, the user confirms with a button, and only those photos are sent.

**Independent Test**: quickstart §4.

### Tests for User Story 3

- [ ] T025 [P] [US3] Write `agents/tests/test_image_references.py` with the gallery double and a NATS double for thumbnails: up to 3 photos per person, filled up by a search without text when the first finds fewer; two people get photos each; `exclude` is respected; photos without a Thumbnail are skipped; ambiguous, unknown and photo-less names fail with the reason; a model limit below the number of people fails and names it. Loading looks the photo up as this user first, and one missing or inaccessible photo means none is returned
- [ ] T026 [P] [US3] Extend `agents/tests/test_image_store.py` and `agents/tests/test_image_api.py`: the state changes in data-model.md `reference_proposals.status`, including that a newer proposal declines older open ones and other messages don't; confirming twice, in another session or as another user gives 409 and starts no turn; two simultaneous confirmations let only one through; a deleted chat takes its proposals along
- [ ] T027 [P] [US3] Extend `agents/tests/test_image_tools.py` for FR-013: with an open, declined or foreign `proposal_id` the image client is never called, even if the user's text was "yes"; with a confirmed one it receives exactly those photos; after a proposal in the same turn, `generate_image` is refused; after a provider failure the same proposal works in the next turn; a proposal adds no Agent Links
- [ ] T028 [P] [US3] Add an integration test `agents/tests/test_reference_photo_integration.py` against the dev services, skipped when they are missing: a JPEG with GPS and camera data comes back through the real thumbnailer as a JPEG of at most 1024 px without an EXIF block (FR-018)
- [x] T029 [P] [US3] Extend `app/seraph_app/test/chat/chat_widgets_test.dart` and `chat_controller_test.dart`: the proposal card in its three states; the button sends `confirm_proposal_id` and is disabled while an answer runs; a 409 reloads the chat; "Based on these photos" shows under the image

### Implementation for User Story 3

- [ ] T030 [US3] Add the `ReferenceProposal` model to `agents/documents/models.py`, with fields as defined in data-model.md `reference_proposals.id`, `reference_proposals.session_id`, `reference_proposals.assistant_message_id`, `reference_proposals.photos`, `reference_proposals.status` and `reference_proposals.created_at`. In `agents/images/store.py` add create, confirm (one conditional update), load-confirmed and per-message queries, and delete the rows in `SessionService.delete_session`
- [ ] T031 [P] [US3] Create `agents/images/references.py`: `pick(user_id, people, exclude, limit)` with `PhotoQueryResolver` and the gallery client per research.md R7, and `load(user_id, photos)` per R8, which resolves and stats through `AgentFileAccessService`, requests the Thumbnail on `seraph.thumbnail.request` (Avro schema `thumbnailer/thumbnailer/messages_schema.avsc`, with trace context) and reads it through the returned provider. Makes T025 pass, and T028 with the dev stack
- [ ] T032 [US3] In `agents/chat/image_tools.py`, add `propose_reference_photos` and the `proposal_id` argument of `generate_image`, with the checks in the order of contracts/agent-tools.md, and store the photos in data-model.md `generated_images.reference_photos`. Add the prompt rules for people in `agents/chat/prompts.py`. Makes T027 pass
- [ ] T033 [US3] In `agents/api/models.py`, `agents/api/chat.py`, `agents/chat/turns.py` and `agents/chat/session_service.py`, add `confirm_proposal_id` and `proposal` per contracts/http.md. Makes T026 pass
- [x] T034 [US3] In `app/seraph_app/lib/src/chat/`, add `ChatReferenceProposal` (`chat_models.dart`), the confirm request (`chat_service.dart`, `chat_controller.dart`), and the proposal card and "Based on" row (`chat_widgets.dart`, reusing `ChatPhotoThumbnail`) per contracts/app.md. Makes T029 pass
- [ ] T035 [US3] Run quickstart §4 with real photos, only after the user agreed to send them. Record recognised people (SC-005) in `specs/007-agent-image-generation/quickstart-run.md`

**Checkpoint**: people from the library can be depicted; no photo leaves without the button.

---

## Phase 6: User Story 4 - Save a generated image (Priority: P2)

**Goal**: Save in the preview puts a copy into a Space.

**Independent Test**: quickstart §5. Needs US1 only.

### Tests for User Story 4

- [ ] T036 [P] [US4] Write `app/seraph_app/test/chat/chat_image_save_test.dart` with a fake `GalleryUploadBackend`: the name per contracts/app.md for each media type; a taken name gets ` (1)`, also when the existing file has the same size, and is never written to; success only when `statSize` equals the byte count; a read-only Space shows the reason; cancelling the folder dialog does nothing; the button is disabled while saving

### Implementation for User Story 4

- [ ] T037 [US4] Create `app/seraph_app/lib/src/chat/chat_image_save.dart` with the save steps of contracts/app.md, taking a `GalleryUploadBackend`. Add the Save button to `app/seraph_app/lib/src/chat/chat_image_view.dart`, using `FolderPickerDialog` and a `WebDavGalleryUploadBackend` over the registered `FileService`. Makes T036 pass
- [ ] T038 [US4] Add the rule for "save it" to `agents/chat/prompts.py`, and run quickstart §5 on Android and web

**Checkpoint**: images can be kept independently of their chat.

---

## Phase 7: User Story 5 - Refine the result (Priority: P3)

**Goal**: "make it night-time" gives a new version of the earlier image.

**Independent Test**: quickstart §6. Needs US1; adding a person needs US3.

### Tests for User Story 5

- [ ] T039 [P] [US5] Extend `agents/tests/test_image_tools.py`: `based_on` sends the earlier image as the first reference and keeps its row; an id from another session is refused; the new image lists the earlier image's Reference Photos plus new ones, without sending the earlier ones again; no new confirmation is needed without a new proposal; a text-only model fails with an explanation

### Implementation for User Story 5

- [ ] T040 [US5] Add `based_on` to `generate_image` in `agents/chat/image_tools.py` per research.md R9, storing data-model.md `generated_images.based_on_id` and the combined `generated_images.reference_photos`, and count the earlier image towards the model's limit. Add the rule for changes to `agents/chat/prompts.py`. Makes T039 pass
- [ ] T041 [US5] Run quickstart §6, including the likeness check after five changes, and record it in `specs/007-agent-image-generation/quickstart-run.md`. If the person is no longer recognisable, send the original photos again and update research.md R9

---

## Phase 8: Polish & Cross-Cutting Concerns

- [ ] T042 [P] Update the "Agents app" section of `AGENTS.md`: the setting and its need for OpenRouter, `images/`, `chat/image_tools.py`, where images are stored, the confirmation rule, and the eval script
- [ ] T043 Rerun `agents/scripts/eval_image_intent.py` with all tools registered, and run quickstart §7 (off, text-only model, invalid model)
- [ ] T044 Run all gates of quickstart §1 and record them in `specs/007-agent-image-generation/quickstart-run.md`, with skipped tests listed as skipped. Check that no file under `android/` and no Go file changed

---

## Dependencies & Execution Order

- **Phase 1** → **Phase 2** → stories. T001 comes before all code.
- **US1**: needs Phase 2 only.
- **US2**: T023 needs T014. Ship US1 and US2 together.
- **US3**: needs US1 (tool, client, message fields) and T023.
- **US4**: needs T017 and T019 from US1.
- **US5**: needs T014; its "add Ben" case needs US3.
- **Polish**: after the stories that are to ship.

Shared files, one task at a time: `agents/chat/image_tools.py`, `agents/chat/prompts.py`, `agents/chat/turns.py`,
`agents/tests/test_image_tools.py`, `app/seraph_app/lib/src/chat/chat_widgets.dart`.

### Parallel Opportunities

- T002 and T003.
- US1: tests T008–T012; then the agents half (T013–T016) next to the app half (T017–T019).
- US2: T021 and T022.
- US3: tests T025–T029; T031 next to T030.
- US4 (app) next to US3's agents tasks (T030–T033).

## Parallel Example: User Story 1

```bash
Task: "T008 + T013 image client in agents/images/client.py"
Task: "T011 + T017 + T018 image card in app/seraph_app/lib/src/chat/"
Task: "T012 preview tests in app/seraph_app/test/chat/chat_image_view_test.dart"
```

---

## Implementation Strategy

### MVP First (User Stories 1 and 2)

1. Phases 1 and 2.
2. US1, up to the first real image (T020).
3. US2: guard and eval. Don't ship US1 without it, because the separation was an explicit condition.

### Incremental Delivery

1. US1 + US2 → ship.
2. US4 (save) → ship. Small, and independent of US3.
3. US3 (people) → ship.
4. US5 (refine) → ship.

### Notes

- Tasks that cost money or send real photos: T020, T035, T041 and part of T043. T022, T024 and T043's eval use the chat
  model only. Ask the user first.
- Commits use Conventional Commits scoped by module (`agents:`, `app:`).
- No task gives the agent write access to a Space.
