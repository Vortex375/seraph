# Quickstart: validating Consistent Sharing and Open With

Run the gates first, then the manual scenarios. Contracts:
- [shares-api.md](contracts/shares-api.md)
- [android-platform-channel.md](contracts/android-platform-channel.md)
- [share-ui.md](contracts/share-ui.md)

## Prerequisites

- Docker (Rancher Desktop): `export DOCKER_HOST=unix:///home/vortex/.rd/docker.sock`. Without it the
  Testcontainers tests skip, and a skip is not a pass.
- Flutter: `export PATH=/home/vortex/Development/flutter/flutter/bin:$PATH`
- An Android device or emulator (API 34+) with a PDF reader, an image viewer and a video player such as VLC
  installed.
- The dev stack: `docker compose -f docker-compose.dev.yml up -d --build`. Sign in as a user with a Space
  that holds a PDF, a JPEG, a 2 GB+ MP4 and an MP3 album.

## Gates (constitution III)

```bash
cd shares && go build ./... && go test ./...
```

```bash
cd api-gateway && go build ./... && go test ./...
```

```bash
cd app/seraph_app && flutter analyze && flutter test && flutter build web --release --base-href=/app/
```

```bash
cd app/seraph_app && flutter build apk
```

- `flutter analyze` must report zero issues.
- The APK build is mandatory because the feature changes `android/`.
- The shares tests must report the R7 regression test, the share root `entries` tests and the migration test as run, not skipped.

## Scenarios

| # | Steps | Expected | Covers |
|---|-------|----------|--------|
| Q1 | Android: open the PDF in the file viewer, tap Share, then Open with, then a PDF reader. Repeat for the JPEG from Gallery and the MP3 from a Track menu. | Each app shows or plays the file. | US1, FR-005, SC-002 |
| Q2 | Android: Open with on the 2 GB MP4, then VLC, then seek to the middle. | Playback within 5 s; the seek works. Device storage use does not grow by the file size. | FR-007a, SC-004a |
| Q3 | Android: after Q2, force-stop Seraph and resume VLC. | VLC reports a read error; nothing more is served. | FR-007b |
| Q4 | Android: a Device only Gallery Item, then Share. | Share link is disabled ("not in Seraph yet"). Open with and Send work offline. | US2-3, FR-008, FR-021 |
| Q5 | Walk all 8 placements on Android and on Web. | Same sheet and order. Web shows no Send. | SC-001, FR-001 |
| Q6 | Android: Gallery, select 5 items, Share, Send, then a mail app. | 5 attachments with their original names. Progress is shown. Once the session is over 1 h old, the next app start or Send removes it from `cacheDir/send`. The Gallery shows no new photos. | US4/5, SC-004, SC-007 |
| Q7 | Cancel a Send of the MP4 halfway. | Nothing is handed over, and no `.part` file is left. | FR-011 |
| Q8 | File browser: select 3 files and 1 folder, Share, Share link, Copy. Open the link in a private window. | Exactly 4 entries. The folder is browsable. `/dav/s/<id>/../` and sibling names give 404. The public lookup JSON has no `owner`, `providerId` or `path`. | US5, FR-016/17/23, SC-005 |
| Q9 | Music album page, Share, Share link, then open it signed out. | Only the album's Tracks are listed. | US6, FR-023a |
| Q10 | Android: Share link on a file twice. | The second time shows the same link. The creation request succeeds on Android. | FR-015, FR-022 |
| Q11 | Open My Shares. | All shares from Q8 to Q10, newest first, with dates. Filter by a title works. | US7, FR-025/26/31 |
| Q12 | In My Shares, revoke one share, then reload its link. | The row is gone, and the link shows "Sorry, there's nothing here". The files are still in the file browser. | FR-029, SC-004b |
| Q13 | Delete a shared file in the file browser, then open My Shares. | The row is marked "Unreachable" and can be revoked. | FR-030 |
| Q14 | As user B, `PUT /api/shares/<A's id>` with a new title. | `404`. A's share is unchanged and still owned by A. | R7 |
| Q15 | Before upgrading, note an existing file share link, a folder share link and a sub-path inside the folder share. Upgrade, which runs migration `000002`. | Both links open and show the same content. The file share is unchanged. The folder share shows the folder as the root's single entry, and the old sub-path is found one level down. In Mongo, no document has a top-level `path` left, and each has a one-entry `items`. | FR-020, SC-006, R5 |
| Q16 | Open any share link signed out. | No My Shares entry and no Share link action. | FR-024, FR-032 |

## Walkthrough results — WP10, 2026-12-21

Environment: dev stack via `docker-compose.dev.yml` (+ an override mounting a
scratch dir at the file provider), `SERAPH_AUTH_ENABLED=false` (every request
is `anonymous`; "signed out" means an incognito browser context, which is what
a recipient sees anyway because `/dav/s` needs no auth). Flutter web app
served at `/app`. Gates run first (below). Android rows need a device and
third-party apps: per gap decisions D001/D003/D004 they are recorded as
**pending a human device walk**, not invented.

### Gates (run 2026-12-21, `DOCKER_HOST=unix:///home/vortex/.rd/docker.sock`)

- `shares`: `go build ./... && go test ./...` — pass. The Testcontainers suite
  **ran** (not skipped): `TestShareCrud`, `TestShareCreateValidation`,
  `TestShareUpdateOwnership` (R7), `TestShareReadSorted`,
  `TestShareMigration000002` (both directions), `TestShareResolve`,
  `TestShareResolveCollidingEntryNames` all `--- PASS` under `go test -v`.
- `api-gateway`: `go build ./... && go test ./...` — pass; the Docker-backed
  e2e suites ran (`TestE2EDirProvider`, `TestE2ESmbProvider`, gallery
  pipeline e2e), no skips anywhere in either module.
- Flutter: `flutter analyze` — **No issues found**. `flutter test` —
  832/832 pass. `flutter build web --release --base-href=/app/` — pass.
  `flutter build apk` — pass (55.3 MB release APK); `android/` is untouched
  by the follow-up crash fix below, so no second APK build was needed.

### Scenario results

| # | Result | Evidence / notes |
|---|--------|------------------|
| Q1 | pending device | Web half walked: the file viewer renders the file and its sheet offers Open-in-new-tab; Android Open-with + third-party readers need the device walk (D001). |
| Q2 | pending device | Needs the device + a 2 GB file; relay streaming code path covered by unit tests only. |
| Q3 | pending device | Force-stop + VLC resume is device-only. |
| Q4 | pending device | Device-only Gallery Items need the device. |
| Q5 | partial (Web) | Live on Web: file-browser list item menu, grid item menu, selection bar, file viewer app bar, album page — all open the same sheet (Create share link / Open in new tab; **no Send**, FR-010). Track menu, now playing and the two Gallery placements are unit-covered (`share_placements_test`, `gallery_view_test`) but were not walked live: the Gallery needs the gallery-ai + immich-ML stack, which this environment does not run. Android rows pending device. |
| Q6 | pending device | Send, progress and the 1 h `cacheDir/send` cleanup are device-only (cleanup code-reviewed per D001). |
| Q7 | pending device | Cancelling a Send mid-fetch is device-only. |
| Q8 | **verified** | 3 files + 1 folder selected → Share → Create share link (POST 201). Recipient (incognito) lists exactly the 4 items; `PROPFIND /dav/s/<id>/` returns the same 4; folder item browsable (`Photos/` → 2 photos); sibling `photo3.jpg` and `Docs/` → 404; `../` and `..%2f` traversal refused (405); public lookup JSON is `{shareId,title,description,readOnly,isDir}` only — no `owner`, no `items`, no paths; `GET /download/s/<id>` → 200 `application/zip`. |
| Q9 | **verified** (after fix O1) | Album page Share → Create share link; signed-out recipient renders the album's track (audio view with Play) and nothing else. The first attempt on the pre-fix build **crashed** — see O1. |
| Q10 | partial | Web half verified: sharing the same single file a second time returns the **same** link (no second POST). Android half pending device. See O3 for a cosmetic label staleness. |
| Q11 | **verified** | My Shares lists every share newest first with dates; row menu offers Copy link / Open / Edit / Revoke; the title filter narrows the list live. |
| Q12 | **verified** | Revoke (confirm dialog → DELETE 200): row disappears; reloading the link signed out shows "Sorry, there's nothing here"; the file remains in the file browser. |
| Q13 | **verified** | After `DELETE` of the shared file via WebDAV, its My Shares row carries an "Unreachable" badge and the row menu still offers Revoke. |
| Q14 | **verified** | With no OIDC in dev, "user B" was simulated at the storage layer: owner flipped to `userB`, then `PUT /api/shares/<id>` as the caller → **404** and the document unchanged (title and owner); flipping ownership back and PUTting → 200. R7 holds. |
| Q15 | **verified** | Two ways. (1) `TestShareMigration000002` exercises 000002 up+down against a real Mongo (see gates). (2) Dev stack: two old-format docs (top-level `path`, no `items`) inserted, migration ledger reset to version 1, shares restarted → 000002 converted both (one-entry `items`, no top-level `providerId/path/isDir/recursive`); the file share link returns the same bytes (200, 187 B), the folder share shows the folder as the root's single entry and the old sub-path resolves one level down (`Photos/photo1.jpg` → 200). Note: golang-migrate records applied versions in `schema_migrations`; a database that already recorded version 2 never re-runs 000002, so simulating "pre-upgrade" requires the ledger at version 1. |
| Q16 | **verified** | Signed-out share view: overflow menu is only Refresh/Download; the per-item sheet in share mode offers only Open in new tab — no My Shares entry, no Share link action. |

### Observations

- **O1 (fixed in this package):** the share-mode `/share` route binding did not
  register `VideoPlayerController`, while `ShareView`'s single-file branch
  (`FileViewerView`) `Get.find()`s it unconditionally — **every single-file
  share link crashed the recipient view** (blank page, `Get.put` error in the
  console). Found by this walkthrough (Q9), fixed in `app.dart`
  (`shareModePages()` now registers it, mirroring the non-share binding) with
  a regression test (`test/share/share_mode_binding_test.dart`, red before,
  green after) and re-verified live on the rebuilt image.
- **O2 (open, cosmetic):** in share mode the viewer labels the opened file
  with the share id ("File Viewer PREMIGFILE…", bare share id above Play)
  instead of the file/track name; the content itself resolves and plays.
- **O3 (open, cosmetic):** after creating a share mid-session, the sheet's
  tile still reads "Create share link" on the same page (`ShareController
  .sharedPaths` is not refreshed after an in-session create); tapping it still
  returns the existing share (the action re-queries the API), so Q10's
  "same link" holds — only the label is stale.
- **O4 (test-data artifact):** shares inserted raw without `readOnly` show as
  "Editable" in My Shares; shares created through the UI are always
  read-only. Not a product path.
- **O5 (status codes):** traversal through the share root answers **405**
  (not 404 as the scenario text says) and a PUT creating an entry under the
  virtual share root answers **409** (contract table says 403 for writes to
  the root itself). Both refuse the request — zero leaks — but the statuses
  differ from the quickstart/contract wording; worth a contract clarification.
- **O6 (environment):** `/preview` thumbnails 500 without the thumbnailer
  service (not part of the walked subset); unrelated to sharing.
