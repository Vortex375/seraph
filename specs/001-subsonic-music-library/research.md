# Research: Subsonic Music Library

Phase 0 output for [plan.md](plan.md). Every decision below resolves an unknown from the Technical Context.

## R1. gonic: import as a module, or use as a reference?

**Decision**: Use gonic as a reference only. Copy its plain response structs (`server/ctrlsubsonic/spec/spec.go`)
and request-parameter helpers (`params/params.go`, plus the small `specid` type it needs) into a new
`subsonic/` package in Seraph, keeping gonic's GPL-3.0 notice on the copied files. Write every handler
against Seraph's own store.

**Rationale**:
- gonic's controller (`server/ctrlsubsonic/ctrl.go`) holds concrete `*db.DB` (GORM + SQLite),
  `*scanner.Scanner` (local filesystem, fsnotify) and a dozen other concrete types. There is no store
  interface to back with MongoDB and remote File Providers. Using it would mean a fork.
- Importing even `spec` alone compiles `construct_by_tags.go`/`construct_by_folder.go`, which pull in
  `jinzhu/gorm`, `go-sqlite3` and `gonic/db`. That puts cgo SQLite into the gateway image for nothing.
- `spec.go` itself is dependency-free apart from `bluemonday` and gonic's name/version. Its `Response`
  envelope already carries the OpenSubsonic fields (`type`, `serverVersion`, `openSubsonic`). It is the
  part worth having, and copying ~1,000 lines beats a dependency on a server that isn't meant as a library.
- License: gonic is GPL-3.0. Seraph is AGPL-3.0, and AGPL-3.0 §13 explicitly allows combining with
  GPL-3.0 code. Copied files keep their GPL-3.0 header and a note naming the gonic commit they came from.

**Alternatives considered**:
- *Import `go.senan.xyz/gonic` and run its controller.* Rejected: it needs gonic's SQLite schema and
  local scanner. Keeping a second database in sync with Seraph's library is the work we'd be avoiding.
- *Write the response types from the spec by hand.* Rejected: there are 60+ structs with XML/JSON tag quirks
  that gonic has already shaken out against real clients.

## R2. Which service owns what

**Decision**: A new Go module `music/` (service name `music`, MongoDB database `seraph-music`) owns the
library, Music Folders and per-user listening data, mirroring `gallery/`. The Subsonic HTTP surface
lives in `api-gateway/subsonic/`, a `GatewayHandler` like `api-gateway/gallery/`. It authenticates,
parses parameters, forwards one NATS request per call to `music`, and encodes the reply as XML or JSON.
Byte-serving endpoints (`stream`, `download`, `getCoverArt`) ask `music` to resolve an id to a physical
`(providerId, path)` for that user, then serve the bytes from the gateway.

**Rationale**: The gateway is the only HTTP ingress, and services talk over NATS (Principle II). Sending
audio bytes over a NATS request/reply would chunk megabytes for no gain, while the gateway already reads
files through the File Provider client with seekable readers (`http.ServeContent` gives Range support).
The constitution says shared code must not be copied, and `music` must not duplicate the gateway's
auth, so auth stays in the gateway.

**Alternatives considered**: *`music` serves HTTP itself.* Rejected: it would need its own copy of OIDC
auth and a second public port. *Extend `gallery`.* Rejected: different read model, different
lifecycle. The spec and CONTEXT.md treat them as parallel features, not one.

## R3. Indexing: where the library comes from

**Decision**: Copy the gallery's pipeline exactly. The `music` service:
- adds a durable JetStream consumer `SERAPH_MUSIC_INGEST` on `SERAPH_FILE_CHANGED`
- filters events through an in-memory prefix cache of every user's resolved Music Folders
- backfills a newly added folder through the paged `seraph.fileindex.list` request, resuming from a
  cursor
- follows `spaces.changed` to re-resolve prefixes
- rescans through the File Provider walk, like `gallery/gallery/rescan.go`

Tags come from `seraph.audio.tags` (audio-metadata) per file. Only files whose MIME type is `audio/*`
(or whose extension is a known audio type) are sent for tags. Folder images (`cover.*`, `folder.*`,
`front.*`) are recorded as cover candidates and never tagged.

**Rationale**: The gallery pipeline already handles every tricky case the spec lists: revoked access,
re-pointed Spaces, restarts mid-backfill, one corrupt file not stalling the rest, and dotfiles. It has
integration tests for each. The cheapest correct way is the same shape, not a new design.

**Alternatives considered**: *Generalize gallery's ingestion into a shared library first.* Deferred. Two
copies are cheap to compare, and the right abstraction becomes visible after `music` exists. Extracting
it now would mean refactoring a heavily tested service as a precondition. Recorded as a follow-up.

## R4. Track identity across moves (FR-016)

**Decision**: Each track document gets its own stable `ObjectID`, which is the Subsonic song id. A
delete marks the track deleted (a tombstone) instead of removing it. When a new audio file appears, the
service first looks for a tombstone deleted in the last 7 days with the same size and the same tag
fingerprint: normalized title, artist, album, disc, track and duration to the second. If it finds one,
it revives that document at the new path, keeping its id. Stars, ratings, play counts, bookmarks and
playlist entries reference the track id, so they follow the move. Tombstones older than 7 days are
purged, and their annotations dropped from listings.

**Rationale**: Seraph has no move event. A WebDAV MOVE reaches the File Index as a remove plus a create
with a new `fileId`. The File Index's `imoHash` isn't carried on events or list entries, and adding it
to both contracts is more change than matching on size plus tags, which the service already has. The 7-day
window covers moves done as delete, then create. A move done as create, then delete (a copy that is then
removed, or two ingest workers racing) has no tombstone to revive when the create arrives, so the identity
moves at the second event instead: a delete finds a live track with the same fingerprint created in the last
10 minutes and re-points the old track's annotations, playlist and queue entries and bookmarks at it, and a
create finds a recent tombstone and does the same. Ingest events only ever act on the live document at a
path, never on a tombstone parked there.

**Alternatives considered**: *Id = hash of path.* Rejected: it breaks on every move, which FR-016
forbids. *Carry `imoHash` on `FileChangedEvent`.* Rejected for now: it's an Avro schema change across
file-indexer, gallery and agents for a marginal gain. Upgrade path if tag-identical duplicates cause
mismatches.

## R5. Albums, artists and per-user visibility

**Decision**: Tracks are stored once per physical file, as gallery photos are. Each track carries a
deterministic `albumId` (hash of normalized album artist, falling back to artist, plus album name) and
`artistId` (hash of the same artist key, see data-model.md). Derived `albums` and `artists` collections,
maintained on ingest, carry the sort keys, genres and the directories their tracks live in. For each
request, the service resolves the user's Music Folders to physical prefixes (fresh, as
`resolveFoldersForUser` does), pages ids from the views under those prefixes, and aggregates counts from
the tracks of just those ids. Search matches anchored word prefixes on a multikey `searchTokens` index.

**Rationale**: Users' folder sets differ, so a per-user list would have to be rebuilt on every folder add
or remove and every Space change. The views are global and keep only the `(providerId, dir)` locations of
their tracks, so the per-user filter is a range on them, and the cost of a page follows the page size
rather than the library (measured in `.scratch/001-subsonic-music-library/scaling-rerun.md`, SC-005).
The per-request aggregation this replaced grew with the track count.

**Alternatives considered**: *Per-user materialized library.* Rejected, as above. *Album identity by
folder.* Rejected: the spec requires one album across two folders.

## R6. Folder browsing ids

**Decision**: Subsonic `getMusicFolders` returns the user's Music Folders, keyed by their ObjectID.
Directory ids are opaque strings encoding `(musicFolderId, relative path)`, base64url, with a `d:`
prefix. The directory tree is derived from the paths of visible tracks, so folders without music don't
appear. Ids are validated against the caller's folders on every use.

**Rationale**: No directory collection needs to be stored. OpenSubsonic allows string ids. Encoding the
Music Folder, not a physical path, means the id never reveals or trusts a physical location.

## R7. Authentication on `/subsonic/rest/*`

**Decision**: The gateway's Subsonic handler authenticates each request in this order:
1. `apiKey` parameter present: if any of `u`/`p`/`t`/`s` is also present, return error 43. Otherwise
   look up SHA-256(key) among stored keys. No match returns error 44. A match sets the user id and
   updates `lastUsedAt`, throttled to once a minute per key.
2. `u` with `p`, or `t` with `s`, and no `apiKey`: return error 42 (auth mechanism not supported). Clients
   are expected to fall back to apiKey.
3. Neither: delegate to the existing `Auth.AuthMiddleware(true, ...)` (session cookie, bearer token,
   Basic with an app password). Its HTTP-level failure responses are replaced with Subsonic error 40 in
   the requested format.

`getOpenSubsonicExtensions` stays public, as the extension requires. `noAuth` mode treats every request
as user `anonymous`, as everywhere else.

API keys are 32 random bytes, base64url-encoded, prefixed `seraph_`, and shown once. They're stored as
SHA-256 in a new `subsonicApiKeys` collection in the gateway's auth database, next to `tokens`, with
`userId`, `name`, `createdAt`, `lastUsedAt`. A fast hash is correct here: the key is 256 random bits,
not a human password, so it can't be brute-forced, and an indexed lookup by hash needs no username.

**Rationale**: This follows FR-013/013a/013b and the OpenSubsonic apiKey rules: keys are random, never
user-supplied, revocable, under 2048 characters, with error codes 42/43/44. Keeping the existing
middleware untouched means the Seraph app's bearer token and the web session work on `/subsonic/rest/*` with no
new code paths.

**Known ceiling**: A key maps to a user id, not to an IdP session. Disabling a user at the identity
provider doesn't disable their keys; Space access is still re-checked on every request. Upgrade path:
bind a key to the user's stored refresh token, as app passwords do, and introspect it.

## R8. Streaming, cover art and transcoding

**Decision**:
- `stream` and `download` serve the original file through the File Provider client with
  `http.ServeContent`, which handles Range, `If-Modified-Since` and Content-Length.
- `maxBitRate`, `format` and `timeOffset` are ignored. `transcodeOffset` and the transcoding extensions
  aren't advertised.
- `getCoverArt` resolves its id to one physical file: the track itself when it has an embedded
  picture, else the folder image. It then asks the thumbnailer for it with a `ThumbnailRequest`, as
  `api-gateway/preview` does. The thumbnailer already renders embedded album art from audio files
  (`thumbnailer/thumbnailer/albumart.go`, which the app's player uses today) and scales images, so `size`
  is honoured in both cases. Without `size` it uses the app's standard thumbnail size, so pre-warmed
  thumbnails are hit.

**Rationale**: Transcoding is deferred (FR-015). The handler leaves one seam, the place where it picks
the reader, which is where a future transcoder slots in. Cover art reuses the thumbnailer instead of a
second picture path.

## R9. audio-metadata fields

**Decision**: Extend `TagsResponse` additively (defaults keep old clients valid):
- `bitRateKbps`, `sampleRateHz`, `channels` (TagLib `AudioProperties`)
- `compilation` (from TCMP/`COMPILATION`)
- `musicBrainzTrackId`, `musicBrainzAlbumId`, `musicBrainzArtistId`

Regenerate with `make` in `audio-metadata/audiometadata/`.

**Rationale**: Subsonic `child` needs `bitRate`. Compilations must not split one album into one per track
artist (edge case in the spec). MusicBrainz ids make `getAlbumInfo2` useful and are free when present.
The spec's assumption is to extend the existing service, not add a second tag reader.

## R10. Seraph app integration

**Decision**: The app's Music page talks to `/subsonic/rest/*` with JSON (`f=json`) and its existing bearer token.
It needs no new music REST API except Music Folder CRUD and API-key management. Playback enqueues
each track by the same WebDAV file URL the file browser uses: the Subsonic `path` field, joined to the
Space path. That way the existing `AuthenticatedAudioSource`, queue, history and background playback are
reused unchanged. Plays are reported with `/subsonic/rest/scrobble`.

**Rationale**: FR-020 allows but doesn't require the player to use Subsonic streaming. Reusing file URLs
keeps one playback path, with tested Range and token refresh, and makes a track played from the Music
page and from the file browser the same history entry. Talking Subsonic from the app also gives the
server implementation a first-party client and test bed.

**Alternatives considered**: *Separate JSON REST API for the app.* Rejected: two APIs over one library.
*Mirror the library locally (like the gallery's drift mirror).* Rejected for v1: no offline or merge
requirement exists, and per-page server queries meet SC-007.

## R11. Protocol scope boundary

**Decision**: Implement exactly the operation groups FR-011 lists, plus the system calls every client
makes before anything else: `ping`, `getLicense`, `getOpenSubsonicExtensions`, `tokenInfo`, and
`getUser` for the caller only, returning fixed roles (stream, download, playlist; no admin). Every
other method returns error 0 (generic) with the message "not supported by Seraph", in the requested
format.

**Rationale**: Without `ping`/`getLicense`/`getUser`, clients such as DSub and Symfonium refuse to
connect at all, which would fail User Story 2. Reading your own user record isn't user administration,
which stays out of scope under FR-014.

## R12. Route prefix

**Decision**: Serve the Subsonic API at `/subsonic/rest/<method>[.view]`. Users enter
`https://<host>/subsonic` as the server URL in clients.

**Rationale**: Clients add `/rest/<method>.view` to whatever server URL the user enters, so a path prefix
needs no client support beyond accepting a URL with a path. That's the usual reverse-proxy setup that
other servers support (Navidrome's base URL, gonic's `-proxy-prefix`). A bare `/rest` at the gateway root
would claim a generic name next to `/api`, `/auth` and the WebDAV routes for one protocol.

**Risk**: An old or badly written client could drop the path from the server URL. The later-milestone
third-party client check in the quickstart would catch it. If one matters, a `/rest` alias can be added
later without changing anything else.
