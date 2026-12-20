---

description: "Task list for Music Navigation & Layout"
---

# Tasks: Music Navigation & Layout

**Input**: Design documents from `/specs/005-music-navigation-layout/`

**Prerequisites**: [plan.md](plan.md), [spec.md](spec.md), [research.md](research.md),
[data-model.md](data-model.md), [contracts/music-ui.md](contracts/music-ui.md), [quickstart.md](quickstart.md)

**Tests**: Included. The plan names a widget test file per source file, and the constitution
(principles III and IV) requires tested, gated changes. Write each story's tests first and watch them
fail. Existing tests that a story's UI change breaks are updated in that story's phase.

**Organization**: Tasks are grouped by user story so each story can be built and checked on its own.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: Can run in parallel (different files, no dependency on an unfinished task)
- **[Story]**: The user story the task belongs to (US1–US5 from spec.md)

## Path Conventions

Single Flutter module. Source: `app/seraph_app/lib/src/music/`. Tests: `app/seraph_app/test/music/`.
Run Flutter commands from `app/seraph_app/` with `/home/vortex/Development/flutter/flutter/bin` on `PATH`.

---

## Phase 1: Setup

**Purpose**: Know the baseline before changing anything

- [x] T001 From `app/seraph_app/`, run `flutter pub get`, `flutter analyze` and `flutter test test/music/`, and record the baseline. Analyze is expected to report zero issues. Note any test that already fails so it is not later blamed on this feature.

---

## Phase 2: Foundational (Blocking Prerequisites)

**Purpose**: The shared page-open helpers and the track overflow menu that US1, US2 and US3 build on (research R2, R4)

**⚠️ CRITICAL**: US1–US3 cannot start until this phase is done. US4 and US5 do not depend on it.

- [x] T002 Add the public functions `openMusicAlbum(context, {client, albumId, highlightTrackId, onPlayAll, onPlay, onPlayNext})`, `openMusicFolder(context, {client, directoryId, …handlers})` and `openMusicArtist(context, {client, artistId, …handlers})` in `app/seraph_app/lib/src/music/music_detail_views.dart`. Each one does a plain `Navigator.of(context).push(MaterialPageRoute(...))` of `AlbumDetailView`, `FolderDetailView` or `ArtistDetailView`, passing the client and the three play handlers through unchanged (research R4).
- [x] T003 Make the private helpers `_openAlbum` and `_openArtist` in `app/seraph_app/lib/src/music/music_view.dart` call `openMusicAlbum` and `openMusicArtist` with `MusicActions`' client and handlers, instead of building the routes themselves. Behaviour stays the same. Depends on T002.
- [x] T004 Add a `TrackMenuButton` widget to `app/seraph_app/lib/src/music/music_detail_views.dart`: a Material `PopupMenuButton` with the `Icons.more_vert` icon and the tooltip "More actions".
  - Constructor parameters: the track, the client, the three play handlers, and the flags `showPlayNext`, `showGoToAlbum` and `showGoToFolder`.
  - Items, in this order: "Play next", "Add to playlist", "Go to album", "Go to folder". Each appears only under the rules in `contracts/music-ui.md` § Track overflow menu.
  - "Add to playlist" needs `data-model.md` TrackChild.id. "Go to album" needs `data-model.md` TrackChild.albumId and calls `openMusicAlbum` with `highlightTrackId` set to the track id. "Go to folder" needs `data-model.md` TrackChild.parent and calls `openMusicFolder` with it as the `data-model.md` MusicDirectory.id to load. "Play next" calls `onPlayNext`, and "Add to playlist" calls the existing `showAddToPlaylistSheet` with `songId`.
  - Depends on T002.
- [x] T005 [P] Add widget tests for `TrackMenuButton` alone to `app/seraph_app/test/music/music_detail_views_test.dart`:
  - Every item shows when every flag and field is present.
  - "Go to album" is hidden when `albumId` is null or `showGoToAlbum` is false, and "Go to folder" is hidden when `parent` is null or `showGoToFolder` is false.
  - "Play next" calls the handler.
  - Use the existing `_FakeSubsonicClient`.

**Checkpoint**: The helpers and the menu exist. No screen uses the menu yet, so there is no visible change.

---

## Phase 3: User Story 1 - Jump from a track to its album or folder (Priority: P1) 🎯 MVP

**Goal**: Every track row in search results, Starred, album, folder and Subsonic Playlist pages has a ⋮ menu offering Go to album and/or Go to folder (FR-001 to FR-006).

**Independent Test**: Search for a track. From its ⋮ menu, Go to album opens the album with the track highlighted, and back returns to the same results. Go to folder opens the folder that holds the file. On an album page the menu has no Go to album, and on a folder page it has no Go to folder.

### Tests for User Story 1

- [x] T006 [P] [US1] Add widget tests to `app/seraph_app/test/music/music_detail_views_test.dart`:
  - The ⋮ menu on an album track row offers "Go to folder" but not "Go to album". Choosing it pushes `FolderDetailView`, which calls `getMusicDirectory` with the track's `parent`.
  - The ⋮ menu on a folder track row offers "Go to album" but not "Go to folder". Choosing it pushes `AlbumDetailView`, which calls `getAlbum` with `albumId`, and the row is highlighted.
- [x] T007 [P] [US1] Add widget tests to `app/seraph_app/test/music/music_view_test.dart`:
  - A search-result track's ⋮ "Go to album" opens the album with that track highlighted, and back shows the same search results again.
  - A Starred track's ⋮ "Go to folder" opens the folder.
- [x] T008 [P] [US1] Add widget tests to `app/seraph_app/test/music/music_playlists_view_test.dart`: a playlist entry's ⋮ offers both "Go to album" and "Go to folder", and each opens its page.

### Implementation for User Story 1

- [x] T009 [US1] Album page track row (`_AlbumDetailViewState._trackTile`) in `app/seraph_app/lib/src/music/music_detail_views.dart`: append `TrackMenuButton(showGoToAlbum: false, showGoToFolder: true, showPlayNext: false, …)` to the trailing row. Leave the existing inline buttons alone for now. Depends on T004.
- [x] T010 [US1] Folder page track row (`_FolderDetailViewState._audioTile`) in `app/seraph_app/lib/src/music/music_detail_views.dart`: append `TrackMenuButton(showGoToAlbum: true, showGoToFolder: false, showPlayNext: false, …)`. Depends on T004.
- [x] T011 [P] [US1] Search and Starred rows (`_trackTile`) in `app/seraph_app/lib/src/music/music_view.dart`: add `trailing: TrackMenuButton(showGoToAlbum: true, showGoToFolder: true, showPlayNext: true, …)` built from `MusicActions`. Tapping the row still plays. Depends on T004.
- [x] T012 [P] [US1] Subsonic Playlist entries (`_MusicPlaylistDetailViewState._entryTile`) in `app/seraph_app/lib/src/music/music_playlists_view.dart`: make the trailing area a `Row(mainAxisSize: MainAxisSize.min)` with the existing "Remove from playlist" button, then `TrackMenuButton(showGoToAlbum: true, showGoToFolder: true, showPlayNext: true, …)` built from the view's client and handlers. Depends on T004.

**Checkpoint**: US1 works. On the album and folder pages a row now has four buttons (Star, Add to playlist, Play next, ⋮) until US2 slims it down.

---

## Phase 4: User Story 2 - Track actions fit on a phone-width row (Priority: P1)

**Goal**: At most three inline buttons per track row, with every earlier action still reachable (FR-007, FR-008; table R3 in research.md).

**Independent Test**: At 360 px width, album and folder rows show Star, Play next and ⋮, and Add to playlist is in the menu. Search, Starred and playlist rows keep the actions they had before (tap to play, Remove from playlist) and offer Play next and Add to playlist from the menu. A title of 25 characters is not truncated.

### Tests for User Story 2

- [x] T013 [P] [US2] In `app/seraph_app/test/music/music_detail_views_test.dart`, update 'a track row adds the track with songIdToAdd' and 'the New playlist option creates before adding' to open the row's ⋮ ("More actions") and pick "Add to playlist" instead of tapping an inline button. Add a test that, at a 360-px-wide surface (`tester.view.physicalSize` with `devicePixelRatio` 1), an album track row has exactly three trailing buttons and a 25-character title is not ellipsized.
- [x] T014 [P] [US2] Add a test to `app/seraph_app/test/music/music_view_test.dart`: the ⋮ "Play next" and "Add to playlist" items on a search-result track work, calling the playNext handler and opening the add-to-playlist sheet.

### Implementation for User Story 2

- [x] T015 [US2] In `app/seraph_app/lib/src/music/music_detail_views.dart`, remove the inline "Add to playlist" `IconButton` from the album track row and the folder track row, leaving Star, Play next and `TrackMenuButton`. "Add to playlist" now comes only from the menu, which is still `showPlayNext: false` there. Depends on T009 and T010.

**Checkpoint**: US1 and US2 together satisfy FR-001 to FR-008.

---

## Phase 5: User Story 3 - Go from an album to its artist (Priority: P2)

**Goal**: The album page's top bar has a ⋮ menu with "Go to artist" (FR-009; research R6).

**Independent Test**: Open an album that has an artist. App-bar ⋮ → Go to artist opens the artist page, and back returns to the album. An album without an artist id does not show the item.

### Tests for User Story 3

- [ ] T016 [P] [US3] Add tests to `app/seraph_app/test/music/music_detail_views_test.dart`:
  - App-bar ⋮ → "Go to artist" calls `getArtist` with the album's `artistId` and shows the artist page.
  - When `artistId` is null, the first `artists[].id` is used.
  - With neither, there is no "Go to artist" item.
  - Update 'the album page adds every song of the album' to reach "Add to playlist" through the app-bar ⋮.

### Implementation for User Story 3

- [ ] T017 [US3] In `_AlbumDetailViewState.build` in `app/seraph_app/lib/src/music/music_detail_views.dart`:
  - Keep the "Play all" and "Star"/"Unstar" actions in the app bar.
  - Replace the "Add to playlist" `IconButton` with a `PopupMenuButton` (tooltip "More actions") holding "Add to playlist", which keeps the existing `showAddToPlaylistSheet(albumId:)` call, and "Go to artist".
  - "Go to artist" appears only when an artist id is known: `data-model.md` Album.artistId, or else the first non-null `data-model.md` Album.artists `id`. It calls `openMusicArtist` with the page's client and handlers.
  - Depends on T002.

**Checkpoint**: US3 works independently of US1 and US2. It needs only T002.

---

## Phase 6: User Story 4 - Album header scrolls away with the tracks (Priority: P2)

**Goal**: The cover and info line scroll with the track list, and the highlighted-track scroll still works (FR-010, FR-011; research R5).

**Independent Test**: Open a long album and scroll. The header leaves the screen while the app bar stays. Opening the album with a highlighted track puts that track in view.

### Tests for User Story 4

- [ ] T018 [P] [US4] Add tests to `app/seraph_app/test/music/music_detail_views_test.dart`:
  - With a 40-track album, dragging the list up moves the cover art (`SubsonicCoverArt`) off screen, and the `AppBar` stays visible.
  - With `highlightTrackId` set to the 35th track, that row is on screen after `pumpAndSettle`.
  - An album with no songs shows both the cover and "No tracks".
  - Check that the existing highlight tests in `music_routes_test.dart` / `music_route_test.dart` still pass.

### Implementation for User Story 4

- [ ] T019 [US4] In `_AlbumDetailViewState._buildBody` in `app/seraph_app/lib/src/music/music_detail_views.dart`:
  - Replace the `Column`/`Expanded` with one `ListView.builder` (still on `_trackScroll`).
  - Item 0 is the header: the cover `Padding` and the info `Text`, wrapped in a widget keyed with a new `GlobalKey _headerKey`. Item `i + 1` is `_trackTile(context, album.songs, i)`.
  - When `songs` is empty, item 1 is the "No tracks" text instead.
  - `_trackTile` keeps receiving the song index, not the list index.
- [ ] T020 [US4] In `_AlbumDetailViewState._scrollToHighlight` in `app/seraph_app/lib/src/music/music_detail_views.dart`, add the header's rendered height (`(_headerKey.currentContext?.findRenderObject() as RenderBox?)?.size.height ?? 0`) to the estimated `jumpTo` offset before the existing `Scrollable.ensureVisible` step. Depends on T019.

**Checkpoint**: US4 works on its own. It does not touch the menus.

---

## Phase 7: User Story 5 - Playlists as a tab (Priority: P3)

**Goal**: The Playlists tab sits directly after Starred, and the top-bar button is gone (FR-012 to FR-014; research R8).

**Independent Test**: The tabs read Starred, Playlists, Artists, Albums, Years, Genres, Folders, and Starred is selected first. The Playlists tab lists, creates (New playlist row), opens and deletes playlists. The top bar shows only Search and API keys.

### Tests for User Story 5

- [x] T021 [P] [US5] In `app/seraph_app/test/music/music_view_test.dart`:
  - Replace 'the app bar opens the playlists' with a test that taps the "Playlists" tab and sees "Road trip".
  - Assert the tab order.
  - Assert that `find.byTooltip('Playlists')` finds nothing.
  - Assert that the Starred tab's content is what shows first.
- [x] T022 [P] [US5] In `app/seraph_app/test/music/music_playlists_view_test.dart`:
  - Pump `MusicPlaylistsView` inside `MaterialApp(home: Scaffold(body: …))`, since it no longer brings its own Scaffold.
  - Change the create test to tap the "New playlist" row text instead of `byTooltip('New playlist')`.
  - Add a test that the empty state shows both the "New playlist" row and "No playlists".

### Implementation for User Story 5

- [x] T023 [US5] In `app/seraph_app/lib/src/music/music_playlists_view.dart`, make `_MusicPlaylistsViewState.build` return the body without a `Scaffold`/`AppBar`/`MediaBottomBar`:
  - Prepend a `ListTile(leading: Icon(Icons.add), title: Text('New playlist'), onTap: _createPlaylist)` to the list. When there are no playlists, show the same row above the "No playlists" text.
  - Error and loading states are unchanged.
  - Update the class doc comment.
- [x] T024 [US5] In `_MusicViewState.build` in `app/seraph_app/lib/src/music/music_view.dart`:
  - Set the `DefaultTabController` to `length: 7`.
  - Add `Tab(text: 'Playlists')` second in the `TabBar`, and `MusicPlaylistsView(client: widget.client, onPlayAll: _playAll, onPlay: _play, onPlayNext: _playback.playNext)` second in the `TabBarView`.
  - Remove the "Playlists" `IconButton` from the app-bar actions.
  - Update the file's header comment, which mentions "a Playlists entry in the app bar".
  - Depends on T023.

**Checkpoint**: All five stories are functional.

---

## Phase 8: Polish & Cross-Cutting Concerns

- [ ] T025 Run `dart format lib/src/music test/music` in `app/seraph_app/`.
- [ ] T026 Run `flutter analyze` in `app/seraph_app/`. It must report **zero issues**, not just zero errors.
- [ ] T027 Run `flutter test` in `app/seraph_app/` (the full suite, not only `test/music/`). Everything must pass, and any test that already failed at T001 must be reported as such.
- [ ] T028 Run `flutter build web --release --base-href=/app/` in `app/seraph_app/`. It must succeed. Nothing under `android/` changes, so no APK build is needed (confirm with `git diff --stat main -- app/seraph_app/android`).
- [ ] T029 Walk through the manual scenarios 1–7 in `specs/005-music-navigation-layout/quickstart.md` at phone width, and record the results in that file's scenarios or in the PR description.

---

## Dependencies & Execution Order

### Phase Dependencies

- **Setup (Phase 1)**: none.
- **Foundational (Phase 2)**: after Setup. Blocks US1, US2 and US3. US3 needs only T002.
- **US1 (Phase 3)**: after T004.
- **US2 (Phase 4)**: after US1's T009 and T010, since it slims the rows US1 extended.
- **US3 (Phase 5)**: after T002.
- **US4 (Phase 6)**: no dependency on Phase 2. Can start right after Setup.
- **US5 (Phase 7)**: no dependency on Phase 2. Can start right after Setup.
- **Polish (Phase 8)**: after every story that is shipping.

### Same-file serialization

`music_detail_views.dart` is touched by T002, T004, T009, T010, T015, T017, T019 and T020. Run those tasks one at a time, in ID order. `music_view.dart` (T003, T011, T024) and `music_playlists_view.dart` (T012, T023) are each serialized the same way. Test tasks on different test files can run in parallel.

### Within Each User Story

Tests first, and confirm they fail. Then implement, then rerun that story's tests.

## Parallel Opportunities

- T005 can run alongside T003, which is in a different file.
- US1: T006, T007 and T008 together. Then T011 (`music_view.dart`) and T012 (`music_playlists_view.dart`) can run alongside T009 → T010 (`music_detail_views.dart`).
- US4 and US5 can each be built in parallel with Phases 2–4, as long as `music_detail_views.dart` edits stay serialized. US5 touches only `music_view.dart` and `music_playlists_view.dart`.

## Parallel Example: User Story 1

```bash
# Tests, three files at once:
Task: "T006 album/folder go-to tests in app/seraph_app/test/music/music_detail_views_test.dart"
Task: "T007 search/Starred go-to tests in app/seraph_app/test/music/music_view_test.dart"
Task: "T008 playlist entry go-to tests in app/seraph_app/test/music/music_playlists_view_test.dart"

# Implementation, one task per file:
Task: "T009 then T010 in app/seraph_app/lib/src/music/music_detail_views.dart"
Task: "T011 in app/seraph_app/lib/src/music/music_view.dart"
Task: "T012 in app/seraph_app/lib/src/music/music_playlists_view.dart"
```

## Implementation Strategy

### MVP

Setup → Foundational → US1 → US2. US1 alone works but leaves four buttons on album and folder rows, so ship US1 and US2 together. Then run Polish T025–T028.

### Incremental Delivery

1. MVP (US1 + US2): navigation from tracks.
2. US3: Go to artist.
3. US4: scrolling album header.
4. US5: Playlists tab.

Each step passes the Phase 8 gates before it is considered done.

## Notes

- Labels and tooltips ("More actions", "Go to album", "Go to folder", "Go to artist", "New playlist") are part of `contracts/music-ui.md`. The tests find controls by them, so keep them exact.
- Widget tests run in a fake-async zone. These pages use only the injected fake client, with no file I/O, so `pumpAndSettle` is enough.
