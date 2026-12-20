# Data Model: Music Navigation & Layout

No new entities, fields or storage. The feature only reads fields the app already parses in
`app/seraph_app/lib/src/music/music_models.dart` from the unchanged Subsonic responses
(see [research.md](research.md) R1).

| Model | Field | Used for | When absent |
|-------|-------|----------|-------------|
| `TrackChild` | `id` | album highlight target; Add to playlist; Star | row actions that need it are disabled (as today) |
| `TrackChild` | `albumId` | "Go to album" → `getAlbum` id | "Go to album" not offered |
| `TrackChild` | `parent` | "Go to folder" → `getMusicDirectory` id (the track's own directory) | "Go to folder" not offered |
| `Album` | `artistId`, else first `artists[].id` | "Go to artist" → `getArtist` id | "Go to artist" not offered |
| `MusicDirectory` | `id`, `children` | the folder page opened by "Go to folder" | page shows its existing error/empty states |
| `Playlist` | (unchanged) | the Playlists tab list | - |

## Relationships used

- Track → Album (`albumId`), Track → Folder (`parent`), Album → Artist (`artistId`).
- All three are references by id only; navigating fetches the target fresh, so a target that disappeared
  since the row was loaded shows the target page's existing "No longer available" / error state.

## State

No new persisted state. Per-page UI state only:

- Album page: the header now scrolls with the list; the highlight scroll accounts for the header
  height.
- Playlists tab: reloads its list each time the tab is built (not kept alive), as the former screen
  reloaded when it opened.
