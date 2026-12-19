# Feature Specification: A More Helpful Chat Agent

**Feature Branch**: `003-helpful-chat-agent`

**Created**: 2026-12-19

**Status**: Draft

**Input**: User description: "As a separate spec I want to also build this feature: we will add the \"agents × gallery-ai\" feature to the chat agent. But I also want to make the Agent more helpful in general: the Agent should get the same file search tool that is available in the file browser, if it doesn't have it already; the Agent should be able to search the music library and recent playlists; the Agent should NOT be able to control the music player directly, but it may include links to albums, tracks, playlists and recent playlists in its results. Clicking them navigates to the corresponding page in the Music app. It should also be able to provide links to other files which opens the file-viewer activity, and it should be able to link to folders, which will open the file browser at that folder. We should fix the file navigation tools the Agent has. It can already list directory contents, but it can not list the top-level file providers / spaces like the file browser can. As such the Agent is unable to walk the directory tree from the top - it can only list a directory if it already knows the provider name and folder name. We should fix that issue resp. streamline the file tools. While we're at it, we should also fix the look & feel of the Agent app. When opening a chat it shows a second navigation bar with a back button beneath the main one. None of the other pages behave that way and it looks awkward. It should behave consistently like the other pages / activities and replace the main nav bar when inside a chat."

Vocabulary: [CONTEXT.md](../../CONTEXT.md) (Space, Music Folder, Track).

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Browse my files from the top (Priority: P1)

A user asks the agent "What's in my Documents space?" or "Find the folder with my tax returns and show me
what's in it". The agent can see which Spaces the user has, walk down from a Space into its folders, and
answer, the same way the user would in the file browser. It no longer needs to be told the exact Space and
folder name first.

**Why this priority**: Today the agent fails at the most basic file question unless the user already knows
the exact location, which makes every other file feature unreliable.

**Independent Test**: In a new chat, ask "Which spaces do I have?" and then "What's in the top folder of
<space>?"; the agent lists them correctly without any path being given.

**Acceptance Scenarios**:

1. **Given** a user with two Spaces, **When** they ask "Which spaces do I have?", **Then** the agent names
   exactly those two Spaces.
2. **Given** a Space with nested folders, **When** the user asks for a file by describing where it is
   ("the invoice in the 2024 folder of my Documents"), **Then** the agent finds it by walking from the
   Space's top level.
3. **Given** a Space the user is not assigned, **When** they ask about it by name, **Then** the agent
   cannot list or read it and says it has no access to such a Space.
4. **Given** a file the user describes by name only, **When** they ask for it, **Then** the agent finds it
   using the same search the file browser uses, which returns the same files and folders for the same words.

---

### User Story 2 - Answers link to the thing they mention (Priority: P1)

When the agent mentions a file, a folder, an album, a track or a playlist, the user can tap it and
land on the matching page: the file viewer for a file, the file browser opened at that folder for a
folder, and the album, track or playlist page in the Music app.

**Why this priority**: An answer the user can't act on is a dead end. Links turn every answer into
navigation, and the music capability depends on them.

**Independent Test**: Ask the agent for a known file, folder and album; tap each link and check it opens
the right page.

**Acceptance Scenarios**:

1. **Given** the agent's answer mentions a file it found, **When** the user taps it, **Then** the file
   opens in the file viewer.
2. **Given** the answer mentions a folder, **When** the user taps it, **Then** the file browser opens at
   that folder.
3. **Given** the answer mentions an album, track or playlist, **When** the user taps it, **Then** the
   Music app opens that album, track or playlist page.
4. **Given** a link to something the user can no longer access or that was deleted since, **When** they
   tap it, **Then** they see a "no longer available" message instead of an error page.
5. **Given** a link, **Then** it only ever points at something a tool returned in this chat, never at a
   location the model made up.

---

### User Story 3 - Ask about my music (Priority: P2)

A user asks "Which Radiohead albums do I have?", "Find the song with 'river' in the title" or "Show me
my road trip playlist". The agent searches the music library and
playlists and answers with links to the albums, tracks and playlists. It never starts, stops or changes
playback: to play something, the user follows the link and presses play there.

**Why this priority**: Valuable, but the Music app already has its own search, so it ranks below
browsing and linking.

**Independent Test**: Ask for an artist's albums, a track by title words and a named playlist; every answer is correct and links to the Music app; the player's state never changes.

**Acceptance Scenarios**:

1. **Given** a library with three albums by an artist, **When** the user asks which albums by that artist
   they have, **Then** the agent lists exactly those three, each linked to its album page.
2. **Given** a track whose title contains "river", **When** the user asks for it, **Then** the agent
   names it with its artist and album and links to it.
3. **Given** a playlist named "Road trip", **When** the user asks for it, **Then** the agent lists its
   tracks and links to the playlist page; asked "which playlists do I have?", it lists all of the user's
   playlists, each linked.
4. **Given** music is playing, **When** the user asks the agent to "play" or "skip" something, **Then** the
   agent says it can't control playback and links to the item instead; playback is unchanged.
5. **Given** a user without any Music Folder, **When** they ask about music, **Then** the agent says they
   have no music library set up.

---

### User Story 4 - The chat looks like the rest of the app (Priority: P3)

When the user opens a chat, the chat's title and its back button take the place of the main navigation
bar, as on every other page that opens on top of a section (for example an album page in Music or a
photo in the Gallery). There is no second bar stacked below the main one.

**Why this priority**: A visible polish issue that doesn't block any task.

**Independent Test**: Open a chat on a phone-sized and a desktop-sized window; exactly one top bar shows,
holding the chat title and back; back returns to the chat list.

**Acceptance Scenarios**:

1. **Given** the chat list, **When** the user opens a chat, **Then** exactly one top bar is shown, with a
   back button and the chat's title.
2. **Given** an open chat, **When** the user presses back (button, system back or browser back), **Then**
   the chat list shows with the main navigation bar.
3. **Given** a chat opened directly by its link, **When** the user presses back, **Then** they land on the
   chat list, not outside the app.
4. **Given** an open chat whose title changes after the first answer, **Then** the top bar shows the new
   title.

### Edge Cases

- A Space or folder with many entries: the agent gets the listing in pages and says when it only looked at
  part of it, instead of silently stopping.
- A folder and a Space with the same name: links and listings always carry which Space they belong to.
- A file's name contains characters that are special in links (spaces, `#`, `?`, `%`, non-Latin letters):
  links still open the right file.
- Links in old chats from before this feature still render as they do today (plain file links).
- A link to an album, track or playlist that was removed since the answer: "no longer available" (US2 scenario 4).
- A music library still being indexed: the agent answers from what is indexed and says indexing is still
  running.
- Asking for music when the user has a Music Folder but no tracks were found in it: the agent says the
  library is empty, not that it doesn't exist.
- The agent is asked to delete, move, rename or upload files: it says it can only look, not change (no new
  write abilities in this spec).

## Requirements *(mandatory)*

### Functional Requirements

**Finding and browsing files**

- **FR-001**: The agent MUST be able to list the Spaces the user is assigned, with the same names the file
  browser shows.
- **FR-002**: The agent MUST be able to list any folder in those Spaces starting from a Space's top level,
  without knowing internal identifiers, so it can walk the tree like the file browser.
- **FR-003**: The agent's file search MUST return the same files and folders the file browser's search
  returns for the same words.
- **FR-004**: The agent's file tools MUST be streamlined into a small set with non-overlapping purposes
  (list Spaces, list a folder, search, look at a file's details, read a file's text); each tool's
  description says when to use it and which tool to use instead.
- **FR-005**: Long folder listings MUST be paged, and the agent MUST be told when a listing is incomplete.
- **FR-006**: The agent MUST NOT see, list, search or read anything outside the user's Spaces.

**Links in answers**

- **FR-007**: Every file, folder, album, track and playlist a tool returns MUST be linkable from the
  agent's answer; links MUST only be created from tool results, never from the model's own text.
- **FR-008**: Tapping a link MUST open: a file in the file viewer; a folder in the file browser at that
  folder; an album, a track or a playlist on its page in the Music app.
- **FR-009**: A link whose target no longer exists or is no longer accessible MUST show a "no longer
  available" message.
- **FR-010**: Links MUST keep working when the chat is reopened later, including on another device of the
  same user.
- **FR-011**: Links in chats created before this feature MUST keep rendering and working as they do today.

**Music**

- **FR-012**: The agent MUST be able to search the user's music library by artist, album and track title,
  and list an artist's albums and an album's tracks.
- **FR-013**: The agent MUST be able to list the user's playlists and look up a playlist's tracks.
  The playlist history kept on a device (recently played queues) is not visible to the agent.
- **FR-014**: The agent MUST NOT be able to start, stop, pause, skip, queue or change anything in the music
  player, or change any playlist, star or rating.
- **FR-015**: Music answers MUST only include music from the user's own Music Folders.

**Chat look & feel**

- **FR-016**: Inside a chat, the chat's own top bar (title, back) MUST replace the main navigation bar; no
  second bar is shown.
- **FR-017**: Back from a chat (button, system back, browser back) MUST return to the chat list, also when
  the chat was opened directly by its link.

### Key Entities

- **Agent Link**: Something an answer points to: its kind (file, folder, album, track, playlist), a
  label, and where it leads. Created only from tool results; stored with the answer so it works when the
  chat is reopened.
- **Space** (existing): the top level the agent can now list.
- **Album / Track / Playlist** (existing, Music): what music links lead to.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: In a new chat, a user can get the contents of any folder at depth 3 by describing its location
  in words, without giving a path, in 9 of 10 attempts.
- **SC-002**: For the same search words, the agent's file search and the file browser's search return the
  same set of files and folders on a test set of 10 searches.
- **SC-003**: 100% of links in agent answers open the right page (file, folder, album, track, playlist) on a test set covering every link kind, on the Android app and the web app.
- **SC-004**: No agent conversation, whatever is asked, changes the music player's state or any playlist,
  star or rating (verified on a test set including direct "play"/"skip"/"add to playlist" requests).
- **SC-005**: A test user assigned to one of two Spaces never sees, through any agent answer or link, a file
  or folder from the other Space.
- **SC-006**: Opening a chat shows exactly one top bar on every supported screen size.

## Assumptions

- The agent stays read-only: no file or music changes (spec input: no player control; no write
  abilities were requested).
- "Same file search as the file browser" refers to the app's global search; the agent's existing
  file search already uses the same server search, but for files only. This spec makes it return
  folders as well, as the file browser's search does.
- The agent's existing document search (indexed document content) is unchanged.
- Music answers cover the Seraph music library (Music Folders). The device's own music, if any, is out of
  scope.
- Links in answers use the existing app pages; no new pages are added except where a Music page can't be
  opened directly yet (then that page gets a direct entry point).
- The web app (Angular) is out of scope; the Flutter app (Android and web) is the chat client.
- English answers; the agent's language behaviour is unchanged.
- Playlists means the user's playlists in the music library. The device-only playlist history (recently
  played queues) is out of scope, because the server can't see it.
- Photo search in the chat is not part of this spec.
