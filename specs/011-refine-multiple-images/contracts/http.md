# HTTP Contract (changes to [010](../../010-refine-image-with-ai/contracts/http.md))

## POST /api/v1/chat/refinements
Multipart, part `image` repeated 1 to 32 times; the order is the picture order.

`201`:
```json
{"session": {"...": "..."}, "source_image": {"id": "a", "media_type": "image/jpeg", "created_at": "..."},
 "source_images": [{"id": "a", "...": "..."}, {"id": "b", "...": "..."}]}
```
`source_image` is the first one, kept for older apps.

| Status | When | `detail` |
|---|---|---|
| 409 | refinement unavailable | text |
| 413 | an image over 40 MB | `{"picture": n}` |
| 413 | more than 32 images | `{"limit": 32}` |
| 415 | an image cannot be read | `{"picture": n}` |

Any error leaves no chat.

## GET /api/v1/chat/sessions/{id}/messages
The first user message carries `source_images` (ordered) and `source_image` (the first).
