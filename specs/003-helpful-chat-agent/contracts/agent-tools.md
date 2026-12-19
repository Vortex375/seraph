# Agent tool contracts

All tools live in `agents/chat/tools.py` (files) and `agents/chat/music_tools.py` (music), wrapped with
`_errors_to_model`. Each docstring states what / when / when-not in one line each (checked by
`test_every_tool_says_what_it_does_when_to_use_it_and_when_not`). Every returned item carries `ref`, and the
same item is added to `ctx.deps.links` (data-model.md, Agent Link).

## Files (replace `search_files`, `list_directory`, `stat_file`, `read_file_excerpt`)

| Tool | Args | Returns |
|---|---|---|
| `list_spaces` | — | `[{space, ref}]` (folder links to each Space's top) |
| `list_folder` | `space`, `path="/"`, `page=1` | Folder listing page (data-model.md) |
| `search_files` | `query` | `[{space, path, is_dir, ref}]` |
| `file_info` | `space`, `path` | `{space, path, is_dir, size, modified, ref}` |
| `read_file` | `space`, `path`, `start_line=1`, `max_lines=80` | `{text, start_line, end_line, truncated, ref}` |

Errors: an unknown or unassigned space → `ToolFailed("no access to a space called '<space>'")`; a missing
path → `ToolFailed("not found")`; `read_file` on a folder or a binary file → `ToolFailed` naming the
tool to use instead.

## Music (new, read-only)

| Tool | Args | Returns |
|---|---|---|
| `search_music` | `query` | `{artists: [...], albums: [...], tracks: [...]}` (Music items, ≤20 each; artists carry `id` for `artist_albums`, no link) |
| `artist_albums` | `artist_id` | `[album items]` |
| `album_tracks` | `album_id` | `{album, tracks: [track items]}` |
| `list_playlists` | — | `[playlist items]` |
| `playlist_tracks` | `playlist_id` | `{playlist, tracks: [track items]}` |

No Music Folder → `ToolFailed("no music library is set up")`. There is no tool that plays, queues, stars,
rates or edits; the client refuses any Subsonic method outside the allowlist (nats.md).

## Prompt additions (`DOCUMENT_CHAT_PROMPT`)

- Start from `list_spaces` when the location is unknown; walk with `list_folder`.
- Link anything you mention from a tool result as `[text](ref:Ln)`; never write paths or URLs as links.
- You can't control playback or change anything; to play, link the item.
