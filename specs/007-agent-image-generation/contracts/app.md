# App

## Answer card

- **Generated Image**: large, one per answer, with a visible label "Generated image". Photos of the library keep today's
  small thumbnail strip. Tap → `/chat/image`.
- **Based on**: under an image with Reference Photos, their thumbnails with the heading "Based on these photos".
- **Proposal**: the thumbnails with the person's name, the text "These photos will be sent to the external image service",
  and the button "Use these photos". Only for `open`; otherwise "Confirmed" or "Not used". The button is disabled while an
  answer is running. Tapping sends "Use these photos" with `confirm_proposal_id`; on `409` the chat is reloaded.
- **Progress**: with a `status` event, "Creating image…" next to the existing spinner.
- **Loading failure**: a placeholder with a retry button. On `404`: "No longer available".

## Route `/chat/image?session=<id>&image=<id>`

Full-screen preview, black background, same behaviour as the gallery's viewer:

- zoom up to 4x, pan while zoomed;
- tap: hides the app bar and the system bars; tap again shows them;
- closing always restores the system bars;
- app bar: back, "Generated image", **Save**.

Back returns to the chat at the same position. Opened directly by its link, back goes to the chat.

## Save

1. `FolderPickerDialog`; cancel does nothing.
2. Name: `generated-<yyyyMMdd-HHmmss>-<first 8 characters of the id>.<png|jpg|webp>`, from the image's creation time.
3. Name taken, including a conditional-PUT collision → ` (1)`, ` (2)` and so on, whatever the size of the existing file.
4. Atomically create with `If-None-Match: *` (never an unconditional `put`), then `statSize` must equal the number of bytes.
5. Message "Saved to <Space>/<folder>/<name>", or the reason it failed, for example a read-only Space.

The button is disabled while saving. Saving again makes a second copy.
