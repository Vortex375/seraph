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
