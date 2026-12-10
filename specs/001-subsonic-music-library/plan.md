# Implementation Plan: Subsonic Music Library

**Branch**: `001-subsonic-music-library` | **Date**: 2026-12-09 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/001-subsonic-music-library/spec.md`

## Summary

Users choose Music Folders in their Spaces. A new `music` service indexes the audio files under them, as
`gallery` does for photos, reading tags through the existing audio-metadata service. It keeps a library of
tracks with stable ids plus per-user playlists, stars, ratings, plays, bookmarks and play queues in MongoDB.
The api-gateway exposes it as an OpenSubsonic-compatible `/subsonic/rest/*` API: third-party clients use API
keys, and every existing Seraph sign-in method also works. The Seraph app gets a Music page that browses and
searches through that same API and plays through the existing media player. gonic serves as a reference; its
response structs are copied, not imported ([research.md](research.md) R1). Milestone 1 covers the library,
the standard-conformant API and the app; testing with third-party clients follows in a later milestone.

## Technical Context

**Language/Version**: Go 1.27.4 (backend, workspace `go.work`); Dart >=3.4.3 / Flutter (app)

**Primary Dependencies**: Uber `fx`, NATS JetStream, mongo-driver v2, gin (gateway), existing
`audio-metadata` (TagLib), `file-provider` client, `spaces` resolve; app: Dio, GetX, just_audio,
audio_service. No new third-party dependencies beyond `bluemonday`, which the copied gonic `spec.go`
uses for sanitising text.

**Storage**: MongoDB database `seraph-music` (tracks, music folders, playlists, annotations, play
queues); API keys in the gateway's existing auth database.

**Testing**: `go test ./...` with testify, Testcontainers MongoDB and embedded NATS (gallery's pattern);
`flutter test`, `flutter analyze` (zero issues), `flutter build web --release --base-href=/app/`.

**Target Platform**: Linux containers (the shared `seraph` image); app on Android, Linux desktop and web.

**Project Type**: Microservice backend + gateway HTTP API + mobile/web app.

**Performance Goals**: Scalability, not fixed timings, which depend on the deployment. Indexing cost
grows linearly with library size (SC-001). Live-change latency, playback start and per-page browse/search
cost stay flat as the library grows to tens of thousands and toward ~100k tracks (SC-002, SC-004,
SC-005). Every list is paged and served by an index, and no request scans the whole library.

**Constraints**: Read-only towards files (FR-006); access re-checked on every request (FR-003); original
file streamed (FR-015); OpenSubsonic API version 1.16.1 envelope.

**Scale/Scope**: 1 to ~5 users per instance, up to ~100k tracks; ~45 Subsonic methods
([contracts/subsonic-api.md](contracts/subsonic-api.md)); 3 new app screens.

No unknowns remain; R1 to R11 in [research.md](research.md) resolve them.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Check | Status |
|-----------|-------|--------|
| I. User data is never lost | Indexing never writes files (FR-006). Removing a Music Folder deletes nothing in storage. Deletes are tombstones, so a move keeps annotations (R4). No upload path exists. | Pass |
| II. Service boundaries over NATS | New `music` module in `go.work`; gateway ↔ music over NATS request/reply; reuses the `events`, `spaces`, `audiometadata` and `messaging` libraries; Avro change only in `audiometadata` (regenerated, not hand-edited); trace context propagated via `messaging.Request`; clients address Music Folders in Space terms. | Pass |
| III. Build gates | Every touched Go module builds and tests; app passes analyze (zero issues), the web release build and `flutter test`. No `android/` change is planned, so no APK gate, unless one appears. Listed per task in quickstart. | Pass |
| IV. Real dependencies in integration tests | `music` integration tests against Testcontainers MongoDB and embedded NATS, plus a fake File Provider (gallery's `gallerytest` pattern); gateway Subsonic conformance tests (Subsonic 1.16.1 schema plus OpenSubsonic definitions, SC-003) against a running `music`; one test per edge case in the spec. | Pass |
| V. Simplicity, localized change | Changes are confined to the new `music/`, the new `api-gateway/subsonic/`, additive `audiometadata` fields, and the app's new `music/` folder. No interface with one implementation; per-request aggregation instead of materialized views (R5); gallery ingestion copied, not abstracted (R3, justified below). | Pass (see Complexity Tracking) |
| Tech & security constraints | No core technology change; additive Mongo schema; API keys stored hashed, never logged; new domain terms (Music Folder, Track, Subsonic API Key) added to `CONTEXT.md` before code. | Pass |

**Post-design re-check (after Phase 1)**: Still passes. The data model adds collections only in the new
database, plus one new gateway collection. The contracts add no change to existing endpoints. The one
cross-module edit (audiometadata Avro) is additive and stated here.

## Project Structure

### Documentation (this feature)

```text
specs/001-subsonic-music-library/
├── plan.md              # This file
├── research.md          # Phase 0 decisions R1–R11
├── data-model.md        # Phase 1 entities and indexes
├── quickstart.md        # Phase 1 validation guide
├── contracts/
│   ├── subsonic-api.md  # /subsonic/rest/* methods, auth, errors
│   ├── music-nats.md    # gateway ↔ music NATS topics
│   └── rest-api.md      # /api/music/folders, /api/subsonic/api-keys
└── tasks.md             # Phase 2 (/speckit-tasks)
```

### Source Code (repository root)

```text
music/                              # NEW Go module + service (added to go.work, Dockerfile, compose)
├── main.go                         # fx wiring, mongo db "seraph-music", service discovery "music"
└── music/
    ├── music.go                    # Provider: Start/Stop, NATS subscriptions
    ├── entities.go                 # MusicFolder, Track, Playlist, Annotation, PlayQueue
    ├── folders.go                  # Music Folder CRUD, access check (from gallery.go)
    ├── ingest.go                   # file-changed consumer, prefix cache (from gallery ingest.go)
    ├── backfill.go / rescan.go     # file-index backfill, provider re-scan (from gallery)
    ├── spaceschanged.go            # re-resolve on Space change (from gallery)
    ├── tags.go                     # audio-metadata call, fingerprint, ids (R4, R5, R9)
    ├── library.go                  # browse/search/list aggregations for a user
    ├── annotations.go              # star, rating, scrobble, now playing, bookmarks, play queue
    ├── playlists.go
    ├── subsonic.go                 # dispatch: method → handler, returns spec structs
    ├── messages.go                 # NATS request/response types and topics
    ├── migrations.go / migrations/ # indexes
    └── *_integration_test.go

subsonic/                           # NEW Go module: copied gonic spec + params + specid (GPL-3.0 headers)
├── spec/spec.go
├── params/params.go
└── specid/specid.go

api-gateway/
├── subsonic/subsonic.go            # NEW GatewayHandler: /subsonic/rest/* auth, params, encode XML/JSON, stream/cover
├── subsonic/apikeys.go             # NEW /api/subsonic/api-keys + key lookup
├── music/music.go                  # NEW /api/music/folders (CRUD, rescan) — mirrors api-gateway/gallery
└── main.go                         # register modules

audio-metadata/audiometadata/messages_schema.avsc   # additive TagsResponse fields (R9) → make
audio-metadata/tagreader/                           # read the new properties

app/seraph_app/lib/src/music/       # NEW
├── music_view.dart                 # Music page: tabs Artists / Albums / Genres / Folders, search
├── music_detail_views.dart         # artist, album, folder, playlist detail
├── music_folders_view.dart         # Music Folder management (reuses gallery folder_picker_dialog)
├── api_keys_view.dart              # create/list/revoke API keys
├── subsonic_client.dart            # Dio JSON client for /subsonic/rest/* with existing auth
└── music_models.dart
app/seraph_app/lib/src/app.dart, app_bar/app_bar.dart   # route + nav entry

CONTEXT.md                          # Music Folder, Track, Subsonic API Key terms
docker-compose.yml, docker-compose.dev.yml, Dockerfile  # music service
```

**Structure Decision**: New `music` service plus a gateway handler, the same split as `gallery` and
`api-gateway/gallery`. The copied gonic code goes in its own small `subsonic` module so both the gateway
(encoding) and `music` (building responses) import one copy without depending on each other.

## Complexity Tracking

| Violation | Why Needed | Simpler Alternative Rejected Because |
|-----------|------------|-------------------------------------|
| Ingestion/backfill/rescan logic duplicated from `gallery` (Principle II: "shared code goes in shared libraries, not copied") | `music` needs the same event-driven read model with the same access rules | Extracting a shared library first means refactoring gallery's heavily tested ingestion before a second user exists. The copy is deliberate, and extraction is a follow-up once both exist. |
| Vendored third-party code (gonic `spec`/`params`) | ~60 response structs already proven against real clients | Importing gonic drags GORM and SQLite into the gateway (R1); hand-writing the structs repeats solved compatibility bugs |
