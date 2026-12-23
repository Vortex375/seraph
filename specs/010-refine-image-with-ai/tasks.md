# Tasks: Refine an Image with AI

**Input**: [spec.md](spec.md), [plan.md](plan.md), [research.md](research.md), [data-model.md](data-model.md),
[contracts/http.md](contracts/http.md), [contracts/agent-tools.md](contracts/agent-tools.md), [quickstart.md](quickstart.md)

**Tests**: included, because constitution principle IV requires them.

Paths are relative to the repository root. `APP` = `app/seraph_app/lib/src`.

## Phase 1: Setup

- [X] T001 [P] Add `pillow` and `python-multipart` as direct dependencies in `agents/pyproject.toml`, run `uv lock`, then `./scripts/generate_requirements.sh` (updates `agents/uv.lock`, `agents/requirements.txt`)
- [X] T002 [P] Add **Source Image** to `CONTEXT.md` (Chat agent section) and widen **Reference Photo** (any image the user confirmed, not only a library photo); add a note to `docs/adr/0005-generated-images-live-with-the-chat.md` that Source Images are kept and deleted the same way

## Phase 2: Foundational

- [X] T003 Add the `SourceImage` model to `agents/documents/models.py`: `data-model.md` `source_images.id`, `source_images.session_id`, `source_images.media_type`, `source_images.data`, `source_images.created_at` (new table, no migration)
- [X] T004 [P] Create `agents/images/source.py`: one function from uploaded bytes to `(media_type, data)` as research R3 and `data-model.md` `source_images.media_type`, `source_images.data` say; raise a safe error for undecodable input. Tests in `agents/tests/test_source_image.py`: GPS/camera EXIF gone, orientation applied, long edge limited, transparency kept as PNG, garbage refused
- [X] T005 Extend `agents/images/store.py`: create a chat titled "New chat" with its Source Image in one transaction; get a Source Image by user, session and id; get the Source Image of a session. Delete it in `delete_session` in `agents/chat/session_service.py`. Tests in `agents/tests/test_image_store.py`: owner only, other session/user gets nothing, deleted with the chat, nothing left after a failed insert

**Checkpoint**: a sanitized Source Image can be stored and read by its owner only.

## Phase 3: User Story 1 - Refine an image from a viewer (P1)

**Goal**: button in both viewers, prompt, new chat, refined image.

**Independent test**: quickstart scenarios 1-3, 5, 7, 8, 10, 11.

### Agents

- [X] T006 [US1] Add `GET /api/v1/chat/capabilities` and `POST /api/v1/chat/refinements` to `agents/api/chat.py` and response models to `agents/api/models.py` per `contracts/http.md` (sanitize via `asyncio.to_thread`); add the availability check to `AgentFactory` in `agents/chat/agent_factory.py` (research R6). Let `GET /sessions/{id}/images/{image_id}` also serve the Source Image
- [X] T007 [US1] Return `source_image` on the first user message in `list_messages` (`agents/chat/session_service.py`) and `ChatMessageResponse` (`agents/api/models.py`), per `contracts/http.md`
- [X] T008 [US1] In `agents/chat/turns.py` look up the chat's Source Image and pass its id to `AgentFactory.create`; in `agents/chat/agent_factory.py` and `agents/chat/prompts.py` add the per-chat instruction of research R5, including spec FR-005 and FR-006 and that a question about the picture generates nothing
- [X] T009 [US1] In `agents/chat/image_tools.py` let `based_on` fall back to the Source Image (no `reference_photos`; `data-model.md` `generated_images.based_on_id`) and mention it in the tool docstring
- [X] T010 [US1] Tests: endpoints (201, 409, 413, 415, nothing created on error, foreign user 404) in `agents/tests/test_image_api.py`; with a `FunctionModel`, the instruction names the id and `generate_image(based_on=<source>)` sends those bytes first, another chat's id is refused, in `agents/tests/test_image_tools.py`

### App

- [X] T011 [P] [US1] Add `canRefineImages()` (cache only successful answers) and `createRefinement(bytes, filename)` to `APP/chat/chat_service.dart`, with tests in `app/seraph_app/test/chat/chat_service_test.dart`
- [X] T012 [P] [US1] Add `sourceImage` (reuse `ChatImage`) to `ChatMessage` in `APP/chat/chat_models.dart`, and render it on the user message in `APP/chat/chat_widgets.dart`, labelled "Original image" and not "Generated image" (spec FR-007)
- [X] T013 [US1] Add `startRefinement(session, sourceImage, prompt)` to `APP/chat/chat_controller.dart`: list the session, `selectSession`, send the prompt through `_sendMessage` with the source image on the optimistic user message; a failed send leaves the prompt in the composer. Test in `app/seraph_app/test/chat/chat_controller_test.dart`
- [X] T014 [US1] In `APP/chat/chat_session_view.dart`, do not call `selectSession` when the chat is already active, in both layout paths (research R7); test in `app/seraph_app/test/chat/chat_running_reload_route_test.dart`
- [X] T015 [US1] Create `APP/chat/refine_image.dart`: `RefineImageButton(loadBytes, filename)` shown only when signed in, not in share mode and `canRefineImages()` is true; dialog naming the external image service, confirm disabled while empty or in flight, stays open with the prompt on error (413/415/409 explained); on success `startRefinement` and `Get.toNamed('/chat/session?id=…')` (spec FR-001 to FR-004, FR-012). Widget test `app/seraph_app/test/chat/refine_image_test.dart`
- [X] T016 [P] [US1] In `APP/gallery/gallery_photo_viewer.dart` add the button to the app bar; move the original-bytes loading of `_fetchBytes` (device copy, else server) into a function both use
- [X] T017 [P] [US1] In `APP/file_viewer/file_viewer_view.dart` add the button for image files only, following the current page, loading with `fetchFileBytes`

**Checkpoint**: refining works from both viewers.

## Phase 4: User Story 3 - Pick any photo in the chat and use it (P1)

**Goal**: the user or the agent chooses the exact images; the confirm button stays. The person-based picker is
removed.

**Independent test**: quickstart scenarios 12-17. Needs T002, not Phase 2 or 3.

### Agents

- [X] T018 [US3] In `agents/images/references.py` delete `ReferencePhotoPipeline.pick`, `PORTRAIT_SEARCH`, `MAX_PHOTOS_PER_PERSON`, the `gallery` constructor argument, the `person` field and the imports only they used (`PhotoQueryDraft`, `PhotoQueryResolver`, `GalleryHit`, `PhotoSearchDirectory`); replace them with one check of the given images (image file type included) per research R9 and `data-model.md` `reference_proposals.photos`, reusing the access and Thumbnail code `load` uses. In `agents/tests/test_image_references.py` delete the `pick` tests, keep the `load` tests without `person`, and test the check (dedupe, order, limit, folder, foreign Space, audio or video file, missing Thumbnail, nothing partial)
- [X] T019 [US3] In `agents/chat/image_tools.py` give `propose_reference_photos` the single argument `images` per `contracts/agent-tools.md`, delete `_reference_prompt_line`, return `{provider_id, path}` as `references` from `generate_image`, and rewrite both docstrings (what, when, when not). Update the pipeline construction in `agents/app/main.py`
- [X] T020 [US3] In `agents/chat/prompts.py` replace the name-based proposal text: propose the images the user pointed out or choose from tool results, ask when unclear; for a named Person search first (one search per person), ask on `ambiguous`, never invent on `unresolved`; number references and say who is who (research R8, R10); a confirmed photo can be the picture to change (keep what was not asked for) or a reference (spec FR-018); keep asking which Person "me" is; a request only to see photos proposes nothing
- [X] T021 [US3] Remove `person` from `ReferencePhotoResponse` in `agents/api/models.py`; update the fixtures in `agents/tests/test_image_api.py`, `agents/tests/test_image_store.py` and `agents/tests/test_reference_photo_integration.py`, dropping the `gallery` argument where they build the pipeline, and keeping one old row with `person` that must still load (research R10)
- [X] T022 [US3] Rewrite the proposal tests in `agents/tests/test_image_tools.py` with a `FunctionModel`: only `images` in the tool schema, search then propose in one turn, `generate_image` blocked until confirmed, typed "yes" sends nothing, invented or foreign images refused, instructions cover ambiguous and unknown names
- [X] T023 [US3] Update `agents/scripts/eval_image_intent.py`, `agents/scripts/image_intent_eval.json` and `agents/tests/test_image_intent_eval.py`: a library-person case is `search_photos` then `propose_reference_photos(images)`, and that search is not a violation

### App

- [X] T024 [P] [US3] Remove `person` from `ChatReferencePhoto` in `APP/chat/chat_models.dart` and label references with the file name in `APP/chat/chat_widgets.dart`; update `chat_service_test.dart`, `chat_widgets_test.dart` and `chat_controller_test.dart` in `app/seraph_app/test/chat/`
- [X] T025 [US3] Make a proposed or used image that is not a Gallery Item show a thumbnail and open in the file viewer on tap (`APP/chat/chat_widgets.dart`, `APP/chat/chat_navigation.dart`); widget test in `app/seraph_app/test/chat/chat_widgets_test.dart`

**Checkpoint**: any accessible image can be proposed; nothing about people remains in the proposal path.

## Phase 5: User Story 2 - Carry on as with any generated image (P2)

**Goal**: further versions, "start again from the original", Save and reopening work in a refinement chat.

**Independent test**: quickstart scenarios 4, 6, 9.

- [X] T026 [US2] Test a second turn in `agents/tests/test_chat_turns.py`: the instruction is still there, a change based on the last version and one based on the Source Image both work without a proposal, history still returns `source_image`; fix what fails
- [X] T027 [US2] In `APP/chat/chat_image_view.dart` title the preview "Original image" for the Source Image (pass it from `APP/chat/chat_widgets.dart`); test in `app/seraph_app/test/chat/chat_image_view_test.dart`

## Phase 6: Polish

- [X] T028 [P] Document the endpoints, `images/source.py` and the Source Image behaviour in the agents section of `AGENTS.md`; rewrite its description of `images/references.py` (no picking) and of the proposal tool
- [X] T029 Confirm the cleanup: `grep -rnE "\.pick\(|PORTRAIT_SEARCH|MAX_PHOTOS_PER_PERSON|_reference_prompt_line" agents --include=*.py --exclude-dir=.venv` finds nothing, and no `propose_reference_photos` call with `people` or `exclude` remains in `agents/`
- [X] T030 Run the gates: `uv run ruff check .`, `uv run mypy .`, `uv run pytest tests/` in `agents/`; `flutter analyze` (zero issues), `flutter test`, `flutter build web --release --base-href=/app/` in `app/seraph_app/`
- [ ] T031 Walk through `specs/010-refine-image-with-ai/quickstart.md` on web and Android, including SC-002 to SC-004 and SC-006 (needs a real image model; costs money)

## Dependencies

- US1: Phase 1 → Phase 2 → Phase 3. T003 before T005; T001 before T004.
- US1 agents: T006 and T007 need T005; T008 and T009 need T005; T010 after T006-T009.
- US1 app: T013 needs T011 and T012; T015 needs T013; T016 and T017 need T015.
- US3 needs only T002. T018 → T019 → T020 → T022, T023; T021 after T018; T025 after T024.
- US1 and US3 both change `image_tools.py`, `prompts.py`, `api/models.py`, `test_image_api.py`,
  `test_image_store.py`, `test_image_tools.py`, `chat_widgets.dart` and `chat_models.dart`: do them one after
  the other.
- US2 needs US1. Polish last.

## Parallel opportunities

- T001 and T002.
- App tasks beside agents tasks, against `contracts/`.
- T011 with T012; T016 with T017.

## Implementation strategy

Either P1 story can ship alone. US3 first is sensible: it fixes what is already released and needs no
groundwork. Then US1 (Phases 1-3), then US2. (T001 is only needed for US1.) Deploy agents before the app; an older server answers 404 to the
capability check, so the button stays hidden.
