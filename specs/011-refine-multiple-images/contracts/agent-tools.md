# Agent Tool Contract (changes to [010](../../010-refine-image-with-ai/contracts/agent-tools.md))

## generate_image
`based_on: list[str] | None` replaces `based_on: str | None`.

- Each id is a Generated Image or Source Image of this chat; anything else refuses the whole call.
- Sent in the given order, then the proposal's images. Duplicates are sent once.
- The number of references must not exceed the model's limit; the refusal names both numbers and nothing is sent.
- With more than one Source Image in the chat, the tool appends the "Reference n is ..." line (research R6).

## Per-chat instruction
Lists every Source Image as `picture n = <id>`. The first message is a request to make one image from them as it
says, with all of them in `based_on` in picture order. Later changes use the latest Generated Image plus whichever
pictures the request names. A number that does not exist: ask, create nothing.

## Unchanged
`propose_reference_photos`, and the press-bound `proposal_id`.
