# Quickstart: validating the Subsonic music library

A run guide that proves the feature end to end. Contracts: [subsonic-api](contracts/subsonic-api.md),
[music-nats](contracts/music-nats.md), [rest-api](contracts/rest-api.md); entities:
[data-model](data-model.md).

## Prerequisites

- Docker (Rancher socket: export `DOCKER_HOST` for Testcontainers, or the integration tests skip
  silently. An `ok` from `go test` is not proof that they ran; check with `-v`).
- A test music folder with tagged files covering: MP3 and FLAC, one compilation, one track without tags,
  one corrupt file, a `cover.jpg` next to an album without embedded art, two albums with the same name by
  different album artists.
- Flutter at `/home/vortex/Development/flutter/flutter/bin/flutter`.

## 1. Build gates (constitution Principle III)

Run in each touched module: `music/`, `subsonic/`, `api-gateway/`, `audio-metadata/`:

```bash
go build ./... && go test ./...
```

App (`app/seraph_app/`):

```bash
flutter analyze && flutter test && flutter build web --release --base-href=/app/
```

Expected: zero analyze issues and every build succeeds. If anything under `android/` changed, also run
`flutter build apk`.

## 2. Bring up the stack

```bash
docker compose -f docker-compose.dev.yml up -d --build
```

Expected: a `music` container is running, and its log shows the ingest consumer `SERAPH_MUSIC_INGEST`
started.

## 3. Library (User Story 1)

1. Sign in to the app, open **Music → Folders**, and add the test folder. Expected: it is listed with
   scan state `backfilling`, and the jobs view shows `music.backfill.<id>` progress up to completion
   (FR-009).
2. `GET /api/music/folders`: `trackCount` equals the number of readable audio files. The corrupt file is
   missing, and the untagged one counts.
3. Through WebDAV, copy in a new track, retag one, delete one, and move one into a sub-folder. Within
   a short time, without a manual rescan (SC-002), `search3` and `getMusicDirectory` reflect all four. The moved track keeps its id
   and its star (R4).
4. Sign in as a second user who has no Music Folders. `getArtists` is empty, and `getSong` with the first
   user's song id returns error 70 (FR-002, SC-006).
5. As admin, revoke the first user's access to the Space. That user's `getArtists` is empty, and `stream`
   for a known id returns error 70 (FR-003).
6. Remove the folder. Its tracks disappear, and the files are unchanged on disk (FR-006, SC-008).

## 4. Subsonic API (User Story 2)

1. In the app, open **Music → API keys** and create a key named "test". It is shown once.
2. `curl "http://localhost:8080/subsonic/rest/ping?v=1.16.1&c=curl&f=json&apiKey=<key>"` returns `status: ok` and
   `openSubsonic: true`.
3. Sending the same request with `&u=x` returns error 43. `?u=x&p=y` returns error 42. A wrong key returns
   error 44.
4. `curl -r 1000-1999 "…/subsonic/rest/stream?id=<song>&…"` returns HTTP 206 with 1000 bytes (FR-012).
5. Call `getPodcasts` and expect error 0 "not supported by Seraph" (FR-014).
6. Run the gateway's Subsonic conformance tests. For every supported method they check the XML and JSON
   responses against the Subsonic 1.16.1 schema (`subsonic-rest-api-1.16.1.xsd`, allowing the OpenSubsonic
   additions) and the OpenSubsonic response definitions, and they check that unsupported methods return
   error 0 (SC-003).
7. Revoke the key in the app. Repeating step 2 now returns error 44 (SC-009).

## 5. Seraph app (User Story 3 and 4)

1. Open **Music**. The Artists, Albums, Genres and Folders tabs list the library. Typing in search shows
   matches as you type (FR-018, FR-019).
2. Play an album. It is queued in track order in the existing player, cover art shows, the history gets
   entries, and playback continues with the screen locked (FR-020, FR-022).
3. A fresh user who opens Music is prompted to add a Music Folder (acceptance scenario US3-5).
4. Find and play a named album by browsing and again by search. Each takes three steps or fewer (SC-007).

## 6. Scalability (SC-001, SC-002, SC-004, SC-005)

These checks compare a run against itself at different sizes, so they hold on any hardware.

1. Run the `music` scaling benchmark (an integration test) with synthetic libraries of 1k, 10k and 100k
   tracks. Expected:
   - Indexing time grows roughly linearly: 10k takes about ten times as long as 1k, and 100k about ten
     times as long as 10k.
   - The cost of one page of `getAlbumList2`, `getArtists`, `getMusicDirectory` and `search3` stays
     roughly flat across the three sizes.
   - The query plans use indexes, with no full collection scan.
2. In the 100k library, a single file change is reflected about as fast as in the 1k library, and `stream`
   starts as fast.
3. If page cost grows with library size, apply the materialization upgrade recorded in
   [research.md](research.md) R5.

## Later milestone: third-party clients

Not part of milestone 1 (see the spec's Assumptions). Connect clients covering Android, iOS and
desktop/web (e.g. Symfonium, play:Sub, Feishin) with an API key and the server URL
`http://<host>/subsonic`. In each, browse by artist, album and folder; search; play and seek; star; rate;
create a playlist; play to the end (scrobble). Check that changes made in one client show in the others.
