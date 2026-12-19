---

description: "Task list for Recent Playlist Actions"
---

# Tasks: Recent Playlist Actions

**Input**: Design documents from `/specs/004-recent-playlist-actions/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/, quickstart.md

**Tests**: Included. The spec does not ask for them, but constitution Principle IV requires an integration
test for the new music-service method, and the plan names the app tests.

**Organization**: Tasks are grouped by user story so each story can be implemented and tested on its own.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: Can run in parallel (different files, no dependencies)
- **[Story]**: Which user story this task belongs to (US1, US2, US3)

Paths are relative to the repository root. The app lives in `app/seraph_app/`; Flutter commands run there
with `/home/vortex/Development/flutter/flutter/bin/flutter`.

---

## Phase 1: Setup (Shared Infrastructure)

- [x] T001 [P] Add a "Recent playlist" entry to `CONTEXT.md`: one of the player's remembered queues (track
  file paths plus the track and position it was stopped at); one is current, the rest form a capped archive;
  distinct from a Subsonic Playlist (research.md R6)

---

## Phase 2: Foundational (Blocking Prerequisites)

None. US1 needs nothing new; the save machinery that US2 and US3 share is built in the US2 phase (US3 depends
on it, see Dependencies).

---

## Phase 3: User Story 1 - Play a recent playlist from a chosen track (Priority: P1) 🎯 MVP

**Goal**: Each track row of an expanded recent playlist is tappable and plays that playlist from the tapped
track at 0:00; Play and Add to queue are unchanged.

**Independent Test**: Expand a recent playlist stored at track 2 / 1:30, tap track 5 → track 5 is current at
position 0, the queue holds the playlist's paths, the entry is current and no new history entry exists.

### Tests for User Story 1

- [x] T002 [US1] Create `app/seraph_app/test/media_player/history_view_test.dart` (set up `FileService`/
  handler the way `test/media_player/audio_handler_history_test.dart` does, plus a fake
  `AudioPlayerController` recording `play()`): (a) tapping track *i* of an archived entry promotes it and
  leaves the handler's current entry at `index` *i* and `positionMs` 0 (data-model.md
  `Recent playlist.index`, `Recent playlist.positionMs`), with archive length one smaller and no duplicate;
  (b) tapping track *i* of the current entry does the same with no new entry; (c) Play still restores the
  stored index and position; (d) `play()` is called after a tap. Confirm the tests fail first.

### Implementation for User Story 1

- [x] T003 [US1] In `app/seraph_app/lib/src/media_player/history_view.dart`, give `_play` an optional track
  index: after the existing promote step, when a track is given, restore a copy of the current
  `HistoryEntry` with `index` = track and `positionMs` = 0 (same `paths`, `lastPlayed`) instead of the stored
  entry; then `play()`. Add `onTap: () => _play(state, archiveIndex, track: i)` to each track `ListTile`
  (iterate with an index, the paths may repeat). Do not use `setPlaylist` (research.md R1). Make T002 pass.

**Checkpoint**: US1 works on its own.

---

## Phase 4: User Story 2 - Save a recent playlist as a music-library playlist (Priority: P2)

**Goal**: "Save as playlist" on each recent playlist creates a new library playlist (name prefilled with its
label) or appends to an existing one, skipping tracks not in the library.

**Independent Test**: Save a recent playlist under a new name → Music → Playlists shows it with the same
tracks in order; a playlist with an out-of-library track reports 1 skipped.

### Tests for User Story 2

- [x] T004 [P] [US2] In `music/music/library_integration_test.go`, add `TestGetSongsByPath` covering
  contracts/subsonic-get-songs-by-path.md: visible paths return their songs with `path` equal to the request;
  a path outside the caller's folders, another user's path, a tombstoned track and a malformed path are all
  omitted; a duplicated path yields one entry; no `path` → error 10; 5001 paths → error 0 `too many paths`.
  Follow the existing helpers in that file (`libraryTrackId`, request via NATS). Run with `DOCKER_HOST` set to
  the Rancher socket and confirm the test ran (not skipped) and failed.
- [x] T005 [P] [US2] In `app/seraph_app/test/music/subsonic_client_test.dart`, add tests that
  `getSongsByPath` sends a form-encoded POST with one `path` field per path and returns a path → id map, and
  that `updatePlaylist` now sends its `songIdToAdd` list as a form-encoded POST.
- [x] T006 [P] [US2] In `app/seraph_app/test/music/music_playlists_view_test.dart` (extend its
  `_FakeSubsonicClient` with `getSongsByPath`), add sheet tests for the `paths` source: ids passed to
  `updatePlaylist` follow the source order with duplicates kept (data-model.md `Path match.songIds`); the
  success snack bar reports the skipped count (data-model.md `Path match.skipped`); no match → "None of these
  tracks are in your music library" and neither `createPlaylist` nor `updatePlaylist` is called; "New
  playlist…" opens the name dialog prefilled with `initialName`; cancelling creates nothing
  (contracts/app-ui.md).

### Implementation for User Story 2

- [x] T007 [P] [US2] In `subsonic/spec/spec.go`, add `type SongsByPath struct { List []*TrackChild
  \`xml:"song" json:"song"\` }` and `Response.SongsByPath *SongsByPath` with tags
  `xml:"songsByPath" json:"songsByPath,omitempty"` (contracts/subsonic-get-songs-by-path.md "Spec change").
- [x] T008 [US2] In `music/music/library.go`, add `subsonicGetSongsByPath` per
  contracts/subsonic-get-songs-by-path.md: read `path` values (`p.GetOrList`), error 10 if none, error 0
  `too many paths` above 5000; `visibleBrowse`; split each path at the first `/` into spaceProviderId and
  `/`-prefixed Space path; `toPhysical` each (drop misses); one `Find` with the visibility filter `andFilter`ed
  with `$or` of `{providerId, path}` pairs; render with `songChildren` (needs a `browseScope` with the folders
  and userId, as `scopeOf` builds); dedupe by path. Register it as `table["getSongsByPath"]` in
  `music/music/subsonic.go`. Depends on T007. Make T004 pass; `gofmt`.
- [x] T009 [US2] In `app/seraph_app/lib/src/music/subsonic_client.dart`: give `call` a named `post` flag that
  sends the same parameters as a form-encoded `dio.post` body (repeated keys for lists) instead of query
  parameters (research.md R3); send `updatePlaylist` with `post: true`; add
  `Future<Map<String, String>> getSongsByPath(List<String> paths)` (POST, parses `songsByPath.song` into
  path → id, ignoring entries without both). Make T005 pass.
- [x] T010 [US2] In `app/seraph_app/lib/src/music/music_playlists_view.dart`: add `String initialName = ''`
  to `showPlaylistNameDialog` (prefills the field); add `List<String>? paths` and `String initialName` to
  `showAddToPlaylistSheet`/`_AddToPlaylistSheet`; for paths, `_songIds()` calls `getSongsByPath` and builds
  the ordered ids and skipped count (data-model.md `Path match.songIds`, `Path match.skipped`); with no ids
  show the "None of these tracks…" snack bar and create nothing; otherwise append in one `updatePlaylist`
  and show the success text from contracts/app-ui.md. Resolve ids before `createPlaylist` so nothing is
  created when none match. Depends on T009. Make T006 pass.
- [ ] T011 [US2] In `app/seraph_app/lib/src/media_player/history_view.dart`, add a "Save as playlist"
  `TextButton.icon` (`Icons.playlist_add_check`) to each entry's action row that calls
  `showAddToPlaylistSheet(context, client: Get.find<SubsonicClient>(), paths: entry.paths, initialName:
  historyLabel(entry, DateTime.now()))`. Depends on T003 (same file) and T010.
- [ ] T012 [US2] In `app/seraph_app/test/media_player/history_view_test.dart`, add a test that the Save as
  playlist button opens the add-to-playlist sheet (register a fake `SubsonicClient` with `Get.put`) and that
  the history and queue are unchanged afterwards (FR-011).

**Checkpoint**: US1 and US2 work on their own.

---

## Phase 5: User Story 3 - Save the playing queue as a music-library playlist (Priority: P3)

**Goal**: The queue drawer saves the current queue, in its shown order, through the same sheet.

**Independent Test**: Reorder/trim a queue, save it from the queue drawer → the library playlist matches the
queue as shown; the button is absent for an empty queue; playback is not interrupted.

### Tests for User Story 3

- [ ] T013 [P] [US3] Create `app/seraph_app/test/media_player/queue_view_test.dart`: with a fake
  `AudioPlayerController` whose `queueItems` carry `extras['path']`, the header shows a "Save as playlist"
  icon button only when the queue is not empty, and tapping it opens the add-to-playlist sheet; with a fake
  `SubsonicClient` the ids passed to `updatePlaylist` follow queue order.

### Implementation for User Story 3

- [ ] T014 [US3] In `app/seraph_app/lib/src/media_player/queue_view.dart`, add an `IconButton`
  (`Icons.playlist_add_check`, tooltip "Save as playlist") to the header row between the title and the track
  count, only when `items` is not empty, calling `showAddToPlaylistSheet(context, client:
  Get.find<SubsonicClient>(), paths: [for (final i in items) i.extras!['path'] as String])` with an empty
  name. Depends on T010. Make T013 pass.

**Checkpoint**: All stories work.

---

## Phase 6: Polish & Cross-Cutting Concerns

- [ ] T015 Go gates: `go build ./... && go test ./...` in `subsonic/`, `music/` and `api-gateway/`
  (`DOCKER_HOST` set; report skipped integration tests as skipped, not passed); `gofmt -l` is empty.
- [ ] T016 Flutter gates in `app/seraph_app/`: `dart format` the touched files, `flutter analyze` reports zero
  issues, `flutter test` passes.
- [ ] T017 Flutter web release build: `flutter build web --release --base-href=/app/` succeeds (no
  `android/` change, so no APK build; add it if one appears).
- [ ] T018 Run the manual scenarios in `specs/004-recent-playlist-actions/quickstart.md` against the dev stack
  (web gallery hangs in the browser pane; use Chrome for the web build).

---

## Dependencies & Execution Order

### Phase Dependencies

- **Setup (Phase 1)**: none.
- **Foundational (Phase 2)**: empty.
- **US1 (Phase 3)**: none.
- **US2 (Phase 4)**: none on US1 except T011, which edits the same file as T003 (do T003 first).
- **US3 (Phase 5)**: depends on T010 (sheet `paths` source) and therefore T009.
- **Polish (Phase 6)**: after the stories you ship.

### Within Each Story

- Tests first, failing; then implementation.
- T007 → T008 (server); T009 → T010 → T011/T014 (app).

### Parallel Opportunities

- T001, T002, T004, T005, T006, T007 touch different files and can start together.
- Server (T004, T007, T008) and app (T005, T006, T009, T010) halves of US2 are independent until manual
  testing.
- After T010: T011–T012 (US2) and T013–T014 (US3) can run in parallel.

---

## Parallel Example: User Story 2

```bash
Task: "T004 TestGetSongsByPath in music/music/library_integration_test.go"
Task: "T005 getSongsByPath/POST tests in app/seraph_app/test/music/subsonic_client_test.dart"
Task: "T006 sheet paths-source tests in app/seraph_app/test/music/music_playlists_view_test.dart"
Task: "T007 SongsByPath type in subsonic/spec/spec.go"
```

---

## Implementation Strategy

### MVP First (User Story 1 Only)

1. T001
2. T002 → T003
3. **Stop and validate**: quickstart scenario 1; T016–T017 gates.

### Incremental Delivery

1. US1 → gates → ship (app only).
2. US2 → gates (Go + Flutter) → ship; the music service must be deployed before or with the app.
3. US3 → gates → ship.

---

## Notes

- `[P]` = different files, no dependency on incomplete tasks.
- Commit per story with Conventional Commits scoped by module (`app:`, `music:`, `subsonic:`).
- Deploy order matters for US2/US3: an app calling `getSongsByPath` on an old music service gets a
  "not supported" error, which the sheet shows as a failure.
