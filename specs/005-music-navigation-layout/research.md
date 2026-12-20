# Research: Music Navigation & Layout

All decisions below come from reading the current code; there were no open NEEDS CLARIFICATION
items in the Technical Context.

## R1 - Data for navigation is already on the wire

- **Decision**: No server change. Use `TrackChild.albumId` for "Go to album", `TrackChild.parent` for
  "Go to folder", and `Album.artistId` (falling back to the first `Album.artists[].id`) for "Go to
  artist".
- **Rationale**: Every track child the music service returns (`getAlbum`, `search3`, `getStarred2`,
  `getPlaylist`, `getMusicDirectory`, `getSong`) is built by `trackChildOf` in
  `music/music/library.go`, which sets `parent` to the directory id of the track's own directory
  (`encodeDirectoryID(folderId, relDir)`) - exactly the id `getMusicDirectory` takes - and sets
  `albumId`/`artistId` when the track has them. `getAlbum` sets the album's `artistId`
  (`music/music/albums.go`). The app models already parse all of these (`music_models.dart`).
- **Alternatives considered**: a `getSong` lookup before navigating - unnecessary, the ids are on the
  row already.

## R2 - One shared track overflow menu

- **Decision**: Add one `TrackMenuButton` widget in `music_detail_views.dart`: a Material
  `PopupMenuButton` (three-dot icon, tooltip "More actions") whose items are Play next, Add to playlist,
  Go to album, Go to folder, each included only when it applies. Callers switch items off with flags
  (`showPlayNext`, `showGoToAlbum`, `showGoToFolder`) instead of the widget guessing which page it is on.
- **Rationale**: Five screens get the same menu (search results, Starred, album, folder, Subsonic
  Playlist). One widget avoids five copies; `PopupMenuButton` is built into Flutter Material, so no
  dependency.
- **Alternatives considered**: a bottom sheet of actions (more code, slower for 4 items); separate
  inline icons (fails FR-008 on 360 px).

## R3 - Inline vs. menu per screen (FR-007, FR-008)

| Screen | Inline | In the menu |
|--------|--------|-------------|
| Album page track row | Star, Play next, ⋮ | Add to playlist, Go to folder |
| Folder view track row | Star, Play next, ⋮ | Add to playlist, Go to album |
| Subsonic Playlist entry | Remove from playlist, ⋮ | Play next, Add to playlist, Go to album, Go to folder |
| Search results / Starred track row | ⋮ | Play next, Add to playlist, Go to album, Go to folder |

Tap on the row keeps playing as today everywhere. Nothing that was inline before is lost: Add to
playlist moves into the menu, everything else that was inline stays.

## R4 - Opening pages from anywhere

- **Decision**: Move the page-opening helpers into `music_detail_views.dart` as public functions
  `openMusicAlbum`, `openMusicFolder`, `openMusicArtist` (context, client, the three play handlers, plus
  `highlightTrackId` for albums). `music_view.dart`'s private `_openAlbum`/`_openArtist` call them
  instead of building routes themselves.
- **Rationale**: The detail pages (album, folder, playlist) must open each other, but `MusicActions`
  and the current helpers live in `music_view.dart`, which imports the detail pages. Keeping the
  helpers next to the pages they build avoids an import cycle and keeps one place that pushes each page.
  Each helper is a plain `Navigator.push`, so back returns to the originating screen with its state
  intact (FR-006).
- **Alternatives considered**: named GetX routes (`/music/album?id=…&track=…` already exists) - would
  reuse the deep-link page, but that page builds its handlers from `Get.find`, which the widget tests of
  the detail pages do not register; pushing the widget directly keeps the injected client and handlers.

## R5 - Album header scrolls with the tracks (FR-010, FR-011)

- **Decision**: Make the header (cover + info line) item 0 of the existing `ListView.builder` (track
  `i` becomes item `i + 1`); drop the `Column`/`Expanded`. The highlight scroll keeps its two steps but
  adds the measured header height (`GlobalKey` on the header, `RenderBox.size.height`) to the estimated
  jump offset before `Scrollable.ensureVisible` places the row exactly. Empty albums render the header
  plus the "No tracks" line as list items.
- **Rationale**: Smallest change that scrolls the header away; the app bar stays fixed because it is the
  Scaffold's. A collapsing `SliverAppBar` was not asked for ("it can stay as-is").
- **Alternatives considered**: `CustomScrollView` with `SliverToBoxAdapter` + `SliverList` - same
  effect, more code.

## R6 - "Go to artist" on the album page (FR-009)

- **Decision**: The album app bar becomes Play all, Star, ⋮ with the menu holding Add to playlist and Go
  to artist (the latter only when an artist id is known).
- **Rationale**: Title + four icons crowds a phone app bar; this keeps the same "less frequent actions
  in ⋮" rule as the track rows.
- **Alternatives considered**: a tappable artist name in the header info line - less discoverable, and
  the spec's ask names an option/menu.

## R7 - "Go to folder" opens one level; back leaves the page

- **Decision**: "Go to folder" pushes `FolderDetailView(directoryId: track.parent)`. Its in-page level
  stack starts at that folder, so the system back leaves the page (FR-006); there is no "up to parent
  folder" control, and the track is not highlighted in the folder.
- **Rationale**: Album-sized folders are short, and stepping up is browsing the Folders tab already
  offers. Both are cheap to add later if wanted. The spec's edge case and FR-005 are worded to match.
- **Alternatives considered**: seeding the level stack with all ancestors (one `getMusicDirectory` call
  per level) - more requests and code for an unrequested feature.

## R8 - Playlists becomes a tab (FR-012 - FR-014)

- **Decision**: `MusicPlaylistsView` loses its own `Scaffold`/`AppBar` and becomes the tab body placed
  second in `MusicView`'s `TabBar`/`TabBarView` (`length: 7`). "New playlist" moves from the app-bar
  action to the first row of the list (add icon, "New playlist"), also shown above the "No playlists"
  text. The app-bar Playlists button is removed. The tab does not keep itself alive, so it reloads the
  list each time it is shown (counts stay current after adding tracks elsewhere).
- **Rationale**: Reuses the whole screen; only its shell changes. No other code refers to tab indices.
- **Alternatives considered**: a FAB on the Music page shown only on the Playlists tab - needs tab-index
  listening in `MusicView`.

## R9 - Verification

- **Decision**: Widget tests in the existing `test/music/*_test.dart` files with their existing fakes
  (`_FakeSubsonicClient`, recorded clients), plus the constitution's Flutter gates: `flutter analyze`
  zero issues and `flutter build web --release --base-href=/app/`. No `android/` change, so no APK gate.
- **Rationale**: The change is app-only UI; the server contracts are unchanged, so no integration test
  across a boundary is added (constitution IV covers boundary-crossing behaviour only).
