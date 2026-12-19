---

description: "Task list for A More Helpful Chat Agent"
---

# Tasks: A More Helpful Chat Agent

**Input**: Design documents from `specs/003-helpful-chat-agent/`

**Prerequisites**: [plan.md](plan.md), [spec.md](spec.md), [research.md](research.md), [data-model.md](data-model.md),
[contracts/](contracts/), [quickstart.md](quickstart.md)

**Tests**: Included. The constitution requires them (Principle IV: agents tested with `FunctionModel`, no
monkeypatching of private functions; boundaries covered against real dependencies). Write each test task
first and see it fail.

**Organization**: by user story (spec.md US1–US4). Agent tests use the fixtures in `agents/tests/conftest.py`
and doubles in `agents/tests/support.py`.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: parallelizable (different files, no dependency on an incomplete task)
- **[Story]**: US1–US4
- Agents gates: `uv run ruff check . && uv run mypy . && uv run pytest` in `agents/`. Flutter is at
  `/home/vortex/Development/flutter/flutter/bin/flutter`.

---

## Phase 1: Setup

- [x] T001 Add **Agent Link** to `CONTEXT.md` (new "Chat agent" section): "Something the agent's answer points to (a file, folder, album, track or playlist), created only from what the agent's tools returned and stored with the answer so it keeps working." _Avoid_: citation, source, URL. Must land before code uses the term

---

## Phase 2: Foundational (Blocking Prerequisites)

**Purpose**: the link model every story's tools write to. US1–US3 all produce Agent Links.

- [x] T002 Write `agents/tests/test_links.py`: `ChatDeps.links` assigns `ref`s `L1, L2, …` in order of first appearance (data-model.md `Agent Link.ref`); adding the same item twice keeps one entry and one ref (unique by data-model.md `Agent Link.kind`, `Agent Link.provider_id`, `Agent Link.path`, `Agent Link.target_id`); a persisted turn stores `kind`, `target_id`, `context_id` and `label`, and reads them back through the session API; a legacy row (`kind` NULL, `label` NULL) reads back as a file link labelled with its path (data-model.md `Agent Link.label`); the migration on an existing `chat_turn_sources` table adds the columns and lets an album and a playlist (both with empty path) coexist in one message
- [x] T003 Create `agents/chat/links.py` with `AgentLink` (fields per data-model.md Agent Link: `Agent Link.kind`, `Agent Link.provider_id`, `Agent Link.path`, `Agent Link.target_id`, `Agent Link.context_id`, `Agent Link.label`, `Agent Link.ref`) and a `LinkCollector` (`add(link) -> ref`, de-duplication, `to_dicts()`). Replace `ChatDeps.citations`, `_citation_from_hit` and `_citations_from_hits` in `agents/chat/tools.py` with `ChatDeps.links: LinkCollector`, and update `search_knowledge_base` to add file links. Update every reader of `citations` in `agents/chat/turns.py` (the de-dup and persistence)
- [x] T004 Add the nullable columns `kind`, `target_id`, `context_id`, `label` and `ref` to `ChatTurnSource` in `agents/documents/models.py`, and widen its unique constraint to `(session_id, assistant_message_id, kind, provider_id, path, target_id)`. In `agents/db/migrations.py`, add the columns if missing and replace `uq_chat_turn_sources_message_provider_path` with the widened constraint (additive; existing rows keep NULLs). Persist the new fields in `agents/chat/turns.py`, read them in `agents/chat/session_service.py` `_citations_by_message`, and add them as optional fields of `FileCitationResponse` in `agents/api/models.py` (contracts/app.md). Makes T002 pass
- [ ] T005 [P] In `app/seraph_app/lib/src/chat/chat_models.dart`, rename `ChatCitation` to `ChatLink` (keeping `fromJson` tolerant of missing keys and of the legacy string form) with `kind`, `targetId`, `contextId` and `ref`, and a `destination` getter per the table in data-model.md "Chat citation / link" (`file`/missing → the current `viewerPath` route). Update the callers in `chat_controller.dart`, `chat_widgets.dart` and `chat_navigation.dart`, and the existing tests in `app/seraph_app/test/chat/`

**Checkpoint**: links persist with kinds and refs; existing chats still render.

---

## Phase 3: User Story 1 - Browse my files from the top (Priority: P1) 🎯 MVP

**Goal**: The agent lists Spaces and walks any folder from the top, in the file browser's coordinates.

**Independent Test**: quickstart §2: Spaces listed; a depth-3 folder found from a description; the mount
whose name differs from its provider works; the second user gets "no access".

### Tests for User Story 1

- [ ] T006 [P] [US1] Rewrite `agents/tests/test_file_access.py` with a spaces-resolve double and a file provider double: a path in Space coordinates (data-model.md `Space location.space`, `Space location.path`) resolves to the real provider and path, also for a mount with `spaceProviderId != providerId` and a non-root path (the R1 bug); `..` escaping the Space is rejected; an unknown or unassigned Space fails with "no access to a space called …"; `list_folder` sorts folders first and pages at 200 with `total`/`has_more` (data-model.md `Folder listing page.entries`, `Folder listing page.page`, `Folder listing page.total`, `Folder listing page.has_more`); the resolve is called once per Space per turn
- [ ] T007 [P] [US1] Write `agents/tests/test_file_tools.py` with `FunctionModel`: the five tools in contracts/agent-tools.md (Files) return the documented shapes and add one link per returned item (folder for `is_dir`, else file) with a matching `ref`; `read_file` on a folder or a binary file fails naming the right tool; the old tool names are gone from the agent's tool list. Update `test_every_tool_says_what_it_does_when_to_use_it_and_when_not` in `agents/tests/test_agent_factory.py` to cover the new tools
- [ ] T008 [P] [US1] Extend the file-indexer search test (`file-indexer/fileindexer/`, the existing search test file, or a new `search_test.go` next to `search.go`) so a directory hit carries `"isDir": true` and a file hit `false`; extend `agents/tests/test_search_client.py` so `SearchFileHit.is_dir` is read and defaults to false when the key is missing

### Implementation for User Story 1

- [ ] T009 [P] [US1] In `file-indexer/fileindexer/search.go`, add `"isDir": file.IsDir` to the reply map (contracts/nats.md `seraph.search`). Read `is_dir` in `agents/chat/search_client.py` (`SearchFileHit.is_dir`). Makes T008 pass
- [ ] T010 [US1] In `agents/spaces/client.py`, add `resolve(user_id, space) -> (provider_id, path, read_only)` over `seraph.spaces.resolve` and `list_space_names(user_id)` (the user's distinct `spaceProviderId`s, sorted) per contracts/nats.md. Rework `agents/chat/file_access.py` to Space coordinates: `_authorize` becomes resolve + join + `..` check, cached per instance per turn; add `list_spaces` and paged `list_folder`; rename `stat_file` → `file_info` and `read_file_excerpt` → `read_file`. Drop the scope-prefix path for file access (keep `get_scopes_for_user` if the knowledge base still uses it). Makes T006 pass
- [ ] T011 [US1] Replace the file tools in `agents/chat/tools.py` with `list_spaces`, `list_folder`, `search_files`, `file_info` and `read_file` per contracts/agent-tools.md, each adding its items to `ctx.deps.links` and returning the `ref`s. Update `FILE_TOOLS`, and build `AgentFileAccessService` with a per-turn instance in `agents/chat/agent_factory.py` so the resolve cache is per turn. Makes T007 pass
- [ ] T012 [US1] In `agents/chat/prompts.py` `DOCUMENT_CHAT_PROMPT`: when a location is unknown, start with `list_spaces` and walk with `list_folder`; when a listing `has_more`, say so or fetch the next page; the agent can only look, never change files (spec edge case)
- [ ] T013 [US1] Extend `agents/tests/test_chat_docker_integration.py` with a real walk: ask for the Spaces, then for a nested folder's contents, and check the streamed answer's links contain that folder's entries (quickstart §2)

**Checkpoint**: US1 works on its own. Answers already carry file and folder links (shown in the list
under the answer).

---

## Phase 4: User Story 2 - Answers link to the thing they mention (Priority: P1)

**Goal**: Inline `ref:` links and the link list open the right page for every kind.

**Independent Test**: quickstart §3: file, folder and (once US3 exists) music links open their pages;
deleted targets show "No longer available"; old chats still work.

### Tests for User Story 2

- [ ] T014 [P] [US2] Extend `app/seraph_app/test/chat/chat_widgets_test.dart`: `[x](ref:L2)` with L2 in the message's links is tappable and navigates to that link's destination; an unknown `ref:` renders as plain text; an `http:` or `file:` link in an answer is not followed; each kind in the link list shows its icon and opens its destination (data-model.md "Chat citation / link" table); a legacy citation without `kind` opens the file viewer as before
- [ ] T015 [P] [US2] Write `app/seraph_app/test/file_viewer/file_link_test.dart` (or extend the existing file viewer/browser tests): a file or folder path with spaces, `#`, `?`, `%` and non-Latin letters round-trips through the link and opens the right item; a missing file in the viewer and a missing folder in the browser show "No longer available"

### Implementation for User Story 2

- [ ] T016 [US2] In `app/seraph_app/lib/src/chat/chat_widgets.dart`, give `MarkdownBody` an `onTapLink` that resolves `ref:` against the message's `ChatLink`s (data-model.md `Agent Link.ref`) and ignores every other scheme; render an unresolved `ref:` link as plain text (a custom link builder or a pre-pass that strips it). In the link list, show an icon per kind and the link's label. Makes T014 pass
- [ ] T017 [US2] In `app/seraph_app/lib/src/chat/chat_navigation.dart`, replace `openChatCitation` with `openChatLink(ChatLink)`, which navigates to `destination` and URL-encodes paths with `Uri.encodeQueryComponent` (file → `FileViewerView.routeName`, folder → `FileBrowserView.routeName`, music → the routes from T026)
- [ ] T018 [US2] Make the file viewer (`app/seraph_app/lib/src/file_viewer/`) and the file browser (`app/seraph_app/lib/src/file_browser/file_browser_controller.dart`) show "No longer available" for a path that doesn't exist (404 from WebDAV), instead of an error page (FR-009). Makes T015 pass
- [ ] T019 [US2] Add the link rule to `DOCUMENT_CHAT_PROMPT` in `agents/chat/prompts.py`: link anything mentioned from a tool result as `[text](ref:Ln)` and never write paths or URLs as links (contracts/agent-tools.md, Prompt additions); add a `FunctionModel` test in `agents/tests/test_links.py` checking that the refs in a tool result match the persisted links

**Checkpoint**: US1 and US2 deliver linked file answers end to end.

---

## Phase 5: User Story 3 - Ask about my music (Priority: P2)

**Goal**: Read-only music search with links to album, track and playlist pages.

**Independent Test**: quickstart §4: artist albums, a track by title, the playlists; "play"/"skip"/"add to
playlist" are declined and change nothing.

### Tests for User Story 3

- [ ] T020 [P] [US3] Write `agents/tests/test_music_client.py`: the client sends `seraph.music.subsonic` with the turn's `userId` and `client = "seraph-agent"`; every method outside the allowlist in contracts/nats.md (e.g. `scrobble`, `star`, `createPlaylist`, `updatePlaylist`, `setRating`) raises before anything is sent; Subsonic error 70 becomes "not found"
- [ ] T021 [P] [US3] Write `agents/tests/test_music_tools.py` with `FunctionModel` and a Subsonic double: each tool in contracts/agent-tools.md (Music) returns Music items (data-model.md "Music items returned to the model") and adds album, track (with data-model.md `Agent Link.context_id` = album id) and playlist links with refs; no music folder gives "no music library is set up"; an empty library gives an empty result; the tool list contains no playback or edit tool
- [x] T022 [P] [US3] Write `app/seraph_app/test/music/music_routes_test.dart`: `/music/album?id=` opens the album; `&track=` highlights and scrolls to that track; `/music/playlist?id=` opens the playlist; an unknown id shows "No longer available"; opened directly, back goes to `/music`

### Implementation for User Story 3

- [ ] T023 [US3] Create `agents/music/__init__.py` and `agents/music/client.py`: a `MusicClient(nc)` with `call(user_id, method, params)` enforcing the allowlist from contracts/nats.md, plus typed helpers for the seven methods. Add a `FakeMusicClient` to `agents/tests/support.py`. Makes T020 pass
- [ ] T024 [US3] Create `agents/chat/music_tools.py` with `search_music`, `artist_albums`, `album_tracks`, `list_playlists` and `playlist_tracks` per contracts/agent-tools.md (Music), each adding links to `ctx.deps.links`; add `MUSIC_TOOLS` and a `music` client field on `ChatDeps`; wire `MusicClient` in `agents/app/main.py` and `agents/chat/agent_factory.py`; add the no-playback rule to `DOCUMENT_CHAT_PROMPT` in `agents/chat/prompts.py`. Makes T021 pass
- [x] T025 [US3] In `app/seraph_app/lib/src/music/music_view.dart`, make `_Actions` public as `MusicActions` with a `MusicActions.fromGet()` constructor (registered `SubsonicClient` and `MusicPlayback`), and use it in `MusicView`
- [x] T026 [US3] Create `app/seraph_app/lib/src/music/music_routes.dart` with `GetPage`s for `/music/album` and `/music/playlist` (contracts/app.md Routes), building `AlbumDetailView` / `MusicPlaylistDetailView` from `MusicActions.fromGet()`; register them in `app/seraph_app/lib/src/app.dart`; back when opened directly goes to `/music`
- [x] T027 [US3] In `app/seraph_app/lib/src/music/music_detail_views.dart` (`AlbumDetailView`) and `app/seraph_app/lib/src/music/music_playlists_view.dart` (`MusicPlaylistDetailView`), add an optional `highlightTrackId` to `AlbumDetailView` (highlight and scroll into view), and show "No longer available" when the server answers not found. Makes T022 pass

**Checkpoint**: US1–US3 work; SC-004 can be checked.

---

## Phase 6: User Story 4 - The chat looks like the rest of the app (Priority: P3)

**Goal**: One top bar inside a chat; back always returns to the chat list.

**Independent Test**: quickstart §5 on phone and desktop sizes, including a direct link.

- [ ] T028 [P] [US4] Extend `app/seraph_app/test/chat/chat_view_test.dart`: on a compact size, selecting a session pushes `/chat/session?id=` with exactly one `AppBar` (back, title) and no main bar; back (button and `maybePop`) returns to the list with the main bar; opening `/chat/session?id=` directly and going back lands on `/chat`; the title updates when the session is renamed; on a large size, `/chat` shows one main bar over the split view and `/chat/session?id=` redirects to `/chat` with that session selected
- [ ] T029 [US4] Create `app/seraph_app/lib/src/chat/chat_session_view.dart` (`ChatSessionView`, route `/chat/session`) with a `Scaffold` whose `AppBar` holds back and the session title (from the controller, reactive), and whose body is `ChatConversationPane`. Register it in `app/seraph_app/lib/src/app.dart`. Back pops when there is a previous route, otherwise `Get.offNamed(ChatView.routeName)`
- [ ] T030 [US4] In `app/seraph_app/lib/src/chat/chat_view.dart`, drop `showCompactConversation`: on a compact layout selecting a session pushes `ChatSessionView`; on a large layout keep the split view, and redirect `/chat/session` to `/chat` with the session selected. In `app/seraph_app/lib/src/chat/chat_widgets.dart`, remove `ChatConversationPane`'s header bar and `onBack`, and show the title as an in-pane heading only on the large layout. Makes T028 pass

**Checkpoint**: all stories complete.

---

## Phase 7: Polish & Cross-Cutting Concerns

- [ ] T031 [P] Update the agents section of `AGENTS.md` (chat/ structure: `links.py`, `music_tools.py`, the `music/` client; the Pydantic AI patterns: tools add to `ctx.deps.links`, not `citations`; inline `ref:` links) per the writing-for-agents rules
- [ ] T032 Run the constitution III gates and report each result: `uv run ruff check . && uv run mypy . && uv run pytest` in `agents/`; `go build ./... && go test ./...` in `file-indexer/`; `flutter analyze` (zero issues), `flutter test` and `flutter build web --release --base-href=/app/` in `app/seraph_app/`. No `android/` change, so no APK build
- [ ] T033 Run [quickstart.md](quickstart.md) §2–§5 on the dev stack (web in Chrome, plus Android for SC-003) and record the results in `specs/003-helpful-chat-agent/quickstart-run.md`

---

## Dependencies & Execution Order

### Phase Dependencies

- **Setup (T001)** → everything.
- **Foundational (T002–T005)**: T002 → T003 → T004; T005 (app) runs in parallel with T002–T004. Blocks all stories.
- **US1 (T006–T013)**: T006, T007 and T008 in parallel; T009 any time; T010 → T011 → T012 → T013.
- **US2 (T014–T019)**: after Phase 2. Inline links can be built against US1's file links; T017's music destinations need T026.
- **US3 (T020–T027)**: after Phase 2. Agents (T020–T024) and app (T022, T025–T027) in parallel.
- **US4 (T028–T030)**: independent of US1–US3 (app chat layout only). It touches `chat_widgets.dart` like T016, so do it after T016 or rebase carefully.
- **Polish (T031–T033)**: last.

### User Story Dependencies

- **US1**: Foundational only. The MVP.
- **US2**: Foundational; its full check needs US1 (file links) and US3 (music links). The mechanism itself needs neither.
- **US3**: Foundational; its links become tappable with US2's T016/T017.
- **US4**: none.

### Parallel Opportunities

- Phase 2: T005 (app) next to T002–T004 (agents).
- US1: T006, T007, T008 and T009 together.
- US3: the agents half (T020, T021, T023, T024) and the app half (T022, T025–T027) together.
- US4 can go to a separate worker at any time (watch the shared `chat_widgets.dart`).

---

## Parallel Example: User Story 1

```bash
Task: "T006 file access tests in agents/tests/test_file_access.py"
Task: "T007 file tool tests in agents/tests/test_file_tools.py"
Task: "T008 + T009 isDir in file-indexer/fileindexer/search.go and agents/chat/search_client.py"
```

## Parallel Example: User Story 3

```bash
Task: "T020 + T023 read-only music client in agents/music/client.py"
Task: "T022 + T025 + T026 + T027 music deep-link routes in app/seraph_app/lib/src/music/"
```

---

## Implementation Strategy

### MVP First (User Story 1)

1. T001, Phase 2.
2. US1 → validate quickstart §2. The agent can now walk the tree, and its answers list file and folder links.

### Incremental Delivery

1. US1 (browse from the top) → ship.
2. US2 (inline links, every kind's destination, "No longer available") → ship.
3. US3 (music) → ship.
4. US4 (chat layout) → ship. It can also go first, since it's independent.

### Notes

- Test tasks are written first and must fail before their implementation task.
- Commits use Conventional Commits scoped by module (`agents:`, `app:`, `file-indexer:`).
- The agent stays read-only: no task adds a tool that changes files, playback, playlists, stars or ratings.
