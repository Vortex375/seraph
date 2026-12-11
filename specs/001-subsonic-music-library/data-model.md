# Data Model: Subsonic Music Library

All collections live in MongoDB database `seraph-music` (service `music`), except `subsonicApiKeys`, which
lives in the gateway's auth database. Ids are Mongo `ObjectID`s unless stated. Decisions are referenced
by their number in [research.md](research.md).

## MusicFolder (`musicFolders`)

A user's chosen folder; counterpart of `GallerySourceFolder` (`gallery/gallery/entities.go`).

| Field | Type | Notes |
|-------|------|-------|
| `_id` | ObjectID | Subsonic music folder id |
| `userId` | string | owner; never visible to another user (FR-002) |
| `spaceProviderId` | string | Space, as picked |
| `path` | string | path within the Space, normalized, as picked |
| `physicalProviderId`, `physicalPath` | string | last resolved prefix; used only to scope REMOVE, never for access |
| `backfillDone` | bool | file-index backfill finished |
| `backfillCursor` | string | resume point |
| `rescanRunning` | bool | provider re-scan in progress |
| `createdAt` | int64 (ms) | |

**Validation**: the user must have access to the Space at ADD time (spaces resolve). `(userId,
spaceProviderId, path)` is unique. A folder nested inside another of the same user's folders is allowed,
and listings de-duplicate by track id, since both resolve to the same physical tracks.

**Indexes**: `{userId: 1}`, unique `{userId: 1, spaceProviderId: 1, path: 1}`.

## Track (`tracks`)

One audio file, stored once per physical file whatever the number of users (R5).

| Field | Type | Notes |
|-------|------|-------|
| `_id` | ObjectID | stable Subsonic song id; survives moves (R4) |
| `providerId`, `path` | string | physical location; unique together while not deleted |
| `dir` | string | parent directory of `path` (for folder browsing) |
| `size`, `modTime` | int64 | from the event or list entry |
| `mime`, `suffix` | string | |
| `title`, `artist`, `album`, `albumArtist`, `genre` | string | tags; title falls back to the file name, artist/album to "" (displayed as Unknown) |
| `year`, `track`, `disc` | int | |
| `durationMs` | int64 | |
| `bitRateKbps`, `sampleRateHz`, `channels` | int | R9 |
| `compilation` | bool | R9 |
| `mbTrackId`, `mbAlbumId`, `mbArtistId` | string | R9, optional |
| `hasPicture` | bool | embedded cover art |
| `albumId` | string | `al-` + hex(sha1(artistKey + "\x00" + norm(album)))[:20] (R5) |
| `artistId` | string | `ar-` + hex(sha1(artistKey))[:20] |
| `fingerprint` | string | hex(sha1(size, norm(title), norm(artist), norm(album), disc, track, durationMs/1000)); matches moves (R4) |
| `searchTokens` | []string | the distinct normalized words of title, artist, album and albumArtist; multikey-indexed, search matches each query word as a prefix of a token |
| `createdAt` | int64 (ms) | first indexed (`getAlbumList?type=newest`) |
| `tagVersion` | int | extraction version; a sweep re-tags below the current one (gallery's metadata sweep) |
| `tagError` | string | set when audio-metadata could not read the file; such tracks are hidden |
| `deleted` | bool | tombstone (R4) |
| `deletedAt` | int64 (ms) | tombstone age; purged after 7 days |

`norm()` = Unicode NFKC, lower-case, trimmed, inner whitespace collapsed.

`artistKey` = `norm("Various Artists")` for a compilation; otherwise `norm(albumArtist)` when that is not
empty; otherwise `norm(artist)`. The `‖` in older drafts of this document always meant "or" (the
fallback), never concatenation. The displayed artist name follows the same rule, so an album and its
artist can never disagree about who they belong to. Ids changed with tag version 3; stars on album and
artist ids created under the old formula are orphaned by the upgrade (song ids and their annotations are
unaffected).

**State transitions**:

```text
(none) ──created event / backfill──▶ live ──deleted event──▶ tombstone ──7 days──▶ purged
                                       ▲                         │
                                       └──created event with same fingerprint (≤7 days): revive at new path
live ──changed event──▶ live (re-tagged; ids recomputed; _id kept)
```

**Indexes**: unique partial `{providerId: 1, path: 1}` where `deleted: false`; `{providerId: 1, dir: 1}`;
`{albumId: 1}`; `{artistId: 1}`; `{genre: 1}`; `{year: 1}`; `{createdAt: -1}`;
`{fingerprint: 1, deleted: 1}`; `{deleted: 1, deletedAt: 1}`.

## CoverImage (`coverImages`)

A folder image (`cover|folder|front.(jpg|jpeg|png|webp)`, case-insensitive) found next to tracks.

| Field | Type | Notes |
|-------|------|-------|
| `providerId`, `dir` | string | unique together; one image per directory (the first, in name order) |
| `path` | string | the image file |

An album's cover is the first of its tracks' embedded pictures, else the cover image of the directory
holding its first track.

## Annotation (`annotations`)

Per user, per item: stars, ratings and play counts (FR-016).

| Field | Type | Notes |
|-------|------|-------|
| `userId` | string | |
| `itemId` | string | track ObjectID hex, `al-…` album id, `ar-…` artist id |
| `starredAt` | int64 (ms) or null | star / unstar |
| `rating` | int 0–5 | 0 = unrated |
| `playCount` | int | incremented by `scrobble` with `submission=true` |
| `lastPlayedAt` | int64 (ms) | |

**Indexes**: unique `{userId: 1, itemId: 1}`; `{userId: 1, starredAt: -1}`; `{userId: 1, playCount: -1}`;
`{userId: 1, lastPlayedAt: -1}`.

Album and artist ids are derived from tags, so their annotations survive re-indexing as long as the tags
do.

## Playlist (`playlists`)

| Field | Type | Notes |
|-------|------|-------|
| `_id` | ObjectID | |
| `userId` | string | owner; playlists are never public (sharing is out of scope) |
| `name`, `comment` | string | name required, non-empty |
| `trackIds` | []string | ordered; duplicates allowed |
| `createdAt`, `changedAt` | int64 (ms) | |

Entries whose track is a tombstone, purged, or not visible to the user are left out of responses but kept
in `trackIds`. They come back if the track is revived or access returns. `updatePlaylist`
`songIndexToRemove` refers to the list the client saw, that is the visible entries; the service maps it to
stored positions, so hidden entries never shift it. `songIdOffset` is a position in the stored list.
`createPlaylist` with a `playlistId` replaces that playlist's songs.

**Index**: `{userId: 1, changedAt: -1}`.

## Bookmark (`bookmarks`) and PlayQueue (`playQueues`)

| Bookmark field | Type | | PlayQueue field | Type |
|---|---|---|---|---|
| `userId` | string | | `userId` | string (unique) |
| `trackId` | string | | `trackIds` | []string |
| `positionMs` | int64 | | `currentId` | string |
| `comment` | string | | `positionMs` | int64 |
| `createdAt`, `changedAt` | int64 | | `changedAt`, `changedBy` | int64, string (client name) |

Bookmark: unique `{userId: 1, trackId: 1}`.

## NowPlaying (in memory)

`userId`, `trackId`, `client`, `since`; set by `scrobble` with `submission=false`; entries expire after
track duration + 1 min. It isn't persisted: losing it on restart matches what every other Subsonic
server does.

## SubsonicApiKey (`subsonicApiKeys`, gateway auth DB)

| Field | Type | Notes |
|-------|------|-------|
| `_id` | ObjectID | key id shown in the app |
| `userId` | string | |
| `name` | string | user label, 1–100 chars |
| `hash` | string | hex SHA-256 of the full key; the key itself is never stored (R7) |
| `prefix` | string | first 8 chars after `seraph_`, to tell keys apart in the list |
| `createdAt`, `lastUsedAt` | int64 (ms) | `lastUsedAt` updated at most once a minute |

**Indexes**: unique `{hash: 1}`; `{userId: 1}`. Revoking deletes the document, and the next lookup misses
(FR-013a).

## Derived views

`albums` and `artists` are derived, rebuildable collections maintained on ingest, delete and tag sweep
(`music.RebuildViews` rebuilds them from the tracks, and the service does so on start when `albums` is
empty). They hold what is needed to filter, sort and page without touching tracks.

| Field | albums | artists |
|---|---|---|
| `_id` | albumId | artistId |
| `name`, `sortName` | album name | artist name |
| `artistId`, `sortArtist` | yes | |
| `year`, `createdAt`, `genres` | min real year, min track `createdAt`, distinct genres | |
| `mbArtistId` | | optional |
| `locations` | `[{providerId, dir}]` of its live tracks | same |
| `searchTokens` | tokens of album and artist name | tokens of the name |

A list request selects and pages ids from the view under the caller's folder filter (`locations` matched
by `providerId` plus a `dir` equal to or below a folder prefix, so the range is indexed), then aggregates
songCount, duration and genre from the tracks of just that page's ids with the visibility rule below. An
album without any visible track is dropped, so a view that lags a write never shows a ghost. The views
are eventually consistent: a crash between a track write and its view update is repaired by the next
event on that album or artist, a rebuild, or the rebuild at start.

- **Album**: name, artist, artistId, year (min), genre (most frequent), songCount, duration, created
  (min `createdAt`), coverArt id = albumId.
- **Artist**: name, albumCount, coverArt = artistId (first album's cover).
- **Genre**: group by `genre`: songCount, albumCount (aggregated per request).
- **Directory**: `(musicFolderId, relPath)`; children are the distinct sub-directories below it (a
  `distinct` over the `dir` prefix range, never the tracks) plus the tracks with `dir` = that path (R6).
- **Starred/highest** lists come from the caller's album annotations; **frequent/recent** from the play
  counts and last-played times of song annotations, played songs only, rolled up to their album.

List endpoints page with `offset` and `size`/`count` (album lists default 10, search 20 per group,
`getSongsByGenre` and `getRandomSongs` 10), capped at 500. `getArtists` has no default size.

**Visibility rule (FR-002, FR-003)**: a track is visible to a user if and only if it isn't deleted, has
no `tagError`, and its `(providerId, path)` lies under one of the user's Music Folders, as freshly
resolved through Spaces for this request. Every id that arrives in a request (song, album, artist,
directory, playlist entry, cover art) is checked against that rule before use. A miss returns Subsonic
error 70 (not found), never 50, so foreign ids can't be probed.
