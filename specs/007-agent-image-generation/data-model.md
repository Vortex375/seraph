# Data Model: Image Generation in the Seraph Agent

Both tables are in the agents' Postgres (`agents/documents/models.py`) and are created by `create_all`. Existing tables
don't change.

## `generated_images` (Generated Image)

| Column | Type | Notes |
|---|---|---|
| `id` | varchar(36), PK | UUID; the model and the app refer to the image by it |
| `session_id` | FK `chat_sessions.id`, `ON DELETE CASCADE`, indexed | owner = the session's `user_id` |
| `assistant_message_id` | varchar(255), **unique** | the turn's `run_id`; at most one image per answer (FR-004) |
| `prompt` | text | as sent to the image model |
| `media_type` | varchar(64) | as returned: `image/png`, `image/jpeg` or `image/webp`; anything else is an error |
| `data` | bytea (`LargeBinary`) | the image itself, unchanged, max. 32 MB |
| `reference_photos` | JSON | `[{person, provider_id, path}]` in Space coordinates; includes those of `based_on_id` |
| `based_on_id` | varchar(36), nullable | the image it was refined from, same session |
| `created_at` | timestamptz | |

**Lifetime**: written once when the provider returns the image, in its own transaction, never updated. Deleted only with the
session. If the turn fails later, the image stays with the failed answer. If the chat was deleted meanwhile, the insert
fails on the foreign key and the image is dropped.

**Loading**: lists of messages must not load `data` (deferred column).

## `reference_proposals` (Reference proposal)

| Column | Type | Notes |
|---|---|---|
| `id` | varchar(36), PK | |
| `session_id` | FK `chat_sessions.id`, `ON DELETE CASCADE`, indexed | |
| `assistant_message_id` | varchar(255), **unique** | the answer that shows it |
| `photos` | JSON | `[{person, provider_id, path}]`, 1 up to the model's limit |
| `status` | varchar(16) | `open`, `confirmed`, `declined` |
| `created_at` | timestamptz | |

```text
open ──confirm button──▶ confirmed   (API only)
open ──newer proposal in the same chat──▶ declined
```

- `confirmed` and `declined` are final.
- A confirmed proposal stays usable in its session, so the user can ask again after a provider failure without confirming
  the same photos twice. The model can't change its photos.

`SessionService.delete_session` deletes both tables' rows explicitly, like the existing ones.

Reference Photo bytes are never stored; only their coordinates are.

## Per-turn state (`ChatDeps`, in memory)

| Field | Purpose |
|---|---|
| `session_id` | scope for the store |
| `images` | the image service, `None` when not configured |
| `photo_search_used` | set by `search_photos` and `propose_reference_photos`; blocks `generate_image` (R6) |
| `generation_attempted` | set before the provider call; blocks a second attempt |
| `generated_image`, `proposal` | what the turn produced, for the stream events |

## App

- `ChatMessage` gains `images: List<ChatImage>` and `proposal: ChatReferenceProposal?`; both missing on old messages.
- `ChatImage`: `id`, `sessionId`, `mediaType`, `createdAt`, `referencePhotos`, `basedOnId`.
- `ChatReferenceProposal`: `id`, `status`, `photos`.
