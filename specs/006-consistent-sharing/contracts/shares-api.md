# Contract: Shares HTTP API and NATS messages

The field model is in [data-model.md](../data-model.md). Every share has the same shape: `items` holds 1 to
1000 entries. Changes from today are marked **changed**.

## Authenticated: `/api/shares` (api-gateway `api-gateway/shares/shares.go`)

### `GET /api/shares` - owner's shares (My Shares)

Returns `200` with a JSON array, newest first (**changed**: it was unordered). Each element is the Share plus
`createdAt` (RFC 3339, from the ObjectID). **changed**: `items` replaces the top-level target fields.

```json
[{ "shareId": "aB3…", "title": "Holiday", "description": "", "readOnly": true, "createdAt": "2026-12-21T10:04:00Z",
   "items": [{ "providerId": "home", "path": "/Photos/IMG_1.jpg", "isDir": false, "recursive": false },
             { "providerId": "home", "path": "/Docs", "isDir": true, "recursive": true }] }]
```

### `GET /api/shares/:shareId` - one owned share

The same element shape, in a one-element array.

### `POST /api/shares` - create

Body: `{shareId, title, description, readOnly, items}`.
- `owner` is always the caller.
- One item is today's single file or folder share; several items make one link for all of them.
- Returns `201` with a one-element array. A validation error (including a body without `items`) returns
  `400` (**changed**: all errors were `500`).

### `PUT /api/shares/:shareId` - edit

- The body may set `title`, `description`, `readOnly` and `items`. Any other field is ignored, so this never
  changes `owner` or `shareId`.
- It matches `shareId` **and** the caller as `owner` (**changed**, R7).
- Returns `200` with a one-element array, or `404` if the share does not exist or is not the caller's.

### `DELETE /api/shares/:shareId` - revoke

Unchanged. It matches `shareId` and the caller as owner, and returns `200`, or `404` when nothing matched.

## Public: `GET /public-api/shares/:shareId` (**changed**, R6)

Returns `200` with a one-element array, or an empty array when the share is unknown:

```json
[{ "shareId": "aB3…", "title": "Holiday", "description": "", "isDir": true, "readOnly": true }]
```

- The response never contains `owner` or `items` (no provider IDs, no paths).
- `isDir` is `false` only for a one-file share. `share_view.dart` keeps its existing branch: the file viewer
  for `false`, the folder browser for `true`.

## Recipient content paths

A **one-file share** is unchanged: `/dav/s/<id>` is the file, and sub-paths are "not found".

**Every other share** (**changed**: one extra level, the item's entry):

| Path | Behaviour |
|------|-----------|
| `PROPFIND /dav/s/<id>/` | virtual read-only folder, one top-level entry per reachable item (file or folder); `404` when no item is reachable |
| `GET /dav/s/<id>/<name>[/<rest>]` | item `<name>`, or `<rest>` inside a folder item. A file item rejects `<rest>`; a non-recursive folder rejects nested `<rest>`. |
| `GET /download/s/<id>` | ZIP of the reachable items |
| `?s=<id>/<name>/...` (preview, audio-tags) | as for `GET /dav/s` |
| write to `/dav/s/<id>/` itself | `403`. Writes inside a folder item follow `readOnly`. |

## NATS `seraph.shares.resolve` (`shares/shares/messages.go`)

The request is unchanged: `{shareId, path}`. The response gains one field:

```json
{ "error": "", "providerId": "", "path": "", "readOnly": true,
  "entries": [{ "name": "IMG_1.jpg", "isDir": false }, { "name": "Docs", "isDir": true }] }
```

- `entries` is set when `path == ""`, except for a one-file share, which returns the file's triple.
- For `path == "<name>[/<rest>]"` the response is the usual `providerId` / `path` / `readOnly` triple.
- An empty response still means "not found".

## NATS `seraph.shares.crud`

The envelope is unchanged. `Share` / `SharePrototype` replace the target fields with `items`. READ by owner
sorts by `_id` descending. UPDATE behaves as R7 describes.
