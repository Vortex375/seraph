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
belongs to the chat and user. No new tool, and adding a Person later still works (their photos follow,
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
