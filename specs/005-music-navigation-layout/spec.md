# Feature Specification: Music Navigation & Layout

**Feature Branch**: `claude/music-app-nav-layout-07c6a0`

**Created**: 2026-12-20

**Status**: Draft

**Input**: User description: "I need additional features in the Music app: when viewing a track (e.g. in the search results, Albums) I should have the option to \"go to Album\" or \"go to Folder\" (\"go to Album\" is of course not shown on the Album page); when viewing an Album I should have a \"go to Artist\" option; these navigation options can resp. should go into an overflow (three-dot) menu if there is no space otherwise. Since there are already \"add to playlist\" and \"enqueue\" actions on tracks, this is likely necessary; when viewing an Album the header that shows the cover art and name is taking up a lot of space. It can stay as-is, but it should scroll with the view. Right now only the track list scrolls while the header is fixed in place and occupies screen estate; \"Playlists\" should be a tab, next to \"Starred\" instead of being hidden away behind a button in the nav bar."

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Jump from a track to its album or folder (Priority: P1)

A listener finds a track somewhere in the Music app (search results, Starred tracks, an album, a
folder, a Subsonic Playlist) and wants to see where it belongs. From the track's row they open a
three-dot menu and pick "Go to album" to open the album the track is on, or "Go to folder" to open
the folder that holds the track's file.

**Why this priority**: It is the main ask and the biggest gap: today a track found by search or in a
playlist is a dead end, and reaching its album or folder means searching or browsing again by hand.

**Independent Test**: Search for a track, open its menu, choose "Go to album" and confirm its album
page opens with the track marked; go back, choose "Go to folder" and confirm the folder holding the
track opens.

**Acceptance Scenarios**:

1. **Given** a track in the search results, **When** the listener opens its menu and picks "Go to
   album", **Then** that track's album page opens with the track highlighted and scrolled into view.
2. **Given** a track in the search results, **When** the listener picks "Go to folder", **Then** the
   folder containing the track's file opens, listing the track among its siblings.
3. **Given** the listener has gone to an album or folder from a track, **When** they press back,
   **Then** they return to the screen they came from, in the state they left it (same search, same
   scroll position).
4. **Given** a track row on an album page, **When** the listener opens its menu, **Then** "Go to
   folder" is offered and "Go to album" is not.
5. **Given** a track row in a folder view, **When** the listener opens its menu, **Then** "Go to
   album" is offered and "Go to folder" is not.
6. **Given** a track that the server reports with no album, **When** the listener opens its menu,
   **Then** "Go to album" is not offered (and likewise "Go to folder" for a track with no containing
   folder).

---

### User Story 2 - Track actions fit on a phone-width row (Priority: P1)

Track rows already carry Star, Add to playlist and Play next. Adding navigation must not crowd the row:
the less frequent actions live in a three-dot overflow menu, so title and artist stay readable on a
phone.

**Why this priority**: Story 1 cannot ship without it; adding two more icons inline would squeeze the
title out on a phone.

**Independent Test**: On a phone-width screen, open an album and a search result list; confirm every
track row shows its title readably, has a three-dot menu, and that every action the row had before is
still reachable.

**Acceptance Scenarios**:

1. **Given** a track row on an album, folder or Subsonic Playlist page, **When** the listener looks at
   it, **Then** Star and Play next stay inline, and a three-dot button opens a menu holding Add to
   playlist and the navigation actions that apply.
2. **Given** a track row in search results or the Starred tab, **When** the listener opens its
   three-dot menu, **Then** it offers Play next, Add to playlist, Go to album and Go to folder; tapping
   the row itself still plays the track as today.
3. **Given** a track row in a Subsonic Playlist, **When** the listener uses Remove from playlist,
   **Then** it still works as before, whether it stays inline or moves into the menu.
4. **Given** any track row, **When** the listener picks Add to playlist or Play next from the menu,
   **Then** the result is the same as the inline button produced before this change.

---

### User Story 3 - Go from an album to its artist (Priority: P2)

A listener viewing an album wants to see the artist's other albums. A "Go to artist" action on the
album page opens that artist's page.

**Why this priority**: Useful and cheap, but an artist is already reachable from the Artists tab, so it
is less pressing than leaving a track.

**Independent Test**: Open any album that has an artist, use "Go to artist", and confirm the artist page
listing that artist's albums opens; back returns to the album.

**Acceptance Scenarios**:

1. **Given** an album page for an album with a known artist, **When** the listener picks "Go to artist",
   **Then** that artist's page opens.
2. **Given** an album the server reports with no artist, **When** the listener views the album page,
   **Then** "Go to artist" is not offered.
3. **Given** the listener opened the album from that same artist's page, **When** they pick "Go to
   artist", **Then** they reach the artist's page (going back to it rather than stacking a duplicate is
   acceptable).

---

### User Story 4 - Album header scrolls away with the tracks (Priority: P2)

On an album page the cover art and album details currently stay fixed at the top while only the track
list scrolls, leaving little room for tracks on a phone. The header keeps its look but scrolls up and out
of view together with the track list.

**Why this priority**: Pure layout comfort; nothing is unreachable today, it just costs screen space.

**Independent Test**: Open an album with more tracks than fit on screen and scroll down; confirm the
cover and details move up out of view and the track list uses the full height below the app bar.

**Acceptance Scenarios**:

1. **Given** an album page, **When** it first opens, **Then** the cover art and album details look as
   they do today, above the first track.
2. **Given** an album page, **When** the listener scrolls down, **Then** the header scrolls out of view
   with the tracks, and the app bar with its actions stays visible.
3. **Given** an album opened with a track to highlight (from a link or from "Go to album"), **When** the
   page loads, **Then** the highlighted track is still scrolled into view, even when that means the header
   is scrolled away.
4. **Given** an album with no tracks, **When** the page opens, **Then** the header shows and a "No
   tracks" message appears below it.

---

### User Story 5 - Playlists as a tab (Priority: P3)

Subsonic Playlists move from a button in the Music app bar to a "Playlists" tab placed directly after
"Starred", so they are as easy to reach as the other library views.

**Why this priority**: A discoverability improvement; playlists already work and are reachable today.

**Independent Test**: Open Music, confirm the tab row reads Starred, Playlists, Artists, … and that the
Playlists tab lists, creates, opens and deletes playlists as the old screen did; confirm the app bar no
longer has a Playlists button.

**Acceptance Scenarios**:

1. **Given** the Music page, **When** it opens, **Then** the tabs are, in order: Starred, Playlists,
   Artists, Albums, Years, Genres, Folders, and Starred is still the tab selected first.
2. **Given** the Playlists tab, **When** the listener uses it, **Then** they can list, create, open and
   delete Subsonic Playlists exactly as from the former Playlists screen.
3. **Given** the Music page, **When** the listener looks at the app bar, **Then** there is no Playlists
   button; Search and API keys remain.
4. **Given** a deep link to one playlist, **When** it is opened, **Then** the playlist page opens as
   before.

---

### Edge Cases

- A track whose album or containing folder no longer exists on the server: going there shows the page's
  existing "No longer available" or error state, with a way back, not a crash.
- Going to a folder that sits several levels deep inside a Music Folder: the folder view opens at that
  folder, and back returns to where the listener came from. Stepping up to parent folders from there is
  not part of this feature (the Folders tab already browses them).
- Chained navigation (track → album → artist → album → folder …): every step stacks, and back unwinds
  them one at a time.
- Track rows the player shows (the queue and Recent playlists in the player) are outside this feature and
  keep their current actions.
- Searching while on the Playlists tab: the search field and results behave as on any other tab.
- Network failure while opening the target of a navigation action: the target page shows its existing
  error state with Retry.

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: Every track row in the Music app's browsing screens (search results, Starred tab, album
  page, folder view, Subsonic Playlist page) MUST offer a three-dot overflow menu.
- **FR-002**: The track overflow menu MUST offer "Go to album" when the track has an album and the
  current page is not that album's page.
- **FR-003**: The track overflow menu MUST offer "Go to folder" when the track has a containing folder
  and the current page is not that folder.
- **FR-004**: "Go to album" MUST open the album page with the originating track highlighted and scrolled
  into view.
- **FR-005**: "Go to folder" MUST open the folder that holds the track's file, listing that track among
  its contents.
- **FR-006**: Navigation from a track or album MUST push a new page; back MUST return to the originating
  screen in its previous state.
- **FR-007**: Actions that a track row offered before this feature (Star, Add to playlist, Play next,
  Remove from playlist, tap to play) MUST remain available on that row, inline or in the overflow menu.
- **FR-008**: On a phone-width screen (360 logical pixels wide), a track row MUST show no more than three
  inline action buttons, including the overflow button.
- **FR-009**: The album page MUST offer "Go to artist" when the album has an artist, opening that
  artist's page.
- **FR-010**: The album page's header (cover art and album details) MUST scroll together with the track
  list, while the app bar stays in place.
- **FR-011**: The album page MUST keep scrolling a highlighted track into view on open.
- **FR-012**: The Music page MUST show a "Playlists" tab directly after "Starred", with Starred still
  the initially selected tab.
- **FR-013**: The Playlists tab MUST provide everything the former Playlists screen offered (list,
  create, open, delete Subsonic Playlists).
- **FR-014**: The Playlists button MUST be removed from the Music page's app bar.
- **FR-015**: Existing deep links to an album or a playlist MUST keep working unchanged.

### Key Entities

- **Track**: one music file in a Music Folder; carries a reference to its album (when tagged) and to the
  folder holding its file.
- **Album**: a group of tracks; carries a reference to its artist when known.
- **Artist**: groups albums; its page lists them.
- **Folder**: a directory inside a Music Folder, browsable level by level.
- **Subsonic Playlist**: a named list of tracks the user curates on the server.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: From any track in search results, the listener reaches its album or its folder in at most
  2 taps (open menu, pick action).
- **SC-002**: From an album page, the listener reaches its artist's page in at most 2 taps.
- **SC-003**: On a 360-pixel-wide phone screen, an album page shows at least 50% more track rows once
  scrolled past the header than it does today.
- **SC-004**: Subsonic Playlists are reachable from the Music page in 1 tap, with no app-bar button
  needed.
- **SC-005**: No action a track row offered before this feature is lost: each is reachable in at most 2
  taps from the row.
- **SC-006**: On a 360-pixel-wide phone screen, a typical track title (up to 25 characters) is shown
  without truncation on every track row.

## Assumptions

- "Music app" means the Music section of the Seraph Flutter app (phone and web builds).
- Which actions stay inline is a default chosen here: Star and Play next inline (most used), Add to
  playlist and navigation in the menu; Remove from playlist stays inline on the Subsonic Playlist page.
  The planning phase may rebalance this as long as FR-007 and FR-008 hold.
- "Go to folder" means the folder directly holding the track's file, not the top-level Music Folder.
  A folder view is not offered a "Go to folder" for its own tracks.
- Album rows in lists (Albums tab, search results) do not get "Go to artist"; it is offered on the album
  page only, as asked. Adding it to album rows later is a separate change.
- An album with several artists navigates to the single artist the server reports as the album's artist.
- The genre album list and the artist page show albums, not tracks, so they gain no track menu.
- The player's queue and Recent playlists screens are out of scope.
- The album page is the only page whose header changes; artist, folder and playlist pages keep their
  layout.
- The server already returns each track's album and containing folder and each album's artist; no
  server change is needed.
