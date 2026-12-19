# Implementation Plan: Recent Playlist Actions

**Branch**: `december-feature-enhancements` | **Date**: 2026-12-19 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/004-recent-playlist-actions/spec.md`

## Summary

Make each track of a recent playlist tappable (play from that track at 0:00, promoting archived entries like
Play does), and add "Save as playlist" to Recent playlists and the queue drawer. Tapping reuses
`restoreHistoryEntry` with index *i* and position 0. Saving reuses the Music section's add-to-playlist sheet
with a new path source; because recent playlists and the queue hold file paths, not song ids, the music
service gets one small Seraph extension method, `getSongsByPath`, built from its existing visibility and
path-translation helpers ([research.md](research.md) R2).

## Technical Context

**Language/Version**: Dart (Flutter, Dart `>=3.4.3 <4.0.0`); Go `1.27.4`

**Primary Dependencies**: GetX, Dio, audio_service (app); `fx`, NATS, MongoDB driver (music service). No new
dependencies.

**Storage**: none new. Recent playlists stay in local app storage; playlists stay in the music service's
MongoDB collections.

**Testing**: `flutter test` (widget/unit, fakes for the Subsonic client); Go integration tests in
`music/music` with Testcontainers + embedded NATS.

**Target Platform**: Flutter web (`/app/`) and Android; Linux containers for services.

**Project Type**: mobile/web app + microservice.

**Performance Goals**: saving 500 tracks completes in two to three requests (lookup, create, append).

**Constraints**: GET URLs stay small: long lists go in form-encoded POST bodies (research R3). The visibility
rule of spec 001 applies unchanged to the lookup.

**Scale/Scope**: up to 5000 paths per lookup; 4 app files, 3 Go files touched.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Status | Notes |
|---|---|---|
| I. User data is never lost | Pass | Saving only creates/appends playlists; never deletes. Tap/Play never drop history entries (no duplicate via `replace`, R1). |
| II. Service boundaries over NATS | Pass | Lookup lives in the music service behind the existing Subsonic NATS request; gateway unchanged; shared `subsonic/spec` gains one field. No Avro schema change. |
| III. Build gates | Planned | Go build/test in `subsonic`, `music`, `api-gateway`; `flutter analyze` zero issues + web release build. No `android/` change, so no APK build. |
| IV. Real dependencies in integration tests | Pass | `getSongsByPath` gets an integration test against Mongo/NATS (visible, foreign, tombstoned, outside folder, duplicates). App tests use the existing fake client pattern. |
| V. Simplicity and localized change | Pass | Cross-module edit (`subsonic/spec`, `music`, app) is required: the app cannot map paths to ids alone (R2). No new widget: the existing sheet gains a source. |
| Tech & security | Pass | No new tech. Lookup is visibility-filtered and bounded (5000). "Recent playlist" is added to `CONTEXT.md`. |

Post-design re-check: unchanged, all pass.

## Project Structure

### Documentation (this feature)

```text
specs/004-recent-playlist-actions/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── subsonic-get-songs-by-path.md
│   └── app-ui.md
└── tasks.md             # /speckit-tasks
```

### Source Code (repository root)

```text
subsonic/spec/spec.go                     # + Response.SongsByPath, type SongsByPath
music/music/subsonic.go                   # register getSongsByPath
music/music/library.go                    # subsonicGetSongsByPath (visibleBrowse + toPhysical + songChildren)
music/music/library_integration_test.go   # getSongsByPath integration test

app/seraph_app/lib/src/music/subsonic_client.dart         # call(post:), getSongsByPath, updatePlaylist via POST
app/seraph_app/lib/src/music/music_playlists_view.dart    # sheet: paths source, skip count; name dialog initialName
app/seraph_app/lib/src/media_player/history_view.dart     # tappable tracks, Save as playlist
app/seraph_app/lib/src/media_player/queue_view.dart       # header Save as playlist button
app/seraph_app/test/media_player/history_view_test.dart   # new
app/seraph_app/test/music/…                               # sheet path-source tests next to existing music tests

CONTEXT.md                                                # "Recent playlist" term
```

**Structure Decision**: existing modules only; the server change sits in the music service where the
visibility rule and path translation already live, and the app changes stay in `music/` and `media_player/`.

## Complexity Tracking

No violations.
