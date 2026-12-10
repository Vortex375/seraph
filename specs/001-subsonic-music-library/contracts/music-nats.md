# Contract: gateway ↔ `music` service (NATS)

JSON request/reply over core NATS via `messaging.Request` (trace context propagated), with queue groups
named after the topic, as `gallery` does. Every request carries the caller's `userId`, which the gateway
sets from authentication and never takes from client input.

## `seraph.music.folder.crud`

Music Folder management; same shape as `seraph.gallery.sourcefolder.crud`.

```jsonc
// request
{"userId": "…", "operation": "LIST" | "ADD" | "REMOVE" | "RESCAN",
 "folder": {"id": "…", "spaceProviderId": "…", "path": "/Music"}}
// response
{"error": "", "errorClass": "" | "NotFound" | "Forbidden" | "Invalid" | "Busy",
 "folders": [{"id": "…", "spaceProviderId": "…", "path": "/Music",
              "trackCount": 1234, "scanState": "idle" | "backfilling" | "rescanning"}]}
```

- ADD checks Space access (spaces resolve) and starts a backfill; nothing changes when access is denied
  (`Forbidden`).
- REMOVE deletes the folder record only; it contacts no other service and changes no file.
- RESCAN refuses with `Busy` while a rescan of that folder runs.

## `seraph.music.subsonic`

One request per Subsonic call, except the byte endpoints.

```jsonc
// request
{"userId": "…", "client": "DSub", "method": "getAlbum", "params": {"id": ["al-…"]}}
// response
{"error": {"code": 70, "message": "Album not found"} | null,
 "body": { /* the method's payload: the subsonic-response fields other than the envelope,
             e.g. {"album": {…}} as defined by the copied gonic spec structs */ }}
```

`params` is the raw multi-valued query/form map (`url.Values`), minus auth parameters, which the gateway
strips. The gateway wraps `body` in the envelope and encodes it as XML or JSON. The `music` service
builds `body` with the shared `subsonic/spec` structs, so both sides agree on the shape.

## `seraph.music.resolve`

Used by `stream`, `download` and `getCoverArt` before serving bytes.

```jsonc
// request
{"userId": "…", "id": "<song|album|artist id>", "purpose": "audio" | "cover"}
// response
{"error": {"code": 70, "message": "…"} | null,
 "providerId": "…", "path": "…",          // physical location to read
 "kind": "file" | "none",                 // cover: the audio file with embedded art, or the folder image
 "mime": "audio/flac", "size": 1234, "modTime": 0}
```

The access check is the visibility rule in [data-model.md](../data-model.md). For `purpose: "audio"`, the
gateway opens the file through the File Provider client and serves it with `http.ServeContent`. For
`purpose: "cover"`, it sends the returned file to the thumbnailer (`ThumbnailRequest`, as
`api-gateway/preview` does). The thumbnailer renders embedded art from audio files and scales images.
`kind: "none"` means the item has no cover art.

## Consumed

| Subject / stream | Consumer | Purpose |
|------------------|----------|---------|
| `SERAPH_FILE_CHANGED` (`seraph.file.*.changed`) | durable `SERAPH_MUSIC_INGEST` | live indexing |
| `SERAPH_SPACES_CHANGED` (`events.SpaceChangedStream`) | durable `SERAPH_MUSIC_SPACES_CHANGED` | re-resolve folder prefixes |
| `seraph.fileindex.list` (request) | n/a | backfill |
| `seraph.audio.tags` (request) | n/a | tags per file |

## Published

Job progress through `messaging.NewJob` with keys `music.ingest` (queue job) and
`music.backfill.<folderId>` / `music.rescan.<folderId>` (batch jobs), shown in the existing jobs view
(FR-009).
