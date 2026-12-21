# Research: Consistent Sharing and Open With

Phase 0 of [plan.md](plan.md). Each entry: decision, rationale, alternatives considered.

## R1 - The Android "local relay" for Open with: a streaming ContentProvider, not an HTTP server

**Decision**: Open with on Android hands the other app a `content://` URI served by a ContentProvider in
the app's own Android module. Its `openFile` returns `StorageManager.openProxyFileDescriptor(MODE_READ_ONLY,
callback, handler)`. The callback answers `onGetSize` from the file size the app already knows, and answers
`onRead(offset, size, buf)` with HTTP Range GETs to the file's existing URL (`/dav/p/...`, or `/dav/s/...`
when viewing a share link, which needs no token), with the user's bearer token, through a small read-ahead window (1 MiB). The provider also answers `getType` (MIME type) and `query`
(`OpenableColumns.DISPLAY_NAME` and `SIZE`), because many receiving apps ask for both.

**Rationale**:
- This is the relay the user asked for: the other app reads, and the app fetches with the credentials, which
  never leave the app (FR-005, FR-007b).
- It streams and seeks: `onRead` gets arbitrary offsets, so a 2 GB video starts right away and can seek
  (FR-007a, SC-004a). `minSdk` is 34; the API exists since 26.
- A `content://` URI is what `ACTION_VIEW` receivers expect for every file type. Image viewers, PDF readers
  and editors generally register for `content:`/`file:` only. An `http://127.0.0.1` URL would open in a
  browser for most types.
- It is device-local by construction. There is no listening socket that other apps or hosts could probe.
  Access is granted per URI (`FLAG_GRANT_READ_URI_PERMISSION`) to the chosen app only.
- It stops with the process (FR-007b), because the provider's registry of opened files is in memory.

**Alternatives considered**:
- *Loopback HTTP proxy* (a Dart `HttpServer` on 127.0.0.1): rejected.
  - Few non-media apps accept `http` URLs in `ACTION_VIEW`.
  - Cleartext traffic to localhost is blocked by default in receiving apps that target API 28+.
  - Any local app could reach the port, so it would need a per-file secret in the URL.
- *Download first, then FileProvider*: rejected for Open with by the 2026-12-21 clarification (large media
  must stream). It is kept for Send (R3).

## R2 - How the relay gets credentials

**Decision**: Dart registers each opened file through a MethodChannel: `openWith(url, name, mimeType, size)`.
Native code generates an unguessable URI `content://<applicationId>.relay/<random-id>/<name>` and keeps
`id -> (url, mime, size)` in memory. When the callback needs a token, it calls back into Dart (`authHeaders`)
on the main looper and caches the headers until a 401/403. On 401/403 it asks again with `force: true`, then
retries once. Dart answers from the existing `LoginController` `authHeaders()` refresh logic.

**Rationale**: There is one source of truth for tokens, the refresh logic already in `LoginController`, and
nothing stored natively. If the Dart engine is gone, the read fails cleanly, which matches FR-007b.

**Alternatives considered**: Passing the token to native code once at open time. Rejected because access
tokens live about 300 s, and a film plays longer than that.

## R3 - Send: download to cache, share via FileProvider, natively; no new Dart dependency

**Decision**:
- **Server files**: `FileService.fetchFileStream` (authenticated, with the existing refresh-and-retry on
  401/403) writes them to `<cacheDir>/send/<session>/<name>.part` and renames each to its final name once
  complete (FR-011, no partial hand-over). The download shows the total size and progress, and can be
  cancelled through a Dio `CancelToken`.
- **Free space**: before starting, the app compares the total size, known from the listing, with the cache
  volume's free space. If the space is short it reports that and does not start (spec edge case). There is
  no item-count limit beyond that.
- **Hand-over**: a native `send(paths, mimeTypes)` call builds `ACTION_SEND` / `ACTION_SEND_MULTIPLE` with
  `FileProvider.getUriForFile` URIs (`androidx.core`, already present through the Flutter embedding) and
  `Intent.createChooser`.
- **Device copies of Gallery Items**: the native side resolves them to their MediaStore URI
  (`relativePath` + `displayName`, as `loadOriginal` does today) and shares that URI directly, with no copy.
- **Share link "Send link"** uses the same channel with `text/plain`.
- **Cleanup** (FR-013, SC-007): at app start and at each new Send, the app deletes `send/` sessions older than
  1 h. That is the cleanup window. A younger session is kept, because its receiver may still be reading it. The `cacheDir` is never scanned by MediaStore, so nothing shows up in the Gallery.

**Rationale**: The native channel is needed for R1 anyway. Adding `send` to it costs a few lines, while
`share_plus` would add a dependency and still could not share MediaStore URIs without copying them.

**Alternatives considered**:
- *`share_plus`*: rejected. It is a new dependency (constitution V), and it copies the files.
- *Streaming relay for Send too*: rejected. The receiver, a messenger for example, may read the file after
  the Seraph process is gone.

## R4 - Device-only and Synced Gallery Items

**Decision**: Open with and Send prefer the device copy (MediaStore URI, granted to the receiver with
`FLAG_GRANT_READ_URI_PERMISSION`). Otherwise they use the server file through R1 or R3 with `spaceDisplayPath`.
Share link requires `providerId` and `path` (a Seraph copy).

**Rationale**: This follows FR-008 and FR-021. Granting a MediaStore URI to the chosen app works because the
app holds `READ_MEDIA_IMAGES` / `READ_MEDIA_VIDEO`. This is verified manually in the quickstart (Q4).

## R5 - Every share is a list of items (one shape, one migration)

**Decision**: Every share replaces its top-level target (`providerId`, `path`, `isDir`, `recursive`) with
`items: [{providerId, path, isDir, recursive}]`. A share always holds at least one item, and nothing else
differs between a one-item share and a many-item share: no kind field, no second entity, no stored names.
Migration `000002_share_items` moves every existing share into the new shape ([data-model.md](data-model.md)).

**Every share root is a read-only virtual folder** with one top-level entry per item, with one exception:
**a share of exactly one file serves that file at its root**, as file shares do today (both decided
2026-12-21). Entries are named after each item's base name, with ` (2)`… for duplicates
in list order. `<name>/<rest>` resolves inside that item.

Resolve (`seraph.shares.resolve`):
- **One-file share**: an empty path returns that file's `providerId` / `path` / `readOnly`, and any sub-path
  is "not found".
- **Every other share**: an empty path returns the root's `entries` (name, isDir). A path `<name>[/<rest>]`
  returns item `<name>`'s `providerId` / `path` / `readOnly`. The owner's Space is resolved per item, as
  today. A file item rejects `<rest>`, and a non-recursive folder rejects nested `<rest>`.

Gateway:
- WebDAV `/dav/s/<id>/` with `entries` is served as a virtual read-only directory, modelled on the existing
  `spacesFileSystem` (`api-gateway/webdav/spaces_fs.go`). Entries whose target is gone are left out (spec
  edge case: the remaining items still show). A root with no reachable entry answers `404`, and the share
  view shows its "nothing here" page.
- `/download/s/<id>` zips the reachable entries.
- Preview and audio-tags take `s=<id>/<name>/...` unchanged.

**Rationale**:
- There is one code path for create, update, resolve and list, and one document shape. The app never
  branches on a share's type when storing or editing it.
- The migration is a single idempotent pipeline update, the constitution's required migration for a
  non-additive change.
- Item names are derived, so a rename-proof name never needs to be stored and kept in sync.
- Hiding the owner's folder layout behind base names also serves FR-023.

**Alternatives considered**:
- *Optional `items` beside the old fields* (the first draft of this plan): rejected. It creates two shapes
  and branches in every read and write.
- *The root is the item itself for any one-item share, folders included* (the second draft): rejected. It
  keeps old folder sub-path URLs valid, but it is a broader special case than the one-file rule.
- *No exception at all*: rejected. A file link would open a folder holding one file.
- *Several single shares for a selection*: rejected. The user would get several links, against FR-016.

**Cost**:
- Paths inside old *folder* shares gain one level: `/dav/s/<id>/a.jpg` becomes
  `/dav/s/<id>/<Folder>/a.jpg`. The share link itself (`#/share?path=<id>`) still opens, so FR-020 is amended
  to "links still open and reach the same content". WebDAV clients mounted on a folder share URL see one
  extra folder.
- Old file share links are unaffected.
- `/api/shares` JSON changes shape.
- Already-installed app builds that read or post top-level `providerId`/`path` stop showing share badges, and
  share creation from them is refused with `400` until they update.

## R6 - Public share lookup leaks owner and paths

**Decision**: `GET /public-api/shares/:shareId` returns a public view:
- `shareId`, `title`, `description`, `readOnly`, and `isDir` (`false` only for a one-file share)

It never returns `owner` or `items`, so no provider IDs and no paths. The response stays a one-element JSON array, the shape
`share_controller.dart` already parses.

**Rationale**: FR-023. The leak is in the gateway handler, and it is the only public caller.

## R7 - Share update can reassign ownership (bug found during research)

**Finding**: In `shares/shares/shares.go` (`UPDATE`), the owner filter tests `filter.Owner.IsDefined()` on
the freshly built filter, which is always false. So the update matches on `shareId` alone, and the `$set`
writes the caller's `owner`. Any signed-in user who knows a share ID can edit that share through
`PUT /api/shares/:id` and take it over.

**Decision**: Filter on `req.Share.Owner` when it is defined, and never `$set` `owner` or `shareId` on
update. A regression test goes in `shares_integration_test.go` (constitution IV: a bug fix lands with a test
that fails without it). This is in scope because FR-018 and FR-027 expose editing from more places.

## R8 - Share CRUD from Android has no credentials

**Decision**: `ShareController` and `ShareEditController` build bare `Dio` instances. They switch to the
authenticated request headers `FileService` already uses (`getRequestHeaders()` and the retry on 401/403).
All share HTTP calls move into one `ShareService`, which also builds the share link URL
(`<serverUrl>/app/#/share?path=<shareId>`). The shared-item lookup (`sharedPaths`, which drives the list badge
and FR-015's "existing link") is built from `items`. It maps only shares with exactly one item, so a file
that sits inside a multi-item share is not reported as "already shared".

**Rationale**: FR-022. The fix goes in one place that every caller routes through, the root cause rather
than a patch at each call site.

## R9 - Creation date and reachability for My Shares

**Decision**:
- **Creation date**: the gateway's owner list (`GET /api/shares`) adds `createdAt`, derived from the
  Mongo `ObjectID` timestamp. Nothing new is stored, and every existing share gets a date.
- **Reachability** (FR-030): the app checks it lazily per visible row, with a `PROPFIND Depth: 1` on
  `/dav/s/<id>/`: reachable if the root lists at least one entry, or for a one-file share, if
  the file answers. That is
  exactly what a recipient's request does, so the check cannot drift from real behaviour.

**Alternatives considered**: Computing reachability in the shares service. Rejected because it would make
the shares service call file providers, a new cross-service dependency, just for a list badge.

## R10 - Route name for My Shares

**Decision**: Route `/my-shares`, label "My Shares", added to `_buildDropdown` in
`app/seraph_app/lib/src/app_bar/app_bar.dart` after "Recent playlists", for every signed-in user.

**Rationale**: Share mode is detected with `Uri.base.fragment.startsWith('/share')`
(`share_controller.dart`). A `/shares` route would switch the app into recipient mode.

## R11 - Share Sheet on Web

**Decision**: On Web the sheet shows Share link and Open with. Open with keeps today's behaviour,
`launchUrl(getFileUrl(path), webOnlyWindowName: '_blank')`, which works because the browser carries the
gateway session cookie. Send is hidden (`kIsWeb`). Gallery and Music use the same call with the item's
`spaceDisplayPath` or Track `path`.

## R12 - Music album as multi-selection

**Decision**: An album's Share button resolves the album's Tracks (`album_tracks`, already loaded on the
album page) to their `path`s (`<spaceProviderId>/<path in space>`, the same form the file browser uses).
It then opens the Share Sheet as for a file-browser multi-selection; a Share link defaults its title to the
album name.

## R13 - Domain terms

**Decision**: Before the code uses them, add **Share Link** (one or more items), **Share Sheet** and
**My Shares** to `CONTEXT.md`. A Share Link is distinct from Space and from an SMB share.
