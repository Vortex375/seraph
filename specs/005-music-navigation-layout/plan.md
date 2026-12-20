# Implementation Plan: Music Navigation & Layout

**Branch**: `claude/music-app-nav-layout-07c6a0` | **Date**: 2026-12-20 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/005-music-navigation-layout/spec.md`

## Summary

Add "Go to album" / "Go to folder" to every track row and "Go to artist" to the album page, behind a
shared three-dot menu so phone-width rows stay readable; make the album header part of the scrolling
track list; and move Subsonic Playlists from an app-bar button to a tab after Starred. App-only: the
server already returns each track's album id and parent directory id and each album's artist id
([research.md](research.md) R1). UI surface: [contracts/music-ui.md](contracts/music-ui.md).

## Technical Context

**Language/Version**: Dart `>=3.4.3 <4.0.0` (Flutter)

**Primary Dependencies**: Flutter Material (`PopupMenuButton`, `TabBar`), GetX (already used for the
registered `SubsonicClient`); no new dependency

**Storage**: N/A (no persisted state)

**Testing**: `flutter test` widget tests in `app/seraph_app/test/music/` with the existing fake Subsonic
clients

**Target Platform**: Seraph Flutter app - web build (`/app/`) and Android

**Project Type**: mobile/web app (Flutter), one module

**Performance Goals**: no extra requests: a navigation action makes exactly the one request the target
page already makes on open

**Constraints**: phone width 360 logical px: at most three inline action buttons per track row (FR-008);
deep-link routes unchanged (FR-015)

**Scale/Scope**: 3 source files (`music_detail_views.dart`, `music_view.dart`,
`music_playlists_view.dart`) and their tests

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Status | Notes |
|-----------|--------|-------|
| I. User data never lost | Pass | Read-only navigation and layout. Playlist create/delete keep their existing confirmation flows. |
| II. Service boundaries over NATS | Pass | No backend, NATS or Avro change. |
| III. Build gates (non-negotiable) | Planned | `flutter analyze` zero issues + `flutter build web --release --base-href=/app/`; nothing under `android/`, so no APK build. Skipped tests are reported as skipped. |
| IV. Real dependencies in integration tests | Pass (N/A) | No boundary-crossing behaviour changes; widget tests with the existing client fakes cover the UI. |
| V. Simplicity, localized change | Pass | Changes stay in `app/seraph_app/lib/src/music/`. One shared menu widget replaces five per-screen copies; page-open helpers move next to the pages (no new abstraction layer); built-in `PopupMenuButton`, no dependency. |
| Domain terms (`CONTEXT.md`) | Pass | Uses Track, Music Folder, Subsonic Playlist. "Folder" in the UI means a directory inside a Music Folder, as the existing Folders tab already does; no new term. |

**Post-design re-check**: Pass - the Phase 1 design adds no services, storage, dependencies or
abstractions beyond the one shared widget noted above.

## Project Structure

### Documentation (this feature)

```text
specs/005-music-navigation-layout/
├── plan.md              # This file
├── research.md          # Phase 0: decisions R1-R9
├── data-model.md        # Phase 1: fields used (no new data)
├── quickstart.md        # Phase 1: gates + manual scenarios
├── contracts/
│   └── music-ui.md      # Phase 1: menus, tabs, album page contract
├── checklists/
│   └── requirements.md  # spec quality checklist
└── tasks.md             # Phase 2 (/speckit-tasks; not created here)
```

### Source Code (repository root)

```text
app/seraph_app/
├── lib/src/music/
│   ├── music_detail_views.dart    # TrackMenuButton; openMusicAlbum/Folder/Artist; album header in
│   │                              #   the scroll list; album app-bar ⋮ with Go to artist; menus on
│   │                              #   album and folder track rows
│   ├── music_view.dart            # Playlists tab (7 tabs), app-bar button removed; menu on search and
│   │                              #   Starred track rows; _openAlbum/_openArtist delegate to helpers
│   └── music_playlists_view.dart  # MusicPlaylistsView as a Scaffold-less tab body with a "New
│                                  #   playlist" row; menu on playlist entries
└── test/music/
    ├── music_detail_views_test.dart   # menus, go-to navigation, header scroll + highlight, go to artist
    ├── music_view_test.dart           # tab order, no Playlists button, search/Starred menus
    └── music_playlists_view_test.dart # tab body + New playlist row; entry menu
```

**Structure Decision**: Single Flutter module; all changes inside `app/seraph_app/lib/src/music/` and
the matching tests. Existing tests that tap the inline "Add to playlist" on track rows or the album app
bar, or the "Playlists" app-bar tooltip, are updated to go through the ⋮ menu / the tab.

## Implementation Notes (for /speckit-tasks)

Ordered by dependency; see research.md for the why.

1. `music_detail_views.dart`: add `openMusicAlbum`, `openMusicFolder`, `openMusicArtist` (R4) and
   `TrackMenuButton` (R2). Point `music_view.dart`'s `_openAlbum`/`_openArtist` at the helpers.
2. Track rows per the R3 table: album page, folder page, playlist entries, search/Starred rows.
3. Album page: header as list item 0 with header-height-aware highlight scroll (R5); app-bar ⋮ with
   Add to playlist + Go to artist (R6).
4. Playlists tab (R8): strip the Scaffold from `MusicPlaylistsView`, add the "New playlist" row, insert
   the tab second, drop the app-bar button, `length: 7`.
5. Tests per file above, then the gates in [quickstart.md](quickstart.md).

Stories 1+2 ship together (menu + navigation); 3, 4 and 5 are independent of each other and of 1+2
except that 3 reuses the open helpers from step 1.

## Complexity Tracking

No constitution violations to justify.
