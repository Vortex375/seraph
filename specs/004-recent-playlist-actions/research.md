# Research: Recent Playlist Actions

## R1. Playing a tapped track from position 0

**Decision**: Tapping track *i* of a recent playlist promotes it to current (archived entries only, via
`HistoryModel.promote`, exactly as Play does), then calls `MyAudioHandler.restoreHistoryEntry` with a copy of
the current entry whose `index` is *i* and `positionMs` is 0, then `AudioPlayerController.play()`.

**Rationale**: `restoreHistoryEntry` already replaces the queue, skips to `index` and seeks to `positionMs`
without touching the history (`audio_handler.dart:145`), and its `seek` writes the new index/position back
through `_saveProgress`. Play (`HistoryView._play`) is the same call with the stored index and position, so
both paths share one function and differ only in the entry they pass. The current entry is handled the same
way: re-restoring its own paths creates no new history entry (spec US1 scenario 3).

**Alternatives considered**:
- `AudioPlayerController.setPlaylist(paths, i)`: goes through `updateQueue`, which `replace`s the history with
  a new current entry. For an archived playlist that would leave the archived copy behind as a duplicate.
- Skipping within the live queue for the current entry: needs a second code path and breaks when the queue
  was edited after the snapshot; the uniform restore is simpler.

## R2. Matching queued file paths to Subsonic song ids

**Decision**: Add a Seraph extension method `getSongsByPath` to the music service. It takes the Space paths
the app already holds (`<spaceProviderId>/<path in space>`, the same string as `TrackChild.path`) and returns
the visible songs at those paths. The app maps path → song id and expands the mapping over the source's order.

**Rationale**:
- Recent playlists and the queue store only paths (`HistoryEntry.paths`, `MediaItem.extras['path']`); tracks
  started from the file browser never had a song id, so client-side id caching cannot cover FR-008.
- The music service already has every piece: `visibleBrowse` (folders + visibility filter), `toPhysical`
  (Space → physical coordinates), `songChildren`/`trackChildOf` (physical → `TrackChild` with Space path).
  The handler is a lookup composed of those.
- The api-gateway forwards any `/subsonic/rest/:method` to the music service (`api-gateway/subsonic/subsonic.go`),
  so no gateway code changes; it decodes into `spec.Response`, so the response field must exist in
  `subsonic/spec`.
- Unknown, foreign, tombstoned or invisible paths are simply absent from the result, so the method reveals
  nothing a `search3` would not (visibility rule unchanged).

**Alternatives considered**:
- Client-side matching via `search3` on file names: ambiguous (same title on several albums) and one request
  per track.
- Walking `getMusicDirectory` per parent directory: one request per distinct folder, and directory ids are
  per Music Folder, so the client would need to re-derive folder membership the server already knows.
- Accepting paths directly in `createPlaylist`/`updatePlaylist`: hides the skip count until after a playlist
  exists, which FR-009 ("none match → nothing created") forbids.

## R3. Request size for long playlists

**Decision**: `SubsonicClient.call` gains a POST form-body option; `getSongsByPath` and `updatePlaylist` use it.
The gateway already merges form-encoded POST bodies into the params (`api-gateway/subsonic/subsonic.go:359`).

**Rationale**: 500 paths (SC-004) or 500 `songIdToAdd` values put 20–50 KB in a GET query string, beyond the
8 KB header limit common reverse proxies apply. One POST keeps one request per step and no partial batches.

**Alternatives considered**: chunking requests (more code, and a failed middle chunk leaves a half-filled
playlist).

## R4. Save flow UI

**Decision**: Generalize the existing `showAddToPlaylistSheet` (`music_playlists_view.dart`) with a third
source, `paths`, alongside `songId`/`albumId`; its `_songIds()` resolves paths via `getSongsByPath`.
`showPlaylistNameDialog` gains an `initialName`. The sheet reports skipped tracks in its success snack bar and
refuses (snack bar, nothing created) when no path matches.

**Rationale**: the sheet already offers "New playlist…" plus the user's playlists, error handling and snack
bars (spec assumption: reuse the Music section's choice). One extra source parameter, no new widget.

## R5. Where the actions live

**Decision**: Recent playlists: a "Save as playlist" button in each expanded entry's action row, next to Play
and Add to queue. Queue drawer: an icon button in the `QueueView` header row, shown only when the queue is not
empty. The queue's paths come from `queueItems[i].extras['path']`. The `SubsonicClient` comes from
`Get.find<SubsonicClient>()`, as the music views do.

## R6. Domain terms

**Decision**: Add "Recent playlist" to `CONTEXT.md` (constitution: new terms are added there before code).
"Queue" and Subsonic "Playlist" are existing terms in code and spec 001.
