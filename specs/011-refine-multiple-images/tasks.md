# Tasks: Refine Several Images with AI

**Input**: [spec.md](spec.md), [plan.md](plan.md), [research.md](research.md), [data-model.md](data-model.md),
[contracts/http.md](contracts/http.md), [contracts/agent-tools.md](contracts/agent-tools.md), [quickstart.md](quickstart.md)

**Tests**: included, because constitution principle IV requires them.

Paths are relative to the repository root. `APP` = `app/seraph_app/lib/src`, `APPT` = `app/seraph_app/test`.

## Phase 1: Setup

Nothing to set up: no new dependency, module or setting.

## Phase 2: Foundational

- [ ] T001 Add `position` to `SourceImage` in `agents/documents/models.py` (`data-model.md` `source_images.position`, `source_images.session_id`: unique `(session_id, position)`) and migration `0005_source_images_position` in `agents/db/migrations.py`. Test in `agents/tests/test_image_store.py` against real Postgres: a filled 010 table upgrades (row becomes picture 1, a second picture can be added), running twice is harmless
- [ ] T002 In `agents/images/store.py`, make `create_source_chat` take an ordered list of `(media_type, data)` and add an ordered "Source Images of this chat" read; tests in `agents/tests/test_image_store.py`: order kept, nothing left after a failed insert, all deleted with the chat (depends on T001)

**Checkpoint**: a chat can hold several numbered Source Images.

## Phase 3: User Story 1 - Refine several selected photos (P1) MVP

**Goal**: select, see numbers, one prompt, new chat, one combined image.

**Independent test**: quickstart scenarios 2, 3, 6, 7, 8.

### Agents

- [ ] T003 [US1] Accept the repeated `image` part in `agents/api/chat.py` and return `source_images` plus `source_image` in `agents/api/models.py`, per contracts/http.md and research R2, R3. Tests in `agents/tests/test_image_api.py`: order kept, one part still works, 33 parts and one bad or oversized picture give the documented status and `detail` and leave no chat (depends on T002)
- [ ] T004 [US1] Return the ordered `source_images` (and `source_image`) on the first user message in `agents/chat/session_service.py`; test in `agents/tests/test_image_api.py` (depends on T002)
- [ ] T005 [US1] Change `based_on` to a list in `agents/chat/image_tools.py` per contracts/agent-tools.md and research R5-R7. Tests in `agents/tests/test_image_tools.py` (update the existing `based_on` calls): order sent, foreign id refuses all, duplicate sent once, "Reference n" line only with several Source Images, over the limit names both numbers and sends nothing
- [ ] T006 [US1] Pass the ordered ids from `agents/chat/turns.py` through `agents/chat/agent_factory.py` and write the numbered instruction in `agents/chat/prompts.py` (contracts/agent-tools.md "Per-chat instruction"); update the factory overrides in `agents/tests/` and add a test in `agents/tests/test_chat_turns.py` that the instruction lists picture n = id (depends on T005)

### App

- [ ] T007 [P] [US1] Make `selectedItems()` in `APP/gallery/gallery_grid_controller.dart` return pick order (research R1); test in `APPT/gallery/gallery_grid_controller_test.dart`, including deselecting the second of three
- [ ] T008 [US1] Replace `selected` with a selection number in `APP/gallery/gallery_tile.dart` and pass it from `APP/gallery/gallery_view.dart`; test in `APPT/gallery/gallery_view_test.dart` that numbers close up on all tiles
- [ ] T009 [US1] Parse `source_images` in `APP/chat/chat_models.dart`, post several `image` parts with `FormData.files` in `APP/chat/chat_service.dart`, and pass the list through `APP/chat/chat_controller.dart`; update `APPT/chat/chat_service_test.dart` and `chat_controller_test.dart`
- [ ] T010 [US1] Show the Source Images with their numbers (no number when there is one) in `APP/chat/chat_widgets.dart` and `APP/chat/chat_image_view.dart`; tests in `APPT/chat/chat_widgets_test.dart` (depends on T009)
- [ ] T011 [US1] Let `APP/chat/refine_image.dart` take an ordered list of sources with optional numbered previews, send all or nothing, and name "Picture n" on read, 413 and 415 errors (contracts/http.md); update the callers in `APP/gallery/gallery_photo_viewer.dart` and `APP/file_viewer/file_viewer_view.dart`; tests in `APPT/chat/refine_image_test.dart` (depends on T009)
- [ ] T012 [US1] Add the button to the selection bar in `APP/gallery/gallery_view.dart`, loading each photo with `fetchGalleryOriginal`; clear the selection only after success; tests in `APPT/gallery/gallery_view_test.dart` (depends on T007, T008, T011)

**Checkpoint**: the whole flow works from the gallery.

## Phase 4: User Story 2 - Carry on using any of the pictures (P2)

**Goal**: follow-ups use an earlier result with originals by number; numbers survive a reload.

**Independent test**: quickstart scenarios 4, 5.

The behaviour comes from T004-T006 and T010; this phase proves it.

- [ ] T013 [US2] Tests in `agents/tests/test_image_tools.py`: a later turn sends result plus picture 3 without a button press and the line maps reference 2 to picture 3; `reference_photos` of the listed Generated Images are carried; history after a reload keeps the numbers

## Phase 5: Polish

- [ ] T014 [P] Update "Source Image" in `CONTEXT.md` (one or several, numbered), the Source Images paragraph in `AGENTS.md`, and `docs/adr/0005-generated-images-live-with-the-chat.md` if it says one
- [ ] T015 Run the gates: `uv run ruff check .`, `uv run mypy .`, `uv run pytest` with Postgres, NATS and MongoDB up (report skips); `flutter analyze` zero issues, `flutter test`, web release build
- [ ] T016 Walk through `specs/011-refine-multiple-images/quickstart.md` with a real image model (needs the user: costs money)

## Dependencies

T001 → T002 → T003, T004. T005 → T006. T007, T008 are independent of the agents work. T009 → T010, T011 → T012.
US2 needs US1. T014-T016 last.

**Parallel**: the agents chain (T001-T006) and the app chain (T007-T012) can run at the same time, against
contracts/http.md.

## Strategy

MVP is Phases 2 and 3. Deploy agents before the app.
