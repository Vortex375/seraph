# Implementation Plan: Consistent Sharing and Open With

**Branch**: `claude/sharing-external-app-consistency-e762c8` | **Date**: 2026-12-21 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/006-consistent-sharing/spec.md`

## Summary

Every file, Gallery Item, Track and album gets one Share button that opens one Share Sheet: Send (Android),
Share link, and Open with. A new "My Shares" page lists, edits and revokes the user's share links. The work
falls into three parts.

- **Android relay and Send**:
  - Open with hands the other app a `content://` URI. The URI is served by a non-exported ContentProvider
    whose seekable proxy file descriptor fetches byte ranges with the user's token. That is the local relay:
    it streams large media and never exposes credentials (R1, R2).
  - Send downloads files to the app cache and shares them through `FileProvider`. Device copies are shared
    as their MediaStore URIs. Both go over the same small platform channel, so the Dart side gains no new
    dependency (R3, R4).
- **One share shape**: every share's single target becomes an `items` list (one or more files or folders,
  each with its own `recursive` flag). One migration converts existing shares.
  - A share of exactly one file serves that file directly, as today.
  - Every other share root is a read-only virtual folder served by the gateway, with each item (file or
    folder) as a top-level entry. It reuses the existing `spacesFileSystem` pattern (R5).
  - Share links still open, but paths inside old folder shares gain one level.
- **Share fixes and My Shares**:
  - The public share lookup stops leaking the owner and paths (R6).
  - Share UPDATE stops letting anyone take over a share (R7).
  - Share requests from Android carry credentials (R8).
  - My Shares reads the owner list, with `createdAt` derived from the ObjectID, and checks reachability
    lazily over `/dav/s` (R9, R10).

## Technical Context

**Language/Version**: Go `1.27.4` (`shares`, `api-gateway`); Dart `>=3.4.3 <4.0.0` (Flutter); Kotlin (the
app's Android module)

**Primary Dependencies**:
- Already in use: `fx`, NATS, the MongoDB driver, gin, `golang.org/x/net/webdav` (Go); GetX, Dio,
  `url_launcher`, `webdav_client` (Dart).
- Already transitive: `androidx.core` (`FileProvider`).
- **No new dependency.**

**Storage**: MongoDB `shares` collection. The top-level target fields are replaced by an `items` array, with
migration `000002_share_items` (data-model.md).
Android `cacheDir/send/` holds temporary Send files.

**Testing**:
- Go: `shares/shares/shares_integration_test.go` (Testcontainers Mongo + embedded NATS), and api-gateway
  webdav/shares tests.
- Flutter: `flutter test` widget tests for the Share Sheet rules, the share-result dialog and My Shares,
  with fake share services.
- Android relay and intents: manual scenarios in [quickstart.md](quickstart.md). There is no Android
  instrumentation-test setup in the repo.

**Target Platform**: Seraph Flutter app, web build (`/app/`) and Android (minSdk 34); Linux server for the
Go services

**Project Type**: mobile/web app plus microservices

**Performance Goals**:
- Open with on a 2 GB video starts playing within 5 s (SC-004a).
- Send of a 10 MB photo reaches the chooser within 5 s (SC-004).
- My Shares lists hundreds of shares in one request.

**Constraints**:
- Credentials never leave the app (FR-005, FR-007b).
- A partial file is never handed over (FR-011).
- Existing share links still open (FR-020); paths inside old folder shares gain one level.
- Share-mode detection uses the `/share` prefix, so the new route is `/my-shares` (R10).

**Scale/Scope**:
- Go: 2 modules (`shares`, `api-gateway`).
- Flutter: about 12 Dart files touched or added. New: a `share/share_service.dart`, `share/share_sheet.dart`,
  `share/my_shares_view.dart` and an Android bridge `share/android_share_bridge.dart`.
- Android: 2 Kotlin files (MainActivity channel, `RelayProvider`), plus manifest and `file_paths.xml`.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Status | Notes |
|-----------|--------|-------|
| I. User data never lost | Pass | The migration converts every share in place and loses none. Only its down migration drops shares with 2+ items, which cannot exist in the old shape, and it says so. Revoking a share deletes only the share record, never its files, and asks first (FR-029). Send writes `.part` files and then renames them, so no partial file is handed over. Nothing writes to user storage. |
| II. Service boundaries over NATS | Pass | Share root resolution lives in the `shares` service, behind the existing `seraph.shares.resolve` topic, with additive JSON fields. These topics are JSON, not Avro, so no generated files change. The gateway still resolves through NATS, and recipients still go through Spaces (each item resolves through the owner's Space). Tracing context is propagated as today. |
| III. Build gates (non-negotiable) | Planned | `go build` and `go test` in `shares` and `api-gateway`, with `DOCKER_HOST` set so Testcontainers runs. `flutter analyze` with zero issues, `flutter test`, and `flutter build web --release --base-href=/app/`. **`flutter build apk` is required**, because `android/` changes. Skipped tests are reported as skipped. |
| IV. Real dependencies in integration tests | Planned | `items` CRUD and validation, root `entries` resolve, the `000002` migration and the R7 ownership regression are tested in the existing Testcontainers/embedded-NATS shares suite. The R7 test fails without the fix. The Android relay is validated manually on a device (quickstart Q1 to Q3), since the repo has no instrumentation harness. That gap is recorded, not hidden. |
| V. Simplicity, localized change | Pass | Changes span 2 Go modules and the app, which the feature itself requires: there is no multi-item share without the backend. Choices kept simple: `items` on the existing entity, not a new service; the existing `spacesFileSystem` pattern for the virtual root; the Android channel in the app module, not a new plugin; no `share_plus`. One `ShareService` replaces the three bare-Dio call sites (a root-cause fix). |
| Data models evolve additively | Pass | The `items` change is not additive, so it ships with migration `000002_share_items` (idempotent pipeline update, up and down), as the constitution requires. |
| Security constraints | Pass | Closes two existing holes (R6 leak, R7 takeover). The relay is non-exported, grants per URI, uses 128-bit random IDs and lives only in memory. No tokens are logged or stored natively. |
| Domain terms (`CONTEXT.md`) | Planned | Share Link (one or more items), Share Sheet and My Shares are added to `CONTEXT.md` before the code uses them (R13). Gallery Item, Track and Space are used as defined. |

**Post-design re-check**: Pass. The Phase 1 design adds no service, no dependency and no abstraction with a
single implementation. `ShareService` is a concrete class that replaces duplicated call sites. The relay is
the one mechanism the clarified FR-007a requires.

## Project Structure

### Documentation (this feature)

```text
specs/006-consistent-sharing/
├── plan.md              # This file
├── research.md          # Phase 0 (R1–R13)
├── data-model.md        # Phase 1
├── quickstart.md        # Phase 1 (gates + Q1–Q16)
├── contracts/
│   ├── shares-api.md            # HTTP + NATS
│   ├── android-platform-channel.md
│   └── share-ui.md
└── tasks.md             # Phase 2 (/speckit-tasks, not created here)
```

### Source Code (repository root)

```text
shares/shares/
├── entities.go          # ShareItem; Share.Items replaces providerId/path/isDir/recursive
├── messages.go          # + ShareResolveResponse.Entries
├── migrations/000002_share_items.{up,down}.json
├── shares.go            # items validate/resolve (one file = the file, else root = entries); UPDATE owner filter (R7); READ sorted
└── shares_integration_test.go

api-gateway/
├── shares/shares.go     # public view (R6), createdAt, 400/404 codes
├── webdav/delegating_fs.go, webdav/share_root_fs.go   # virtual share root (like spaces_fs.go)
└── download/download.go # ZIP of a share root

app/seraph_app/
├── lib/src/share/
│   ├── share_service.dart         # NEW: authenticated share CRUD + link URL (R8)
│   ├── share_sheet.dart           # NEW: ShareTarget, the sheet, Send/Open with flows
│   ├── android_share_bridge.dart  # NEW: `seraph/share` channel client
│   ├── my_shares_view.dart        # NEW: /my-shares
│   ├── share_controller.dart, share_edit_controller.dart, share_dialog.dart  # use ShareService
│   └── share_view.dart            # isDir picks viewer or browser as today; root 404 → "nothing here"
├── lib/src/app_bar/app_bar.dart   # My Shares nav entry
├── lib/src/file_viewer/, file_browser/, gallery/, music/, media_player/  # Share buttons (contracts/share-ui.md)
├── android/app/src/main/
│   ├── AndroidManifest.xml        # RelayProvider, FileProvider, <queries> VIEW/SEND
│   ├── res/xml/file_paths.xml
│   └── kotlin/.../MainActivity.kt, RelayProvider.kt
└── test/share/                    # sheet rules, result dialog, My Shares widget tests

CONTEXT.md                         # Share Link, Share Sheet, My Shares
```

**Structure Decision**: The existing modules are extended in place. No new Go module and no new Flutter
plugin. There is one share shape everywhere: the app sends and reads `items` only. Android-only code stays in the app module, because it has a single caller.

## Complexity Tracking

No constitution violations to justify.
