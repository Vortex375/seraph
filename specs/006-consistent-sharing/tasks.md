---

description: "Task list for Consistent Sharing and Open With"
---

# Tasks: Consistent Sharing and Open With

**Input**: Design documents from `/specs/006-consistent-sharing/`. The design is in [plan.md](plan.md),
[spec.md](spec.md), [research.md](research.md), [data-model.md](data-model.md), [contracts/](contracts/)
and [quickstart.md](quickstart.md).

**Tests**: Included. The constitution (IV) requires integration tests against real dependencies for the
shares/NATS/Mongo changes, and a regression test for the R7 bug fix. The plan names Flutter widget tests
for the sheet, the link dialog and My Shares. The Android relay and intents have no test harness in the
repo, so they are validated by the manual quickstart scenarios.

**Organization**: Tasks are grouped by user story. Phase order follows dependencies, not only priority:
- US2 (P1) comes before US1 (P1), because US2 puts the Share buttons on screen and US1's Android Open
  with needs them.
- US6 (P3) is last.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: can run in parallel (different files, no dependency on an incomplete task)
- **[Story]**: the user story from spec.md (US1–US7)
- Paths are from the repository root. `app/` means `app/seraph_app/`.

---

## Phase 1: Setup

**Purpose**: Domain vocabulary first. The constitution requires new terms in `CONTEXT.md` before code uses them.

- [ ] T001 Add **Share Link** (one or more items; a one-file share opens the file, every other share opens a folder of its items; distinct from Space and from an SMB share), **Share Sheet** and **My Shares** to `CONTEXT.md` (research.md R13)

---

## Phase 2: Foundational (blocking prerequisites)

**Purpose**: The single share shape across backend, gateway and app, the authenticated `ShareService`, and
the Share Sheet skeleton. Every story builds on these.

**⚠️ CRITICAL**: No user story work can begin until this phase is complete.

### Tests (write first, must fail)

- [ ] T002 Extend `shares/shares/shares_integration_test.go` (Testcontainers Mongo + embedded NATS) with these tests. Run them with `DOCKER_HOST=unix:///home/vortex/.rd/docker.sock`; a skip is not a pass.
  - (a) Migration `000002`: an old-shape document becomes one with a single `items` entry, and the top-level target fields are gone (data-model.md Share.items).
  - (b) CREATE validation per data-model.md Share.items and ShareItem.providerId / ShareItem.path: an empty list, more than 1000 items, a duplicate `providerId`+`path` and an empty path are each rejected.
  - (c) The R7 regression: user B's UPDATE of user A's share changes nothing and leaves `owner` as A (data-model.md Share.owner). This test must fail on the current code.
  - (d) An owner READ is sorted newest first.
- [ ] T003 Extend `TestShareResolve` in `shares/shares/shares_integration_test.go`. Cover the root rules from data-model.md ShareResolveResponse.entries and contracts/shares-api.md:
  - a one-file share: an empty path gives the file's triple, and any sub-path is not found
  - a one-folder share: an empty path gives one entry
  - a three-item share with two items named `IMG_1.jpg`: the entries are `IMG_1.jpg` and `IMG_1 (2).jpg`
  - `<name>/<rest>` resolves inside the item
  - a file item with `<rest>` is not found
  - a non-recursive folder item with a nested `<rest>` is not found

### Backend: shares service

- [ ] T004 In `shares/shares/entities.go`, add the `ShareItem` struct and replace `Share`/`SharePrototype` `ProviderId`, `Path`, `Recursive` and `IsDir` with `Items []ShareItem` (data-model.md Share.items, ShareItem.providerId, ShareItem.path, ShareItem.isDir, ShareItem.recursive)
- [ ] T005 [P] Add `shares/shares/migrations/000002_share_items.up.json` with the pipeline update from data-model.md (Migration). Add `000002_share_items.down.json`, which deletes shares with more than one item and then restores the top-level fields from `items[0]`. Migration JSON cannot hold comments, so state that data loss in the commit message (data-model.md, Migration).
- [ ] T006 In `shares/shares/messages.go`, add `Entries []ShareEntry` (`name`, `isDir`) to `ShareResolveResponse` (data-model.md ShareResolveResponse.entries)
- [ ] T007 In `shares/shares/shares.go` `handleCrud`, change three things (depends on T004):
  - Validate CREATE and UPDATE per data-model.md Share.items, ShareItem.providerId and ShareItem.path, returning an error string the gateway maps to `400`.
  - UPDATE: filter on `shareId` and `req.Share.Owner`, and `$set` only `title`, `description`, `readOnly` and `items`, never `owner` or `shareId` (research.md R7, data-model.md Share.owner).
  - READ: sort by `_id` descending.
- [ ] T008 In `shares/shares/shares.go` `resolveShare`, implement the root rules (depends on T004, T006):
  - one file item: the root is that file
  - otherwise an empty path returns `Entries`; derive each name per data-model.md (Derived, Entry name)
  - `<name>[/<rest>]` resolves that item through the owner's Space per item, keeping today's file and non-recursive rules (ShareItem.recursive)

### Gateway

- [ ] T009 In `api-gateway/shares/shares.go`:
  - Add `createdAt` (RFC 3339 from `Share._id`, data-model.md Share._id) to the owner GET responses.
  - Make `GET /public-api/shares/:shareId` return only `shareId`, `title`, `description`, `readOnly` and `isDir` (`false` only for a one-file share) (research.md R6, contracts/shares-api.md).
  - Map validation errors to `400` and missing or foreign shares on PUT and DELETE to `404`.
- [ ] T010 [P] Write the test first. In `api-gateway/webdav/share_root_fs_test.go`, cover the virtual root with a stub item resolver:
  - entries are listed with real Stat info
  - an unreachable entry is omitted
  - zero reachable entries give `fs.ErrNotExist` (404)
  - Mkdir, OpenFile for write, RemoveAll and Rename on the root are refused
- [ ] T011 Add `api-gateway/webdav/share_root_fs.go`, a read-only virtual directory built from `ShareResolveResponse.Entries`, modelled on `api-gateway/webdav/spaces_fs.go`. In `api-gateway/webdav/delegating_fs.go` `getFsAndPath`, case `"s"`, return it when the resolve response carries entries (depends on T006, T010).
- [ ] T012 In `api-gateway/download/download.go`, make `/download/s/<id>` on a share root with entries stream a ZIP of the reachable entries; the one-file and inside-item paths stay unchanged (contracts/shares-api.md, Recipient content paths)

### App: share service and sheet skeleton

- [ ] T013 Create `app/lib/src/share/share_service.dart`:
  - authenticated `list`, `get`, `create`, `update` and `revoke` against `/api/shares`, using `FileService.getRequestHeaders()` with `retryOnTokenFailure` (research.md R8)
  - a JSON mapping of data-model.md Share.items and ShareItem fields, and `createdAt`
  - `linkFor(shareId)` = `<serverUrl>/app/#/share?path=<shareId>`
  - `existingShareFor(serverPath)`, which matches only shares with exactly one item (R8, FR-015)
  - register it in `app/lib/src/initial_binding.dart`
- [ ] T014 Rework three files to use `ShareService` and `items` only (depends on T013):
  - `app/lib/src/share/share_controller.dart` and `app/lib/src/share/share_edit_controller.dart`: no bare `Dio`. `sharedPaths` is built from one-item shares, and the public lookup reads the new public view.
  - `app/lib/src/share/share_dialog.dart`: "Include Subfolders" is shown only for a share of exactly one folder, and edits `items[0].recursive` (data-model.md ShareItem.recursive).
- [ ] T015 [P] In `app/lib/src/share/share_view.dart`, a root that answers 404 shows the existing "Sorry, there's nothing here" state. Keep the existing `isDir` branch: viewer for `false`, browser for `true`.
- [ ] T016 Write the test first. In `app/test/share/share_sheet_test.dart`, cover the action rules from the data-model.md Share Sheet table, per platform and share mode:
  - order Send, Share link, Open with
  - Send hidden on Web
  - Share link disabled with "N items are not in Seraph yet" when a target lacks `ShareTarget.serverPath`
  - Open with only for exactly one non-folder target
  - no Share link in share mode
- [ ] T017 Create `app/lib/src/share/share_sheet.dart`:
  - `ShareTarget` (data-model.md ShareTarget.name, .serverPath, .deviceRef, .isDir, .mimeType, .size)
  - `showShareSheet(List<ShareTarget>)` as a modal bottom sheet with the tiles, icons and labels from contracts/share-ui.md
  - tile handlers left as stubs that later stories fill in
  - make T016 pass

**Checkpoint**: Shares are one shape end to end, old links resolve after migration (quickstart Q15), and the sheet renders with correct rules.

---

## Phase 3: User Story 2 - One Share button, one Share Sheet, everywhere (Priority: P1)

**Goal**: Every single-item placement shows the same Share button and sheet. On Web, Open with works from
every feature.

**Independent Test**: Walk the single-item placements on Web and Android. Each opens the same sheet in the same
order, and Web shows no Send (quickstart Q5, the single-item rows).

### Tests

- [ ] T018 [P] [US2] In `app/test/share/share_placements_test.dart`, check that the file viewer app bar, a Track menu (`TrackMenuButton`) and the now-playing view each show a Share button that opens the sheet with the expected targets. Use the existing fakes in `app/test/music/`.

### Implementation

- [ ] T019 [US2] In `app/lib/src/share/share_sheet.dart`, implement Open with on Web: `launchUrl(fileService.getFileUrl(path), webOnlyWindowName: '_blank')` (research.md R11). Then remove `FileViewerController.openExternally` in `app/lib/src/file_viewer/file_viewer_controller.dart`.
- [ ] T020 [US2] In `app/lib/src/file_viewer/file_viewer_view.dart`, replace the `open_in_new` app-bar button with the Share button for the open file (FR-004)
- [ ] T021 [P] [US2] In `app/lib/src/file_browser/file_browser_list_view.dart`, replace the per-item "Share" menu entry with "Share", which opens the sheet. The shared-item badge also opens the sheet.
- [ ] T022 [P] [US2] In `app/lib/src/file_browser/file_browser_grid_view.dart`, add "Share" to the item popup menu
- [ ] T023 [P] [US2] In `app/lib/src/gallery/gallery_photo_viewer.dart`, add a Share app-bar action. It builds the `ShareTarget` from the Gallery Item: `serverPath` from `spaceDisplayPath` when `providerId` is set, and `deviceRef` from the device copy (data-model.md ShareTarget.serverPath, ShareTarget.deviceRef).
- [ ] T024 [P] [US2] In `app/lib/src/music/music_detail_views.dart`, add "Share" to `TrackMenuButton`, with the target from the Track's `path` (FR-023a)
- [ ] T025 [P] [US2] In `app/lib/src/media_player/audio_player_view.dart`, add a Share action for the current Track

**Checkpoint**: The sheet is reachable from every single-item placement, and Open with works on Web.

---

## Phase 4: User Story 1 - Open a file in another app on Android (Priority: P1) 🎯 MVP

**Goal**: Open with on Android streams the file to the chosen app through the local relay, or opens the
device copy.

**Independent Test**: Quickstart Q1–Q4 on a device. This story depends on US2 for the buttons.

### Implementation

- [ ] T026 [US1] Create `app/android/app/src/main/kotlin/net/umbasa/seraph/app/RelayProvider.kt` per contracts/android-platform-channel.md:
  - an in-memory registry keyed by a 128-bit `SecureRandom` id, evicting the oldest entry beyond 64 (data-model.md RelayEntry.id)
  - `getType` and `query` (`DISPLAY_NAME`, `SIZE`)
  - `openFile("r")` through `StorageManager.openProxyFileDescriptor` with a 1 MiB read-ahead window of Range GETs; 401/403 → `authHeaders(force)` and one retry; other failures → `EIO`
  - write modes → `SecurityException`
- [ ] T027 [US1] In `app/android/app/src/main/kotlin/net/umbasa/seraph/app/MainActivity.kt`, add the `seraph/share` MethodChannel:
  - `openWith`: register an entry, then `ACTION_VIEW` with a read grant through a chooser; return `false` when no activity resolves
  - `openDeviceCopy`: MediaStore lookup by `relativePath` + `displayName`, then `ACTION_VIEW`
  - the native→Dart `authHeaders` call, posted to the main looper with a 10 s timeout
- [ ] T028 [US1] In `app/android/app/src/main/AndroidManifest.xml`, declare `RelayProvider` (`${applicationId}.relay`, `exported="false"`, `grantUriPermissions="true"`). Add `<queries>` intents for `ACTION_VIEW` on `content` with any MIME type.
- [ ] T029 [US1] Create `app/lib/src/share/android_share_bridge.dart`, the Dart client for the `seraph/share` channel. It handles `authHeaders` by returning `FileService.getRequestHeaders()` after `LoginController.refreshTokenIfNeeded(force: ...)`.
- [ ] T030 [US1] In `app/lib/src/share/share_sheet.dart`, implement Open with on Android:
  - a device copy goes to `openDeviceCopy`
  - otherwise call `openWith(url, name, mimeType, size)`, with the URL from `FileService.getFileUrl` (`/dav/s` in share mode) and `size`/`mimeType` per data-model.md ShareTarget.size and ShareTarget.mimeType
  - a `false` result shows "No app on this device can open this file type"

**Checkpoint**: The MVP. Open with works on Web and Android from every feature (quickstart Q1–Q4).

---

## Phase 5: User Story 3 - Share link from any feature, with the link in hand (Priority: P1)

**Goal**: Share link creates a read-only share, or shows the existing one, and puts the link in hand.

**Independent Test**: Quickstart Q10, and Q8 for one item. Creating a link from a Gallery Item and opening it
signed out shows the photo.

### Tests

- [ ] T031 [P] [US3] In `app/test/share/share_link_dialog_test.dart`, use a fake `ShareService` to cover:
  - a new target creates a share with `readOnly: true`, the item's name as title, and `recursive: true` for a folder (data-model.md Share.readOnly, Share.title, ShareItem.recursive)
  - an existing one-item share is shown without a create call
  - Copy puts `linkFor(id)` on the clipboard
  - Unshare asks before revoking

### Implementation

- [ ] T032 [US3] Create `app/lib/src/share/share_link_dialog.dart` per contracts/share-ui.md "Share link result": the title, the selectable link, Copy (`Clipboard`), Send link (Android), Edit… (opens `ShareDialog`) and Unshare with a confirmation
- [ ] T033 [US3] In `app/lib/src/share/share_sheet.dart`, wire the Share link tile. For one target, use `ShareService.existingShareFor` or create a share with defaults, then open the dialog. Label the tile "Show share link" when one exists (FR-014, FR-015).
- [ ] T034 [US3] Add `sendText` to `MainActivity.kt` (`ACTION_SEND` `text/plain` through a chooser) and to `app/lib/src/share/android_share_bridge.dart`, for Send link

**Checkpoint**: Share links work from every single-item placement on both platforms.

---

## Phase 6: User Story 4 - Send files directly on Android (Priority: P2)

**Goal**: Send hands the actual files to Android's share chooser.

**Independent Test**: Quickstart Q6 with one file, and Q7. Send a server photo to a messenger; it arrives
as an image.

### Tests

- [ ] T035 [P] [US4] In `app/test/share/send_files_test.dart`, cover:
  - the download writes `<name>.part` and renames it only on completion
  - a cancel or failure leaves no file and hands nothing over
  - a free-space shortfall refuses before downloading
  - cleanup deletes `send/` sessions older than 1 h and keeps younger ones (research.md R3)

### Implementation

- [ ] T036 [US4] Create `app/lib/src/share/send_files.dart`, per research.md R3:
  - downloads server targets into `<cacheDir>/send/<session>/` through `FileService.fetchFileStream` wrapped in `retryOnTokenFailure`, with byte progress and a Dio `CancelToken`
  - checks total size (ShareTarget.size) against free space first
  - provides `cleanupOldSendSessions()` (>1 h)
- [ ] T037 [US4] Add `send` to `MainActivity.kt`: `ACTION_SEND`/`ACTION_SEND_MULTIPLE`, `FileProvider` URIs for cache paths, MediaStore URIs for device copies, and a read grant through a chooser. Add it to `app/lib/src/share/android_share_bridge.dart` too.
- [ ] T038 [US4] In `app/android/app/src/main/AndroidManifest.xml`, declare the `androidx.core.content.FileProvider` (`${applicationId}.files`). Add `app/android/app/src/main/res/xml/file_paths.xml` with `<cache-path name="send" path="send/"/>`.
- [ ] T039 [US4] In `app/lib/src/share/share_sheet.dart`, wire the Send tile. Show the progress dialog per contracts/share-ui.md, with "Preparing N files (X MB)…" and Cancel. Device copies skip the download.
- [ ] T040 [US4] Call `cleanupOldSendSessions()` at startup on Android (`app/lib/src/initial_binding.dart`) and before each Send

**Checkpoint**: Send works for single items from every feature.

---

## Phase 7: User Story 5 - Share a multi-selection (Priority: P2)

**Goal**: The selection bars in the file browser and Gallery open the sheet, with Send and Share link for
many items.

**Independent Test**: Quickstart Q8 (3 files + 1 folder → 4 entries, no leaks) and Q6 (5 Gallery Items → 5
attachments).

### Tests

- [ ] T041 [P] [US5] Extend `app/test/share/share_link_dialog_test.dart` and `app/test/share/share_sheet_test.dart`:
  - several targets create one share with all items, title "N items", and duplicates dropped (data-model.md Share.items)
  - a partial selection asks "N of M items are not in Seraph yet. Share the other K?"
  - Send with folders offers to send only the files

### Implementation

- [ ] T042 [US5] In `app/lib/src/share/share_sheet.dart`, handle several targets:
  - Share link always creates a new share, after the partial-selection confirmation
  - Send drops folders with a notice
- [ ] T043 [P] [US5] In `app/lib/src/file_browser/file_browser_view.dart`, add Share to the selection AppBar. Targets come from `SelectionController` paths.
- [ ] T044 [P] [US5] In `app/lib/src/gallery/gallery_view.dart` `_SelectionBar`, add Share. Targets come from the selected Gallery Items, as in T023.

**Checkpoint**: Multi-selection sharing works. Recipients of a multi-item link see exactly the selected items.

---

## Phase 8: User Story 7 - Manage all my shares in one place (Priority: P2)

**Goal**: A My Shares page lists, filters, edits and revokes the user's share links.

**Independent Test**: Quickstart Q11–Q13 and Q16.

### Tests

- [ ] T045 [P] [US7] In `app/test/share/my_shares_view_test.dart`, use a fake `ShareService` to cover:
  - newest first, with title, target label, date and "Editable"
  - the filter matches title or target label
  - Revoke confirms, removes the row and calls `revoke`
  - the empty state text
  - an unreachable row shows the chip (data-model.md OwnedShare.reachable)

### Implementation

- [ ] T046 [US7] Create `app/lib/src/share/my_shares_view.dart` per contracts/share-ui.md "My Shares":
  - route `/my-shares` (research.md R10), list from `ShareService.list`
  - the target label per data-model.md (Derived, Target label), and `createdAt`
  - a lazy reachability check per visible row: `PROPFIND Depth: 1` on `/dav/s/<id>/`; reachable if there is at least one entry, or for a one-file share if the file answers (research.md R9)
  - the search filter
  - row actions Copy link, Open (share view), Edit and Revoke
  - pull-to-refresh on Android and a refresh button on Web
- [ ] T047 [US7] Register `GetPage(name: MySharesView.routeName, ...)` in `app/lib/src/app.dart`. In `app/lib/src/app_bar/app_bar.dart` `_buildDropdown`, add "My Shares" after "Recent playlists", hidden in share mode (FR-025, FR-032).

**Checkpoint**: All share links can be found and revoked in one place.

---

## Phase 9: User Story 6 - Share from Music (Priority: P3)

**Goal**: An album page shares all its Tracks, like a multi-selection. Single Tracks were covered in US2.

**Independent Test**: Quickstart Q9.

### Tests

- [ ] T048 [P] [US6] In `app/test/music/music_detail_views_test.dart`, check that the album page has a Share action that opens the sheet with one target per album Track and the album name as the default link title

### Implementation

- [ ] T049 [US6] In `app/lib/src/music/music_detail_views.dart`, add Share to the album page actions. Targets come from the loaded album Tracks' `path`s, with the album name passed as the default title (research.md R12).

**Checkpoint**: Every placement in FR-002 is done.

---

## Phase 10: Polish & cross-cutting

- [ ] T050 Run the Go gates with `DOCKER_HOST=unix:///home/vortex/.rd/docker.sock`: `go build ./... && go test ./...` in `shares/` and in `api-gateway/`. Confirm T002/T003 ran and did not skip, and report any skip as a skip.
- [ ] T051 Run the Flutter gates in `app/seraph_app/`:
  - `flutter analyze` with zero issues
  - `flutter test`
  - `flutter build web --release --base-href=/app/`
  - `flutter build apk`, required because `android/` changed
- [ ] T052 Walk quickstart.md Q1–Q16 on an Android device and in a browser, and record the results in `specs/006-consistent-sharing/quickstart.md`, including Q15 against a database holding pre-migration shares
- [ ] T053 [P] Update `AGENTS.md` (Flutter app notes): describe the `seraph/share` channel, `RelayProvider`, and that Android sharing changes need `flutter build apk`

---

## Dependencies & Execution Order

### Phase dependencies

- **Setup (1)** → **Foundational (2)** → the story phases → **Polish (10)**.
- Within Foundational:
  - backend T004 → T006 → T007/T008 → gateway T009/T011/T012
  - app T013 → T014; T016 → T017
  - The backend and app tracks are independent until the quickstart run.

### User story dependencies

- **US2** needs Foundational only.
- **US1** needs US2, for the buttons.
- **US3** needs US2. Its `sendText` uses the channel from US1 (T027/T029). Without US1 it ships Copy only, and Send link follows.
- **US4** needs US2 and the channel from US1.
- **US5** needs US3 for Share link and US4 for Send, for the multi-target paths.
- **US7** needs Foundational, and US3 for the shared link dialog. It is otherwise independent.
- **US6** needs US5's multi-target handling.

### Parallel opportunities

- T005 and T006 can run alongside T004's follow-ups (different files).
- T010 runs beside the backend tasks.
- T015 runs beside T013/T014.
- US2: T021–T025 are parallel (one file each).
- US5: T043 and T044 are parallel.
- US7 can run in parallel with US4 or US5 once US3 is done.
- All test tasks marked [P] can be written up front within their phase.

## Parallel example: User Story 2

```bash
Task: "Add Share to file browser list item menu in app/lib/src/file_browser/file_browser_list_view.dart"
Task: "Add Share to file browser grid item menu in app/lib/src/file_browser/file_browser_grid_view.dart"
Task: "Add Share action to Gallery viewer in app/lib/src/gallery/gallery_photo_viewer.dart"
Task: "Add Share to TrackMenuButton in app/lib/src/music/music_detail_views.dart"
Task: "Add Share action to now playing in app/lib/src/media_player/audio_player_view.dart"
```

## Implementation strategy

### MVP

Phases 1–2, then US2 and US1. That fixes the broken Android Open with and puts one Share Sheet everywhere.
Stop and validate with quickstart Q1–Q5.

### Incremental delivery

1. Add US3: share links from everywhere, with the link in hand (Q10).
2. Add US4: Send (Q6, Q7).
3. Add US5: multi-selection (Q8).
4. Add US7: My Shares (Q11–Q13).
5. Add US6: album sharing (Q9).
6. Finish with Polish: gates, then the full quickstart.

Phase 2 changes the share shape and runs a migration. Deploy the backend, gateway and app together, because
already-installed app builds will not read the new `/api/shares` shape (research.md R5, Cost).
