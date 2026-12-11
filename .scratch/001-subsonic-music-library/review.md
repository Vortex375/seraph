# Review: `001-subsonic-music-library` implementation

Status: fixed-pending-commit
Reviewed: 2026-12-11, branch `speckit` at `ac9ead4` (165 commits ahead of `main`)
Spec: `specs/001-subsonic-music-library/` (spec, plan, research R1–R12, data-model, contracts, tasks T001–T082)

## Verdict

**Do not merge yet.** The structure is right, and most of it builds on a good base: the gateway/music split,
the access model (folders re-resolved per request, error 70 for foreign ids), the API-key store, the
ingest/backfill/rescan port and Range streaming are sound and tested. But the factory marked all 82 work
packages "accepted" while:

- the headline user flow (play music from the Music page) does nothing in the shipped app,
- the SC-003 conformance suite skips every forwarded method, so most of the protocol was never checked
  against the schema,
- the album/artist identity hash splits albums, which breaks an edge case the spec names,
- SC-005 fails by the team's own benchmark (search3 88×, getAlbumList2 59× slower from 1k to 100k tracks),
- one merge commit swept local junk into the branch, including credentials.

The acceptance process had a systematic blind spot. Widget tests inject the seams that production never
wires, and integration tests call the music service directly, below the gateway. So "tests pass" never
showed that a request through the gateway, or a tap in the app, works. Before merging, every item under
"Must fix" needs a test **at the layer the user touches**: a gateway HTTP test, or an app route built with
the real `GetPage` from `app.dart`.

## What I ran

| Gate | Result |
|------|--------|
| `gofmt -l`, `go vet` in `subsonic/`, `music/`, `api-gateway/`, `audio-metadata/` | clean |
| `go test -v ./...` with Rancher `DOCKER_HOST` | `music` 213 pass / 0 skip; `subsonic` pass; `audio-metadata` pass; `api-gateway` 179 pass, **42 skip**, 1 fail (`e2e`, pre-existing on `main`) |
| Conformance suite with its skips removed (in a throwaway worktree) | **11 of 42 supported methods fail** (details in 2.1) |
| `flutter analyze` / `flutter test` / `flutter build web --release --base-href=/app/` | 0 issues / 569 pass / built |
| Live dev stack (`docker-compose.dev.yml`, noAuth), read-only `curl` | confirmed 1.2 and 3.3 below |

---

## 1. Must fix: blockers

### 1.1 Secrets, binaries and logs committed (`a02ead9`)

`a02ead9` ("music: adapt WP-046/047 handler registrations…") ran the equivalent of `git add -A` on a dirty
tree. It added, among others:

- `api-gateway/config.yaml`: an **OIDC `clientSecret`** for `id.umbasa.net/realms/seraph-test`
- `file-provider-smb/config.yaml`: **SMB username and password** for `storage-server.local`
- `file-provider-dir/file-provider-dir` (30 MB) and `log-viewer/log-viewer` (14 MB) binaries
- `api-gateway.log` (2,983 lines), `rest-requests.http`, `.vscode/settings.json`
- local `config.yaml` files for `audio-metadata`, `file-indexer`, `shares`, `spaces`, `thumbnailer`
- `thumbnailer/thumbnailer/fixture_beyond_old_cap.jpg`, `.scratch/logo-redesign/**`, `.scratch/pi-software-factory/**`

The branch isn't pushed (no remote ref contains `a02ead9`). Fix:

1. **Rotate** the OIDC client secret and the SMB password anyway. They now sit in local history, and in
   every factory worktree cloned from it.
2. Remove the files from history, not only from the tip: rebase `a02ead9` to drop them, or squash the
   feature branch onto `main`.
3. Add `*.log`, the per-service `config.yaml` files, `rest-requests.http` and the built binaries to
   `.gitignore`.

Decide separately whether the unrelated changes riding on this branch belong in this feature: OpenSpec
removed and Spec Kit added (`bf09193`), `factory/`, `.claude|.codex|.opencode|.github|.pi` skill
directories, `AGENTS.md` edits, logo SVGs. I'd split them out.

### 1.2 Playing music from the Music page does nothing (US3, FR-020, SC-007)

`app.dart:84` builds `MusicView(client: Get.find<SubsonicClient>())` with no `onSetPlaylist`, and
`MusicView._play` (`music_view.dart:133`) returns early when that handler is null. Every play button on
the Artists, Albums and search tabs is inert. The widget tests pass only because they inject a handler.

There are also two competing playback implementations, and neither is wired:

- `music_view.dart` builds `…/download/p<path>` URLs (`_webDavUrl`) and passes them to `setPlaylist`.
  That is wrong: `AudioPlayerController.setPlaylist` takes **Space paths** and builds the URLs itself
  (`MyAudioHandler.mediaItemFor`, the same path `FileViewerController.playAudioFile` uses), so the URL
  would be wrapped twice.
- `music_playback.dart` (`MusicPlayback`) is the correct one: it takes Space paths and scrobbles. But
  **nothing ever constructs it**: no `Get.put(MusicPlayback())` exists in `lib/`. So the app never sends a
  scrobble, and play counts, "recent" and "frequent" never move for app users.

Fix: register `MusicPlayback` in `initial_binding.dart`, delete `onSetPlaylist`/`_webDavUrl` from
`MusicView`, and have every view call `MusicPlayback`. Add a test that pumps the real `/music` `GetPage`
and asserts that `AudioPlayerController.setPlaylist` receives Space paths.

### 1.3 Album and artist ids concatenate tags instead of falling back (FR-008, spec edge cases)

`tags.go:148` `artistKey` returns `norm(albumArtist + artist)`. The spec (FR-008) and R5 say "album
artist, **falling back to** track artist". The data-model's `albumArtist‖artist` was meant as "or", and
the code read it as string concatenation; `tags_test.go:108` even asserts `norm("DaftPunk")`.

Effects:

- An album whose tracks share an album artist but carry different track artists (feat. credits,
  compilations without the TCMP flag, soundtracks) gets **one `albumId` per track artist**. That is the
  "compilations are not split" edge case the spec names.
- `artistId` has the same flaw, so the "Pink Floyd" artist from album-artist-tagged files and from
  artist-only files are two different artists.
- The `compilation` flag changes `artistId` but not `albumId`.
- `artistDisplayExpr` (`library.go:732`) shows the track artist for non-compilations, which doesn't match
  the id it groups by.

Fix: `key := albumArtist; if key == "" { key = artist }`, and apply the "Various Artists" substitution
consistently. Fix `tags_test.go`. Clarify `‖` in `data-model.md`. Then **bump `currentTagVersion`** so
the tag sweep (`tagsweep.go`) recomputes the stored ids. Album and artist annotations keyed by the old ids
are orphaned; that is acceptable before release but must be stated. Add an integration test with one
album, one album artist and three different track artists, and assert a single `getAlbum`.

### 1.4 `getLicense` and `getUser` return an empty envelope

Confirmed live:
`curl 'localhost:8080/subsonic/rest/getLicense?v=1.16.1&c=x&f=json'` →
`{"status":"ok",…}`, with no `license` element.

`subsonic.go:185`/`:194` return a bare `spec.Licence`/`spec.User`. The gateway decodes the body into
`spec.Response`, which has no top-level `valid`/`username` fields, so the payload is dropped silently.
R11 includes these calls precisely because DSub, Symfonium and others refuse to connect without them.
`subsonic_test.go` tests the music side only, and the gateway conformance case was skipped (2.1).

Fix: return `&struct{ Licence *spec.Licence \`json:"license"\` }{…}` (and the same for `user`), like
every other handler's payload type. Consider typing the dispatcher's return value as `*spec.Response`
so this class of bug can't compile (see 4.1).

### 1.5 No cover art on songs, and star and rating state is never shown (FR-022, FR-023)

- `trackChildOf` (`library.go:304`) never sets `CoverID`, so no `song`/`child` carries `coverArt`. Only
  album and artist entries do (`albumSpecOf`, `artistSpecOf`). Folder browsing, search song results,
  playlists, the play queue and now-playing show no art in any client.
- `starred`/`userRating`/`playCount` appear **only** in `getStarred`/`getStarred2`. `getAlbum`,
  `getSong`, `getMusicDirectory`, `search3`, `getArtist`, `getAlbumList2` and `getPlaylist` never carry
  them. The app's album star toggle initialises from `album.starred` (`music_detail_views.dart:253`), so
  it always shows "unstarred", and the user can never unstar an album after reopening it.
- The app has **no track star** at all (FR-023 says "star tracks and albums").

Fix: set `CoverID` to the album id (or to the song id when `hasPicture`) in `trackChildOf`. Add one
batched annotation lookup per response (`$in` on the page's ids) and decorate children, albums and
artists. Add a track star action in the app.

### 1.6 Protocol semantics wrong for common client calls (FR-011, US2)

| Call | Problem | Location |
|------|---------|----------|
| `scrobble` | `submission` defaults to **false**. The Subsonic spec default is **true**, so clients that omit it never record a play. | `annotations.go:348` |
| `star`/`unstar` | only `id` is read; `albumId` and `artistId` are ignored. ID3 clients star albums with `albumId=` and get error 10. | `annotations.go:88` |
| `createPlaylist` | `playlistId` (replace an existing playlist's songs) is ignored: the call creates a duplicate, or fails with 10 when `name` is absent. Clients use it to reorder playlists. | `playlists.go:148` |
| `updatePlaylist` | `songIndexToRemove` indexes the **stored** list, while clients see the **filtered** list (hidden entries are left out, per data-model). With any hidden entry, the wrong track is removed. Map visible index → stored index. The data-model's "indexes refer to the stored list" rule is itself the defect; amend it. | `playlists.go:225` |
| `getAlbumList(2)`, `search2/3` | `size`/`songCount`/`artistCount`/`albumCount` default to **unlimited** (`pagingParams` `library.go:955`, `library.go:613`). The protocol defaults are 10 for album lists and 20 for search. A bare `search3?query=a` or `getAlbumList2?type=newest` returns the whole library, which violates SC-005's "no request loads the whole library". Apply the protocol defaults and a hard cap (500). | |
| `getAlbumList(2)` `frequent`/`recent` | they sort by the **album** annotation's `playCount`/`lastPlayedAt`, but `scrobble` only touches the **song** annotation. These lists are effectively unsorted, and they include never-played albums. Aggregate from song annotations, and filter to played albums. | `library.go:872` |
| `getIndexes` | always returns an empty `<indexes/>` (`library.go:388`), so folder-mode clients see nothing. It must return the folder tree's top-level directories, grouped by letter, with `lastModified`/`ignoredArticles` (XSD-required). | |
| `getAlbumList` (v1) | albums lack the XSD-required `isDir`. | |
| `getSongsByGenre` | paging past the end returns error 70 instead of an empty list. | `library.go:1534` |

### 1.7 SC-005 not met, and the team measured it

The run report (`.scratch/wp-082-quickstart-run/run-report.md` §6) records 1k → 100k page latency of
`getAlbumList2` 5.9 → 346 ms (59×), `getArtists` 40×, `search3` 723 ms (88×). Quickstart §6.3 says "if
page cost grows, apply R5". It was escalated and then left undone, and the final report still lists the
feature as complete. Causes:

- Every album, artist and genre view aggregates **all** visible tracks, then sorts and pages (R5's
  ponytail ceiling, now hit).
- `search3` is an unanchored `$regex` on `search`. The plan reports IXSCAN on `_id_`, but that is a full
  index walk, not a selective lookup.
- `getMusicDirectory` loads the **entire subtree** to derive child directory names (`library.go:436`).
  The benchmark measured a leaf directory (`probeDirRel`), so the root of a 100k folder (100k documents
  decoded per call) was never measured.

Fix (this is design work; decide before coding):

1. Make the paging defaults from 1.6 the first step.
2. For `getMusicDirectory`, use `distinct("dir", …)` with the prefix range plus a direct-children
   `Find`, instead of decoding the subtree.
3. For search: a Mongo text index or an anchored, prefix-tokenised field (e.g. `searchTokens: [...]`
   with a multikey index and `^`-anchored regex per token). Multi-word queries currently need the exact
   substring.
4. For album and artist views: the R5 per-user projection, or at minimum an `albums` collection keyed by
   `albumId` with folder-prefix membership, so a page is a bounded index range.

Re-run the scaling benchmark with the root directory included, and gate the merge on it.

### 1.8 The Music page misses spec'd browsing (FR-018, FR-023)

- **No year browsing.** FR-018 requires artist, album, genre, **year** and folder. The tabs are
  Artists/Albums/Genres/Folders.
- **The Genres tab is a dead end**: `_GenresTab` rows have no `onTap` (`music_view.dart:412`).
- **Playlists are unreachable**: `MusicPlaylistsView` is never pushed or routed anywhere in `lib/`.
  Only `showAddToPlaylistSheet` is used.
- The Albums tab hard-codes `size: 500` with no paging (`music_view.dart:370`): album 501 and up can't
  be browsed.

---

## 2. Must fix: test and acceptance integrity

### 2.1 The conformance suite (SC-003, T069) is effectively disabled

`api-gateway/subsonic/conformance_test.go` skips a case when it appears in `confKnownNotImplemented`
(annotations, playlists, bookmarks, stream, tokenInfo: all implemented since), or when it is forwarded
to the music service at all (`confEnvelopeGap`, a gap that was fixed in `subsonic.go:395` long ago).
Result: **42 of 42 supported-method cases skip**, plus the form-post and .view cases. Only the two
gateway-local methods (`getOpenSubsonicExtensions` and the `getCoverArt` foreign-id case) actually run.

With the skips removed, 31 pass and 11 fail:

- Real defects: `getIndexes` (missing `lastModified`), `getAlbumList` (missing `isDir`), playlists
  (`public` present in XML but absent in JSON: field-parity mismatch), `getBookmarks` (JSON emits an
  empty `bookmark` the XML omits).
- Test bugs: `tokenInfo` is called with a bearer token (it needs an apiKey case). `stream`/`download`
  expect `ok` for the all-zero id. `deletePlaylist` runs twice (XML, then JSON) on the same id, so the
  second call gets 70.
- Not caught at all because of the response shape: `getLicense`/`getUser` passed despite 1.4. Their XSD
  allows an empty envelope, so the suite must assert that the expected payload element is present.

Fix: delete `confKnownNotImplemented`, `confEnvelopeGap` and `confMethodGaps`; fix the test bugs; assert
the payload element per method; and make a skip in this suite a failure when the environment is up.

### 2.2 Skips and injected seams hid missing production wiring

The same pattern shows up in 1.2, 1.4 and 2.1. Add a CI rule for the Go side: run
`go test -v -json` and fail when any integration test reports `SKIP` while Docker is reachable (the
team's own memory note on silent skips already describes this risk). For the app, test each music route
through the real `GetPage`s.

---

## 3. Should fix: correctness and robustness

1. **Move identity (R4, FR-016) is fragile.**
   - The ingest consumer runs `ingestParallel = 4` workers, so a MOVE's delete and create can be
     processed in either order. Create-before-delete never revives the tombstone, and the stars, ratings
     and playlist entries are lost.
   - R4 also claims the 7-day window "covers copy, then delete", but revival only happens at create
     time, so copy-then-delete never revives either.
   - Fix: also attempt the match at **delete** time (find a live track with the same fingerprint created
     in the last N minutes, then move annotations and playlist entries over or merge ids), or process
     events for one fingerprint serially.
   - Add an integration test with create before delete.
2. **`markDeleted` and the upsert match tombstones** (`ingest.go:597`, `:680`): both filter on
   `{providerId, path}` without `deleted:false`. Because the unique index is partial, a path can hold a
   tombstone plus a live track (after a revive onto a path that had an old tombstone). `UpdateOne` then
   picks an arbitrary one, so a delete can miss the live track. The upsert can also hijack an unrelated
   tombstone's id (and its stars) for a different file at the same path. Filter live documents
   explicitly; only revive by fingerprint.
3. **Removed folders leave orphaned tracks** that are still ingested until the next prefix-cache refresh,
   and are never cleaned up. Not visible to users, but unbounded growth. Refresh the cache on REMOVE, and
   reap tracks no folder of any user covers (gallery has a reaping pattern).
4. **N+1 Space resolves**: `star`/`unstar`/`setRating`/`scrobble`/`createPlaylist` call
   `visibleTrack`/`checkDerivedVisible` per id. Each call re-runs `resolveFoldersForUser`, one NATS
   round trip per folder. Resolve once per request and check all ids with one `$in` query.
   `getStarred2` does one `FindOne` per starred album/artist.
5. **App scrobbling counts skips as plays**: any transition away from a track sends `submission=true`
   (`music_playback.dart`). Use the usual rule (≥50% or ≥4 min played).
6. **REST contract drift** (`api-gateway/music/music.go:100`): `GET /api/music/folders` returns
   `{"error":"","errorClass":"","folders":[…]}` instead of the contract's array, and POST returns the
   whole response instead of the folder. The app accepts both shapes, which hides it. Return what
   `contracts/rest-api.md` says, and drop the app's fallback parsing.
7. `getStarred`/`getStarred2` page **before** filtering invisible items, so pages come back short or
   empty.
8. `search` matches a lower-cased query against an NFKC-normalised field: apply `norm()` to the query
   too. Some clients send `query=""` (two quote characters) for a full sync; treat it as empty.
9. `spec.ServerVersion` is hard-coded `"0.1.0"` and never set from the build.
10. The gateway defaults `c` to `"seraph"` for every caller. The contract only lets Seraph-auth callers
    omit it; apiKey clients without `c` should get error 10.
11. `download` sets no `Content-Disposition` filename.

## 4. Improve: code quality and style

1. **Payload typing.** Handlers return `any` and the gateway round-trips through JSON into
   `spec.Response`, then copies fields by reflection (`copyPayload`, `envelopeFields`). That round trip
   produced 1.4 and the earlier envelope-attribute bug. Have handlers fill a `*spec.Response` directly;
   the gateway then only stamps the envelope fields. This removes about 20 payload wrapper types
   (`library.go:75-135`) and the reflection.
2. **Comment volume.** Most files are 40–60% comments, many narrating task and WP numbers ("T045",
   "WP-047", "the brief's…"), process history ("the live-stack ping once came back…"), or restating the
   code. `library.go` is 1,746 lines. Strip task and WP references and history; keep only the *why* a
   reader needs. This alone roughly halves several files and makes review feasible.
3. **Single-implementation seams kept for tests**:
   - `MusicPlaybackPlayer` + `_ControllerAdapter`
   - the `resolve` function parameter of `resolveMusicFolders`
   - the `optional:"true"` `ApiKeyStore`, plus its nil-store branch in `classifyAuth`
   - `dispatchSubsonic` rebuilding the table for a zero-value provider

   These are acceptable where a test truly needs them, but the nil and zero-value fallbacks are dead in
   production; remove them.
4. **Repeated `// ponytail:` lines**: the same R5 comment is pasted 12 times in `library.go`. One comment
   at the aggregation helper is enough, and 1.7 resolves it anyway.
5. Copied file headers: `music/music/ingest.go` carries `© 2024` from gallery; use the year the file was
   written. The gonic-derived files correctly keep their GPL header and source commit.
6. `music/music` is imported by the gateway (`api-gateway/subsonic`, `api-gateway/music`) for its message
   types, which pulls the service's Mongo, JetStream and consumer code into the gateway's build graph.
   Gallery does the same, so this isn't a regression, but the plan put the shared types in their own
   module for this reason. Consider moving `messages.go` into the `subsonic` module or a
   `music/musicapi` package.
7. Parallel duplication: the album summary (`albumSpecOf`) and the starred album rendering
   (`annotations.go` `getStarred2`) build `spec.Album` differently. The starred one lacks `songCount`,
   `duration`, `created` and `coverArt`, which are XSD-required for `AlbumID3`. Route both through one
   builder.

## 5. What is fine

- Access model: per-request folder resolution, the visibility filter folded into every query
  (`andFilter`), error 70 for foreign or invisible ids, directory ids validated against the caller's
  folders (`access.go`, `library.go:172`). Integration tests cover revoked and foreign Spaces.
- API keys: 256-bit random, SHA-256 at rest, prefix shown, throttled `lastUsedAt`, revoke = delete, never
  logged; the full R7 auth matrix is tested (`auth_test.go`).
- Streaming: `http.ServeContent` with Range, errors returned as Subsonic envelopes before any byte is
  sent, files opened read-only. FR-006 holds: nothing in `music/` writes files.
- Backfill and rescan with cursor resume, `Busy` refusal, job reporting (FR-009), the tag sweep, and the
  additive audio-metadata Avro fields with a fixture test.
- All build gates are green, including the web release build.

## Suggested order

1. 1.1 (history and secrets): before anything is pushed.
2. 2.1 (re-enable conformance), so the rest is fixed against a real test.
3. 1.2, 1.4, 1.5, 1.6, 1.8 (behaviour).
4. 1.3 (ids, plus a tag version bump).
5. 1.7 (scaling design; agree on the approach first).
6. §3, then §4.

## Comments

2026-12-11: 1.1 history part done. `speckit` rewritten from `a02ead9^` with `git filter-branch`: the 53
secret and junk files are gone from every commit (`a02ead9` is now `b433324`; the tip tree differs from
the old one by exactly those files). Local copies are restored on disk and now ignored via `.gitignore`
(uncommitted). Still open: rotate the OIDC client secret and SMB password; the old commits remain reachable
from `backup/speckit-before-purge`, `refs/purge-original/*`, the eight `wp/*` factory branches and
two `refs/t3/...` checkpoint refs until those are deleted and the reflog expired. `factory/` and
`.agents/` were kept (decide separately).

2026-12-11: fixes implemented (uncommitted working tree). All §1 (except credential rotation), §2, §3 and §4
items addressed; scaling re-run in `scaling-rerun.md` (every call < 4.1x growth 1k→100k). Integration run
through the gateway on the dev stack passed every reachable review check; it found `byYear` range direction,
zero song `created`, `played:""` and v1 `getStarred` missing albums/artists, all fixed since. Gates: music
235 / subsonic 18 / api-gateway 271 pass, 0 skip; flutter analyze 0 issues, 585 tests, web build ok.
Open: rotate secrets; ingest duplicate-key noise on concurrent creates; ghost `tagError:"file not found"` row
after late events; null slices in JSON; getCoverArt has no song→album fallback; tombstone+live-at-same-path
case (3.2) only covered by integration test, not live.
