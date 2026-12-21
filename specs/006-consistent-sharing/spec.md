# Feature Specification: Consistent Sharing and Open With

**Feature Branch**: `claude/sharing-external-app-consistency-e762c8`

**Created**: 2026-12-21

**Status**: Draft

**Input**: User description: "I want consistent sharing and \"open with external application\" options across File Browser, Gallery and Music features in the Android and Web app. Each feature must offer the options to share a link, share a file directly or open a file in an external app. The options must be available when viewing a single file (or Photo or Track) and, where applicable on multi-selection of files as well. [...] For Android it might be necessary to set up a local HTTP proxy that handles authentication, to allow other apps to access the files. [...] It might not be possible to create a share link from multiple files (only for a single file or folder). But in that case we should extend the shares feature to support this. Sending files directly will be supported on Android only (i.e. not supported on Web - there you can only open with external app or share link)."

## Terms

- **Share Sheet**: the one drawer the app opens from every Share button. It lists the Share Actions available for
  what the user chose on the current platform.
- **Share Actions**: the three things the Share Sheet offers:
  - **Send**: hand the file content itself to another app on the device (messenger, mail, nearby share).
    Android only.
  - **Share link**: create (or reuse) a Seraph share link that anyone with the link can open without an account.
  - **Open with**: open the file in another app on this device (or, on Web, in a new browser tab).
- **Share link**: an existing Seraph concept today limited to exactly one file or one folder. This feature lets
  one share link cover one or more files and folders (a **multi-item share link** when it covers several). Not to be confused with a *Space*
  (which `CONTEXT.md` says never to call a share) or an SMB share.
- **My Shares**: a new top-level screen listing all of the signed-in user's share links, for viewing, editing and
  revoking them.

## Current State (feasibility findings)

Recorded so the plan starts from facts, not from the request's wording:

- **Open with** exists only in the file viewer, and only works on Web: it opens the raw file address in a new tab,
  authenticated by the browser's session. On Android the button does nothing. Even if it opened the address,
  another app could not read it: the server accepts the app's credentials only from the app itself, so another
  app has no way in. Making it work on Android needs the app to hand the content over itself (a local copy, or a
  local relay that adds the credentials). Both are feasible; nothing of either exists yet.
- **Share link** can be created only from the file browser's list view, per item. Grid view, the file viewer,
  Gallery and Music offer none. The share dialog never shows or copies the resulting link. On Android the share
  requests go out without the user's credentials, so creating a share there likely fails today.
- **Share links cover exactly one file or one folder.** A multi-item share link is not possible today, so the
  shares feature must be extended (FR-016 to FR-020).
- The public share lookup returns the owner's account and the file's internal path to anyone holding the link.
- **Send** does not exist anywhere. Nothing in the app saves server files to the device yet.
- **Bulk selection** exists in the file browser (actions: Play next, Add to queue) and in Gallery (Back up again,
  Free up space, Erase). Neither offers sharing.
- **Gallery Items** may be *Device only*. Those have no Seraph copy, so no share link can point at them, but they
  can be sent or opened from the device copy.
- **No overview of a user's shares exists.** The server can already list a user's own shares, but the app uses
  that list only to mark shared items in the file browser. To edit or revoke a share, the user has to find the
  shared item in the file browser's list view again.
- **Shares carry their creation time** implicitly (in their stored identifier), so existing shares can show a
  creation date too; it is just not exposed today.
- **Music** Tracks are files in a Space, so the same file-based actions apply to them. Subsonic Playlists are
  explicitly not public (spec 001), so a playlist itself is never shared, only its Tracks.

## Clarifications

### Session 2026-12-21

- Q: Which Music surfaces beyond single Tracks get sharing? → A: Albums, shared as a multi-selection of their
  Tracks. No sharing from artists, Subsonic Playlists or the queue.
- Amendment: add a "My Shares" top-level navigation entry that lists all of the user's share links for viewing,
  editing and revoking; creating shares stays out of it (User Story 7).
- Q: Must Open with on Android stream large media, or may it fetch the whole file first? → A: It must stream,
  through a local relay in the app.
- Q: Should a share with one item behave differently from a share with several? → A: No. Every share is a
  list of items, and its link opens a folder that shows each item (file or folder) at the top level. The
  exception is a share of exactly one file, whose link opens that file directly.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Open a file in another app on Android (Priority: P1)

An Android user views a PDF in the file browser, a photo in Gallery, or a Track in Music, taps Share and picks
Open with. Android's app chooser appears. They pick a PDF reader, a photo editor or another music player, and that
app shows the file.

**Why this priority**: The action already appears in the file viewer and silently does nothing on Android. It is a
visible defect, and it is the foundation the other Share Actions reuse on Android.

**Independent Test**: On an Android device, open a PDF, a JPEG and an MP3 from the three features, choose Open
with, and confirm a third-party app displays or plays each one.

**Acceptance Scenarios**:

1. **Given** an Android user viewing a server file in the file viewer, **When** they choose Open with, **Then** the
   system app chooser lists apps that handle that file type, and the chosen app opens the file's content.
2. **Given** an Android user viewing a Synced or Cloud only Gallery Item, **When** they choose Open with, **Then**
   the chosen app opens the full-resolution original, not a thumbnail.
3. **Given** a Device only Gallery Item, **When** they choose Open with, **Then** the device copy is opened, without
   contacting the server.
4. **Given** no installed app handles the file type, **When** they choose Open with, **Then** the app says so
   instead of doing nothing.
5. **Given** a Web user, **When** they choose Open with from any of the three features, **Then** the file opens in a
   new browser tab, as the file viewer does today.

---

### User Story 2 - One Share button, one Share Sheet, everywhere (Priority: P1)

Wherever a single file, Gallery Item or Track is shown, the user finds the same Share button. Tapping it opens the
Share Sheet with Send, Share link and Open with. Actions that do not apply are left out, so the sheet never offers
something that cannot work.

**Why this priority**: Consistency is the core of the request. Today each feature offers a different, partial
subset.

**Independent Test**: Visit the file viewer, the file browser list and grid, the Gallery viewer, a Track's menu
and the now-playing screen on Android and Web. Confirm each has a Share button that opens the same sheet with
the same action order and labels.

**Acceptance Scenarios**:

1. **Given** Android, **When** the user opens the Share Sheet for a server file, **Then** it offers Send, Share
   link and Open with, in that order.
2. **Given** Web, **When** the user opens the Share Sheet, **Then** it offers Share link and Open with, and Send is
   absent.
3. **Given** a Device only Gallery Item, **When** the user opens the Share Sheet, **Then** Share link is shown
   disabled, with the reason ("not in Seraph yet"), and Send and Open with work from the device copy.
4. **Given** the user is a share-link recipient (not signed in), **When** they view a shared file, **Then** no Share
   link action is offered, but Open with is.

---

### User Story 3 - Share link from any feature, with the link in hand (Priority: P1)

The user chooses Share link for a file, Gallery Item or Track. The share is created with sensible defaults
(read-only, default title), and the link is shown at once with Copy, and on Android also Send link through
the system's share chooser. If the item is already shared, the existing link is shown instead of a duplicate. The
existing share settings (title, description, editing, subfolders, unshare) stay reachable from there.

**Why this priority**: Share links exist but are buried in one view, and even there the user never sees the link.

**Independent Test**: Create a share link from a Gallery Item, copy it, open it in a private browser window, and
see the photo without signing in.

**Acceptance Scenarios**:

1. **Given** an unshared file, **When** the user chooses Share link, **Then** a read-only link is created and shown,
   with Copy available, in no more than one further tap.
2. **Given** an already shared file, **When** the user chooses Share link, **Then** the existing link is shown, and
   no second share is created.
3. **Given** a shown link, **When** the user opens Edit, **Then** they can change title, description, allow editing
   and (for folders) subfolders, or unshare.
4. **Given** the Android app, **When** the user creates a share link, **Then** it succeeds (today it fails for
   lack of credentials).

---

### User Story 4 - Send files directly on Android (Priority: P2)

An Android user picks Send for a file, Gallery Item or Track. The app fetches the content, shows progress,
and opens Android's share chooser with the actual file attached, under its original name and type. They send it
to a messenger or mail app.

**Why this priority**: The most common way people pass photos and documents on a phone. It depends on the same
content hand-over as User Story 1.

**Independent Test**: Send a server photo from Gallery to a messenger, and confirm the recipient receives the
image file, not a link.

**Acceptance Scenarios**:

1. **Given** a server file, **When** the user chooses Send, **Then** the system share chooser opens with the file
   attached under its original file name.
2. **Given** a large file is being fetched, **When** the user waits, **Then** progress is shown and they can cancel.
3. **Given** the fetch fails (offline, server error), **When** it fails, **Then** the user sees an error and no
   partial file is handed to another app.

---

### User Story 5 - Share a multi-selection (Priority: P2)

In the file browser or Gallery, the user selects several items and taps Share in the selection bar. The same
Share Sheet opens. Send (Android) hands all selected files to the chosen app at once. Share link creates a single
link that shows exactly the selected items to the recipient. Open with is not offered for more than one item.

**Why this priority**: Explicitly requested, and it needs the shares feature extended for multi-item share links.

**Independent Test**: Select three photos and one folder in the file browser, create a share link, open it
signed out, and see exactly those four items. Then select five Gallery Items and Send them to a mail app as five
attachments.

**Acceptance Scenarios**:

1. **Given** a multi-selection, **When** the user opens the Share Sheet, **Then** it offers Send (Android only) and
   Share link, and no Open with.
2. **Given** a multi-selection of files and folders, **When** the user creates a Share link, **Then** one link
   results, and its recipient sees exactly the selected items (folders browsable as in a folder share), and nothing
   else from the surrounding folders.
3. **Given** a selection of exactly one item, **When** the user creates a Share link, **Then** it behaves as a
   single-item share (same link as User Story 3).
4. **Given** a Gallery selection containing Device only items, **When** the user chooses Share link, **Then** the
   app says how many items are not in Seraph and offers to share the rest. **When** they choose Send, **Then**
   all items are sent, device copies used where present.
5. **Given** a multi-selection with a folder, **When** the user chooses Send, **Then** the app says folders cannot
   be sent and offers to send only the files.

---

### User Story 6 - Share from Music (Priority: P3)

From a Track's menu or the now-playing screen, the user opens the Share Sheet for that Track. From an album
page the user can share the whole album, which behaves exactly like a multi-selection of the album's Tracks.
Artist pages, Subsonic Playlists and the play queue get no Share button.

**Why this priority**: The request left Music to evaluation. Single Tracks and albums reuse the file and
multi-selection mechanisms at little extra cost.

**Independent Test**: From the now-playing screen on Android, Send the playing Track to a messenger; on Web, open it
with Open with in a new tab.

**Acceptance Scenarios**:

1. **Given** a Track's menu or the now-playing screen, **When** the user taps Share, **Then** the Share Sheet opens
   for that Track's file, with the same actions as for any file.
2. **Given** an album page, **When** the user taps Share, **Then** the Share Sheet behaves as a multi-selection of
   the album's Tracks: Send (Android) and Share link, no Open with.
3. **Given** an album share link, **When** a signed-out recipient opens it, **Then** they see exactly the album's
   Tracks as files, and nothing else from the folders they sit in.

---

### User Story 7 - Manage all my shares in one place (Priority: P2)

The user opens "My Shares" from the app's main navigation, next to Cloud Files, Gallery, Music, Chat and Recent
playlists. It lists every share link they have created, from any feature and either platform, newest first.
Each entry shows its title, what it points to (the item's name, or "N items" for a multi-item share), whether
it allows editing, and when it was created. From an entry they can copy the link, open the shared content, edit
the share's settings, or revoke it. Nothing new is created here.

**Why this priority**: Without it, sharing more from more places (User Stories 3, 5 and 6) creates links the user
cannot find again, and revoking a link means remembering where each shared item lives.

**Independent Test**: Create share links from the file browser, Gallery and an album. Open My Shares and see all
three. Revoke one, then confirm its link no longer opens and the others still do.

**Acceptance Scenarios**:

1. **Given** a signed-in user with shares, **When** they open My Shares from the main navigation, **Then** they see
   all their share links, newest first, each with title, target, editing flag and creation date.
2. **Given** a user with no shares, **When** they open My Shares, **Then** they see an empty state explaining that
   shares are created with the Share button on files, Gallery Items and Tracks.
3. **Given** an entry, **When** the user chooses Copy link, **Then** the share's link is copied (and on Android can
   also be sent through the system share chooser).
4. **Given** an entry, **When** the user edits it, **Then** they can change the same settings as from the Share
   Sheet (title, description, allow editing, subfolders for folder shares), and the list shows the change.
5. **Given** an entry, **When** the user revokes it and confirms, **Then** it disappears from the list, its link stops
   working at once, and the shared files themselves are untouched.
6. **Given** a share whose target was deleted or is no longer accessible to the owner, **When** the user opens My
   Shares, **Then** the entry is still listed, marked as no longer reachable, and can be revoked.
7. **Given** a share-link recipient who is not signed in, **When** they view shared content, **Then** My Shares is
   not in the navigation.

---

### Edge Cases

- A file is deleted, renamed or becomes inaccessible between opening the Share Sheet and choosing an action: the
  action fails with a clear message, and no stale or partial content is handed over.
- The user's session expires while fetching content on Android: credentials refresh without user action, or the
  user is told to sign in again.
- Very large files (multi-GB video) with Open with on Android: the other app starts playing while the content is
  still loading, can seek, and the device needs no room for a full copy.
- Very large files with Send on Android: the user sees the size before the fetch starts and can cancel; the device
  must have room for it.
- The other app keeps reading a file after the user leaves Seraph or the app is sent to the background: reading
  keeps working for a reasonable time, then stops; access does not outlive the Seraph app process.
- Low device storage: the app reports it and does not start a fetch it cannot finish.
- Content fetched for Send or Open with stays on the device only as long as it is needed and is cleaned up
  afterwards; it never shows up in the user's own files or Gallery.
- A share-link recipient whose link pointed at a multi-item share where some items were since deleted: the
  remaining items still show; a share whose every item is gone shows the existing "nothing here" page.
- A share's owner loses access to the Space: the link stops working, as today.
- Multi-selection of hundreds of items for Send: the app either sends them all with progress, or states a limit up
  front.
- A share is revoked on another device while My Shares is open: the next refresh drops it; editing it reports
  that it no longer exists.
- A user with many shares (hundreds): My Shares stays usable, and can be filtered by title or target name.
- The same file reaching a selection twice (e.g. an album whose Track list repeats a file) is shared once.

## Requirements *(mandatory)*

### Functional Requirements

**Share Sheet and placement**

- **FR-001**: The app MUST present one Share Sheet, with the same layout, labels and action order (Send, Share
  link, Open with), from every Share button in File Browser, Gallery and Music, on Android and Web.
- **FR-002**: A Share button MUST be available in: the file viewer; each item of the file browser in list and grid
  view; the Gallery viewer; the file browser selection bar; the Gallery selection bar; a Track's menu; the
  now-playing screen; an album page.
- **FR-003**: The Share Sheet MUST show only actions that can work for the current item(s), platform and user;
  an action that is unavailable for a reason the user can fix (e.g. Device only item for Share link) MUST be shown
  disabled with that reason.
- **FR-004**: The existing standalone Open with button in the file viewer MUST be replaced by the Share button.

**Open with**

- **FR-005**: On Android, Open with MUST let the user pick from installed apps that handle the file's type, and the
  picked app MUST receive the file's full content, read-only, without the user's Seraph credentials leaving the app.
- **FR-006**: On Web, Open with MUST open the file in a new browser tab, for File Browser, Gallery and Music alike.
- **FR-007**: Open with MUST be offered for a single item only.
- **FR-007a**: On Android, Open with MUST let the other app start reading the file before all of it has been
  fetched, and jump to any position in it (seek), so large video and audio start playing without waiting for the
  whole file.
- **FR-007b**: On Android, the means by which another app reads a file opened with Open with MUST be usable only
  from the same device, MUST serve only files the user explicitly opened with Open with, and MUST stop serving
  them once the Seraph app no longer runs.
- **FR-008**: For Gallery Items, Open with and Send MUST use the device copy when one exists and the server
  original otherwise; never a thumbnail.

**Send (Android only)**

- **FR-009**: On Android, Send MUST hand one or more files to the system share chooser as file content, under their
  original names and types.
- **FR-010**: Send MUST NOT be offered on Web.
- **FR-011**: While content is being fetched for Send, the app MUST show progress and allow cancelling; a
  cancelled or failed fetch MUST NOT hand partial content to another app. (Open with on Android streams instead,
  per FR-007a; a failed read there surfaces as a read error in the other app.)
- **FR-012**: Folders MUST NOT be sent; a selection containing folders offers to send only its files.
- **FR-013**: Content the app keeps on the device for Send or Open with MUST be removed once no longer needed, and
  MUST NOT appear in the user's files or Gallery.

**Share link**

- **FR-014**: Choosing Share link MUST create a read-only share with a default title (the item's name, or
  "N items") and show the link with Copy, and on Android also send-link through the system share chooser,
  within one screen.
- **FR-015**: If the single chosen item already has a share of exactly that one item, Share link MUST show the
  existing link instead of creating another (a multi-selection always creates a new link);
  the existing edit options (title, description, allow editing, subfolders, unshare) MUST be reachable from there.
- **FR-016**: Users MUST be able to create one share link for a set of files and folders chosen by multi-selection
  (a multi-item share link).
- **FR-017**: A multi-item share link's recipient MUST see exactly the shared items and be able to view, open
  with, and download each one; shared folders behave as folder shares do today; nothing outside the shared items
  is reachable through the link.
- **FR-018**: A multi-item share link MUST be editable (title, description, unshare) like a single-item share, and
  MUST appear in the owner's list of shares.
- **FR-019**: Items of a multi-item share link MUST resolve with the owner's current access, as single shares do: if
  the owner loses access to an item, the link no longer serves it.
- **FR-020**: Existing share links MUST still open and reach the same content. A share of one file still opens
  that file directly. Every other share presents its items as top-level entries of one folder, so paths
  inside an old folder share gain one level.
- **FR-021**: Share link MUST be unavailable for Device only Gallery Items; for a mixed selection the app MUST say
  how many items are excluded and offer to share the rest.
- **FR-022**: Share link creation and editing MUST work on Android as on Web.
- **FR-023**: Public share lookups MUST NOT reveal the owner's account or internal storage paths to recipients;
  they reveal only what the recipient needs (title, description, item names and types).
- **FR-023a**: In Music, a Track's menu and the now-playing screen MUST offer the Share Sheet for that Track's
  file; an album page MUST offer it for all the album's Tracks as a multi-selection. Artist pages, Subsonic
  Playlists and the play queue offer no Share button.
- **FR-024**: Share link MUST NOT be offered to a user viewing content through someone else's share link.

**My Shares**

- **FR-025**: The app MUST offer a "My Shares" entry in its main navigation, alongside Cloud Files, Gallery,
  Music, Chat and Recent playlists, on Android and Web, for every signed-in user.
- **FR-026**: My Shares MUST list every share link the signed-in user owns, single-item and multi-item, newest
  first, showing title, target (item name, or "N items"), whether editing is allowed, and creation date.
- **FR-027**: From each entry, the user MUST be able to copy the link (on Android also send it through the system
  share chooser), open the shared content, edit the share's settings, and revoke the share after a confirmation.
- **FR-028**: My Shares MUST NOT offer creating a share.
- **FR-029**: Revoking a share MUST make its link stop working immediately and MUST NOT change or delete the
  shared files.
- **FR-030**: Shares whose targets are gone or no longer accessible to the owner MUST be listed, marked as no
  longer reachable, and revocable.
- **FR-031**: My Shares MUST let the user filter the list by title or target name.
- **FR-032**: My Shares MUST NOT be shown to a share-link recipient who is not signed in.

### Key Entities

- **Share**: a public, revocable grant to read (and optionally edit) content the owner has access to. Today it
  targets one file or one folder; it now targets one or more items, with no separate kind of share for several.
  Attributes: public ID, owner, title, description, read-only flag, targets, creation time.
- **Share Target**: one file or folder in a Space that a share points at; for folders, whether subfolders are
  included.
- **Share Sheet request**: what the user asked to share: one or more files, Gallery Items or Tracks, each resolved
  to either a server file (Space and path), a device copy, or both.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: Every one of the eight placements in FR-002 offers a Share button on both Android and Web, and each
  opens the same Share Sheet (verified by a walkthrough of all 16 placement/platform pairs).
- **SC-002**: On Android, Open with succeeds for a PDF, a JPEG, an MP4 and an MP3 from each feature that shows that
  type, in a third-party app, on the first attempt.
- **SC-003**: From tapping Share on a single item, a user has a share link copied in at most 3 taps.
- **SC-004**: On Android, a 10 MB photo is handed to the system share chooser within 5 seconds of choosing Send on a
  typical home Wi-Fi connection.
- **SC-004a**: On Android, a 2 GB video chosen with Open with starts playing in a third-party player within 5
  seconds on a typical home Wi-Fi connection, and seeking to its middle works.
- **SC-004b**: A user can find and revoke any one of their share links from My Shares in at most 4 taps after
  opening the app's navigation, regardless of where the shared item lives.
- **SC-005**: A multi-item share link of N selected items shows exactly N items to a signed-out recipient, and
  attempts to reach any other path through it are refused (0 leaks across a test set of sibling files and parent
  folders).
- **SC-006**: All share links created before the change still open and reach the same content.
- **SC-007**: After Send or Open with completes or is cancelled, no copy of the fetched file remains on the device
  beyond the app's cleanup window, and none appears in the device's Gallery or the user's files.

## Assumptions

- Android and Web are the target platforms; other Flutter targets get Web or Android behaviour wherever they
  happen to match, and no specific work.
- Share links keep today's options; no expiry, password or download limit is added by this feature.
- Share link defaults to read-only; allowing editing stays an explicit choice in the edit options.
- A multi-item share link is a snapshot of the selection: items added later to the same folders are not included.
- Open with for multiple items is not offered on either platform; the OS offers no common way to open many files
  in one app.
- Sending folders is out of scope; zipping folders for Send is not offered.
- Subsonic Playlists are never published as such (spec 001), and this feature adds no sharing from playlists,
  artists or the queue.
- Users see and manage only their own shares in My Shares; an administrator view of everyone's shares is out of
  scope.
- On Android, Open with uses a local relay inside the app that serves the opened file to the other app on the
  device and adds the user's credentials itself (decided 2026-12-21, so large media can stream). Send still hands
  over fetched file content.
- The recipient view for share links remains the app's existing share view: a one-file share opens in the file
  viewer, every other share as a folder.
- The app chooser and share chooser are the system's own; the app does not build its own app picker.
- Device only Gallery Items can be sent and opened from the device copy without uploading them first.
