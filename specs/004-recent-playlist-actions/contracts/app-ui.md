# Contract: App UI behaviour

## Recent playlists (`HistoryView`)

Expanded entry (current or archived):

| Control | Behaviour |
|---|---|
| Play | Unchanged: resume stored track and position (promotes archived first) |
| Add to queue | Unchanged: append paths |
| Save as playlist (new) | Opens the add-to-playlist sheet with this entry's paths; "New playlist…" name prefilled with `historyLabel(entry)` |
| Track row *i* (now tappable) | Promote if archived; restore with index *i*, position 0; play |

## Queue drawer (`QueueView`)

Header row: `Queue · Save as playlist (icon, tooltip "Save as playlist") · N tracks`. The icon is present only
when the queue is not empty. It opens the add-to-playlist sheet with the queue's paths in current queue order
and an empty name.

## Add-to-playlist sheet with paths

1. Pick an existing playlist, or "New playlist…" (name required; cancel creates nothing).
2. Resolve paths via `getSongsByPath`; build ordered ids (duplicates kept).
3. No ids → snack bar `None of these tracks are in your music library`; nothing created or changed.
4. Otherwise create (if new) and append the ids in one `updatePlaylist` call.
5. Success snack bar: `Added to "<name>"`, plus ` (<n> tracks not in your music library were skipped)` when
   n > 0. Failure: `Could not add to playlist: <reason>`.

Saving never changes the queue, playback position, or recent playlists.
