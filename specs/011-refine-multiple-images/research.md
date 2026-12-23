# Research: Refine Several Images with AI

Builds on [spec 010's research](../010-refine-image-with-ai/research.md). Only what changes is listed.

## R1 Pick order
**Decision**: Use the order of `GalleryGridController.selected`. `selectedItems()` re-orders the mirror's rows by it.
**Rationale**: the set is insertion-ordered, so removing an id closes the numbers up (FR-002) with no new state.
**Alternatives**: a separate ordered list (two structures to keep in step).

## R2 Hand-over
**Decision**: the existing `POST /api/v1/chat/refinements` takes the `image` part repeated, in order. All images are
read and sanitized first, then the chat and every Source Image are written in one transaction (FR-004).
**Rationale**: one request gives all-or-nothing for free; one part stays valid, so an older app keeps working.
**Alternatives**: one upload per image (needs cleanup of half-made chats).

## R3 Upper bound on the upload
**Decision**: the server refuses more than 32 images (413), and keeps the 40 MB limit per image. The app checks
nothing.
**Rationale**: an abuse guard at the trust boundary, above what image models take; not the model's limit (FR-009).
**Alternatives**: no bound (an accidental "several hundred" selection is decoded and stored).

## R4 Storage
**Decision**: `source_images` gets `position` (1 upwards); unique `session_id` becomes unique
`(session_id, position)`. Migration `0005` in `db/migrations.py`.
**Rationale**: the table exists on deployed servers and `create_all` does not alter it.

## R5 Using several images
**Decision**: `generate_image(based_on=...)` takes a list of ids of this chat (Generated and Source Images), sent in
the given order, before any proposal images. The per-chat instruction lists "picture n = id". A first turn passes all
Source Images in picture order.
**Alternatives**: a second argument for source images (two ways to say the same thing).

## R6 Telling the image service which is which
**Decision**: when the chat has more than one Source Image, the tool appends one line to the prompt it sends:
"Reference 1 is the earlier result. Reference 2 is picture 3." The stored prompt is the sent one.
**Rationale**: in a follow-up the reference number differs from the picture number. FR-006 should not depend on the
chat model getting that right.

## R7 The model's limit
**Decision**: unchanged check in `generate_image`; its message names the limit and how many were asked for. Nothing
is dropped. The photos stay in the chat, so the user can name a subset.

## R8 Consent
**Decision**: unchanged. Source Images need no button within their chat; a proposal's images need the press that
started the turn.

## R9 Which selections
The gallery holds only photos, so every selection qualifies; no filter is needed for FR-001.
