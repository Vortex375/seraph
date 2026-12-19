# Data Model: A More Helpful Chat Agent

Why each piece exists: [research.md](research.md). Wire formats: [contracts/](contracts/).

## Space location (agent tools)

| Field | Type | Rule |
|---|---|---|
| `space` | string | a `spaceProviderId` of one of the user's Spaces, as the file browser's top level shows it |
| `path` | string | space-relative, starts with `/`; `/` is the Space's top; `..` segments are rejected |

Resolved per call via `seraph.spaces.resolve` → real `(providerId, path)`; an unknown or unassigned `space`
is an error ("no access to a space called …").

## Folder listing page

| Field | Type | Rule |
|---|---|---|
| `entries` | `{name, is_dir, size, modified, ref}[]` | sorted folders first, then by name; at most 200 |
| `page` | int | 1-based |
| `total` | int | entries in the folder |
| `has_more` | bool | `page * 200 < total` |

## Agent Link (`ChatTurnSource`, additive columns)

| Column | Type | Rule |
|---|---|---|
| `kind` | `file` \| `folder` \| `album` \| `track` \| `playlist` \| NULL | NULL = legacy row, treated as `file` |
| `provider_id` | string | file/folder: the `space`; music: empty string |
| `path` | text | file/folder: space-relative path; music: empty string |
| `target_id` | string? | music: the album, track or playlist id; NULL for file/folder |
| `context_id` | string? | track: its album id (the page a track link opens); NULL otherwise |
| `label` | text? | what the user sees; NULL (legacy) → `path` |
| `ref` | string? | `L<n>`, unique within one assistant message; NULL for legacy rows |

- Unique per message by `(kind, provider_id, path, target_id)`: the existing unique constraint on
  `(session_id, assistant_message_id, provider_id, path)` is widened to include `kind` and `target_id`
  (index re-created in `db/migrations.py`, since the music rows share empty paths).
- Created only by tools from their own results; never from model text.
- `ref`s are assigned in order of first appearance in the turn.

## Chat citation / link (API and app)

`{provider_id, path, label, kind, target_id, context_id, ref}`. Missing keys are allowed (legacy rows).

App `ChatLink.destination`:

| kind | opens |
|---|---|
| `file` (or missing) | `/view?path=<space>/<path>` (today's `viewerPath`) |
| `folder` | `/files?path=/<space>/<path>` |
| `album` | `/music/album?id=<target_id>` |
| `track` | `/music/album?id=<context_id>&track=<target_id>` |
| `playlist` | `/music/playlist?id=<target_id>` |

## Music items returned to the model

`{ref, kind, id, name, artist?, album?, year?, track_count?, duration?}`, with only the fields that kind has.
