# Data Model: Recent Playlist Actions

No stored data changes. No schema, collection or migration is added; the entities below exist already and
this feature only reads them or writes through existing operations.

## Recent playlist (`HistoryEntry`, app, local storage)

| Field | Meaning |
|---|---|
| `paths` | Ordered Space paths `<spaceProviderId>/<path in space>`; duplicates allowed |
| `index` | Current track |
| `positionMs` | Resume position in the current track |
| `lastPlayed` | Epoch ms |

`HistoryState` = one optional `current` + capped `archive`.

Transitions used here:
- **Tap track i** (archived): `promote` → current; then current's `index = i`, `positionMs = 0` (written via
  restore + seek). No new entry.
- **Tap track i** (current): `index = i`, `positionMs = 0`. No new entry.
- **Save as playlist**: none (FR-011).

## Queue (app, in memory)

Ordered `MediaItem`s; each carries its Space path in `extras['path']`. Save reads it, never changes it.

## Library playlist (music service, `Playlist`, spec 001)

Owner-only, ordered song ids, duplicates allowed. Created with `createPlaylist`, appended with
`updatePlaylist songIdToAdd`; unchanged by this feature.

## Path match (transient)

The `getSongsByPath` result: a set of `(path, songId)` pairs for the requested paths that are visible songs.
The app turns a source path list into:

- `songIds`: for each source path in order, its song id if matched (duplicates kept, FR-008)
- `skipped`: count of source positions with no match (FR-009)

Validation: `songIds` empty → no playlist is created or changed.
