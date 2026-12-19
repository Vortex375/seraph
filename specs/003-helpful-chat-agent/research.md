# Research: A More Helpful Chat Agent

Phase 0 of [plan.md](plan.md). Each entry: Decision / Rationale / Alternatives considered. The code facts were
read from the repository on 2026-12-19.

## Current state (what exists)

- **Space coordinates.** A Space has `fileProviders[]`, each `{spaceProviderId, providerId, path, readOnly}`.
  The file browser's top level lists the user's `spaceProviderId`s (WebDAV `/p/`, `spacesFileSystem`), and a
  path `/p/<spaceProviderId>/<rest>` is resolved with `seraph.spaces.resolve`
  (`{userId, spaceProviderId}` → `{providerId, path, readOnly}`, error if not the user's), then
  `path.Join(path, rest)` on the real provider (`api-gateway/webdav/delegating_fs.go`).
- **Agent file access** (`agents/chat/file_access.py`): tools take `provider_id` + `path`. `_authorize` compares
  them with scopes built by `SpacesClient.get_scopes_for_user` as `(spaceProviderId or providerId, real
  provider path prefix)`, then talks to `FileProviderClient(provider_id)` directly. **Bug**: this mixes
  coordinate systems. It works only when a mount's `spaceProviderId == providerId` and its path is `/`.
  There is no tool listing the user's Spaces, so the agent can't start from the top.
- **File search**: the app (`/api/search`) and the agent (`AgentSearchClient`) both use `seraph.search`,
  answered by file-indexer (`file-indexer/fileindexer/search.go`) with `{providerId: spaceProviderId,
  path: space-relative}`. Results already match the file browser's, and already include folders (the index
  holds directories, `File.IsDir`), but the reply doesn't say which hits are folders.
- **Citations**: tools append `{provider_id, path, label}`; persisted as `ChatTurnSource(provider_id, path)`
  (no kind, no label); the app shows them as `ListTile`s under the Markdown answer and opens
  `FileViewerView` with `viewerPath = providerId + path`.
- **Music**: Subsonic is served over NATS `seraph.music.subsonic` (`MusicSubsonicRequest{userId, client,
  method, params}` → `{error, body}`), with `userId` scoping. The app's Music detail pages (`ArtistDetailView`,
  `AlbumDetailView`, `MusicPlaylistDetailView`) are pushed with `MaterialPageRoute` and need a
  `SubsonicClient` and play callbacks (`_Actions` in `music_view.dart`). They have no named routes, and there
  is no track page.
- **Chat layout**: `ChatView` is one `Scaffold` with the main `seraphAppBar`. On a compact screen it swaps
  the session list for `ChatConversationPane` in place, and the pane draws its own header with a back button
  under the main bar. That is the double bar.

## R1 — The agent works in Space coordinates

**Decision**: Every agent file tool takes `space` (a `spaceProviderId`, exactly the names the file browser
shows at its top level) and a space-relative `path`. `AgentFileAccessService` resolves each call with
`seraph.spaces.resolve` for the turn's user (cached per turn), joins the path as the gateway does, and
rejects any path that escapes with `..`. The scope-prefix authorization and `get_scopes_for_user` are no
longer used for file access. Resolve already refuses Spaces the user isn't assigned (FR-006).

**Rationale**: It fixes the coordinate bug at its root: one rule, the same as WebDAV. Search hits, links and
the app's paths all use Space coordinates already, so no translation is needed anywhere.

**Alternatives**: Keeping provider coordinates and adding a provider list (the app could not open the
resulting links, and the bug stays); listing through WebDAV over HTTP (no user token in the agents service).

## R2 — Streamlined file tools

**Decision**: Five tools, replacing `search_files`, `list_directory`, `stat_file` and `read_file_excerpt`:

| Tool | Purpose |
|---|---|
| `list_spaces()` | the user's Spaces (top level of the file browser) |
| `list_folder(space, path="/", page=1)` | folder entries, 200 per page, with `total` and `has_more` |
| `search_files(query)` | the file browser's search: files and folders, by name |
| `file_info(space, path)` | size, modification time, folder or not |
| `read_file(space, path, start_line=1, max_lines=80)` | text of a file |

Each docstring keeps the what / when / when-not rule. The model sees only these names, so the history of old
sessions that mentions earlier tool names is harmless (they are past calls).

**Rationale**: FR-002, FR-004, FR-005; paging stops silent truncation.

**Alternatives**: Keeping the old names with new parameters (`provider_id` would keep inviting the old
mistake).

## R3 — Search says which hits are folders

**Decision**: file-indexer's search reply map gains `"isDir": file.IsDir` (an additive key in
`events.SearchReply.Reply`). `AgentSearchClient` reads it, and the agent's hits become file or folder links.
The app's search ignores unknown keys.

**Rationale**: FR-003 is already met for which hits are found. This only lets the agent link a folder as a
folder.

**Alternatives**: A `file_info` call per hit (N extra round trips).

## R4 — Agent Links: stored kinds and inline references

**Decision**: `ChatTurnSource` gains additive, nullable columns `kind` (`file|folder|album|track|playlist`),
`target_id` (Subsonic id for music), `label`, `context_id` (album id for a track) and `ref` (short id unique
within the turn, e.g. `L3`); `db/migrations.py` adds them. Tools build links only from their own results
(`ChatDeps.citations` becomes `ChatDeps.links`, with the same de-duplication by `(kind, space/path or
target_id)`), and every item they return to the model carries its `ref`. The system prompt tells the model
to link inline as `[text](ref:L3)`. The app's Markdown `onTapLink` resolves `ref:` only against that
message's links; an unknown `ref:` renders as plain text, and other URL schemes are not followed. The
link list under the answer stays, now with an icon per kind. Rows with `kind = NULL` are file links built
from `provider_id`/`path` as today (FR-011).

**Rationale**: FR-007 (links only from tool results, enforced by the app), FR-010 (persisted), FR-011.

**Alternatives**: Letting the model write paths in URLs (unverifiable, which FR-007 forbids); links only as
the list under the answer (no inline links, which the user asked for).

## R5 — Music tools are read-only by construction

**Decision**: `agents/music/client.py` calls `seraph.music.subsonic` with `client = "seraph-agent"` and an
**allowlist** of read-only methods: `getMusicFolders`, `search3`, `getArtist`, `getAlbum`, `getSong`,
`getPlaylists`, `getPlaylist`. Any other method raises before sending. Tools:

| Tool | Subsonic | Links |
|---|---|---|
| `search_music(query)` | `search3` (artists, albums, songs; 20 each) | album, track |
| `artist_albums(artist_id)` | `getArtist` | album |
| `album_tracks(album_id)` | `getAlbum` | album, track |
| `list_playlists()` | `getPlaylists` | playlist |
| `playlist_tracks(playlist_id)` | `getPlaylist` | playlist, track |

No music folder → `ToolFailed("no music library is set up")`; folders but zero tracks → an empty result the
prompt explains (spec edge cases). Track links carry `context_id` = the track's album id.

**Rationale**: FR-012–FR-015. The allowlist makes "never controls playback or edits" a property of the
client, not of the prompt (SC-004). Player control lives only in the app, which the agent can't reach.

**Alternatives**: A separate music NATS API for the agent (duplicates Subsonic semantics).

## R6 — Music pages reachable by route

**Decision**: Named routes `/music/album?id=<albumId>&track=<trackId?>` and `/music/playlist?id=<id>`,
registered in `app.dart`. They build `AlbumDetailView` / `MusicPlaylistDetailView` from a shared
`MusicActions` (the current private `_Actions`, made public and constructible from the registered
`SubsonicClient` and the media player controller, so a deep link doesn't need the Music page underneath).
A track link opens its album with the track highlighted and scrolled into view (there is no track page).
A Subsonic "not found" shows "No longer available" (FR-009). The existing in-app pushes are unchanged.

**Rationale**: FR-008; the same pages the Music app uses.

**Alternatives**: A new track page (not requested; the album gives the context).

## R7 — Chat layout

**Decision**: The conversation gets its own route, `/chat/session?id=<id>`, a `Scaffold` whose `AppBar`
(back, session title) replaces the main bar, like Music's detail pages. Compact layout: selecting a session
pushes that route, and back pops to `/chat`. Opened directly (deep link or reload), back goes to
`Get.offNamed('/chat')`. Large layout: `/chat` keeps the split view under the main bar, and the pane shows the
title as an in-pane heading with no back button. `/chat/session` on a large layout redirects to `/chat` with
that session selected. `ChatConversationPane` loses its own header bar.

**Rationale**: FR-016, FR-017; one top bar on every size (SC-006).

**Alternatives**: Swapping the `appBar` inside the one `ChatView` (browser back and deep links would still
skip the list).

## R8 — Testing

**Decision**:
- agents: `FunctionModel` tests per tool with doubles for spaces resolve, file provider, search and music NATS
  (`tests/support.py`); a test that the music client refuses non-allowlisted methods; a links persistence and
  migration test on the SQLite fixture; the existing tool-docstring test.
- file-indexer: extend the search test with `isDir`.
- app: widget tests for `ref:` link resolution (known, unknown, other scheme), each link kind's navigation,
  the music deep-link routes (including "No longer available"), and chat layout on compact and large sizes.
- Docker dev integration (`tests/test_chat_docker_integration.py`): list Spaces and walk to a nested folder
  for real.

## Compatibility note

Photo citations from photo search (added separately) remain file links whose path is an image. They keep
working with `kind = file`.

## Open items

None.
