# Contract: Subsonic API (`/subsonic/rest/*`)

Served by the api-gateway (`api-gateway/subsonic`). It is compatible with Subsonic API 1.16.1 plus
OpenSubsonic. A method is reachable as `/subsonic/rest/<method>` and `/subsonic/rest/<method>.view`, via
GET or POST (form-encoded body, the OpenSubsonic `formPost` behaviour). The `/subsonic` prefix keeps the protocol out of
the gateway's root namespace: clients are configured with the server URL `https://<host>/subsonic` and
append `/rest/...` themselves (R12). Nothing is served at `/rest`.

## Common parameters

| Param | Required | Meaning |
|-------|----------|---------|
| `v` | yes | client protocol version; below 1.0.0 returns error 20 |
| `c` | yes | client name (recorded in now playing / play queue) |
| `f` | no | `xml` (default), `json`; `jsonp` returns error 0 |
| `apiKey` | see auth | OpenSubsonic API key |

If `v` or `c` is missing the response is error 10. Seraph's own clients (bearer token, session) may omit
`c`, which defaults to `seraph`.

## Envelope

```json
{"subsonic-response": {"status": "ok", "version": "1.16.1", "type": "seraph",
  "serverVersion": "<seraph version>", "openSubsonic": true, ...}}
```

Errors use `status: "failed"` and `error: {code, message}`, always with HTTP 200, in the requested format.
The only exceptions are the byte endpoints (`stream`, `download`, `getCoverArt`), which return the error
envelope with HTTP 200 when they fail before any bytes are sent.

## Authentication (R7)

| Request carries | Result |
|-----------------|--------|
| `apiKey` only | key valid → request runs as the key's user; unknown or revoked → **44**; no `c` (client name) → **10** (Seraph-auth callers may omit `c`) |
| `apiKey` + any of `u`,`p`,`t`,`s` | **43** |
| `u`+`p` or `u`+`t`+`s`, no `apiKey` | **42** (password/token auth not supported) |
| none of the above, with `Authorization: Bearer`, `Authorization: Basic` (app password) or session cookie | Seraph's existing auth; failure → **40** |
| nothing at all | **10** |

`getOpenSubsonicExtensions` needs no authentication.

## Extensions advertised (`getOpenSubsonicExtensions`)

`apiKeyAuthentication` v1, `formPost` v1. Transcoding extensions are **not** advertised (FR-015).

## Supported methods

| Group | Methods | Notes |
|-------|---------|-------|
| System | `ping`, `getLicense` (always valid), `getOpenSubsonicExtensions`, `tokenInfo` (apiKey only), `getUser` (caller only: stream, download, playlist, coverArt roles true; admin, settings, upload, podcast, share, jukebox false) | R11 |
| Browsing | `getMusicFolders`, `getIndexes`, `getMusicDirectory`, `getGenres`, `getArtists`, `getArtist`, `getAlbum`, `getSong`, `getArtistInfo`, `getArtistInfo2`, `getAlbumInfo`, `getAlbumInfo2` | info calls return only data Seraph has (MusicBrainz ids, cover URLs); no external lookups |
| Lists | `getAlbumList`, `getAlbumList2` (types: random, newest, highest, frequent, recent, alphabeticalByName, alphabeticalByArtist, starred, byYear, byGenre), `getRandomSongs`, `getSongsByGenre`, `getNowPlaying`, `getStarred`, `getStarred2` | `musicFolderId` filter supported. Paging: `size`/`count` default 10 (album lists, `getRandomSongs`, `getSongsByGenre`) and are capped at 500; a page past the end is empty. `frequent`/`recent` rank by the caller's song play counts and last-played times (played songs only). `getStarred*` filter by visibility, then page |
| Search | `search2`, `search3` | `query=""` (or two quote characters) lists everything (paged), as clients doing a full sync expect. Words match as prefixes of the normalized words of title, artist, album and album artist. `songCount`/`artistCount`/`albumCount` default 20, cap 500 |
| Playlists | `getPlaylists`, `getPlaylist`, `createPlaylist`, `updatePlaylist`, `deletePlaylist` | own playlists only; `username` param other than self → 50 |
| Media retrieval | `stream`, `download`, `getCoverArt` | original bytes, HTTP Range (R8); `maxBitRate`, `format`, `timeOffset` ignored; `getCoverArt` via the thumbnailer, `size` honoured |
| Annotation | `star`, `unstar`, `setRating`, `scrobble` | `scrobble` with `submission=false` → now playing; `true` → play count + last played |
| Bookmarks | `getBookmarks`, `createBookmark`, `deleteBookmark`, `getPlayQueue`, `savePlayQueue` | |

## Unsupported methods

Every other method, including `getPodcasts` & co., internet radio, `jukeboxControl`, chat, shares, user
management, `getScanStatus`/`startScan`, `getLyrics`, `hls`, `getVideos` and `getSimilarSongs`, returns
error **0** with message `"<method> is not supported by Seraph"` (FR-014). An unknown method name returns
the same error.

## Error codes used

| Code | When |
|------|------|
| 0 | unsupported method; internal error (message gives no internals) |
| 10 | missing required parameter |
| 20 | client version too old |
| 40 | Seraph auth failed |
| 42 | password/token auth attempted |
| 43 | conflicting auth parameters |
| 44 | invalid API key |
| 50 | acting on another user's data (e.g. `username` param) |
| 70 | id not found **or not visible to the caller** (never distinguishes the two) |

## Id formats

| Kind | Format |
|------|--------|
| song | 24-hex ObjectID (Track `_id`) |
| album | `al-<20 hex>` |
| artist | `ar-<20 hex>` |
| directory | `d:<base64url(musicFolderId + "/" + relPath)>`; a Music Folder root is its own id |
| playlist | 24-hex ObjectID |
| cover art | song id, album id, or artist id |

`path` on `child` elements is the Space path (`<spaceProviderId>/<path in space>`), never a physical path.
The Seraph app uses it to build WebDAV file URLs (R10).
