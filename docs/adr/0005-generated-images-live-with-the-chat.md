---
status: accepted
date: 2026-12-21
---

# Generated Images live with the chat

A Generated Image must remain available on every device for as long as its chat,
without becoming visible in Gallery Mode or photo search. Saving a copy to a Space
is a separate, explicit user action; until then the chat itself is the image's home.

## Decision

Store the image bytes in the agents' Postgres database (`agents-db`), in a new
`generated_images` table whose rows belong to a chat session. An image's lifetime
is its chat's lifetime: there is no expiry and no cleanup job. **Save** copies the
bytes to a Space and leaves the row alone.

| Place | Holds the image? |
|---|---|
| `agents-db`, volume `agents-pgdata` | yes, the only stored copy until the user saves one |
| Any Space / file provider | only after Save |
| Device | in memory while shown; the image response is `Cache-Control: private, no-store` |
| OpenRouter / Google | no download link is requested (`b64_json`); their own retention terms were not found |
| Agent message history (`chat_sessions.agent_state`) | no, only the image's id |

## Considered options

**The `agents-data` volume (`/data`).** Rejected: although it is already mounted and
unused by agents code, it would make the database smaller at the cost of two stores
to keep consistent, cleanup after crashes and deleted chats, and a second thing to
back up.

**A hidden folder in a Space or its own file provider.** Rejected: it would give the
agent write access, against FR-022, and bring the images into indexing.

**Redis or a temp directory with expiry.** Rejected: images would vanish from old
chats, contradicting FR-019.

**Only on the device.** Rejected: the image would not be available on the user's
other devices.

## Consequences

- Deleting a chat deletes its images in the same transaction, so no orphaned files
  can remain.
- Ownership is checked with the same `session.user_id` rule as the chat's messages.
- The images are outside every file provider, so the File Index, Gallery Mode and
  photo search cannot see them (FR-011).
- The images are included in whatever backup covers the chats.
- The database grows by an estimated 1 to 2 MB per image, about 1 to 2 GB per 1,000
  images. That is fine for a household; if it stops being fine, the bytes can move
  to files behind the same endpoint.

## Note (spec 010)

Source Images (the sanitized copy of an image the user chose to refine, table `source_images`) are kept the same
way: in `agents-db`, owned by their chat, readable only by its owner and deleted with it, never in a Space.
