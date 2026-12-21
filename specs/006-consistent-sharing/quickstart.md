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
