# Chat API changes

All under `/api/v1/chat`, which the gateway already forwards. Older apps ignore the new fields and the new event.

## `POST /sessions/{session_id}/messages/stream`

```json
{ "message": "Use these photos", "confirm_proposal_id": "0b1c…" }
```

`confirm_proposal_id` is optional. The change `open` → `confirmed` is one conditional update before the turn starts. If the
proposal is unknown, in another session or not `open`: `409`, and no turn starts. Without the field,
proposals are left as they are; a new proposal sets the session's older open ones to `declined`.

### Stream events

`delta`, `done` and `error` gain two cumulative fields:

```json
{ "id": "…", "role": "assistant", "type": "done", "citations": [],
  "images": [{ "id": "7f3a…", "media_type": "image/png", "created_at": "2026-12-21T18:04:11Z", "based_on_id": null,
               "reference_photos": [{ "person": "Anna", "provider_id": "photos", "path": "/2024/a.jpg" }] }],
  "proposal": null }
```

`proposal`: `{ "id", "status", "photos": [{ "person", "provider_id", "path" }] }` or `null`.

New event when image generation starts:

```json
{ "id": "…", "role": "assistant", "type": "status", "activity": "generating_image", "citations": [] }
```

It ends with the next event of another type. While nothing else is sent, a comment line `: keep-alive` follows every 15 s.

## `GET /sessions/{session_id}/messages`

Every message gains `images` (default `[]`) and `proposal` (default `null`), in the same form.

## `GET /sessions/{session_id}/images/{image_id}`

The stored bytes. `200` with the stored `Content-Type`, `Cache-Control: private, no-store`,
`X-Content-Type-Options: nosniff`. `404` if the chat or image doesn't exist or belongs to another user, without telling these
cases apart.

## `DELETE /sessions/{session_id}`

Also deletes the chat's Generated Images and proposals. Copies saved to a Space remain.
