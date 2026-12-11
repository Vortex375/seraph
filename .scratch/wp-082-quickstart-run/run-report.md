# WP-082 run report: quickstart.md §1–§6 end to end

Branch: `wp/wp-082-run-quickstart-md-1-6-end-to-end-on-dock`
Date: 2026-12-11/12. Environment: Rancher Desktop (Docker 27.3.1,
`DOCKER_HOST=unix:///home/vortex/.rd/docker.sock`), Go 1.27.5, Flutter 3.47.5.

Verdicts: ✅ pass · ❌ fail · 🔀 deviation (validated equivalently, justified) · ⛔ blocked.

## Method notes

- **Testcontainers ryuk disabled**: the reaper cannot connect to the Rancher
  socket on this host (uid-1000 mode-600 sock), which made every integration
  test skip. All Go runs use `TESTCONTAINERS_RYUK_DISABLED=true`; `-v` logs
  show mongo containers created/used/terminated per run — tests demonstrably
  RUN, not skip.
- **Stack bring-up reused the compose project `seraph`**: a previous dev
  stack (same volumes/ports, started before this WP) already held every host
  port. Rather than stop foreign containers or shift ports, the stack was
  rebuilt and brought up from THIS worktree under the same project name
  (`docker compose -p seraph -f docker-compose.dev.yml up -d --build`), which
  recreated all services from this branch's image (incl. the new `music`
  service) while keeping the named volumes. Container names/ports unchanged.
- Corpus: synthetic, generated with ffmpeg into the `dirtest` provider mount
  (`/home/vortex/loeschen/test/wp082-music`, host path outside the repo —
  nothing bulky committed; the unit fixture `audio-metadata/tagreader/
  testdata/corrupt.mp3` is a 79-byte stub): tagged MP3 + tagged FLAC, one
  compilation (Various Artists + TCMP), one untagged track, one corrupt file,
  cover.jpg beside an album without embedded art, two same-named albums
  ("Echoes") by different album artists (Alpha/Beta). All files were written
  through WebDAV (`/dav/p/dirtest/...`) so the real event pipeline ran.

## §1 Build gates

`go build ./... && go test -count=1 -v ./...` with the env above:

| Module | Result | Evidence |
|---|---|---|
| subsonic/ | ✅ | `/tmp/wp082r2-subsonic.log`: all packages ok, EXIT=0 |
| audio-metadata/ | ✅ | `/tmp/wp082r2-audio-metadata.log` + re-run after fix 3f613e3 (`go test ./...` ok) |
| music/ | ✅ | `/tmp/wp082r2-music.log` + `/tmp/wp082r2-music2.log`: all ok incl. integration (mongo testcontainer lifecycle in logs) |
| api-gateway/ | ✅ | `/tmp/wp082r2-gw2.log`: all packages ok after fixes 2b83620 + (rebased) 76e03f8; one pre-existing load-flake (`TestE2EGalleryPipelineLiveEvent` timed out once while builds ran in parallel, passes standalone in 0.55s — `/tmp/wp082r2-e2e-retry.log`) |

App (`app/seraph_app/`): `flutter analyze` zero issues
(`/tmp/wp082r2-analyze.log`), `flutter test` all passed (`/tmp/wp082r2-fluttertest.log`),
`flutter build web --release --base-href=/app/` ✓ (`/tmp/wp082r2-webbuild.log`).
`flutter build apk`: not required — nothing under `android/` changed.
gofmt: clean in all four modules.

## §2 Stack bring-up — ✅

`docker compose -p seraph -f docker-compose.dev.yml up -d --build` (see method
note) brings the whole stack up; `seraph-music-1` runs. The
`SERAPH_MUSIC_INGEST` consumer is confirmed: the music service's `music.ingest`
Queue Job reports "Up to date" through `GET /api/jobs` — that job polls the
durable consumer's `Info` every 10 s and can only report while the durable
exists and answers (a failed poll logs "failed to read consumer info" and
never reaches "Up to date"). The NATS monitoring port was unreachable through
the Rancher port-forward, so the job route is the direct evidence.

## §3 Library (US1) — live against the running stack

1. Add folder + backfill: `POST /api/music/folders
   {"spaceProviderId":"dirtest","path":"/wp082-music"}` → 201, listed with
   `scanState:"backfilling"`; job `music.backfill.6b1c2ced666089503bf84b15`
   reached `completed` ("7 files added" over the whole mount — backfill walks
   the Space's physical mount root by design, see backfill.go's doc comment;
   visibility is folder-path-scoped at query time). ✅
2. `GET /api/music/folders` trackCount: **6** = every readable audio file
   (2 tagged MP3/FLAC + compilation ×2 + same-name Beta MP3 + untagged);
   corrupt file missing (tagError, see defect 1); untagged counted. ✅
3. Ingest follow-through without manual rescan (SC-002):
   - new track: PUT → appears in `search3` seconds later ✅
   - retag: re-PUT with new metadata → `search3` shows "Closing (retagged)" ✅
   - delete: DELETE → track leaves every listing ✅ (observation: after a
     delete event the row can be re-touched by a late non-delete event into
     `tagError:"file not found"` with `deleted:false` — still invisible, and
     the documented upsert fallback in ingest.go; noted, not a quickstart
     violation)
   - move keeps id and star (R4): `star?id=…` then WebDAV `MOVE` into a
     sub-folder → same song id `6b1c2d58…ea57` at the new path AND the star
     annotation still resolves (`getStarred`/`getStarred2` return it with
     `starred` timestamp). ✅ (Note: `MOVE` into a not-yet-existing target
     directory fails 403/405 — create the directory first, as WebDAV clients
     do.)
4. Second-user isolation — 🔀 the dev stack runs `SERAPH_AUTH_ENABLED: false`
   (noAuth ⇒ every caller is `anonymous`), so a second identity is not
   expressible over live HTTP; verified instead by the passing module tests
   (`access_integration_test.go`: foreign user ids ⇒ error 70, revocation
   hides tracks — all green in the music suite).
5. Space-access revocation — live: removing `anonymous` from **every** space
   mapping `dirtest` (two existed) ⇒ `getArtists` empty index,
   `getMusicFolders` empty, `stream?id=…` ⇒ **error 70** (FR-003). ✅
6. Folder removal — `DELETE /api/music/folders/<id>` → 204, folder gone,
   `getArtists` empty (tracks invisible), and all 9 corpus files byte-identical
   before/after (`md5sum` diff empty) — FR-006/SC-008. ✅

## §4 Subsonic API (US2) — live

1. API key: `POST /api/subsonic/api-keys {"name":"test"}` → 201 with the key
   shown once (prefix `0PA8jx8D`), list endpoint never carries keys. ✅
2. `ping?…&apiKey=<key>` → `status:"ok"`, `openSubsonic:true` ✅ — this
   exposed **defect 2** (below), fixed and re-verified live.
3. Auth matrix: `apiKey+u=x` → **43**; `u=x&p=y` → **42**; wrong key → **44**. ✅
4. `stream` with `Range: bytes=1000-1999` → **HTTP 206**, exactly **1000
   bytes**, `Content-Range: bytes 1000-1999/60971`. ✅ (FR-012)
5. `getPodcasts` → error **0** "getPodcasts is not supported by Seraph". ✅
6. Conformance suite: `go test ./subsonic/` green (XSD 1.16.1 + OpenSubsonic
   tolerance, field parity, unsupported ⇒ error 0). ✅
7. Revoke: `DELETE /api/subsonic/api-keys/<id>` → 204; ping with the old key
   → **44**; list empty. ✅ (SC-009)

Defects found and fixed during the run (gates re-run green):

1. `3f613e3` **fix(audio-metadata)**: corrupt files wearing an audio
   extension (junk named `.mp3`) were indexed as empty tracks — TagLib trusts
   the extension, returns a non-null FileRef with zeroed properties and no
   tags. The reader now classifies "no usable audio properties AND no tags"
   as Unsupported, so ingest sets `tagError` and the file leaves every
   listing (quickstart §3.2 "the corrupt file is missing"). Test-first:
   `TestTagsCorruptWearingAudioExtension`. Live-verified: re-PUT of the
   corrupt files ⇒ `tagError:"not a supported audio file"`, trackCount back
   to the readable set.
2. `2b83620` **fix(api-gateway)**: forwarded success responses lost the
   envelope identity — `copyPayload` only shielded status/version/xmlns, so
   the zero-value fields of the decoded music payload clobbered
   `type:"seraph"`, `serverVersion`, `openSubsonic:true` (every forwarded
   success went out with `openSubsonic:false`, violating the envelope
   contract and quickstart §4.2). The conformance suite missed it because its
   only unskipped forwarded case is the gateway-local
   `getOpenSubsonicExtensions`. Test-first: `TestPingSucceedsWithAuth` now
   asserts the full envelope in XML and JSON; live ping shows
   `openSubsonic:true` after redeploy.

## §5 App (US3/US4) — widget tests + live HTTP equivalents (🔀 device steps)

The factory cannot drive a device; each GUI step maps to a passing widget
test (all green in `flutter test`) plus the live-HTTP equivalent where one
exists:

| Quickstart step | Widget test evidence (passing) | Live equivalent |
|---|---|---|
| §5.1 tabs list library; search-as-you-type | `music_view_test.dart` "render the tab lists…", "typing shows debounced search3 results while typing" | `search3` live (§3/§4) ✅ |
| §5.2 album playback queue/cover/history | `music_view_test.dart` album play; `music_detail_views_test.dart` play-all/cover; `music_playback_test.dart` queue cases | cover.jpg fixture indexed as CoverImage; `getAlbum`/`getSong` live |
| §5.3 fresh-user empty-library prompt | `music_view_test.dart` "prompts to add a Music Folder when there are none" | after folder removal, `getMusicFolders` empty ✅ |
| §5.4 find album ≤3 steps | `music_route_test.dart` + search case | `getArtists`→`getAlbum`→`stream` all live ✅ |

## §6 Scalability — ✅ executed, criteria recorded, R5 escalated

`music/music/scaling_integration_test.go` (WP-078, opt-in `scaling` tag):
`go test -tags scaling -count=1 -v ./music/ -run TestScaling` → **PASS**
(full log copied to `.scratch/wp-082-quickstart-run/scaling-run.log`).

Measured (dev hardware; embedded NATS + mongo:8 testcontainer):

- Indexing: batch1 1k → 571 tracks/s; marginal batch2 (9k) → 296 tracks/s;
  marginal-throughput ratio 0.52 (the test's linearity criterion, passed);
  projected 100k ingest ≈ 337 s at the batch-2 rate.
- Query plans at every size: `getMusicDirectory` IXSCAN×2
  (`tracks_providerId_dir_idx`), `search3` songs IXSCAN (`_id_`),
  album/artist `$match` IXSCAN — **no COLLSCAN anywhere**. ✅
- Page latency (median, 5 iters): getAlbumList2 5.9→32.5→346.0 ms;
  getArtists 3.5→17.5→140.0 ms; getMusicDirectory 0.90→1.13→1.00 ms;
  search3 8.2→119.2→723.7 ms; getSong 0.85→1.13→1.22 ms; resolve(audio)
  0.98→0.88→0.77 ms.
- Single-file change / stream-start proxies: getSong and resolve stay flat
  at 100k (≈1 ms). ✅

**R5 verdict logged by the benchmark itself**: page-cost growth 1k→100k is
getAlbumList2 **59×**, getArtists **40×**, search3 **88×**, getMusicDirectory
flat (1.1×) — the quickstart §6.3 condition ("page cost grows ⇒ apply R5")
is met for three of four endpoints. R5 (per-user materialized projection) is
a read-model redesign across ingest/folders/spaceschanged in music/; the WP
constraints escalate cross-module redesign instead of improvising it, and the
merged WP-078 benchmark deliberately treats the R5 verdict as advisory.
**Escalated for supervisor decision** rather than applied unilaterally (this
matches the earlier E4 ruling request).

## Escalations / findings for follow-up

- **R5 decision** (above): apply the materialized projection now or schedule
  a dedicated WP; measurements attached.
- Second-user isolation needs an auth-enabled dev profile to be testable live
  (noAuth stack ⇒ anonymous only).
- Observations (no action taken): delete-then-late-event leaves
  `tagError:"file not found"` rows instead of tombstones (invisible either
  way); `TestE2EGalleryPipelineLiveEvent` flakes under heavy parallel load.