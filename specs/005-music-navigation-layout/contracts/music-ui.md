# UI Contract: Music Navigation & Layout

The user-facing surface this feature adds or changes in the Flutter app's Music section. Labels and
tooltips are part of the contract: widget tests find controls by them.

No server, NATS or HTTP contract changes. The deep-link routes `/music/album?id=…[&track=…]` and
`/music/playlist?id=…` stay as defined in `specs/003-helpful-chat-agent/contracts/app.md` (FR-015).

## Track overflow menu

A three-dot `IconButton`-style menu button with tooltip **"More actions"** at the end of a track row.
Items, in this order, each shown only when the rule holds:

| Item label | Shown when | Effect |
|------------|-----------|--------|
| **Play next** | the row has no inline Play next | queues the track next (same handler as the inline button) |
| **Add to playlist** | track has an `id` | opens the existing Add-to-playlist sheet with `songIdToAdd` |
| **Go to album** | track has an `albumId` and the row is not on an album page | pushes the album page, highlighting and scrolling to this track |
| **Go to folder** | track has a `parent` and the row is not on a folder page | pushes the folder page for `parent` |

Per screen (inline controls left to right, then the menu):

| Screen | Inline | Menu items |
|--------|--------|-----------|
| Album page | Star, Play next, ⋮ | Add to playlist, Go to folder |
| Folder page | Star, Play next, ⋮ | Add to playlist, Go to album |
| Subsonic Playlist page | Remove from playlist, ⋮ | Play next, Add to playlist, Go to album, Go to folder |
| Search results, Starred tab | ⋮ | Play next, Add to playlist, Go to album, Go to folder |

A tap on the row itself plays as before on every screen.

## Album page

- App bar actions: **Play all**, **Star/Unstar**, then a ⋮ menu (tooltip **"More actions"**) with
  **Add to playlist** (whole album, as before) and **Go to artist** (only when an artist id is known;
  pushes the artist page).
- Body: one scrolling list; the cover art and info line are its first item and scroll away with the
  tracks. Empty album: header, then "No tracks". "No longer available" and error states are unchanged.
- A highlighted track (deep link or "Go to album") is scrolled into view below the app bar on load.

## Music page tabs

- Tab order: **Starred, Playlists, Artists, Albums, Years, Genres, Folders**; Starred selected first.
- App-bar actions: **Search music** and **API keys** only (the **Playlists** button is gone).
- Playlists tab: first row **"New playlist"** (add icon) creates a playlist via the existing name
  dialog; below it the playlists as before (tap opens, **Delete playlist** with confirmation). With no
  playlists the "New playlist" row is followed by "No playlists".

## Navigation

Every "Go to …" item pushes a page on top of the current one; system/app-bar back pops it and shows the
previous page as it was. Pages opened this way get the same play handlers as the page that opened them.
