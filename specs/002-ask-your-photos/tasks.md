---

description: "Task list for Ask Your Photos"
---

# Tasks: Ask Your Photos

**Input**: Design documents from `specs/002-ask-your-photos/`

**Prerequisites**: [plan.md](plan.md), [spec.md](spec.md), [research.md](research.md), [data-model.md](data-model.md),
[contracts/](contracts/), [quickstart.md](quickstart.md)

**Tests**: Included. The constitution requires them (Principle IV: integration tests against real Postgres/NATS
for every boundary crossed; agents tested with `FunctionModel`). Write each test task before the task it
covers and see it fail first.

**Organization**: Tasks are grouped by user story. Server work shared by the Gallery search bar (US1) and
the chat (US3) is in Phase 2.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: Can run in parallel (different files, no dependencies on incomplete tasks)
- **[Story]**: US1–US4 from spec.md
- Paths are repo-relative. Go tests: `go test ./...` in the module; set `DOCKER_HOST` to the Rancher socket or
  integration tests skip silently (a skip is not a pass). Flutter is at
  `/home/vortex/Development/flutter/flutter/bin/flutter`.

---

## Phase 1: Setup

**Purpose**: Vocabulary and the shared event contract.

- [x] T001 Add **Photo Query** to `CONTEXT.md` under Gallery Mode, in the same format as Place: "What a user is looking for in their photos, in structured form: an optional visual description, required people, an optional Place, an optional Capture Date range and an optional content tag." _Avoid_: search query, filter. Must land before any code names it (constitution, Technology & Security Constraints)
- [x] T002 Extend `events/gallery_photo_changed.go`: add the `GalleryPhotoMetadata = "metadata"` change kind and an optional `Meta *GalleryPhotoMeta` field (`capturedAt int64`, `capturedAtOffset *int`, `place *GalleryPhotoPlace` with the six `geo.Place` fields), per data-model.md `GalleryPhotoChangedEvent.meta` and contracts/nats.md. Define the place struct in `events` (do not import `gallery/geo`). Update the doc comment: `meta` is set on `upserted` and `metadata`, never on `deleted`

---

## Phase 2: Foundational (Blocking Prerequisites)

**Purpose**: gallery-ai knows every photo's Capture Date and Place, and can search by date, Place and several
people. Agents can resolve names. Both US1 and US3 need all of this.

**⚠️ CRITICAL**: No user story work can begin until this phase is complete.

### gallery-ai: storing metadata

- [x] T003 Write integration tests in `gallery-ai/galleryai/service_integration_test.go`: (a) an `upserted` event with `meta` stores the metadata columns with `meta_seq = seq`; (b) a `metadata` event updates only the metadata columns: `seq`, `model`, `analysed_at`, embeddings and faces (including a `manual` face) are unchanged, and no ML call is made (fake ML counts calls); (c) `metadata` at seq N+1, followed by a late `upserted` at seq N, leaves the N+1 metadata and still stores N's analysis; (d) `metadata` for an unknown photo is acked and inserts nothing; (e) replaying the same `metadata` twice gives the same row
- [x] T004 Add migration `gallery-ai/galleryai/migrations/000004_photo_metadata.up.sql` and `.down.sql` with the columns and indexes in data-model.md `photos` (`photos.captured_at`, `photos.captured_at_offset`, the Place columns, `photos.meta_seq`). All columns nullable, additive only
- [x] T005 In `gallery-ai/galleryai/service.go`: `store` writes `ev.Meta` in the same transaction, as a separate `UPDATE … WHERE meta_seq IS NULL OR meta_seq <= $seq` after the `photos` upsert, so the guard holds whether or not the analysis was stale (data-model.md `photos.meta_seq`). Handle `events.GalleryPhotoMetadata` in `handle` with that same `UPDATE` alone, with no thumbnail and no ML call. Put the metadata `UPDATE` in one helper used by both paths. Makes T003 pass

### gallery: publishing metadata

- [x] T006 Write integration tests in `gallery/gallery/photochanged_integration_test.go`: ingesting a photo with EXIF date, offset and GPS publishes `upserted` whose `meta` matches the stored document; a delete publishes `deleted` without `meta`. In `gallery/gallery/sweep_integration_test.go`: a re-extraction that changes the Capture Date, and a Place re-resolution that changes the Place, each publish one `metadata` event with the new `seq` and values; a sweep pass that bumps no `seq` publishes nothing
- [x] T007 Change `publishPhotoChanged`/`dispatchPhotoChanged` in `gallery/gallery/warm.go` to take an optional `*events.GalleryPhotoMeta`, and add a helper that builds it from `capturedAt`, `capturedAtOffset` and a `*geo.Place` (nil Place gives a nil `place`). Pass it from the `upserted` calls in `gallery/gallery/ingest.go` and `gallery/gallery/backfill.go`, using the values each call just wrote, and pass nil for `deleted`
- [x] T008 In `gallery/gallery/sweep.go`, after each `withSequence` update that bumped `seq` (re-extraction, around line 256; Place re-resolution, around line 342), call `dispatchPhotoChanged` with `events.GalleryPhotoMetadata`, the new `seq` and the metadata just written. Makes the sweep half of T006 pass
- [x] T009 Write integration tests in `gallery/gallery/photo_replay_integration_test.go`: the metadata replay publishes one `metadata` event, with `meta` and the current `seq`, per non-deleted photo; it resumes after `lastId` when stopped mid-run; it sets `done` and does not run again; it runs even when the `photoReplay` marker is already done
- [x] T010 In `gallery/gallery/photo_replay.go`, turn `runPhotoReplay` into a loop parameterised by marker id, job name/label and a per-document event builder. Keep the existing replay as is (`photoReplay`, `upserted`, which now also sends `meta` per T007). Add the one-off `photoMetadataReplay` (marker `photoMetadataReplay`, change `metadata`, projection also reads `capturedAt`, `capturedAtOffset` and `place`, job label "Updating photo dates and places in gallery-ai"). Start both from `startPhotoReplay`, one after the other. Document how to re-run both markers in the file comment (research R3)

### gallery-ai: search filters and places

- [x] T011 Write integration tests in `gallery-ai/galleryai/api_integration_test.go`: (a) `capturedFrom`/`capturedTo` are inclusive wall days, with a photo at 23:30 +02:00 counted on its wall day and a NULL-offset photo using `utcOffset`; (b) Place at each `level` matches photos inside it, and photos with no Place never match; (c) two `personIds` return only photos containing both, and same-name Persons still count as one; (d) filters combine with `text`, `tag` and `prefixes`; (e) the places topic returns distinct Places with counts under the prefixes only, excluding deleted photos
- [x] T012 In `gallery-ai/galleryai/messages.go`, replace `SearchRequest.PersonID` with `PersonIDs []string`, and add `CapturedFrom`, `CapturedTo` (`YYYY-MM-DD`), `UTCOffset int` and `Place *PlaceFilter` (data-model.md `PlaceFilter.level`, `PlaceFilter.countryCode`, `PlaceFilter.admin1Code`, `PlaceFilter.localityId`). Add `PlacesTopic = "seraph.gallery.ai.places"` and the `PlacesRequest{Prefixes}`/`PlacesResponse{Error, Places []PlaceCount}` types per contracts/nats.md. Reject a `PlaceFilter` whose codes don't fit its level, and a from date after the to date, with an error response
- [x] T013 In `gallery-ai/galleryai/api.go` `search`: add one `EXISTS` clause per person id, keeping the same-name merge subquery; add the wall-day range as `p.captured_at + COALESCE(p.captured_at_offset, $utcOffset)` against UTC day bounds (data-model.md `photos.captured_at_offset`), the same rule as the app's `_dateRangePredicate`; and add the Place equality on the level's column(s). Add a `places` handler (distinct Place columns plus `count(*)` under `prefixFilter`, `NOT deleted`, Place not null) and register it in `subscribeAPI`. Makes T011 pass
- [x] T014 In `gallery/gallery/messages.go` and `gallery/gallery/ai_api.go`: `GallerySearchRequest` takes the new fields from T012 in place of `PersonId`, and `aiSearch` passes them through. Add `GalleryPlacesTopic = "seraph.gallery.places"` (`GalleryPlacesRequest{UserId}` / `GalleryPlacesResponse{Error, Places}`) using `askAI` with `prefixesOf`. Extend `gallery/gallery/ai_api_integration_test.go`: places and search are scoped to the user's folders, and a user without the folder gets no hits
- [x] T015 In `api-gateway/gallery/gallery.go` `GET gallery/search`: read the repeated `person` parameter, `from`, `to`, `utcOffset`, `country`, `admin1` and `locality` (the most specific one sets the level) per contracts/http.md; return 400 on a malformed date or offset. Extend `api-gateway/gallery/ai_integration_test.go` with a request carrying every new parameter

### agents: gallery client and resolver

- [x] T016 [P] Create `agents/chat/gallery_client.py`: an async NATS client with `people(user_id)`, `places(user_id)` and `search(user_id, *, text, tag, person_ids, place, captured_from, captured_to, utc_offset, limit)` over `seraph.gallery.people`, `seraph.gallery.places` and `seraph.gallery.search` (JSON request/reply, trace context propagated as `fileprovider/trace_context.py` does). Raise `GalleryAiUnavailable` on `error == "ai-unavailable"` and `RuntimeError` on any other error. Add a `FakeGalleryClient` double in `agents/tests/support.py`
- [x] T017 [P] Write `agents/tests/test_photo_query_resolver.py`: case-insensitive exact person matching, with same-name Persons giving one entry (data-model.md `ResolvedPhotoQuery.persons`); place matching at each level; "A, B" qualified by an admin1 or country name; the most photos wins between candidates; unknown names land in data-model.md `ResolvedPhotoQuery.unresolved.people` / `ResolvedPhotoQuery.unresolved.place`; a tag not in the server's tags is dropped (data-model.md `PhotoQueryDraft.tag`)
- [x] T018 Create `agents/chat/photo_query.py` with the `PhotoQueryDraft` Pydantic model (data-model.md `PhotoQueryDraft.text`, `PhotoQueryDraft.people`, `PhotoQueryDraft.place`, `PhotoQueryDraft.captured_from`, `PhotoQueryDraft.captured_to`, `PhotoQueryDraft.tag`, with validators: empty text becomes None, people de-duplicated, from ≤ to), the `ResolvedPhotoQuery`/`PlaceFilter` models (camelCase JSON aliases per contracts/http.md), and `PhotoQueryResolver(gallery_client).resolve(user_id, draft, tags)` implementing research R5. Makes T017 pass

**Checkpoint**: the quickstart §2 and §3 checks pass. Server filters and metadata are complete.

---

## Phase 3: User Story 1 - Type one sentence in the Gallery search bar (Priority: P1) 🎯 MVP

**Goal**: A typed query becomes text/person/Place/date/tag pills, with plain-text search as the fallback.

**Independent Test**: quickstart §4 and §5 steps 1, 2 and 4. "Anna in Lisbon" gives person and Place pills
and the right photos; "house in winter" gives only a text pill; with agents stopped the query is searched as
plain text.

### Tests for User Story 1

- [x] T019 [P] [US1] Write `agents/tests/test_photos_api.py` against the `app`/`client` fixtures, with a `FunctionModel` returning fixed drafts and a `FakeGalleryClient`: `POST /v1/photos/query` returns the resolved JSON shape from contracts/http.md; an empty `q` gives 400; `ai-unavailable` gives 503; an unusable model output gives 502; the prompt the model receives contains `today` and the server's tag list
- [x] T020 [P] [US1] Write tests in `app/seraph_app/test/gallery/gallery_ai_filter_test.dart` and `app/seraph_app/test/gallery/gallery_view_test.dart` with a fake `GalleryService`: `ask()` applies text, Place and date pills from a parse result and sends Place/date with the search; a timeout or error applies one text pill and shows "Searched as plain text"; an all-empty result also falls back; reopening the field shows `GalleryAiFilter.query`; removing the Place pill re-runs the search without Place; a newer `ask` wins over a slower older one

### Implementation for User Story 1

- [x] T021 [US1] Add `PHOTO_QUERY_PROMPT` to `agents/chat/prompts.py`: English only; the visual description contains only appearance (data-model.md `PhotoQueryDraft.text`); people and place as written; a season, month or time of day becomes dates only when tied to a year or a relative time, and otherwise stays visual (spec FR-003); northern-hemisphere seasons; relative dates resolved against the given `today`; the tag only from the listed tags
- [x] T022 [US1] In `agents/chat/photo_query.py`, add `PhotoQueryParser(model, resolver)` with `parse(user_id, q, today, utc_offset) -> ResolvedPhotoQuery`. It is a Pydantic AI `Agent` with `output_type=PhotoQueryDraft` and `PHOTO_QUERY_PROMPT`, with today and the tag list (from `seraph.gallery.analysis.status`, via the gallery client) as a dynamic instruction, then the resolver. Build it once in `AgentFactory` (`agents/chat/agent_factory.py`) like `_title_agent`
- [x] T023 [US1] Create `agents/api/photos.py` with `POST /v1/photos/query` (body `{q, today, utcOffset}`, response `ResolvedPhotoQuery`, errors per contracts/http.md, user from `auth/`), a `get_photo_query_parser` dependency, and wire the gallery client into the lifespan and the router in `agents/app/main.py`. Makes T019 pass
- [x] T024 [US1] In `api-gateway/agents/agents.go`, proxy `/v1/photos` and `/v1/photos/*path` to agents, next to the `/v1/chat` routes, and extend `api-gateway/agents/agents_test.go`
- [x] T025 [US1] In `app/seraph_app/lib/src/gallery/gallery_service.dart`, add `parseQuery(q)` (POST `/api/v1/photos/query` with the device's `today` and `utcOffset`, a 5 s timeout, returning a `GalleryParsedQuery`), and extend `search()` with `personIds`, `from`, `to`, `utcOffset` and Place parameters per contracts/http.md
- [x] T026 [US1] In `app/seraph_app/lib/src/gallery/mirror/gallery_mirror.dart`, change `GalleryAiFilter.person` to `persons: List<GalleryPerson>` (data-model.md `GalleryAiFilter.persons`; all required, `activeCount` counts each one), and add `query` (data-model.md `GalleryAiFilter.query`) and `label` (data-model.md `GalleryAiFilter.label`). Update `==`/`hashCode`, `withRelevance` and `copyWith`, and every caller (`gallery_view.dart`, `gallery_people_view.dart`, the pill bar)
- [x] T027 [US1] In `app/seraph_app/lib/src/gallery/gallery_search_controller.dart`: `applyAi(grid, {text, tag, persons, query})` sends the grid filter's current Place and date range with the search while an AI part exists. Add `ask(grid, query)`: call `parseQuery`; on success set the Place and date on the filter and call `applyAi`; on timeout, error or an empty result call `applyAi(text: query)` and report the fallback. Return the `unresolved` names to the caller. Use the existing `_generation` guard. Makes T020 pass
- [x] T028 [US1] In `app/seraph_app/lib/src/gallery/gallery_view.dart`, make the search field's submit call `search.ask`; show a progress indicator in the app bar while it runs (FR-016); show "Searched as plain text" as a snackbar on fallback; refill the field from `GalleryAiFilter.query`. Removing the Place or date pill while an AI part exists re-runs `applyAi`, so the server-side intersection stays correct
- [x] T029 [US1] Create `agents/scripts/eval_photo_query.py` and `agents/scripts/photo_query_eval.json` with 30 representative queries and their expected drafts (people, places, absolute and relative dates, bare seasons, visual-only, combinations). The script runs the real parser on each query with a fixed `today` and prints the pass rate (SC-002). Opt-in: it needs `OPENAI_API_KEY` and is not part of pytest

**Checkpoint**: US1 is fully usable. This is the MVP.

---

## Phase 4: User Story 2 - Several people in one search (Priority: P1)

**Goal**: "Anna and Ben" and the People… menu both require every chosen person.

**Independent Test**: quickstart §5 step 3, plus picking a second person from People… while one is already
chosen.

- [x] T030 [P] [US2] Extend `app/seraph_app/test/gallery/gallery_ai_people_test.dart` and `app/seraph_app/test/gallery/gallery_view_test.dart`: a parse result with two persons shows two person pills and sends both ids; removing one pill re-searches with the other; picking a person from People… adds to `GalleryAiFilter.persons` instead of replacing it; picking an already-chosen person changes nothing
- [x] T031 [US2] In `app/seraph_app/lib/src/gallery/gallery_view.dart` (`_pickPerson`, the pill bar) and `app/seraph_app/lib/src/gallery/gallery_people_view.dart`, add the picked person to `persons` (data-model.md `GalleryAiFilter.persons`), render one removable pill per person with its avatar, and remove only that person on its pill's close. The People screen's "show photos" keeps its current behaviour: it sets exactly that one person. Makes T030 pass

**Checkpoint**: US1 and US2 work together. Multi-person search on the server already landed in T013.

---

## Phase 5: User Story 3 - Ask the chat agent for photos (Priority: P2)

**Goal**: The chat agent searches photos and shows them as thumbnails that open in the Gallery.

**Independent Test**: quickstart §6. Photos by person, place and time appear as thumbnails; tapping one
opens Gallery Mode on that reply's photos; a restricted user never sees another Space's photos.

### Tests for User Story 3

- [x] T032 [P] [US3] Write `agents/tests/test_photo_tool.py` with `FunctionModel` and `FakeGalleryClient`: `search_photos` resolves names, calls search with `user_id`, and appends at most 50 citations in result order; the result reports `count`, `shown` and `unresolved` (contracts/agent-tool.md); no arguments raises `ModelRetry`; `GalleryAiUnavailable` gives a failed tool result "photo search is not available"; citations in a persisted turn come only from tool hits. Check that `test_every_tool_says_what_it_does_when_to_use_it_and_when_not` passes with the new tool
- [x] T033 [P] [US3] Extend `app/seraph_app/test/chat/chat_widgets_test.dart`: a reply whose citations include image paths (data-model.md `ChatCitation.isPhoto`) shows a thumbnail strip of at most 50 plus text links for the rest; tapping a thumbnail navigates to Gallery Mode with a "From chat" filter holding the reply's photo keys and opens the viewer at the tapped photo

### Implementation for User Story 3

- [x] T034 [US3] Add `search_photos` to `agents/chat/tools.py` per contracts/agent-tool.md: the arguments mirror data-model.md `PhotoQueryDraft` and are resolved through `PhotoQueryResolver`; give `ChatDeps` a `gallery` client field and a server `utc_offset`; add it to `BASE_TOOLS` wrapped with `_errors_to_model`. Pass the gallery client into `ChatDeps` in `agents/chat/agent_factory.py`. Add one line to `DOCUMENT_CHAT_PROMPT` in `agents/chat/prompts.py`: use `search_photos` for photo requests and refine it on follow-ups. Makes T032 pass
- [x] T035 [US3] In `app/seraph_app/lib/src/chat/chat_models.dart`, add `ChatCitation.isPhoto` (data-model.md `ChatCitation.isPhoto`: the path extension is one the gallery shows; reuse the gallery's extension list rather than copying it)
- [x] T036 [US3] In `app/seraph_app/lib/src/chat/chat_widgets.dart`, render a reply's photo citations as a horizontal thumbnail strip of at most 50, using the gallery's cloud thumbnail loader (`gallery/gallery_image_loader.dart`) with Space coordinates; non-photo citations keep their text links
- [x] T037 [US3] In `app/seraph_app/lib/src/chat/chat_navigation.dart`, add `openChatPhoto(citations, index)`: set the gallery grid's filter to `GalleryAiFilter(keys: <the reply's photos>, label: 'From chat')` (data-model.md `GalleryAiFilter.label`), navigate to `GalleryView`, and open the viewer at the tapped photo. Show the `label` pill in the gallery pill bar (`gallery_view.dart`); removing it clears the filter. Makes T033 pass

**Checkpoint**: US1–US3 work. The same Photo Query gives the same photos in the Gallery and the chat (SC-004).

---

## Phase 6: User Story 4 - Corrections when a name or place is not known (Priority: P3)

**Goal**: Unknown people and places are named back to the user, and the rest of the search still applies.

**Independent Test**: quickstart §5 step 5. "Zoe in Paris" applies Paris and says no person called Zoe was
found.

- [x] T038 [P] [US4] Extend `app/seraph_app/test/gallery/gallery_view_test.dart`: a parse result with `unresolved.people = ["Zoe"]` and a resolved Place applies the Place pill and shows "No person called "Zoe""; an unresolved place shows "No photos taken in a place called "Atlantis""; both together show one combined message
- [x] T039 [US4] In `app/seraph_app/lib/src/gallery/gallery_view.dart`, show the `unresolved` names returned by `search.ask` (data-model.md `ResolvedPhotoQuery.unresolved.people`, `ResolvedPhotoQuery.unresolved.place`) as one snackbar after the pills are applied. Makes T038 pass

**Checkpoint**: all user stories are complete.

---

## Phase 7: Polish & Cross-Cutting Concerns

- [x] T040 [P] Update `.scratch/gallery-search-as-filter/spec.md` "Known ceilings": the 1000-hit cap now applies after Place and date, which the server filters. Point to this spec
- [x] T041 [P] Document `POST /v1/photos/query`, the `search_photos` tool and the eval script in `agents/` (the AGENTS.md agents structure list: `chat/photo_query.py`, `chat/gallery_client.py`, `api/photos.py`)
- [x] T042 Run the constitution III gates and report each result: `go build ./... && go test ./...` in `events`, `gallery`, `gallery-ai` and `api-gateway` (confirm the integration tests ran, not skipped); `uv run ruff check . && uv run mypy . && uv run pytest` in `agents`; `flutter analyze` (zero issues), `flutter test` and `flutter build web --release --base-href=/app/` in `app/seraph_app`. `android/` is untouched, so no APK build
- [x] T043 Run the [quickstart.md](quickstart.md) validation §2–§6 on the dev stack (web app in Chrome, not the browser pane) and `agents/scripts/eval_photo_query.py` (expect ≥ 90%); record the results in `specs/002-ask-your-photos/quickstart-run.md`

---

## Dependencies & Execution Order

### Phase Dependencies

- **Setup (T001–T002)**: none. T002 blocks T005, T007, T008 and T010.
- **Foundational (T003–T018)**: blocks every user story.
  - Metadata chain: T003 → T004 → T005; T006 → T007 → T008; T009 → T010 (after T007).
  - Filter chain: T011 → T012 → T013 → T014 → T015.
  - Agents: T016 and T017 in parallel → T018.
  - The metadata, filter and agents chains are independent of each other.
- **US1 (T019–T029)**: after Phase 2. T021 → T022 → T023 → T024; T025 → T026 → T027 → T028. The agents and app halves meet only through contracts/http.md, so they can run in parallel.
- **US2 (T030–T031)**: after T026 (`persons`). Independent of the rest of US1.
- **US3 (T032–T037)**: after Phase 2; T037 needs T026 (`label`). Independent of US1's parse endpoint.
- **US4 (T038–T039)**: after T027.
- **Polish (T040–T043)**: after the stories being shipped.
- **Convergence (T044–T052)**: after T043. T044 → T045; T046 → T047 (needs T045); T048 → T049 (app half, parallel with the agents half, they meet only through contracts/http.md); T050 any time; T051 after T045, T047 and T049; T052 after T051.

### User Story Dependencies

- **US1 (P1)**: Foundational only.
- **US2 (P1)**: shares the `GalleryAiFilter.persons` change (T026) with US1. The server side is in Phase 2.
- **US3 (P2)**: Foundational only, plus T026 for the filter label. It can ship before US1.
- **US4 (P3)**: builds on US1's `ask` flow.

### Parallel Opportunities

- Phase 2: three independent chains (gallery-ai/gallery metadata; search filters; agents client and resolver).
- US1: the agents half (T021–T024) and the app half (T025–T028) in parallel; T029 any time after T022.
- US3: the agents tool (T032, T034) in parallel with the app (T033, T035–T037).
- US2 and US3's app work touch different files (`gallery_view.dart` pills vs `chat/`), except the pill bar: do T031 and T037's pill change one after the other.

---

## Parallel Example: Phase 2

```bash
Task: "T003 + T004 + T005 gallery-ai metadata storage (gallery-ai/galleryai/service.go, migrations/000004_*)"
Task: "T011 + T012 + T013 gallery-ai search filters and places (gallery-ai/galleryai/api.go, messages.go)"
Task: "T016 gallery client in agents/chat/gallery_client.py"
Task: "T017 resolver tests in agents/tests/test_photo_query_resolver.py"
```

## Parallel Example: User Story 1

```bash
Task: "T019 parse endpoint tests in agents/tests/test_photos_api.py"
Task: "T020 app ask/fallback tests in app/seraph_app/test/gallery/gallery_view_test.dart"
```

## Parallel Example: User Story 3

```bash
Task: "T032 + T034 search_photos tool in agents/chat/tools.py"
Task: "T033 + T035 + T036 photo thumbnails in app/seraph_app/lib/src/chat/chat_widgets.dart"
```

---

## Implementation Strategy

### MVP First (User Story 1)

1. Phase 1 and Phase 2. Validate with quickstart §2–§3: metadata is backfilled and the server filters work.
2. Phase 3 (US1). Validate with quickstart §4–§5. Ship.

### Incremental Delivery

1. Foundation → US1 (search bar) → ship.
2. US2 (several people: two small app tasks) → ship.
3. US3 (chat photos) → ship. It can also go before US1 if the chat matters more, since it needs only Phase 2.
4. US4 (unresolved messages) → ship.

### Notes

- Each test task is written first and must fail before its implementation task.
- Commit per task or logical group, Conventional Commits scoped by module (`gallery-ai:`, `gallery:`, `agents:`, `app:`, `api-gateway:`, `events:`).
- Never edit generated files. These contracts are hand-written JSON structs (plan Complexity Tracking).

---

## Phase 8: Convergence

**Purpose**: The 2026-12-19 amendment (spec Clarifications): whole-word person matching, `ambiguous` names,
FR-018a. Agents and app only; no Go, NATS or schema change, `android/` untouched. Each test task comes
before the task it covers and must fail first.

- [ ] T044 [P] Extend `agents/tests/test_photo_query_resolver.py` per research R5: `"anna"` and `"smith anna"` resolve to Anna Smith with `ambiguous == []`; `"an"` lands in `unresolved.people`; with Persons "Anna" and "Anna Smith", `"Anna"` gives only "Anna" (exact wins); with Anna Smith and Anna Jones, `"Anna"` gives both in `persons` and one `ambiguous` entry `{name: "Anna", persons: [both]}`; two same-name Persons still collapse to one and raise no ambiguity; a Person reached by two typed names appears once; `ResolvedPhotoQuery` serializes `ambiguous` per contracts/http.md. Also extend `agents/tests/test_photos_api.py`: `POST /api/v1/photos/query` with an ambiguous name returns `ambiguous` in its 200 body in the contracts/http.md shape (Constitution IV: the app↔agents boundary) per FR-002 (missing)
- [ ] T045 In `agents/chat/photo_query.py`, implement R5 in `PhotoQueryResolver._match_people`: casefold and collapse whitespace; exact full-name matches win; otherwise every typed word must equal a whole word of the name; group matches by full name (most photos represents the group); add every group; dedupe persons by id; add `AmbiguousName {name, persons}` and `ResolvedPhotoQuery.ambiguous` (data-model.md). Update the module docstring. Makes T044 pass per FR-002 (missing)
- [ ] T046 [P] Extend `agents/tests/test_photo_tool.py`: with Anna Smith and Anna Jones, `search_photos(people=["Anna"])` searches with both ids and returns `ambiguous: [{name: "Anna", matched: ["Anna Smith", "Anna Jones"]}]` (contracts/agent-tool.md); a single match returns `ambiguous: []` per FR-018a (missing)
- [ ] T047 In `agents/chat/tools.py`, add `ambiguous` to the `search_photos` result per contracts/agent-tool.md and update its `people` docstring line (one line, what/when/when-not rule); in `agents/chat/prompts.py`, add one `DOCUMENT_CHAT_PROMPT` line: when `ambiguous` is non-empty, name the Persons each name matched and offer to search again with one full name. Makes T046 pass per FR-018a, US3/AC6 (missing)
- [ ] T048 [P] Extend `app/seraph_app/test/gallery/gallery_view_test.dart` (and the `GalleryParsedQuery.fromJson` test): a parse result with two persons and `ambiguous` for "Anna" applies both pills and shows `"Anna" matched Anna Smith and Anna Jones`; with an unresolved name as well, both appear in one snackbar; a missing or empty `ambiguous` shows nothing new per US4/AC3 (missing)
- [ ] T049 In `app/seraph_app/lib/src/gallery/mirror/gallery_mirror.dart` (data-model.md `GalleryParsedQuery.ambiguousPeople`), `gallery_search_controller.dart` (`GalleryAskResult`) and `gallery_view.dart` (`_unresolvedMessage` → one combined message), read `ambiguous` and show it in the existing snackbar after the pills are applied (research R8). Makes T048 pass per FR-002, US4/AC3 (missing)
- [ ] T050 [P] Update the `chat/photo_query.py` entry in `AGENTS.md` (agents structure): people match by full name or by whole words, a name matching several Persons adds all of them and is listed in `ambiguous` per plan R5 (partial)
- [ ] T051 Run the constitution III gates for the touched modules and report each result: `uv run ruff check . && uv run mypy . && uv run pytest` in `agents`; `flutter analyze` (zero issues), `flutter test` and `flutter build web --release --base-href=/app/` in `app/seraph_app`. No Go module or `android/` is touched per Constitution III (missing)
- [ ] T052 Run the new quickstart checks (§4 Anna Smith/Anna Jones parse checks, §5 step 6, §6 step 5) on the dev stack (web app in Chrome, not the browser pane) and `agents/scripts/eval_photo_query.py` to confirm no regression against the recorded 76.7%; append the results to `specs/002-ask-your-photos/quickstart-run.md` per SC-002, US3/AC6, US4/AC3 (missing)
