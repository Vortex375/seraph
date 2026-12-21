# Data Model: Consistent Sharing and Open With

## Share (MongoDB `shares` collection, `shares/shares/entities.go`)

There is one shape for every share. A share always holds a list of items; a "single" share is just a share
with one item. There is no kind field and no separate single or multi entity.

| Field | Type | Notes |
|-------|------|-------|
| `_id` | ObjectID | Unchanged. Its timestamp is the share's **creation time** (exposed as `createdAt`, R9). |
| `shareId` | string | Unchanged. Public, unique, 24 random alphanumerics by default. |
| `owner` | string | Unchanged. Never changed by UPDATE (R7). |
| `title`, `description` | string | Unchanged. Default title: item name, album name, or "N items". |
| `readOnly` | bool | Unchanged. Applies to every item. Default `true` for new shares. |
| `items` | `[]ShareItem` | **Replaces** the former top-level `providerId`, `path`, `isDir` and `recursive`. Holds at least one item. |

**ShareItem** (embedded)

| Field | Type | Notes |
|-------|------|-------|
| `providerId` | string | Space provider ID of the item. Items may span spaces (a Gallery selection can). |
| `path` | string | Path inside that space. |
| `isDir` | bool | Whether the item is a folder. |
| `recursive` | bool | For folders: whether subfolders are shared. The Share Sheet sets `true` for every folder it shares; a one-folder share can switch it off in Edit. `false` for files. |

Nothing else is stored. In particular, item names are not stored (see Derived).

**Derived (computed when needed, never stored)**:
- **Share root**:
  - **Exactly one item, and it is a file**: the root *is* that file, as file shares behave today.
  - **Otherwise** (any folder item, or several items): a read-only virtual folder with one top-level entry
    per item, file or folder. A folder item's contents sit below its entry.
- **Entry name**: the base name of `path`. When several items share a base
  name, later ones get ` (2)`, ` (3)`… before the extension, in list order. The app never adds, removes or
  reorders items after creation (it only edits `recursive`), so in practice the names are stable.
- **Target label** (My Shares): the item's name for one item, "N items" otherwise.

**Validation (CREATE and UPDATE)**
- `items` holds 1 to 1000 entries.
- Each item has a non-empty `providerId` and `path`.
- The same `providerId` + `path` appears at most once (spec edge case: shared once).
- UPDATE may set `title`, `description`, `readOnly` and `items`. It never sets `owner` or `shareId`. Editing
  the "Include subfolders" switch on a one-folder share updates `items[0].recursive`.
- Access is not checked at create or update. It is checked at every resolve through the owner's Space, as
  today.

**Lifecycle**: created (Share Sheet) → edited (Share Sheet / My Shares) → revoked = deleted (Share Sheet /
My Shares). There is no soft delete. Revoking never touches the targets (FR-029).

**Migration** `shares/shares/migrations/000002_share_items.up.json`: one pipeline update moves every
document's top-level target into `items` and removes the old fields:

```json
[{ "update": "shares", "updates": [{ "q": { "items": { "$exists": false } }, "multi": true,
   "u": [ { "$set": { "items": [{ "providerId": "$providerId", "path": "$path",
                                  "isDir": "$isDir", "recursive": "$recursive" }] } },
          { "$unset": ["providerId", "path", "isDir", "recursive"] } ] }] }]
```

- It is idempotent, because the filter skips migrated documents.
- `.down.json` does the reverse from `items[0]`. Shares with more than one item cannot be expressed in the
  old shape, so the down migration deletes them. Migration JSON cannot hold comments, so this is stated here
  and in the commit that adds it.
- Mongo 8 (compose) supports pipeline updates.

## ShareResolveResponse (NATS, `shares/shares/messages.go`), extended additively

| Field | Notes |
|-------|-------|
| `error`, `providerId`, `path`, `readOnly` | Unchanged. |
| `entries` | **New** `[{name, isDir}]`. Set when the request addresses the share root (`path == ""`) of any share except a one-file share. `providerId` is then empty. |

An empty response (no `providerId`, no `entries`) still means "not found". The shares service lists
`entries` from the stored items, without checking them; the gateway drops entries whose target is gone.

## App-side (in memory, Dart)

**ShareTarget**: what a Share button was pressed on, resolved before the sheet opens.

| Field | Notes |
|-------|-------|
| `name` | Display and file name. |
| `serverPath` | `<spaceProviderId>/<path>` or null (Device only Gallery Item). |
| `deviceRef` | `(relativePath, displayName)` of the device copy or null. |
| `isDir` | Folders: Share link only. |
| `mimeType`, `size` | From listing / tags / MediaStore; needed by the relay (R1). |

The **Share Sheet** derives its actions from `List<ShareTarget>`, the platform and share mode:

| Action | Offered when | Disabled (with reason) when |
|--------|--------------|-----------------------------|
| Send | Android, not share mode, at least one non-folder target | - (folders are dropped with a notice) |
| Share link | signed in (not share mode) | any target lacks `serverPath`: "N items are not in Seraph yet" (offer the rest when at least one has one) |
| Open with | exactly one non-folder target | - |

**OwnedShare** (My Shares row): `shareId`, `title`, `items`, target label (item name or "N items"),
`readOnly`, `createdAt`, `link`, lazily computed `reachable` (unknown → yes/no, R9).

## Android-side (in memory, Kotlin)

**RelayEntry**: `id` (random 128-bit, URL-safe) → `url`, `mimeType`, `size`, `displayName`. Lives in the
process. It is dropped on process death, and the oldest entry is evicted once 64 entries are held.
