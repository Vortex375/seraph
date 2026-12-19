# Feature Specification: Recent Playlist Actions

**Feature Branch**: `december-feature-enhancements`

**Created**: 2026-12-19

**Status**: Draft

**Input**: User description: "I want to make enhancements to the \"recent playlists\" feature: when tapping a recent playlist it shows the \"play\" and \"add to queue\" buttons, but the individual tracks are not tappable. I want to keep those buttons but also make it so you can tap on each track to play it directly. The tapped track starts playing from the beginning (no position resume like when you press play). From the recent playlists screen and from the queue drawer in the player, I want to be able to save the playlist as a subsonic playlist."

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Play a recent playlist from a chosen track (Priority: P1)

A listener opens Recent playlists, expands an entry (the current one or an archived one) and taps one of
its tracks. The whole playlist becomes the playing queue, the tapped track starts playing from its
beginning, and the rest of the playlist follows it in order. The existing Play and Add to queue buttons
stay as they are.

**Why this priority**: It removes the most common friction on the screen: today the listener can only
resume where the playlist left off, then skip manually to the track they wanted.

**Independent Test**: Expand any recent playlist, tap its third track, and confirm the player shows that
track playing from 0:00 with the playlist's other tracks in the queue around it.

**Acceptance Scenarios**:

1. **Given** an archived playlist that was last stopped in track 2 at 1:30, **When** the listener taps
   track 5 in its expanded list, **Then** track 5 plays from 0:00, the queue holds the playlist's tracks
   in their stored order, and track 5 is the current item.
2. **Given** an archived playlist, **When** the listener taps one of its tracks, **Then** that playlist
   becomes the current recent playlist, exactly as when pressing Play.
3. **Given** the current playlist, **When** the listener taps one of its tracks, **Then** playback jumps
   to that track from 0:00 and no new recent-playlist entry is created.
4. **Given** an expanded recent playlist, **When** the listener presses Play, **Then** playback still
   resumes at the stored track and position (unchanged behaviour).
5. **Given** an expanded recent playlist, **When** the listener presses Add to queue, **Then** its tracks
   are still appended to the queue (unchanged behaviour).

---

### User Story 2 - Save a recent playlist as a music-library playlist (Priority: P2)

From Recent playlists, the listener chooses to save an entry (current or archived) as a playlist in
their music library, so it shows up next to their other playlists in the Music section and in any other
Subsonic client they use.

**Why this priority**: Recent playlists are temporary (the archive is capped and entries can be swiped
away); saving keeps a good mix permanently. It is second because it needs the music library, while
Story 1 works for any audio.

**Independent Test**: Save a recent playlist under a new name, open Music → Playlists and confirm a
playlist with that name exists and holds the same tracks in the same order.

**Acceptance Scenarios**:

1. **Given** an expanded recent playlist whose tracks are all in the music library, **When** the listener
   chooses Save as playlist and enters a name, **Then** a new library playlist with that name is created
   holding every track in the stored order, and a confirmation names the playlist.
2. **Given** the save action, **When** the name prompt opens, **Then** it is prefilled with the recent
   playlist's label and the listener can edit it.
3. **Given** the save action, **When** the listener picks an existing library playlist instead of a new
   name, **Then** the tracks are appended to that playlist and its existing tracks are kept.
4. **Given** the name prompt, **When** the listener cancels, **Then** nothing is created.

---

### User Story 3 - Save the playing queue as a music-library playlist (Priority: P3)

In the player's queue drawer, the listener chooses to save the current queue as a library playlist,
with the same choices as Story 2.

**Why this priority**: Same value as Story 2 from the place the listener is while listening; it reuses
Story 2's save flow, so it comes after it.

**Independent Test**: Build a queue, open the queue drawer, save it under a new name, and confirm the
library playlist holds the queue's tracks in queue order.

**Acceptance Scenarios**:

1. **Given** a non-empty queue, **When** the listener chooses Save as playlist in the queue drawer and
   enters a name, **Then** a library playlist with the queue's tracks in queue order is created.
2. **Given** a queue the listener has reordered or trimmed, **When** they save it, **Then** the saved
   playlist matches the queue as shown, not the order it was originally started in.
3. **Given** an empty queue, **When** the listener opens the queue drawer, **Then** the save action is
   not available.
4. **Given** a save in progress, **When** it finishes, **Then** playback has not been interrupted.

---

### Edge Cases

- A recent playlist or queue contains tracks that are not in the music library (for example audio
  played from the file browser in a space the library does not index, or a file not yet indexed): the
  tracks that are in the library are saved, the rest are skipped, and the confirmation says how many
  were skipped.
- None of the tracks are in the music library: no playlist is created, and the listener is told why.
- A track file was moved or deleted since the playlist was recorded: tapping it behaves like playing
  any unavailable file today (the player reports the error); saving treats it as not in the library.
- The same track appears more than once: it is saved as many times as it appears, in place.
- The server is unreachable or rejects the request: the listener sees an error, nothing is reported as
  saved, and a playlist created before the failure is not left half-filled without telling the listener.
- The listener enters an empty name: the save cannot be confirmed until a name is given.
- A library playlist with the same name already exists and the listener chose "new": a second playlist
  with that name is created (library playlists may share names), the existing one is not touched.
- Very long playlists (hundreds of tracks): the save completes and preserves order.

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: Each track row of an expanded recent playlist MUST be tappable.
- **FR-002**: Tapping a track MUST make that recent playlist's tracks the playing queue, in their stored
  order, with the tapped track as the current item, and start playing it from its beginning.
- **FR-003**: Tapping a track of an archived recent playlist MUST promote that playlist to current, the
  same way Play does.
- **FR-004**: The Play and Add to queue buttons MUST keep their current behaviour, including Play's
  resume of the stored track and position.
- **FR-005**: The Recent playlists screen MUST offer a Save as playlist action for every entry, current
  and archived.
- **FR-006**: The player's queue drawer MUST offer a Save as playlist action whenever the queue is not
  empty.
- **FR-007**: Save as playlist MUST let the listener either create a new library playlist under a name
  they enter (prefilled with the recent playlist's label where there is one) or append to one of their
  existing library playlists.
- **FR-008**: A saved playlist MUST contain the source's tracks that exist in the music library, in the
  source's order, duplicates included.
- **FR-009**: Tracks that cannot be matched to the music library MUST be skipped, and the confirmation
  MUST state how many were skipped; if none match, no playlist MUST be created and the listener MUST be
  told why.
- **FR-010**: On failure the listener MUST see an error message, and the app MUST NOT report success.
- **FR-011**: Saving MUST NOT change the queue, the playback position, or the recent-playlists list.
- **FR-012**: The saved playlist MUST be visible in the Music section's playlists and to other clients of
  the same music library.

### Key Entities

- **Recent playlist**: an ordered list of track file locations with a stored current track and position
  and a last-played time; one is current, the rest form a capped archive.
- **Queue**: the player's current ordered list of tracks, possibly edited (reordered, items removed)
  since it was started.
- **Library playlist**: a named, ordered list of music-library songs owned by the listener, shared with
  every client of the music library.
- **Music-library song**: a track the library has indexed; a recent-playlist or queue track maps to at
  most one song by its file location.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: A listener starts any track of a recent playlist with 2 taps from the Recent playlists
  screen (expand, tap track), down from expand + Play + one skip per preceding track.
- **SC-002**: 100% of tapped tracks start at 0:00, whatever position the recent playlist was stored at.
- **SC-003**: A listener saves a recent playlist or the queue as a library playlist in under 30 seconds,
  including typing a name.
- **SC-004**: A saved playlist's track order matches its source for 100% of matched tracks, for
  playlists of at least 500 tracks.
- **SC-005**: Every save either reports success with the skipped-track count or reports an error; no
  save ends silently.

## Assumptions

- The tracks in recent playlists and the queue are stored as file locations, so saving needs each one
  matched to a music-library song; tracks played from the file browser outside the library's indexed
  spaces will not match, and skipping them (FR-009) is acceptable.
- Tapping a track plays the whole recent playlist from that track rather than the single track alone,
  mirroring how tapping a track in an album or library playlist works.
- The save flow reuses the existing "Add to playlist" choice (existing playlist or New playlist…) the
  Music section already offers for songs and albums.
- The recent playlist's label (the one already shown on the Recent playlists screen) is a sensible
  default name; the queue has no label, so its name prompt starts empty.
- The music library is reachable with the listener's existing sign-in; no new permissions are needed.
- The server already supports creating and appending to playlists; matching a track's file location to a
  library song needs a small server addition (see plan).
