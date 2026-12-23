# Research: Refine an Image with AI

## R1. The app uploads the bytes it is showing

**Decision**: multipart upload from the viewer (device copy first, else the server original; the gallery
viewer's existing order).
**Rationale**: one path for device-only photos, gallery items and files; the server needs no path
resolution or access check, because the user's own client already read the image.
**Alternatives**: send `provider_id`/`path` and let agents fetch it: does not work for device-only photos.

## R2. Create the chat first, then send the prompt as a normal message

**Decision**: `POST /api/v1/chat/refinements` creates chat + Source Image; the existing stream endpoint runs
the turn.
**Rationale**: streaming, progress, errors, reload polling and draft restore stay untouched.
**Alternatives**: one request that uploads and streams: needs a second way into the chat controller.
**Known limit**: if the create request succeeds but its response is lost, a chat without messages remains
(FR-012 is not met in that one case). The user can delete it.

## R3. Sanitize on the server with Pillow

**Decision**: decode, apply EXIF orientation, limit the long edge to 2048 px, re-encode as JPEG (PNG if
transparent), keep only the colour profile. Refuse uploads over 40 MB (413) and undecodable data (415).
Run off the event loop.
**Rationale**: FR-009 has to hold whatever the client sends. The thumbnailer only reads files in a
provider, so it cannot serve device-only photos.
**Consequence**: formats Pillow cannot read, notably HEIC and camera RAW, are refused with a message.
HEIC support (`pillow-heif`) can be added later. Animated files use the first frame.

## R4. The Source Image is its own table, usable as `based_on`

**Decision**: `source_images`, one row per chat. `generate_image(based_on=<source id>)` falls back to it.
**Rationale**: the tool already sends the `based_on` image first as the reference and checks that it
belongs to the chat and user. No new tool, and adding another photo later still works (it follows,
with the usual confirmation). Keeping it out of `generated_images` stops it being listed or marked as
generated.
**Alternatives**: a `kind` column on `generated_images`: needs a migration and a filter at every reader.

## R5. The chat model gets the image's id, not its pixels

**Decision**: a per-turn instruction: this chat refines Source Image `<id>`; change it with `based_on`,
keep everything not asked for, go back to it when the user asks for the original. The image model receives
the pixels.
**Rationale**: the configured chat model may not accept images, the photo would go to a second provider,
and the bytes would end up in the message history.
**Consequence**: the agent cannot describe the photo. Asked "what is in this photo?", it says so and asks
what to change.

## R6. Availability is asked from the server

**Decision**: `GET /api/v1/chat/capabilities`; true when an image model is configured and takes at least one
input image. The app caches a successful answer and hides the button on `false` or error. Also hidden in
share mode.

## R7. Opening the chat

**Decision**: select the new session, send through the controller, then `Get.toNamed('/chat/session?id=…')`,
so back returns to the viewer. `ChatSessionView` must skip `selectSession` when that chat is already active:
on wide layouts it reselects today, which would cancel the running reply stream.

## R8. The proposal tool takes only images

**Decision**: `propose_reference_photos(images)`, each image `{provider_id, path}` in Space coordinates, the
form `search_photos` returns. `people` and `exclude` are removed with `ReferencePhotoPipeline.pick` and its
portrait search, per-person limit and name checks. The pipeline keeps the access check, Thumbnail check and
`load`, and no longer needs the gallery.
**Rationale**: user decision (smallest API surface); finding photos already has tools.
**Alternatives**: keep `people` beside `images`: two ways to do one thing. Pass link refs (`L1`): they are
numbered per turn, so they cannot point at an earlier answer's results.
**Consequences**: handling ambiguous or unknown names moves from the tool into the instructions, fed by the
search's `ambiguous` and `unresolved`. One search per named person, because a search returns only photos that
show all of them.

## R9. All or nothing, checked at proposal time

**Decision**: deduplicate; refuse an empty list, more images than the model accepts (naming the limit), and any
image that the user cannot open, is a folder, is not an image by its file type, or yields no Thumbnail.
The file type check is needed because the thumbnailer also answers for audio files (their album art). Nothing is stored on refusal. `load`
checks access again at send time, as today.
**Consequence**: a chosen photo is sent as its 1024 px Thumbnail, while a Source Image from the viewer keeps
up to 2048 px (R3). Accepted: this is what Reference Photos already do.

## R10. Reference Photos have no person name

**Decision**: stored and returned as `{provider_id, path}`. The server no longer appends the
"reference N shows ..." line; the instructions tell the model to say in its description who is who, numbering
the references in order: the image being changed first, then the proposal's images. The app labels a reference
with its file name.
**Compatibility**: old rows keep an ignored `person` key; an older app shows an empty label.
