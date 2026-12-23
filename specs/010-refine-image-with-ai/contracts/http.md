# Chat API changes

All under `/api/v1/chat`, already forwarded by the gateway. Signed-in user as for the other routes.

## `GET /capabilities`

`200 {"image_refinement": true}`. `false` when no image model is configured, it takes no input images, or
the provider cannot be asked.

## `POST /refinements`

`multipart/form-data`, one file part `image` (at most 40 MB).

`201`:

```json
{ "session": { "...": "as POST /sessions" },
  "source_image": { "id": "…", "media_type": "image/jpeg", "created_at": "2026-12-23T10:00:00Z" } }
```

`409` refinement unavailable, `413` too large, `415` not a readable image. On any error nothing is created.

The app then sends the prompt with the existing `POST /sessions/{id}/messages/stream`.

## `GET /sessions/{id}/images/{image_id}`

Also serves the chat's Source Image. Same headers and `404` rule.

## `GET /sessions/{id}/messages`

Every message gains `source_image` (default `null`), set on the first user message of a refinement chat.

## Reference Photos (stream events and history)

`images[].reference_photos[]` and `proposal.photos[]` are `{"provider_id", "path"}`; `person` is gone.

## `DELETE /sessions/{id}`

Also deletes the Source Image.
