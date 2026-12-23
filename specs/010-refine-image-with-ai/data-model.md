# Data Model

## `source_images` (new)

| Column | Type | Notes |
|---|---|---|
| `id` | string(36), PK | Used by the image route and `based_on` |
| `session_id` | FK `chat_sessions.id`, cascade, unique | One per chat |
| `media_type` | string(64) | `image/jpeg` or `image/png` |
| `data` | binary, deferred | Sanitized (research R3) |
| `created_at` | timestamptz | |

- Created in one transaction with its chat (title "New chat", so it is named after the first turn).
- Readable only through its chat's owner. Deleted with the chat.
- Never changed. Never in a Space, the file index or Gallery Mode.

## `generated_images` (unchanged)

`based_on_id` may now hold a `source_images.id`. A version made from the Source Image has no
`reference_photos` unless Persons were added and confirmed.

## Chat history

The first user message of the chat carries `source_image` (derived, not stored on the message).
