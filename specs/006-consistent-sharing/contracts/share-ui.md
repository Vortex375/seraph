# Contract: Share UI surface (Flutter app)

## Share button placements (FR-002, FR-023a)

| Placement | File | Targets | Replaces / joins |
|-----------|------|---------|------------------|
| File viewer app bar | `file_viewer/file_viewer_view.dart` | the open file | replaces the `open_in_new` button (FR-004) |
| File browser list item menu | `file_browser/file_browser_list_view.dart` | the item | replaces the "Share" menu entry; the shared-item badge then opens the sheet |
| File browser grid item menu | `file_browser/file_browser_grid_view.dart` | the item | new entry |
| File browser selection bar | `file_browser/file_browser_view.dart` | the selection | joins Play next / Add to queue |
| Gallery viewer app bar | `gallery/gallery_photo_viewer.dart` | the Gallery Item | joins Upload / Photo details |
| Gallery selection bar | `gallery/gallery_view.dart` (`_SelectionBar`) | the selection | joins Back up again / Free up space / Erase |
| Track menu | `music/music_detail_views.dart` (`TrackMenuButton`) | the Track | new entry |
| Now playing | `media_player/audio_player_view.dart` | the current Track | new action |
| Album page | `music/music_detail_views.dart` | the album's Tracks | joins Play / Star / Add to playlist |

Every placement uses the icon `Icons.share`, the label "Share", and calls `showShareSheet(targets)`.

## Share Sheet (modal bottom sheet)

The sheet lists up to three tiles, always in this order, filtered by the rules in
[data-model.md](../data-model.md):

1. **Send**, `Icons.send`: "Send file" or "Send N files". Android only.
2. **Share link**, `Icons.link`: "Create share link". It reads "Show share link" when the sheet has one target
   and a share of exactly that item exists (FR-015).
3. **Open with**, `Icons.open_in_new`: "Open with…" on Android, "Open in new tab" on Web.

A disabled tile shows its reason as the subtitle.

## Progress (Send of server files)

- Before the fetch starts, the dialog shows "Preparing N files (X MB)…". If free space is short, it reports
  that instead and does not start.
- While fetching, it shows a linear progress bar (bytes) and Cancel.
- Cancel deletes the session's `.part` files, and nothing is handed over.

## Share link result (FR-014, FR-015)

A dialog shows:
- the title
- the link, as selectable text
- **Copy**, which puts it on the clipboard and shows "Link copied"
- **Send link** (Android)
- **Edit…**, which opens the existing `ShareDialog`, with the share ID field read-only for existing shares.
  "Include Subfolders" appears only for a share of exactly one folder.
- **Unshare**, after a confirmation

Before a share is created from a partial selection, a confirmation reads: "N of M items are not
in Seraph yet. Share the other K?"

## My Shares (`/my-shares`, FR-025 to FR-032)

- A nav dropdown entry, "My Shares", placed after "Recent playlists" (`app_bar/app_bar.dart`). It is hidden
  in share mode.
- The page has a search field at the top, which filters by title or target label, case-insensitive.
- It is a list, newest first. Each row shows:
  - an icon: file or folder for one item, a stack for several
  - the title
  - the target label, the creation date, and "Editable" when `!readOnly`
  - an "Unreachable" chip once the lazy check fails
- Row actions: tap → the share result dialog above. The overflow menu offers Copy link, Open, Edit and Revoke.
  Revoke asks first: "Revoke 'title'? The link stops working; your files stay."
- **Open** goes to the share view (`/share?path=<id>`), which shows what a recipient sees.
- The empty state reads: "No shares yet. Use the Share button on a file, photo or track to create one."
- Pull-to-refresh is available on Android, and a refresh button on Web.
