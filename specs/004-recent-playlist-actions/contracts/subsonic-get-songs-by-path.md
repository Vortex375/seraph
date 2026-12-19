# Contract: `getSongsByPath` (Seraph Subsonic extension)

Served by the music service through the api-gateway's generic forwarding:
`GET|POST /subsonic/rest/getSongsByPath[.view]`, with the usual Subsonic auth and `f`/`v`/`c` parameters.
Clients SHOULD use a form-encoded POST: the path list can be long.

## Parameters

| Name | Required | Repeats | Meaning |
|---|---|---|---|
| `path` | yes | yes, 1–5000 | A Space path `<spaceProviderId>/<path in space>`, the same string `TrackChild.path` returns |

## Response

```json
{ "subsonic-response": { "status": "ok", ...,
  "songsByPath": { "song": [ { "id": "65f…", "path": "space1/Music/A/01.flac", ... } ] } } }
```

XML: `<songsByPath><song .../></songsByPath>`. `song` entries are ordinary `TrackChild`s (same shape and
star/rating decoration as `getSong`).

- One entry per distinct requested path that is a visible song (the visibility rule of spec 001: not deleted,
  no tag error, under one of the caller's Music Folders as resolved now).
- Order is unspecified; clients match entries by `path`. Duplicate requested paths yield one entry.
- A path that is malformed, unknown, foreign, tombstoned or outside the caller's folders is omitted. Omission
  never distinguishes these cases.
- No matching path → `"songsByPath": { "song": [] }`, status `ok`.

## Errors

| Case | Error |
|---|---|
| no `path` | 10 (required parameter missing) |
| more than 5000 `path` values | 0 with message `too many paths` |
| folder resolution / database failure | 0 (generic), logged |

## Spec change

`subsonic/spec.Response` gains `SongsByPath *SongsByPath` (`xml:"songsByPath" json:"songsByPath,omitempty"`),
`SongsByPath{ List []*TrackChild xml:"song" json:"song" }`.
