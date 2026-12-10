---

description: "Task list for the Subsonic music library"
---

# Tasks: Subsonic Music Library

**Input**: Design documents from `specs/001-subsonic-music-library/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/, quickstart.md

**Tests**: Included. Constitution Principle IV requires integration tests against real dependencies for
behaviour that crosses a service boundary, a NATS contract or a database. SC-003 requires conformance
tests. Integration tests follow the pattern in `gallery/gallery/gallery_integration_test.go`
(Testcontainers MongoDB, embedded NATS, a `spaces` resolve stub). Run them with `-v` and the Rancher
`DOCKER_HOST`, otherwise they skip silently.

**Organization**: Phases follow spec priority: US1 (P1), US3 (P1), US4 (P2), US2 (P3). Story numbers are the
spec's.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: Can run in parallel (different files, no dependencies on incomplete tasks)
- **[Story]**: User story from spec.md (US1–US4)
- References: `R<n>` = research.md decision, `FR-`/`SC-` = spec.md, `data-model.md Entity.field` = canonical
  field definition and constraint

---

## Phase 1: Setup (Shared Infrastructure)

**Purpose**: New modules, wiring and domain terms

- [ ] T001 Add the terms **Music Folder**, **Track** and **Subsonic API Key** to `CONTEXT.md` (Storage and access section, same format as Gallery Source Folder; Music Folder: user-owned, Space terms, no device side, never moves or deletes files)
- [ ] T002 Create Go module `umbasa.net/seraph/music` in `music/go.mod` and add `./music` to `go.work`
- [ ] T003 [P] Create Go module `umbasa.net/seraph/subsonic` in `subsonic/go.mod` and add `./subsonic` to `go.work`
- [ ] T004 Create `music/main.go` with fx wiring copied from `gallery/main.go`: logging, messaging, config, mongodb (default db `seraph-music`), tracing (`tracing.serviceName` = `music`), service discovery announce `music`, `music.NewMigrations`, Start/Stop hooks
- [ ] T005 [P] Add the `music` build and binary to `Dockerfile` (build list on line 12, `COPY` on line 64)
- [ ] T006 [P] Add a `music` service (`command: [music]`, depends on nats and mongodb, `SERAPH_NATS_URL`, `SERAPH_MONGO_URL`) to `docker-compose.yml` and `docker-compose.dev.yml`, next to `gallery`
- [ ] T007 [P] Add `music/config.yaml.example` mirroring `gallery/config.yaml.example`

---

## Phase 2: Foundational (Blocking Prerequisites)

**Purpose**: The shared Subsonic types, the music service skeleton, the gateway `/subsonic/rest` handler with
Seraph's existing auth, and the additive audio-metadata fields. Every story builds on these.

**⚠️ CRITICAL**: No user story work can begin until this phase is complete

### Shared Subsonic types (R1)

- [ ] T008 [P] Copy gonic `server/ctrlsubsonic/spec/spec.go` into `subsonic/spec/spec.go`: keep only the response structs and `NewResponse`/`NewError`, drop the `construct_*` builders. Replace `gonic.Name`/`gonic.Version` with `type` = `seraph` and a `ServerVersion` variable. Keep the GPL-3.0 header and add a line naming the source gonic commit
- [ ] T009 [P] Copy gonic `server/ctrlsubsonic/specid/specid.go` and `params/params.go` into `subsonic/specid/specid.go` and `subsonic/params/params.go` with GPL-3.0 headers. Change `specid` to the id formats in `contracts/subsonic-api.md` (Id formats): song/playlist 24-hex, `al-`, `ar-`, `d:` base64url
- [ ] T010 [P] Unit tests in `subsonic/spec/spec_test.go`: XML and JSON encoding of `NewResponse()` and of an error envelope match the examples in `contracts/subsonic-api.md` (Envelope), including `openSubsonic: true`

### audio-metadata fields (R9)

- [ ] T011 Add the fields `bitRateKbps`, `sampleRateHz`, `channels`, `compilation`, `musicBrainzTrackId`, `musicBrainzAlbumId` and `musicBrainzArtistId`, with defaults, to `TagsResponse` in `audio-metadata/audiometadata/messages_schema.avsc`, as listed in `contracts/rest-api.md`. Run `make` in `audio-metadata/audiometadata/` to regenerate `messages.go`
- [ ] T012 Read the new properties (TagLib audio properties; TCMP/`COMPILATION`; MusicBrainz ids) in `audio-metadata/tagreader/reader.go` and return them from `audio-metadata/tagreader/responder.go`
- [ ] T013 Extend `audio-metadata/tagreader/reader_test.go` with a fixture asserting bit rate, sample rate, channels, compilation and a MusicBrainz id (add fixtures to `audio-metadata/tagreader/testdata/`)

### Music service skeleton

- [ ] T014 Create `music/music/messages.go` with topics `seraph.music.folder.crud`, `seraph.music.subsonic` and `seraph.music.resolve`, and their request/response types, exactly as in `contracts/music-nats.md`
- [ ] T015 Create `music/music/entities.go` with `MusicFolder`, `Track`, `CoverImage`, `Annotation`, `Playlist`, `Bookmark`, `PlayQueue` and their `Prototype` types (`entities.Definable`, as in `gallery/gallery/entities.go`). Fields per `data-model.md`: MusicFolder, Track, CoverImage, Annotation, Playlist, Bookmark, PlayQueue
- [ ] T016 Create the Mongo migrations in `music/music/migrations/` (JSON, golang-migrate format as in `gallery/gallery/migrations/`) and `music/music/migrations.go`. Use exactly the indexes listed in `data-model.md`:
  - MusicFolder indexes, including unique `MusicFolder.userId`+`MusicFolder.spaceProviderId`+`MusicFolder.path`
  - Track indexes, including the unique partial `Track.providerId`+`Track.path` where `Track.deleted` is false
  - CoverImage unique `CoverImage.providerId`+`CoverImage.dir`
  - Annotation unique `Annotation.userId`+`Annotation.itemId`
  - Playlist index
  - Bookmark unique `Bookmark.userId`+`Bookmark.trackId`
  - PlayQueue unique `PlayQueue.userId`
- [ ] T017 Create `music/music/music.go`: `Params`/`Result`, `MusicProvider`, and `Start` (fail fast without JetStream, as in `gallery/gallery/gallery.go` `Start`). Queue-subscribe the three topics from T014 with trace extraction and respond helpers. `Stop` drains and waits
- [ ] T018 Create `music/music/access.go`: `resolveFoldersForUser` (fresh spaces resolve per request; drop folders that fail to resolve), `translate`/`toPhysical` between Space and physical paths, and a `visibleTrackFilter(userId)` returning the Mongo filter for the visibility rule in `data-model.md` (Derived views → Visibility rule; uses `Track.deleted`, `Track.tagError`, `Track.providerId`, `Track.path`). Port from `gallery/gallery/query.go`
- [ ] T019 Create `music/music/subsonic.go`: a dispatcher from `method` to handler funcs `func(ctx, userId, client string, p params.Params) (any, *spec.Error)`. Unknown or unsupported methods return error 0 `"<method> is not supported by Seraph"` (`contracts/subsonic-api.md`, Unsupported methods). Register `ping`, `getLicense` and `getUser` (caller only, fixed roles as in the contract, R11)
- [ ] T020 Create the integration test harness `music/music/music_integration_test.go`. Copy `TestMain`, `setup`, `requireIntegration`, `startMusicProvider(t, accessible)` and `subscribeSpaceResolve` from `gallery/gallery/gallery_integration_test.go`. Add a fake audio-metadata responder on `seraph.audio.tags` that answers from a map, and a `subsonicCall(t, nc, userId, method, params)` helper

### Gateway `/subsonic/rest` handler

- [ ] T021 Create `api-gateway/subsonic/subsonic.go`: an fx `Module`, and a `GatewayHandler` registering `GET`/`POST` `/subsonic/rest/:method`, with the method name taken without the `.view` suffix. It:
  - parses query and form params into `url.Values`
  - checks `v` and `c` (error 10/20; `c` defaults to `seraph` for Seraph auth)
  - authenticates with step 3 of R7 only: no `apiKey`, so it delegates to `Auth.AuthMiddleware(true, "Seraph")`, and maps its HTTP failure to Subsonic error 40; `apiKey` and `u`/`p`/`t`/`s` handling is added in US2
  - strips auth params
  - sends `seraph.music.subsonic` via `messaging.Request`
  - wraps `body` in `spec.NewResponse()` and encodes XML or JSON per `f`, always HTTP 200
- [ ] T022 Register `subsonic.Module` in `api-gateway/main.go` and add `umbasa.net/seraph/subsonic` and `umbasa.net/seraph/music` to `api-gateway/go.mod`
- [ ] T023 Make `getOpenSubsonicExtensions` public in `api-gateway/subsonic/subsonic.go` (answered by the gateway, no auth). Advertise only `formPost` v1 for now; `apiKeyAuthentication` is added in US2
- [ ] T024 Gateway tests in `api-gateway/subsonic/subsonic_test.go` with a stub `seraph.music.subsonic` responder:
  - `ping` works with bearer auth, in XML and in JSON
  - a missing `v` gives error 10
  - failed auth gives error 40 with HTTP 200
  - `/subsonic/rest/ping.view` works
  - nothing is served at `/rest/ping`

**Checkpoint**: `curl -H "Authorization: Bearer …" "localhost:8080/subsonic/rest/ping?v=1.16.1&f=json"` returns `status: ok` through the running `music` service.

---

## Phase 3: User Story 1 - Build a music library from folders already in Seraph (Priority: P1) 🎯 MVP

**Goal**: Users add Music Folders through Seraph's API. Their audio files are indexed with tags and kept
current by file events, per user and Space access, without writing any file.

**Independent Test**: Add a folder of tagged music through `POST /api/music/folders`, wait for the backfill, and
check through `/subsonic/rest/search3?query=` and `getMusicDirectory` that every readable track is listed with
correct tags. Then add, retag, move and delete files and check that the library follows (quickstart §3).

### Tests for User Story 1 ⚠️

> Write these first and make sure they fail before implementing.

- [ ] T025 [P] [US1] Folder CRUD integration tests in `music/music/folders_integration_test.go`:
  - ADD succeeds with Space access and returns `Forbidden` without it
  - a duplicate ADD is rejected
  - LIST shows only the caller's folders (FR-002)
  - REMOVE contacts no other service and touches no file (FR-006)
- [ ] T026 [P] [US1] Ingest integration tests in `music/music/ingest_integration_test.go`:
  - a created audio event inside a folder becomes a Track with tags from the fake responder
  - an event outside every folder is ignored
  - a dotfile or directory is ignored
  - a changed event re-tags but keeps `_id`
  - a deleted event tombstones
  - an unreadable file sets `tagError` and doesn't stall later events
  - a non-audio file is ignored, except `cover.jpg`, which becomes a CoverImage
- [ ] T027 [P] [US1] Move-identity integration test in `music/music/identity_integration_test.go`: delete then create the same size and tags at a new path, and the same `_id` is revived (R4). After 7 days (inject the clock) the tombstone is purged. A different file with the same tags but another size isn't matched
- [ ] T028 [P] [US1] Backfill and rescan integration tests in `music/music/backfill_integration_test.go`:
  - a folder added after its files exist is filled from a stub `seraph.fileindex.list`
  - a backfill interrupted midway resumes from its cursor without duplicates
  - a rescan finds a file the index missed
- [ ] T029 [P] [US1] Access integration tests in `music/music/access_integration_test.go`:
  - after Space access is revoked (the stub resolve returns an error), the user's `search3` is empty and `getSong` for a known id returns error 70 (FR-003, SC-006)
  - a second user with no folders gets error 70 for the first user's ids (FR-002)
  - a `spaces.changed` re-point moves the prefix
- [ ] T030 [P] [US1] Subsonic browse integration tests in `music/music/browse_integration_test.go`:
  - `getMusicFolders` returns the caller's folders
  - `getIndexes`/`getMusicDirectory` return a tree derived from track `dir` values, with empty folders absent (R6)
  - `getSong` returns tag fields
  - `search3` with an empty query pages through all visible tracks
  - a nested folder doesn't list a track twice

### Implementation for User Story 1

- [ ] T031 [US1] Implement Music Folder CRUD in `music/music/folders.go`, following `gallery/gallery/gallery.go`:
  - LIST, ADD and REMOVE, per `contracts/music-nats.md`
  - ADD validates `data-model.md` MusicFolder.path (normalized), checks Space access, enforces the unique `MusicFolder.userId`+`MusicFolder.spaceProviderId`+`MusicFolder.path`, caches `MusicFolder.physicalProviderId`/`MusicFolder.physicalPath` and starts a backfill
  - REMOVE deletes only the record
- [ ] T032 [US1] Implement `music/music/tags.go`:
  - call `seraph.audio.tags`
  - fill the Track fields in `data-model.md`; title falls back to the file name per `data-model.md` Track.title
  - compute `Track.albumId`, `Track.artistId` (compilations go under "Various Artists") and `Track.fingerprint` exactly as `data-model.md` defines them, with `norm()` = NFKC, lower-case, trimmed, collapsed whitespace
  - build `Track.search`
  - on Unsupported/Unreadable errors, set `Track.tagError`
  - set `Track.tagVersion`
- [ ] T033 [US1] Implement the ingest consumer and prefix cache in `music/music/ingest.go`, ported from `gallery/gallery/ingest.go`:
  - durable `SERAPH_MUSIC_INGEST` on `events.FileChangedStream`
  - audio check by MIME `audio/*` or a known extension
  - cover images matching `cover|folder|front.(jpg|jpeg|png|webp)` upsert `data-model.md` CoverImage (first in name order per `CoverImage.dir`)
  - Created/Changed → upsert by `Track.providerId`+`Track.path`, keeping `_id`
  - Deleted → tombstone (`Track.deleted`, `Track.deletedAt`)
  - `fs.ErrNotExist` → tombstone
  - failures stay unacked
- [ ] T034 [US1] Implement move identity in `music/music/identity.go`, following R4 and the `data-model.md` Track state transitions:
  - before inserting a new Track, find a tombstone with the same `Track.fingerprint` and `Track.deletedAt` within 7 days, and revive it at the new path
  - a background purge removes tombstones older than 7 days
- [ ] T035 [US1] Port backfill in `music/music/backfill.go` from `gallery/gallery/backfill.go`. It pages `seraph.fileindex.list` per folder prefix, upserts through the same path as ingest, saves `MusicFolder.backfillCursor`/`MusicFolder.backfillDone`, and resumes incomplete backfills on Start
- [ ] T036 [US1] Port rescan in `music/music/rescan.go` from `gallery/gallery/rescan.go`. A RESCAN op walks the File Provider tree, guarded by `MusicFolder.rescanRunning` (`Busy` while running), and resumes on Start (FR-005)
- [ ] T037 [US1] Port the `spaces.changed` consumer in `music/music/spaceschanged.go` from `gallery/gallery/spaceschanged.go`, as durable `SERAPH_MUSIC_SPACES_CHANGED`
- [ ] T038 [US1] Implement the browse handlers in `music/music/library.go`, all filtered by `visibleTrackFilter` (T018):
  - `getMusicFolders`
  - `getIndexes` and `getMusicDirectory`: directory ids per R6, validated against the caller's folders
  - `getSong`, building `spec.TrackChild` with `path` = Space path, never physical (`contracts/subsonic-api.md`, Id formats)
  - `search2` and `search3`: song results only in this story, with `songCount`/`songOffset` and empty-query paging
  - an id not visible returns error 70
- [ ] T039 [US1] Add `api-gateway/music/music.go`, mirroring `api-gateway/gallery/gallery.go` source-folder routes. It serves `GET`/`POST` `/api/music/folders`, `DELETE /api/music/folders/:id` and `POST /api/music/folders/:id/rescan`, maps the `errorClass` values to the status codes in `contracts/rest-api.md`, and is registered in `api-gateway/main.go`
- [ ] T040 [US1] Gateway integration test in `api-gateway/music/music_integration_test.go` for the four routes against a running `music` provider, following `api-gateway/gallery/gallery_integration_test.go`

**Checkpoint**: The library builds and follows changes. It can be browsed and searched by folder through `/subsonic/rest` with a bearer token.

---

## Phase 4: User Story 3 - Browse and play music in the Seraph app (Priority: P1)

**Goal**: A Music page in the app with Artists, Albums, Genres and Folders tabs, search as you type, cover art,
playlists and stars, playing through the existing media player.

**Independent Test**: With an indexed library, open Music, find an album by browsing, by folder and by search,
play it, and check queue, background playback and history (quickstart §5).

**Depends on**: US1 (library and browse handlers).

### Tests for User Story 3 ⚠️

- [ ] T041 [P] [US3] Integration tests in `music/music/library_integration_test.go`:
  - `getArtists`, `getArtist`, `getAlbum` and `getGenres` group by `albumId`/`artistId`, with compilations kept as one album and same-named albums by different album artists kept apart (spec Edge Cases)
  - each `getAlbumList2` type returns the right order and honours `musicFolderId`
  - `search3` returns artists, albums and songs
  - untagged tracks group under Unknown Artist/Album
- [ ] T042 [P] [US3] Annotation and playlist integration tests in `music/music/annotations_integration_test.go`:
  - star/unstar and `setRating` (0–5; 6 is rejected with error 10)
  - `scrobble submission=true` increments play count
  - `getStarred2`
  - create/update/delete playlist
  - a playlist entry for a tombstoned track is hidden and returns on revive (FR-016)
  - `username` set to another user gives error 50
- [ ] T043 [P] [US3] Cover art resolve integration test in `music/music/resolve_integration_test.go`. `seraph.music.resolve` with `purpose: cover` returns:
  - `file` with the track's own path for a track with `hasPicture`
  - `file` with the image path for an album without embedded art but with a folder image
  - `none` otherwise
  - error 70 for a foreign id
- [ ] T044 [P] [US3] Widget tests in `app/seraph_app/test/music/music_view_test.dart` with a fake `SubsonicClient`:
  - the tabs render lists
  - search shows results while typing
  - tapping play on an album calls `AudioPlayerController.setPlaylist` with WebDAV URLs in track order
  - the empty-library state prompts the user to add a Music Folder

### Implementation for User Story 3

- [ ] T045 [US3] Extend `music/music/library.go` with aggregations over visible tracks for the derived Album, Artist and Genre views in `data-model.md` (Derived views). This covers:
  - `getArtists`, `getArtist`, `getAlbum`, `getGenres`
  - `getAlbumList`/`getAlbumList2`, all types in `contracts/subsonic-api.md`; random uses `$sample`
  - `getRandomSongs`, `getSongsByGenre`
  - `search2`/`search3` artist and album results
  - `getArtistInfo`/`getArtistInfo2`/`getAlbumInfo`/`getAlbumInfo2`, from stored MusicBrainz ids only
  
  Every list is paged and index-backed (SC-005). Mark the per-request aggregation with the `ponytail:` comment from R5
- [ ] T046 [US3] Implement annotations in `music/music/annotations.go`:
  - `star`/`unstar` (song, album and artist ids) → `data-model.md` Annotation.starredAt
  - `setRating` → `Annotation.rating`, enforcing its 0–5 range with error 10 outside it
  - `scrobble` (`submission=true` → `Annotation.playCount`/`Annotation.lastPlayedAt`; `false` → in-memory NowPlaying per `data-model.md`, expiring after duration + 1 min)
  - `getStarred`/`getStarred2`
  - `getNowPlaying`
  - every id passes the visibility check first
- [ ] T047 [US3] Implement playlists in `music/music/playlists.go`:
  - `getPlaylists`, `getPlaylist`, `createPlaylist`, `updatePlaylist` (add/remove by index into the stored `Playlist.trackIds`), `deletePlaylist`
  - enforce `data-model.md` Playlist.name (required, non-empty) and `Playlist.userId` ownership
  - hide entries in `Playlist.trackIds` that aren't visible, without deleting them
  - a `username` other than the caller gives error 50
- [ ] T048 [US3] Implement `seraph.music.resolve` in `music/music/resolve.go`. `audio` resolves a visible track's physical file. `cover` resolves a song, album or artist id to one file per the CoverImage rule in `data-model.md`: the first track with `Track.hasPicture`, else the CoverImage of the first track's `CoverImage.dir`. It responds `file`/`none` as `contracts/music-nats.md` describes
- [ ] T049 [US3] Implement `getCoverArt` in `api-gateway/subsonic/media.go`:
  - call `seraph.music.resolve` (`purpose: cover`)
  - `file`: send a `thumbnailer.ThumbnailRequest` for that file, as `api-gateway/preview/preview.go` does, with width/height = `size`, or 512 when `size` is absent (the size the thumbnailer pre-warms; `galleryThumbnailSize` in `app/seraph_app/lib/src/gallery/gallery_tile.dart`); the thumbnailer renders embedded art from audio files (`thumbnailer/thumbnailer/albumart.go`)
  - `none` or an error: Subsonic error envelope (R8)
- [ ] T050 [P] [US3] Create `app/seraph_app/lib/src/music/music_models.dart`: Dart models for the JSON shapes used (artist, album, child/song, directory, genre, playlist, search result), parsed from `subsonic-response`
- [ ] T051 [P] [US3] Create `app/seraph_app/lib/src/music/subsonic_client.dart`, a Dio client for `/subsonic/rest/<method>` with `f=json`, `v=1.16.1` and `c=seraph-app`. It uses the existing login's headers, as `GalleryService._getRequestHeaders` does in `app/seraph_app/lib/src/gallery/gallery_service.dart`, maps `status: failed` to an exception carrying code and message, and has `coverArtUrl(id, size)`
- [ ] T052 [US3] Create `app/seraph_app/lib/src/music/music_view.dart`: a Music page (`routeName` `/music`) with tabs Artists, Albums, Genres and Folders, plus a search field querying `search3` debounced as the user types. When `getMusicFolders` is empty it shows a prompt linking to the Music Folders screen (US3 scenario 5)
- [ ] T053 [US3] Create `app/seraph_app/lib/src/music/music_detail_views.dart` with artist (albums), album (tracks, cover, star) and folder (`getMusicDirectory`) detail pages, plus play-all, play and play-next actions
- [ ] T054 [US3] Wire playback in `app/seraph_app/lib/src/music/music_playback.dart`:
  - map each song's Space `path` to the same WebDAV file URL the file browser uses
  - call `AudioPlayerController.setPlaylist(urls, index)` / `enqueue(urls, playNext:)` in `app/seraph_app/lib/src/media_player/audio_player_controller.dart` (R10)
  - report plays with `scrobble` (`submission=false` on start, `true` on completion)
- [ ] T055 [US3] Add playlist views to `app/seraph_app/lib/src/music/music_playlists_view.dart`: list, create, add to playlist (from album and track menus), remove, delete (FR-023)
- [ ] T056 [US3] Register the routes in `app/seraph_app/lib/src/app.dart` and add a "Music" entry next to "Gallery" in the navigation dropdown in `app/seraph_app/lib/src/app_bar/app_bar.dart` (FR-017)
- [ ] T057 [US3] Run the app gates in `app/seraph_app/`: `flutter analyze` (zero issues), `flutter test`, `flutter build web --release --base-href=/app/`

**Checkpoint**: The app browses, searches and plays the library through the existing player, and stars and playlists persist.

---

## Phase 5: User Story 4 - Manage Music Folders and see indexing progress (Priority: P2)

**Goal**: Add and remove Music Folders in the app, see per-folder track counts and scan state, see job progress,
and trigger a rescan.

**Independent Test**: Add a large folder from the app, watch progress to completion in the jobs view, trigger a
rescan, then remove the folder (quickstart §3.1, §3.6).

**Depends on**: US1 (folder CRUD, backfill, rescan).

### Tests for User Story 4 ⚠️

- [ ] T058 [P] [US4] Integration test in `music/music/jobs_integration_test.go`. During a backfill, job events with keys `music.backfill.<folderId>` and `music.ingest` are published with done/total, as in `contracts/music-nats.md` (Published). LIST reports `trackCount` and `scanState` `backfilling` → `idle`
- [ ] T059 [P] [US4] Widget test in `app/seraph_app/test/music/music_folders_view_test.dart` with a fake client: the folders list shows the track count and state, add opens the picker, remove asks for confirmation, rescan calls the API

### Implementation for User Story 4

- [ ] T060 [US4] Publish job progress through `messaging.NewJob` (`messaging/job.go`) in `music/music/backfill.go`, `music/music/rescan.go` and `music/music/ingest.go`. Use the keys from `contracts/music-nats.md`, as the gallery's `reportIngestJob` does (FR-009)
- [ ] T061 [US4] Add `trackCount` (count of visible live tracks under the folder) and `scanState` (from `data-model.md` MusicFolder.backfillDone and `MusicFolder.rescanRunning`) to LIST responses in `music/music/folders.go`
- [ ] T062 [P] [US4] Create `app/seraph_app/lib/src/music/music_service.dart`, a Dio client for `/api/music/folders` (list, add, remove, rescan), following `GalleryService` in `app/seraph_app/lib/src/gallery/gallery_service.dart`
- [ ] T063 [US4] Create `app/seraph_app/lib/src/music/music_folders_view.dart`: list with track count and scan state; add via the existing `app/seraph_app/lib/src/gallery/folder_picker_dialog.dart`; remove with a confirmation stating that no files are deleted; rescan; and a link to the jobs view (`app/seraph_app/lib/src/jobs/jobs_view.dart`). Register its route in `app/seraph_app/lib/src/app.dart` and link it from the Music page (FR-021)
- [ ] T064 [US4] Run the app gates in `app/seraph_app/`: `flutter analyze` (zero issues), `flutter test`, `flutter build web --release --base-href=/app/`

**Checkpoint**: Milestone 1 is complete: the library (US1), the app Music page (US3) and folder management (US4).

---

## Phase 6: User Story 2 - Listen with any Subsonic-compatible client (Priority: P3)

**Goal**: Third-party OpenSubsonic clients can connect with an API key. The remaining protocol methods
(stream, download, bookmarks, play queue) are implemented, and every response conforms to the standard
(SC-003). Testing with real clients is a later milestone.

**Independent Test**: Protocol-level requests with an API key cover browse, search, stream with Range, star,
rate, playlist and scrobble, and are checked against the Subsonic/OpenSubsonic definitions (quickstart §4).

**Depends on**: US1; US3 for the browse/annotation/playlist handlers it exposes.

### Tests for User Story 2 ⚠️

- [ ] T065 [P] [US2] API key store tests in `api-gateway/auth/apikeys_integration_test.go`:
  - create returns `seraph_` + base64url(32 bytes)
  - only `data-model.md` SubsonicApiKey.hash is stored, never the key
  - the list never contains the key
  - an empty name or one of 101 characters is rejected per `SubsonicApiKey.name`
  - deleting another user's key gives 404
  - lookup after revoke misses
  - `SubsonicApiKey.lastUsedAt` updates at most once a minute
- [ ] T066 [P] [US2] Auth matrix tests in `api-gateway/subsonic/auth_test.go`, one case per row of `contracts/subsonic-api.md` (Authentication): valid key, unknown or revoked key (44), key with `u` (43), `u`+`p` (42), `u`+`t`+`s` (42), bearer, Basic app password, session, nothing (10). `getOpenSubsonicExtensions` works unauthenticated
- [ ] T067 [P] [US2] Media integration test in `api-gateway/subsonic/media_integration_test.go`:
  - `stream` with `Range: bytes=1000-1999` returns 206 and 1000 bytes (FR-012)
  - `download` returns the full file
  - `maxBitRate`/`format` still return the original bytes (FR-015)
  - a foreign id gives error 70 with no bytes
- [ ] T068 [P] [US2] Bookmark and play queue integration tests in `music/music/bookmarks_integration_test.go`: create/get/delete bookmark, save/get play queue round trip, and an entry for a tombstoned track hidden
- [ ] T069 [US2] Conformance tests in `api-gateway/subsonic/conformance_test.go`:
  - for every supported method in `contracts/subsonic-api.md`, call it against a seeded `music` provider and validate the XML response against `subsonic-rest-api-1.16.1.xsd` (vendor it in `api-gateway/subsonic/testdata/`, allowing OpenSubsonic attributes)
  - check that the JSON response has the same fields
  - every method in the unsupported list and an unknown name return error 0 (SC-003, FR-014)

### Implementation for User Story 2

- [ ] T070 [US2] Add the API key store in `api-gateway/auth/apikeys.go`:
  - collection `subsonicApiKeys` with a migration in `api-gateway/auth/migrations/`: unique `data-model.md` SubsonicApiKey.hash, index `SubsonicApiKey.userId`
  - `Create(userId, name)` generates the key from `crypto/rand`, stores the SHA-256 hex as `SubsonicApiKey.hash` and the first 8 characters after `seraph_` as `SubsonicApiKey.prefix`
  - `List`, `Delete(userId, id)` and `Lookup(key) (userId, ok)`; Lookup updates `SubsonicApiKey.lastUsedAt` with the once-a-minute throttle
  - keys are never logged
- [ ] T071 [US2] Add the REST routes `GET`/`POST`/`DELETE` `/api/subsonic/api-keys` to `api-gateway/subsonic/apikeys.go`, per `contracts/rest-api.md`. Validate `SubsonicApiKey.name` (1–100 characters). The key appears only in the POST response. `/api/*` never accepts API keys
- [ ] T072 [US2] Complete authentication in `api-gateway/subsonic/subsonic.go`, steps 1–2 of R7 before the existing delegation:
  - `apiKey` with any of `u`/`p`/`t`/`s` → 43
  - `apiKey` alone → `Lookup`, 44 on a miss
  - `u`+`p` or `u`+`t`+`s` → 42
  - nothing → 10
  - `noAuth` mode → user `anonymous`
  - add `apiKeyAuthentication` v1 to `getOpenSubsonicExtensions`
  - implement `tokenInfo` (apiKey callers only)
- [ ] T073 [US2] Implement `stream` and `download` in `api-gateway/subsonic/media.go`. Call `seraph.music.resolve` (`purpose: audio`), open the file with the File Provider client and serve it with `http.ServeContent` (Range, Content-Type from `Track.mime` in `data-model.md`). Ignore `maxBitRate`/`format`/`timeOffset`, and leave a single reader-selection seam for future transcoding (R8, FR-015)
- [ ] T074 [US2] Implement bookmarks and the play queue in `music/music/bookmarks.go`:
  - `getBookmarks`/`createBookmark`/`deleteBookmark`, keyed by `data-model.md` Bookmark.userId+`Bookmark.trackId`, storing `Bookmark.positionMs`
  - `getPlayQueue`/`savePlayQueue`, one `data-model.md` PlayQueue per `PlayQueue.userId`, with `PlayQueue.changedBy` = client name
  - every id passes the visibility check first
- [ ] T075 [US2] Add the API keys screen `app/seraph_app/lib/src/music/api_keys_view.dart` and client methods in `app/seraph_app/lib/src/music/music_service.dart`:
  - list (name, prefix, created, last used)
  - create with a name, then show the key once with a copy button and the server URL `https://<host>/subsonic`
  - revoke with confirmation
  - link it from the Music page menu (FR-024)
- [ ] T076 [P] [US2] Widget test in `app/seraph_app/test/music/api_keys_view_test.dart`: a created key is shown once and gone after closing the dialog, and revoke removes the row
- [ ] T077 [US2] Run the app gates in `app/seraph_app/`: `flutter analyze` (zero issues), `flutter test`, `flutter build web --release --base-href=/app/`

**Checkpoint**: The API is standard-conformant and reachable with API keys. Real-client testing waits for the later milestone (quickstart "Later milestone").

---

## Phase 7: Polish & Cross-Cutting Concerns

**Purpose**: Scalability verification, docs, and the full gates

- [ ] T078 Scaling benchmark in `music/music/scaling_integration_test.go` (opt-in tag). Seed 1k, 10k and 100k synthetic tracks, then:
  - check that indexing time grows roughly linearly
  - check that the cost of one page of `getAlbumList2`, `getArtists`, `getMusicDirectory` and `search3` stays roughly flat
  - assert through `explain` that those queries use indexes (SC-001, SC-002, SC-004, SC-005)
  
  If page cost grows, apply the R5 upgrade
- [ ] T079 [P] Add a tag-version sweep in `music/music/tagsweep.go`, as the gallery's metadata sweep does, that re-tags tracks below the current `data-model.md` Track.tagVersion, so tracks indexed before T011/T012 gain the new fields
- [ ] T080 [P] Add the `music` service and the `/subsonic` server URL to `README.md`, and an ADR `docs/adr/0004-music-library-read-model.md` recording R2, R3 (copied pipeline, extraction as follow-up) and R7
- [ ] T081 Run `gofmt -l` and `go build ./... && go test ./...` (with `-v` and the Rancher `DOCKER_HOST`, confirming the integration tests ran, not skipped) in `music/`, `subsonic/`, `api-gateway/` and `audio-metadata/`
- [ ] T082 Run quickstart.md §1–§6 end to end on `docker compose -f docker-compose.dev.yml up -d --build`

---

## Dependencies & Execution Order

### Phase Dependencies

- **Setup (Phase 1)**: none
- **Foundational (Phase 2)**: depends on Setup; blocks all stories
- **US1 (Phase 3)**: depends on Foundational
- **US3 (Phase 4)**: depends on US1 (the library it browses)
- **US4 (Phase 5)**: depends on US1; independent of US3 (its app screen links from the Music page if present)
- **US2 (Phase 6)**: depends on US1, and on US3 for the handlers it exposes to third parties
- **Polish (Phase 7)**: after the stories in scope

### Within Each Story

- Tests are written first and fail before implementation
- In `music/`: entities and migrations (Phase 2) → access/tags → ingest/backfill → handlers
- In the gateway: music handlers before gateway routes
- In the app: client and models before views; the app gates are the last task of each story

### Parallel Opportunities

- Setup: T003, T005, T006, T007
- Foundational: T008–T010 (the `subsonic/` module), T011–T013 (`audio-metadata`) and T014–T020 (`music/`) are three independent tracks; T021–T024 follow T008/T009 and T014
- US1: tests T025–T030 all [P]; then T031–T038 share `music/music/`, so run them in order; T039/T040 (gateway) in parallel with T033–T038
- US3: tests T041–T044 [P]; T050/T051 (app) in parallel with T045–T049 (backend)
- US4: T058/T059 [P]; T062 in parallel with T060/T061
- US2: tests T065–T068 [P]; T075/T076 (app) in parallel with T070–T074 (gateway/music)

---

## Parallel Example: User Story 1

```bash
# Tests first, all in different files:
Task: "Folder CRUD integration tests in music/music/folders_integration_test.go"
Task: "Ingest integration tests in music/music/ingest_integration_test.go"
Task: "Move-identity integration test in music/music/identity_integration_test.go"
Task: "Backfill and rescan integration tests in music/music/backfill_integration_test.go"
Task: "Access integration tests in music/music/access_integration_test.go"
Task: "Subsonic browse integration tests in music/music/browse_integration_test.go"

# Gateway folder routes alongside the music-side ingest work:
Task: "Add api-gateway/music/music.go"
Task: "Gateway integration test in api-gateway/music/music_integration_test.go"
```

## Parallel Example: User Story 3

```bash
# Backend and app in parallel once US1 is done:
Task: "Aggregations in music/music/library.go"            # backend track
Task: "Dart models in app/seraph_app/lib/src/music/music_models.dart"   # app track
Task: "Subsonic client in app/seraph_app/lib/src/music/subsonic_client.dart"
```

---

## Implementation Strategy

### MVP First (User Story 1)

1. Phase 1 Setup → Phase 2 Foundational
2. Phase 3 US1 → **validate**: quickstart §3 through the API
3. The library exists and follows changes; nothing user-facing yet beyond the API

### Milestone 1 (spec Assumptions)

1. MVP above
2. US3 → the app Music page (quickstart §5)
3. US4 → folder management and progress in the app
4. Polish T078–T082 for the milestone 1 scope

### Then

5. US2 → API keys, stream/download, bookmarks/play queue, conformance (quickstart §4)
6. Later milestone: third-party client testing (quickstart "Later milestone")

---

## Notes

- [P] = different files, no dependency on incomplete tasks
- Copied code (gallery pipeline, gonic structs) is copied deliberately per plan.md Complexity Tracking; don't
  abstract it in this feature
- Commit after each task or logical group; stop at any checkpoint to validate the story on its own
