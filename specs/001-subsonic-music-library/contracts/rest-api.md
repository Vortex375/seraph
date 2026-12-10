# Contract: Seraph REST additions

All routes are under the authenticated `apiGroup` (`/api/…`) and use Seraph's existing auth (session,
bearer, app password). They're used by the Seraph app; they aren't part of the Subsonic API.

## Music Folders (`api-gateway/music`)

Mirrors `api-gateway/gallery`'s source-folder routes and forwards to `seraph.music.folder.crud`.

| Method | Path | Body | Success | Errors |
|--------|------|------|---------|--------|
| GET | `/api/music/folders` | – | 200 `[{id, spaceProviderId, path, trackCount, scanState}]` | |
| POST | `/api/music/folders` | `{spaceProviderId, path}` | 201 folder | 400 invalid path, 403 no Space access, 409 already added |
| DELETE | `/api/music/folders/:id` | – | 204 | 404 |
| POST | `/api/music/folders/:id/rescan` | – | 202 | 404, 409 rescan already running |

## Subsonic API keys (`api-gateway/subsonic`)

| Method | Path | Body | Success | Errors |
|--------|------|------|---------|--------|
| GET | `/api/subsonic/api-keys` | – | 200 `[{id, name, prefix, createdAt, lastUsedAt}]` (never the key) | |
| POST | `/api/subsonic/api-keys` | `{name}` | 201 `{id, name, prefix, createdAt, key}`: `key` appears **only** here | 400 name empty or over 100 chars |
| DELETE | `/api/subsonic/api-keys/:id` | – | 204; key stops working on its next use | 404 (also for another user's key) |

A key is `seraph_` + base64url(32 random bytes). It's never logged. Creating a key requires an
interactive Seraph sign-in (session or bearer), not another API key: `/api/*` doesn't accept API keys at
all.

## audio-metadata `TagsResponse` (additive, `audio-metadata/audiometadata/messages_schema.avsc`)

New fields, all with defaults so existing callers (`api-gateway/audio`) are unaffected:

```json
{ "name": "bitRateKbps", "type": "int", "default": 0 },
{ "name": "sampleRateHz", "type": "int", "default": 0 },
{ "name": "channels", "type": "int", "default": 0 },
{ "name": "compilation", "type": "boolean", "default": false },
{ "name": "musicBrainzTrackId", "type": "string", "default": "" },
{ "name": "musicBrainzAlbumId", "type": "string", "default": "" },
{ "name": "musicBrainzArtistId", "type": "string", "default": "" }
```

Regenerate `messages.go` with `make` in `audio-metadata/audiometadata/`.
