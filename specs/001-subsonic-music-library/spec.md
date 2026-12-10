# Feature Specification: Subsonic Music Library

**Feature Branch**: `001-subsonic-music-library`

**Created**: 2026-12-09

**Status**: Draft

**Input**: User description: "I want to add the actual subsonic support. Subsonic is for Music what Gallery
mode is for photos. Just like gallery mode, the user will select certain folders which are then scanned for
music files and indexed. It follows all the same rules for spaces etc. There is no upload feature and no sync
pairs - Music folders must be on Seraph already. Music file metadata is extracted with the existing metadata
service and stored on MongoDB. A new microservice will handle this. On the API level we should support the
full subsonic protocol. There is a Go implementation `sentriz/gonic` available on GitHub that we could use -
either as an actual module / dependency or as reference for the implementation. We should also extend
seraph-app with music browser functionality. This will add a new page (like gallery and file browser). The
music browser must offer functionality for browsing by metadata, file structure and for searching. It must
integrate with the existing media player functionality. The media player may be extended to support the
subsonic streaming endpoints."

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Build a music library from folders already in Seraph (Priority: P1)

A user picks one or more folders in their Spaces that hold music, the same way they pick Gallery Source
Folders today. Seraph finds every music file under them, reads its tags (title, artist, album, album
artist, genre, year, track and disc number, duration, cover art) and keeps the library current as files
are added, changed, moved or deleted, without the user doing anything further.

**Why this priority**: Every other story reads from this library. Without it there is nothing to browse,
search or stream.

**Independent Test**: Add a folder containing tagged music as a Music Folder, wait for the scan to finish,
and check through Seraph's own API that every track is listed with correct tags; then add, retag and delete
a file and check the library follows.

**Acceptance Scenarios**:

1. **Given** a user with access to a Space containing 500 tagged tracks, **When** they add that folder as a
   Music Folder, **Then** all 500 tracks appear in their library with the tags stored in the files, grouped
   into the right artists and albums.
2. **Given** an indexed Music Folder, **When** a track is added, retagged or deleted through WebDAV or
   directly on the underlying storage, **Then** the library reflects the change without a manual rescan.
3. **Given** two users who each added different Music Folders, **When** either looks at their library,
   **Then** they see only tracks from their own Music Folders.
4. **Given** a user whose access to a Space is revoked, **When** they next use their library, **Then** tracks
   from that Space are no longer visible or playable to them.
5. **Given** a Music Folder, **When** the user removes it, **Then** its tracks disappear from their library
   and no file in Seraph is changed or deleted.

---

### User Story 2 - Listen with any Subsonic-compatible client (Priority: P3)

A user creates an API key in the Seraph app, points an existing OpenSubsonic client (on phone, desktop or
web) at Seraph with it, and browses, searches, streams and downloads their library, manages playlists,
stars and rates tracks, and has their plays recorded, exactly as with any other Subsonic server.

**Why this priority**: It opens Seraph's music to the whole ecosystem of existing Subsonic apps, cars and
devices. In milestone 1 the API is built to the standard and used by the Seraph app (Story 3), but
testing with third-party clients waits for a later milestone.

**Independent Test**: In milestone 1, make protocol-level requests with an API key to an instance with an
indexed library: browse by artist, album and folder, search, stream with a byte range, star, rate, create
a playlist and scrobble. Check each response against the published Subsonic/OpenSubsonic definitions in
XML and JSON. In a later milestone, repeat the same flows from real third-party clients.

**Acceptance Scenarios**:

1. **Given** a user with an indexed library and a Subsonic API key created in the Seraph app, **When** they
   add Seraph as a server in a Subsonic client with that key, **Then** the client connects and lists their
   artists, albums and folders.
2. **Given** a client configured with a username and password instead of an API key, **When** it connects,
   **Then** it is refused with the protocol's authentication error.
3. **Given** a connected client, **When** the user revokes its API key in the Seraph app, **Then** the
   client's next request is refused.
4. **Given** a connected client, **When** the user plays a track and seeks within it, **Then** playback
   starts and seeking works without first downloading the whole file.
5. **Given** a connected client, **When** the user creates a playlist, stars an album or rates a track,
   **Then** the change is visible from another client and from the Seraph app.
6. **Given** a client requesting a track or cover art outside the user's Music Folders, **When** the request
   is made, **Then** it is refused with the protocol's "not found" or "not authorized" error and no data is
   returned.
7. **Given** a client calling an operation Seraph does not support, such as podcasts or
   internet radio, **When** the call is made, **Then** it
   receives a well-formed protocol error rather than a crash, timeout or malformed response.

---

### User Story 3 - Browse and play music in the Seraph app (Priority: P1)

From a new Music page in the Seraph app, alongside the gallery and file browser, the user browses their
library by artist, album, genre and year, browses it by folder structure, searches it, and plays tracks,
albums or folders through the app's existing media player, queue and history.

**Why this priority**: Milestone 1 focuses on the Seraph app. It gives users music without installing
anything else and is the first client of Seraph's Subsonic API.

**Independent Test**: With an indexed library, open the Music page, find an album by browsing, by folder and
by search, play it, and check that it runs in the existing player with queue, background playback and
history.

**Acceptance Scenarios**:

1. **Given** an indexed library, **When** the user opens the Music page, **Then** they can switch between
   browsing by artists, albums, genres and folders.
2. **Given** the Music page, **When** the user types part of a track, album or artist name, **Then**
   matching artists, albums and tracks are listed as they type.
3. **Given** an album or folder, **When** the user plays it, **Then** its tracks are queued in order in the
   existing media player, with cover art and tags shown, and plays appear in the player history.
4. **Given** a track playing from the Music page, **When** the app is sent to the background or the screen
   locks, **Then** playback continues and is controllable from system media controls, as it is today.
5. **Given** a user with no Music Folders, **When** they open the Music page, **Then** they are guided to
   choose one.

---

### User Story 4 - Manage Music Folders and see indexing progress (Priority: P2)

The user adds and removes Music Folders from the app, sees how many tracks each holds, and can see that a
scan is running and how far it has got; they can trigger a rescan of a folder.

**Why this priority**: App users can't build a library without it: choosing folders in the app is how
milestone 1 users start, so it follows directly after the library and the Music page. Its folder add/remove
can be exercised through the API first, which is why it isn't P1.

**Independent Test**: Add a large folder from the app, watch progress advance to completion, trigger a
rescan, then remove the folder.

**Acceptance Scenarios**:

1. **Given** the Music Folders screen, **When** the user adds a folder via the existing folder picker,
   **Then** it is listed and indexing starts.
2. **Given** a running scan, **When** the user views it, **Then** they see progress through Seraph's
   existing background-job reporting.
3. **Given** a folder that is a sub-folder of an existing Music Folder, **When** the user adds it, **Then**
   no track is listed twice.

---

### Edge Cases

- A file with missing or partial tags: it still appears, using its file name as title and grouped under an
  "Unknown Artist" / "Unknown Album".
- Tags with several artists, or an album artist differing from track artists (compilations): the album is
  grouped under its album artist, and compilations are not split into one album per track artist.
- The same album spread across two folders, or two different albums with the same name by different
  artists: they are kept as separate albums when the album artist differs.
- Non-music files (playlists, cue sheets, images, text) in a Music Folder: ignored, except folder images,
  which may serve as album cover art when no picture is embedded.
- A corrupt or unreadable music file: skipped and reported, never blocking the rest of the scan.
- A file moved within a Music Folder: it keeps its stars, ratings, play counts and playlist entries.
- A file that disappears while it is being streamed: the stream ends with an error, without affecting other
  playback.
- A Space re-pointed by an administrator to another File Provider: the library follows the Space, as Gallery
  Mode does.
- A very large library (100,000+ tracks): browsing and search stay responsive.
- A track in a playlist that is later deleted or whose folder is removed: it drops out of the playlist as
  seen by clients; the rest of the playlist is unchanged.

## Clarifications

### Session 2026-12-09

- Q: How do third-party Subsonic clients sign in? → A: Only with per-user OpenSubsonic API keys. The Seraph
  app needs no API key: Seraph's existing authentication modes also work on the Subsonic endpoints.
- Q: What does "full protocol" cover? → A: Only the operations in FR-011; podcasts, internet radio,
  jukebox, chat, shares and user administration return the protocol's error.
- Q: Should the server transcode? → A: Yes eventually, but deferred; it is added later as an optional
  feature. Until then streams are the original file.

## Requirements *(mandatory)*

### Functional Requirements

**Library and indexing**

- **FR-001**: Users MUST be able to add and remove Music Folders, each a folder in one of their Spaces,
  addressed in Space terms exactly like Gallery Source Folders.
- **FR-002**: Music Folders MUST belong to one user; one user's Music Folders, library, playlists, stars,
  ratings and play history MUST NOT be visible to another user.
- **FR-003**: Access to every track, folder and cover image MUST be checked against the user's current Space
  access on each request; losing access to a Space MUST remove its tracks from the user's view.
- **FR-004**: The system MUST index every supported music file under a user's Music Folders, reading tags and
  embedded cover art through Seraph's existing audio metadata service.
- **FR-005**: The library MUST follow file additions, changes, moves and deletions in Music Folders
  automatically, and MUST support a user-triggered rescan of a folder.
- **FR-006**: Indexing MUST be read-only towards the files: it MUST NOT create, modify, move or delete any
  file in Seraph.
- **FR-007**: There MUST be no upload, sync pair or device-to-Seraph transfer in this feature; music MUST
  already be in Seraph.
- **FR-008**: The library MUST group tracks into artists (by album artist, falling back to track artist),
  albums and genres, and MUST also expose the original folder hierarchy.
- **FR-009**: Initial scans and rescans MUST report progress through Seraph's existing background-job
  reporting.

**Subsonic protocol**

- **FR-010**: Seraph MUST expose the library over the Subsonic API (version 1.16.1) and declare the
  OpenSubsonic extensions it implements, so that unmodified third-party clients work against it.
- **FR-011**: Seraph MUST implement the protocol's browsing (by folder and by ID3 tags), album and song
  lists, search, streaming, downloading, cover art, playlists, starring, rating, scrobbling, now-playing,
  bookmarks and play-queue operations, for both XML and JSON responses.
- **FR-012**: Streaming MUST support seeking within a track (byte ranges) without the client downloading the
  whole file first.
- **FR-013**: Third-party Subsonic clients MUST authenticate only with a per-user API key (the OpenSubsonic
  API-key method). The protocol's own username-and-password sign-in, in clear or as a salted hash, MUST be
  refused with the protocol's authentication error. This does not affect FR-013b: Seraph's existing
  sign-in methods are separate from the protocol's password sign-in.
- **FR-013a**: Users MUST be able to create, name, list and revoke their own Subsonic API keys from the Seraph
  app; a revoked key MUST stop working on its next request. Keys MUST be stored so that a leaked database
  does not reveal usable keys, and a key MUST be shown in full only once, when created.
- **FR-013b**: The Subsonic endpoints MUST also accept every authentication mode Seraph already supports
  (browser session, bearer token, app password), so the Seraph app uses them with its existing sign-in and
  never needs an API key.
- **FR-014**: The supported operations are exactly those listed in FR-011. Podcasts, internet radio,
  jukebox, chat, shares and user administration are out of scope; calls to them, and to any other
  unsupported operation, MUST return the protocol's standard error response, never an HTTP error page or
  malformed body.
- **FR-015**: Streaming MUST deliver the original file. A client's request for a lower bit rate or another
  format MUST still succeed by delivering the original file, and the server MUST NOT advertise
  transcoding support. Transcoding is deferred (see Assumptions) and the feature MUST NOT rule out adding it
  later as an optional, per-instance setting.
- **FR-016**: Playlists, stars, ratings, play counts, bookmarks and play queues MUST persist across server
  restarts and MUST survive a rescan or a file move within a Music Folder.

**Seraph app**

- **FR-017**: The app MUST add a Music page reachable from the main navigation, alongside the gallery and file
  browser.
- **FR-018**: The Music page MUST offer browsing by artist, album, genre, year and folder structure.
- **FR-019**: The Music page MUST offer search across track, album and artist names, with results as the
  user types.
- **FR-020**: Playing from the Music page MUST use the existing media player, including its queue, history,
  background playback and system media controls; the player MAY gain support for streaming through the
  Subsonic endpoints.
- **FR-021**: The app MUST let the user add and remove Music Folders using the existing folder picker, and
  show per-folder track counts and scan state.
- **FR-022**: The Music page MUST show cover art for albums and tracks where available.
- **FR-023**: The app MUST let the user star tracks and albums and manage playlists, with changes shared with
  third-party clients.
- **FR-024**: The app MUST offer a screen to create, name, list and revoke Subsonic API keys for
  third-party clients (FR-013a).

### Key Entities

- **Music Folder**: A folder in Seraph whose music files make up a user's library; owned by one user,
  identified by Space and path. Counterpart of a Gallery Source Folder; no device side.
- **Track**: One music file in a Music Folder, with its tags (title, artist, album, album artist, genre,
  year, track/disc number, duration), file format, size and whether it carries cover art.
- **Album**: Tracks sharing an album name and album artist; has a cover image, year and genre.
- **Artist**: A performer grouping albums (by album artist) and tracks.
- **Playlist**: A user's ordered list of tracks, with a name and optional comment.
- **Subsonic API Key**: A secret a user issues to one third-party client, with a name, creation time and
  last-used time; revocable at any time. Never used by the Seraph app itself.
- **Listening state**: Per user and per track: star, rating, play count, last played, bookmark position;
  plus the user's saved play queue.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: Indexing scales with the library: indexing a library ten times larger takes about ten times
  as long, never disproportionately longer. Tracks already indexed can be browsed and played while a scan
  is still running.
- **SC-002**: A file added, retagged or deleted in a Music Folder is reflected in the library without
  manual action, and how quickly does not depend on how large the library already is.
- **SC-003**: Every supported operation's responses, in both XML and JSON, match the published Subsonic
  1.16.1 and OpenSubsonic definitions: element names, types, required fields and error codes. Every
  unsupported operation returns the standard error response.
- **SC-004**: How long playback takes to start does not depend on library size: a track starts as quickly
  in a library of tens of thousands of tracks as in one of a hundred.
- **SC-005**: A library can grow to tens of thousands of tracks, and on to around a hundred thousand,
  without browsing, search or indexing becoming noticeably slower. Browsing and search results arrive in
  pages, and no request has to load the whole library to answer one page.
- **SC-006**: No request from any client returns a track, folder or cover image the user has no Space access
  to (verified by tests against revoked and foreign Spaces).
- **SC-007**: A user can find and start playing a given album from the Music page within three steps, by
  browsing (for example Albums → album → play) or by search (type → result → play).
- **SC-008**: Indexing and rescans change zero files in Seraph.
- **SC-009**: A revoked API key is refused on 100% of requests made after revocation, and username/password
  sign-in is refused on 100% of Subsonic requests.

## Assumptions

- Music Folders mirror Gallery Source Folders: per user, stored in Space terms, following Space re-pointing
  and access revocation; Seraph has no shared household library in this feature.
- Tags and cover art come from the existing audio metadata service; its current fields are enough, and any
  extra fields it needs (for example multiple artists or MusicBrainz IDs) are added there rather than in a
  second tag reader.
- A new backend service owns the music library, as the gallery service owns Gallery Mode, and the library is
  built from the same file-change events.
- Supported formats are those the audio metadata service can read (at least MP3, FLAC, Ogg Vorbis, Opus,
  AAC/M4A, WAV).
- `sentriz/gonic` (GPL-3.0, compatible with Seraph's AGPL-3.0) may be reused or used as a reference; that
  choice belongs to planning, not to this spec.
- Folder images such as `cover.jpg` or `folder.jpg` are used as album art when no picture is embedded.
- The Seraph app is the only first-party client changed; the Angular web app gets no music page in this
  feature.
- Milestone 1 delivers the library, the Subsonic API built to the standard, and the Seraph app's Music
  page. Checking compatibility with real third-party clients (connecting, browsing, playback, playlists,
  stars and scrobbling across Android, iOS and desktop or web clients) is a later milestone, and so is
  fixing any client-specific quirks it finds.
- Third-party clients must support the OpenSubsonic API-key method; clients that can only sign in with a
  username and password are not supported, by decision, because Seraph does not store readable passwords.
- Transcoding (lower bit rates, other formats) is wanted but deferred to a follow-up feature, where it
  becomes an optional per-instance setting. Until then every stream is the original file.
- Scrobbling to external services (Last.fm, ListenBrainz) is out of scope; plays are only recorded in
  Seraph.
