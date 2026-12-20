# Quickstart: Validate Music Navigation & Layout

## Prerequisites

- Flutter SDK at `/home/vortex/Development/flutter/flutter/bin` (not on `PATH` by default).
- For the manual run: the dev stack (`docker compose -f docker-compose.dev.yml up -d`) with at least one
  Music Folder indexed that holds albums with more tracks than fit on a phone screen.

```bash
export PATH="/home/vortex/Development/flutter/flutter/bin:$PATH"
cd app/seraph_app && flutter pub get
```

## Automated gates (constitution III)

```bash
flutter analyze
```

Expected: `No issues found!` (zero issues, not just zero errors).

```bash
flutter test test/music/
```

Expected: all pass, including new tests for the track menu, album header scrolling, "Go to artist" and
the Playlists tab (contract: [contracts/music-ui.md](contracts/music-ui.md)).

```bash
flutter build web --release --base-href=/app/
```

Expected: build succeeds. No `android/` files change, so no APK build is required.

## Manual scenarios (phone width, ~360 px)

1. **Track → album** (US1): Music → search a track title → ⋮ on a track → Go to album. The album opens
   with that track highlighted and in view. Back returns to the same search results.
2. **Track → folder** (US1): same search → ⋮ → Go to folder. The folder holding the file opens and lists
   the track. Back returns to the search.
3. **Menus per page** (US1/US2): on an album page a track's ⋮ shows Add to playlist and Go to folder but
   not Go to album; on a folder page it shows Go to album but not Go to folder. Titles stay readable.
4. **Album → artist** (US3): on an album page, app-bar ⋮ → Go to artist opens the artist's albums.
5. **Header scroll** (US4): open a long album and scroll; the cover and info line leave the screen, the
   app bar stays.
6. **Playlists tab** (US5): the tab row reads Starred, Playlists, Artists, …; Playlists lists, creates
   (New playlist row), opens and deletes playlists; the app bar has no Playlists button.
7. **Deep links unchanged** (FR-015): open the `/music/album?id=<albumId>&track=<trackId>` route - the
   album opens with the track highlighted even though the header is now part of the scroll.

## Scenario results — WP04 run (2026-12-20)

**No manual click-through was performed.** The dev stack on this machine is reachable only through the
api-gateway's OIDC login, and — per the SC-003 gap decision (D001) — this verification environment has no
indexed Music Folder with server data to browse, so the preconditions above cannot be met here. Instead,
each scenario was verified against the widget tests that cover it (all in `app/seraph_app/test/music/`,
all passing in the WP04 full-suite run: 706/706, music module 120/120).

| # | Scenario | Verified by (widget tests) | Result |
|---|----------|---------------------------|--------|
| 1 | Track → album, highlighted, back to search | `music_view_test.dart`: *"a search result track goes to its album highlighted, and back returns to the same results"*; `music_routes_test.dart`: *"/music/album?id=&track= highlights and scrolls to the track"* | pass |
| 2 | Track → folder | `music_view_test.dart`: *"a Starred track goes to the folder holding its file"*; `music_detail_views_test.dart`: TrackMenuButton *"shows every item when every flag and field is present"* (both items offered when the track has album and parent) | pass |
| 3 | Menus per page, readable titles | `music_detail_views_test.dart`: *"album row menu offers Go to folder only and opens the folder"*, *"folder row menu offers Go to album only and opens the album with the track highlighted"*, *"\"Go to album\" hides when showGoToAlbum is false"*, *"\"Go to folder\" hides when showGoToFolder is false"*, *"at 360 px an album track row has exactly three trailing buttons and a 25-character title is not ellipsized"* | pass |
| 4 | Album → artist | `music_detail_views_test.dart`, group *Album app-bar menu (US3)*: menu holds "Add to playlist" and "Go to artist"; "Go to artist" opens the artist page (artistId and artists[] fallback); item absent without an artist id | pass |
| 5 | Header scroll | `music_detail_views_test.dart`: *"dragging scrolls the header away while the app bar stays"*; quantitative check *"SC-003: at 360 px, scrolling past the header reveals at least 50% more track rows"* (40-track album, widget-test measurement per D001; the production measurement on a real dev stack remains not verified) | pass |
| 6 | Playlists tab | `music_view_test.dart`: *"the Playlists tab lists playlists and the app bar has no playlists button"* (order Starred, Playlists, Artists, …; Starred initial; no app-bar Playlists button; New playlist row); `music_playlists_view_test.dart`: list (*"renders the playlists of the getPlaylists response"*), create (*"creating through the dialog calls createPlaylist and refreshes the list"*), open (*"renders the entries of the getPlaylist response"*), delete (*"deleting only happens after confirmation"*, *"deleting the playlist only happens after confirmation and pops back"*) | pass |
| 7 | Deep links unchanged | `music_routes_test.dart`: *"/music/album?id= opens the album"*, *"/music/album?id=&track= highlights and scrolls to the track"*, *"/music/playlist?id= opens the playlist"*, back-navigation tests (*"back from a directly opened album/playlist goes to /music"*, *"back from an album opened under /music pops to /music"*) | pass |

Automated gates at the same run: `flutter analyze` — `No issues found!`; `flutter test` — 706/706 passed;
`flutter build web --release --base-href=/app/` — build succeeded; `git diff --stat main --
app/seraph_app/android` — empty (no APK build needed).
