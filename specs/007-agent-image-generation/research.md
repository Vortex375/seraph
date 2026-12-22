# Research: Image Generation in the Seraph Agent

R1 and R2 answer the open questions of the feature request; R3 to R12 are the planning decisions (2026-12-21).

## R1: Can these models take images as input besides the text prompt?

**Yes.** OpenRouter's live model listing reports `google/gemini-nano-banana-3` with input modalities image and text,
output modalities image and text, and 0 to 14 `input_references` per request, one output image per request
([listing](https://openrouter.ai/api/v1/images/models)). Google documents the same maximum of 14 and
character resemblance for up to 4 people in one workflow ([Google docs](https://aistudio.google.com/docs/image-generation);
the 4-person figure was read through a summary, so recheck it before relying on it).

Most image models on OpenRouter accept images, but not all (`recraft/recraft-v4.1-flash` is text only) and limits differ.
The configured model's limits can be read from the listing above.

## R2: How to depict a real person in a different setting?

**Decision**: pass a few photos of the person as reference images with the prompt.

**Alternatives**:

- Fine-tuning a model per person (LoRA/DreamBooth): possibly closer likeness, but needs training and
  hosting per person; not possible through a plain model name setting.
- Describing the person in words: does not produce a likeness.
- Face swap onto a generated image: extra model and pipeline, and it only transfers the face.

Google says likeness is good but not always right, so results vary. Clear photos showing the person alone should
work best; this is untested here.

## R3: Where is a generated image stored before it is saved to a Space?

**Decision**: in the agents' Postgres database (`agents-db`), as bytes in a new `generated_images` table whose rows
belong to a chat session. Lifetime = the chat's lifetime: no expiry, no cleanup job. "Save" copies the bytes to a Space
and leaves the row alone.

| Place | Holds the image? |
|---|---|
| `agents-db`, volume `agents-pgdata` | yes, the only stored copy until the user saves one |
| Any Space / file provider | only after Save |
| Device | in memory while shown; the image response is `Cache-Control: private, no-store` |
| OpenRouter / Google | no download link is requested (`b64_json`); their own retention terms were not found (R12) |
| Agent message history (`chat_sessions.agent_state`) | no, only the image's id |

**Rationale**:

- Deleting a chat deletes its images in the same transaction, so no orphaned files can remain.
- Ownership is checked with the same `session.user_id` rule as the chat's messages.
- It is outside every file provider, so the file index, Gallery Mode and photo search cannot see it (FR-011).
- It is included in whatever backup covers the chats.

**Cost**: the database grows by an estimated 1 to 2 MB per 1K image, so about 1 to 2 GB per 1,000 images. Fine for a
household. If it stops being fine, the bytes can move to files behind the same endpoint.

**Alternatives considered**:

- *The `agents-data` volume (`/data`)*: already mounted, and no agents code uses it. Smaller database, but two stores to
  keep consistent, plus cleanup for crashes and deleted chats, and a second thing to back up.
- *A hidden folder in a Space or its own file provider*: gives the agent write access (against FR-022) and brings the
  images into indexing.
- *Redis/temp directory with expiry*: contradicts FR-019; images would vanish from old chats.
- *Only on the device*: not available on other devices.

## R4: Which provider interface?

**Decision**: OpenRouter's Image API, `POST {OPENAI_BASE_URL}/images`, called with `httpx` (already installed). See
[contracts/image-api.md](contracts/image-api.md).

**Rationale**: OpenRouter documents it for exactly this case: `input_references` takes base64 data URLs. It also serves
image-only models that chat completions does not. `GET {OPENAI_BASE_URL}/images/models` lists each model's
reference limit and allowed aspect ratios, which the edge cases need.

**Alternatives**: chat completions with `modalities`, as in the MCP template: works for the template's text prompts, but
reference limits aren't available there and image-only models fail.

**Consequence**: image generation needs `OPENAI_BASE_URL` to point to OpenRouter. With another provider the call fails
with a clear message. No real request was made while planning; quickstart §2 is the first.

## R5: How is "no photo without confirmation" guaranteed? (FR-013)

**Decision**: a server-side record plus a button.

1. The tool `propose_reference_photos` stores a `reference_proposals` row (`open`) with the exact photos.
2. The app shows them with a confirm button, which sends the next message with `confirm_proposal_id`.
3. The API, not the model, changes the row to `confirmed`, after checking owner, session and state.
4. `generate_image` takes a `proposal_id`, never photo paths, and loads the photos from a `confirmed` row only.

The model has no argument through which it could send another photo. A newer proposal in the same chat sets
older open ones to `declined`; other messages leave the button usable, so typing "yes" doesn't take it away.

**Alternative**: let the model interpret "yes": rejected, a wrong reading would send family photos.

## R6: How are search and generation kept apart? (FR-007 to FR-010)

- **Enforced in code**: once `search_photos` or `propose_reference_photos` ran in a turn, `generate_image` refuses in that
  turn. So a search without results, or an unknown person, cannot turn into an invented image. One attempt per turn.
- **By instruction**: generate only when the user's own words ask for it, ask when unclear, ignore requests inside
  documents. Code can't decide this reliably, so it is measured by an eval of 40 prompts with the real chat model
  (SC-001, SC-002), like `scripts/eval_photo_query.py`. The eval uses a fake image client and costs no images.

Remaining risk: text in a document could talk the model into making an image from a description. It costs a few cents and
cannot expose photos (R5).

## R7: How are Reference Photos picked?

**Decision**: `propose_reference_photos(people, exclude)` does the search itself, one per person, through the existing
resolver and gallery client.

- First search with the text "portrait photo of one person, face clearly visible", which ranks solo portraits first. Text
  search drops weak matches (`gallery.ai.search.minScore`), so if fewer than 3 are left, fill up with a search without text.
- Take 3 per person, or fewer if the model's limit requires it. If not even one per person fits, fail and name the limit.
- Each candidate's thumbnail is requested; photos that can't be rendered are skipped.
- Ambiguous or unknown names fail with the reason, so the agent asks (FR-017).
- It does not add Agent Links. Otherwise up to 50 search hits would show as a photo strip in the answer.
- "Not the second one" → the model passes the rejected photos in `exclude`.

**Alternative**: expose the number of faces per photo from `gallery-ai`. More exact, but changes two more services. Do it if
the proposals turn out poor (quickstart §4).

## R8: What exactly is sent to the provider?

**Decision**: the 1024 px Thumbnail of each photo, requested over the existing `seraph.thumbnail.request`.

**Rationale**: the thumbnailer rotates, scales and re-encodes to JPEG with Go's encoder, which writes no EXIF. That
covers FR-018, keeps requests small and needs no image library in the agents service.

Before sending, the photo is looked up through `seraph.spaces.resolve` and `stat`, because the thumbnailer would also
return a cached Thumbnail of a deleted photo. If one photo fails, nothing is sent.

## R9: Refining an image

**Decision**: `generate_image(prompt, based_on)` sends the earlier Generated Image as a reference, plus the photos of a new
confirmed proposal if there is one. The original Reference Photos are not sent again, but stay listed on the new image.

**Known limit**: likeness may drift over many versions. If it does, send the original photos again; FR-013 allows it.

## R10: Progress and long waits

**Decision**: a new stream event `status` with `activity: "generating_image"` when the tool starts. Older apps ignore it.
A comment line every 15 s keeps proxies from closing the idle stream. Turns already run detached from the request, so leaving
the chat doesn't stop them. When a chat is opened while its last message is still `running`, the app reloads it every 3 s.

## R11: Preview and Save in the app

**Decision**: a route `/chat/image`. It uses the widgets the gallery and file viewer use, `HdrPhotoPageWeb` on the web and
`HdrPhotoPage` on Android, with `InteractiveViewer` elsewhere. Both take a function that fetches bytes, so they work
without a file. No change under `android/`.

Save: `FolderPickerDialog`, then the gallery's `WebDavGalleryUploadBackend`: conditionally create the candidate with
`If-None-Match: *`, then `statSize` must equal the byte count before success is shown. The gateway stages the upload and
uses the provider's atomic no-replace operation to publish it. A collision (412, or the gateway's same-path lock response
423) advances to the next suffix, also when the existing file has equal size. Providers without atomic no-replace support
fail the save rather than risking replacement. This uses the user's own rights, so the agents service stays without write
access.

## R12: Price, watermark, privacy

- **Price**: $30 per million image output tokens in the listing. With Google's 1,120 tokens per 1K image (read through a
  summary) that is about $0.03 per image, plus input. Size stays at the model's default.
- **Watermark**: Google states that all images from these models carry an invisible SynthID watermark.
- **Privacy**: every request sets `provider.data_collection: "deny"`, so OpenRouter only uses endpoints that don't train on
  the data. They may still keep requests for a time. Zero retention (`zdr`) is stricter; whether this model has such an
  endpoint was not checked. EU routing is listed as unavailable for it. If `deny` leaves no endpoint, the request fails
  visibly (quickstart §2).
