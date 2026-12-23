# Tasks: Refine an Image with AI

**Input**: [spec.md](spec.md), [plan.md](plan.md), [research.md](research.md), [data-model.md](data-model.md),
[contracts/http.md](contracts/http.md), [quickstart.md](quickstart.md)

**Tests**: included, because constitution principle IV requires them.

Paths are relative to the repository root. `APP` = `app/seraph_app/lib/src`.

## Phase 1: Setup

- [ ] T001 [P] Add `pillow` and `python-multipart` as direct dependencies in `agents/pyproject.toml`, run `uv lock`, then `./scripts/generate_requirements.sh` (updates `agents/uv.lock`, `agents/requirements.txt`)
- [ ] T002 [P] Add **Source Image** to `CONTEXT.md` (Chat agent section) and widen **Reference Photo** only if its wording conflicts; add a note to `docs/adr/0005-generated-images-live-with-the-chat.md` that Source Images are kept and deleted the same way

## Phase 2: Foundational

- [ ] T003 Add the `SourceImage` model to `agents/documents/models.py`: `data-model.md` `source_images.id`, `source_images.session_id`, `source_images.media_type`, `source_images.data`, `source_images.created_at` (new table, no migration)
- [ ] T004 [P] Create `agents/images/source.py`: one function from uploaded bytes to `(media_type, data)` as research R3 and `data-model.md` `source_images.media_type`, `source_images.data` say; raise a safe error for undecodable input. Tests in `agents/tests/test_source_image.py`: GPS/camera EXIF gone, orientation applied, long edge limited, transparency kept as PNG, garbage refused
- [ ] T005 Extend `agents/images/store.py`: create a chat titled "New chat" with its Source Image in one transaction; get a Source Image by user, session and id; get the Source Image of a session. Delete it in `delete_session` in `agents/chat/session_service.py`. Tests in `agents/tests/test_image_store.py`: owner only, other session/user gets nothing, deleted with the chat, nothing left after a failed insert

**Checkpoint**: a sanitized Source Image can be stored and read by its owner only.

## Phase 3: User Story 1 - Refine an image from a viewer (P1, MVP)

**Goal**: button in both viewers, prompt, new chat, refined image.

**Independent test**: quickstart scenarios 1-3, 5, 7, 8, 10, 11.

### Agents

- [ ] T006 [US1] Add `GET /api/v1/chat/capabilities` and `POST /api/v1/chat/refinements` to `agents/api/chat.py` and response models to `agents/api/models.py` per `contracts/http.md` (sanitize via `asyncio.to_thread`); add the availability check to `AgentFactory` in `agents/chat/agent_factory.py` (research R6). Let `GET /sessions/{id}/images/{image_id}` also serve the Source Image
- [ ] T007 [US1] Return `source_image` on the first user message in `list_messages` (`agents/chat/session_service.py`) and `ChatMessageResponse` (`agents/api/models.py`), per `contracts/http.md`
- [ ] T008 [US1] In `agents/chat/turns.py` look up the chat's Source Image and pass its id to `AgentFactory.create`; in `agents/chat/agent_factory.py` and `agents/chat/prompts.py` add the per-chat instruction of research R5, including spec FR-005 and FR-006 and that a question about the picture generates nothing
- [ ] T009 [US1] In `agents/chat/image_tools.py` let `based_on` fall back to the Source Image (no `reference_photos`; `data-model.md` `generated_images.based_on_id`) and mention it in the tool docstring
- [ ] T010 [US1] Tests: endpoints (201, 409, 413, 415, nothing created on error, foreign user 404) in `agents/tests/test_image_api.py`; with a `FunctionModel`, the instruction names the id and `generate_image(based_on=<source>)` sends those bytes first, another chat's id is refused, in `agents/tests/test_image_tools.py`

### App

- [ ] T011 [P] [US1] Add `canRefineImages()` (cache only successful answers) and `createRefinement(bytes, filename)` to `APP/chat/chat_service.dart`, with tests in `app/seraph_app/test/chat/chat_service_test.dart`
- [ ] T012 [P] [US1] Add `sourceImage` (reuse `ChatImage`) to `ChatMessage` in `APP/chat/chat_models.dart`, and render it on the user message in `APP/chat/chat_widgets.dart`, labelled "Original image" and not "Generated image" (spec FR-007)
- [ ] T013 [US1] Add `startRefinement(session, sourceImage, prompt)` to `APP/chat/chat_controller.dart`: list the session, `selectSession`, send the prompt through `_sendMessage` with the source image on the optimistic user message; a failed send leaves the prompt in the composer. Test in `app/seraph_app/test/chat/chat_controller_test.dart`
- [ ] T014 [US1] In `APP/chat/chat_session_view.dart`, do not call `selectSession` when the chat is already active, in both layout paths (research R7); test in `app/seraph_app/test/chat/chat_running_reload_route_test.dart`
- [ ] T015 [US1] Create `APP/chat/refine_image.dart`: `RefineImageButton(loadBytes, filename)` shown only when signed in, not in share mode and `canRefineImages()` is true; dialog naming the external image service, confirm disabled while empty or in flight, stays open with the prompt on error (413/415/409 explained); on success `startRefinement` and `Get.toNamed('/chat/session?id=…')` (spec FR-001 to FR-004, FR-012). Widget test `app/seraph_app/test/chat/refine_image_test.dart`
- [ ] T016 [P] [US1] In `APP/gallery/gallery_photo_viewer.dart` add the button to the app bar; move the original-bytes loading of `_fetchBytes` (device copy, else server) into a function both use
- [ ] T017 [P] [US1] In `APP/file_viewer/file_viewer_view.dart` add the button for image files only, following the current page, loading with `fetchFileBytes`

**Checkpoint**: MVP works from both viewers.

## Phase 4: User Story 2 - Carry on as with any generated image (P2)

**Goal**: further versions, "start again from the original", Save and reopening work in a refinement chat.

**Independent test**: quickstart scenarios 4, 6, 9.

- [ ] T018 [US2] Test a second turn in `agents/tests/test_chat_turns.py`: the instruction is still there, a change based on the last version and one based on the Source Image both work without a proposal, history still returns `source_image`; fix what fails
- [ ] T019 [US2] In `APP/chat/chat_image_view.dart` title the preview "Original image" for the Source Image (pass it from `APP/chat/chat_widgets.dart`); test in `app/seraph_app/test/chat/chat_image_view_test.dart`

## Phase 5: Polish

- [ ] T020 [P] Document the endpoints, `images/source.py` and the Source Image behaviour in the agents section of `AGENTS.md`
- [ ] T021 Run the gates: `uv run ruff check .`, `uv run mypy .`, `uv run pytest tests/` in `agents/`; `flutter analyze` (zero issues), `flutter test`, `flutter build web --release --base-href=/app/` in `app/seraph_app/`
- [ ] T022 Walk through `specs/010-refine-image-with-ai/quickstart.md` on web and Android, including SC-002 to SC-004 (needs a real image model; costs money)

## Dependencies

- Phase 1 → Phase 2 → US1 → US2 → Polish. T003 before T005; T001 before T004.
- Agents: T006 and T007 need T005; T008 and T009 need T005; T010 after T006-T009.
- App: T013 needs T011 and T012; T015 needs T013; T016 and T017 need T015; T019 needs T012.
- US2 builds on US1, since it needs a refinement chat to exist.

## Parallel opportunities

- T001 and T002.
- The app tasks can be built beside the agents tasks, against `contracts/http.md`.
- T011 with T012; T016 with T017.

## Implementation strategy

MVP is Phases 1-3. US2 is mostly verification of spec 007 behaviour. Deploy agents before the app; an older
server answers 404 to the capability check, so the button stays hidden.
