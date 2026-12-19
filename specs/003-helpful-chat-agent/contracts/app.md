# App contracts (routes and chat API)

## Chat API: message citations (agents, extended)

`GET /v1/chat/sessions/{id}/messages` (`ChatMessageResponse.citations`, today `FileCitationResponse`) and the
cumulative `citations` of the stream's turn events (`POST …/messages/stream`) carry each link as:

```json
{ "provider_id": "", "path": "", "label": "Kid A", "kind": "album", "target_id": "al-42",
  "context_id": null, "ref": "L2" }
```

Keys added by this feature may be missing (legacy rows); the app then treats the link as a file link, as
today.

## Inline links in answers

Markdown links with the `ref:` scheme, e.g. `[Kid A](ref:L2)`. The app resolves them only against the same
message's links. An unknown ref renders as plain text, and any other scheme (`http:`, `file:`, …) is not
followed from agent answers.

## Routes (new or changed)

| Route | Shows | Back |
|---|---|---|
| `/chat/session?id=<sessionId>` | one conversation, its own top bar (back, title) | `/chat` (pop, or `offNamed` when opened directly) |
| `/music/album?id=<albumId>[&track=<trackId>]` | album page; with `track`, that track highlighted and scrolled to | pop, or `/music` when opened directly |
| `/music/playlist?id=<playlistId>` | playlist page | pop, or `/music` when opened directly |

Existing routes used by links: `/view?path=<space>/<path>`, `/files?path=/<space>/<path>` (paths
URL-encoded with `Uri.encodeQueryComponent`).

A music route whose id no longer exists shows "No longer available".
