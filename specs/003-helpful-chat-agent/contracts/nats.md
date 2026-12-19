# NATS contracts used by agents

All existing topics; agents always send the turn's `userId`, never a client-supplied one. Trace context is
propagated on every hop.

## `seraph.spaces.resolve` (existing, now used by agents)

Request `{userId, spaceProviderId}` → `{error, providerId, path, readOnly}`. A non-empty `error`, or an empty
`providerId`, means no access. The agent then joins `path` and the space-relative path, as
`api-gateway/webdav/delegating_fs.go` does.

## `seraph.spaces.crud` READ (existing)

Used by `list_spaces`: `{operation: "READ", space: {users: [userId]}}` → the user's Spaces; the agent lists
every `fileProviders[].spaceProviderId`, de-duplicated and sorted.

## `seraph.search` (existing, one additive field)

File replies gain `reply.isDir: bool`. Old readers ignore it.

```json
{ "requestId": "…", "replyId": "…", "type": "files",
  "reply": { "providerId": "documents", "path": "taxes/2024", "isDir": true } }
```

## `seraph.music.subsonic` (existing)

`{userId, client: "seraph-agent", method, params}` → `{error, body}`. The agent's client allows only these
methods and raises before sending anything else:

`getMusicFolders`, `search3`, `getArtist`, `getAlbum`, `getSong`, `getPlaylists`, `getPlaylist`.

Subsonic error code 70 (not found) maps to `ToolFailed("not found")`.
