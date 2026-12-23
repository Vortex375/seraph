# Feature Specification: Refine an Image with AI

**Feature Branch**: `010-refine-image-with-ai`

**Created**: 2026-12-23

**Status**: Draft

**Input**: User description: "Image generation follow-up: when viewing an image on the gallery or file viewer, I want to have a button \"refine this image with AI\" on the toolbar. When I press it I can input a prompt. When I confirm the prompt the image is sent to a new chat session in Seraph agents and the app navigates to that chat session. The agent is given the selected image and the prompt with instructions to refine the image based on my inputs. Afterwards this behaves the same as the existing image generation feature, i.e. the \"refined\" image stays in the chat conversation and I can optionally choose to save it, refine it further etc."

Builds on [spec 007](../007-agent-image-generation/spec.md) (image generation in the chat). Vocabulary:
[CONTEXT.md](../../CONTEXT.md) (Gallery Item, Space, Generated Image, Reference Photo). The image the user
chooses to refine is called the **Source Image** here; add it to `CONTEXT.md` before it appears in code.

**Extension (2026-12-23)**, from the user: "The existing refinement feature makes no sense. The Agent told me
that it can not specify or hand-pick the reference picture. It can only name a person [...]. I should be able to
search for _any_ picture (including pictures of a person), then pick (or let the Agent pick) a photo for
refinement. Before that photo is sent to the external model, it requires the user's permission via clicking in the
conversation."

This corrects spec 007: there, library photos can only be proposed by naming a Person, and the photos are chosen
for the agent. Here the user, or the agent on the user's behalf, chooses the exact photos. The click in the
conversation stays.

Follow-up decision, from the user: "the person name argument should also be removed from the proposal tool
(minimize API surface), it only accepts the list of images". Finding people is the photo search's job; proposing
takes images and nothing else (no names, no exclusion list).

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Refine an image from a viewer (Priority: P1)

A user is looking at a photo in Gallery Mode. They tap "Refine this image with AI" in the toolbar, type "remove
the people in the background and make the sky warmer", and confirm. The app opens a new chat that shows their
photo and their words, and the agent answers with a refined version of the photo.

**Why this priority**: This is the feature.

**Independent Test**: Open a photo in the gallery viewer, use the button, enter a change; a new chat opens with
the photo, the prompt and a refined image, and the original file is unchanged.

**Acceptance Scenarios**:

1. **Given** a photo open in the gallery viewer, **When** the user looks at the toolbar, **Then** there is a
   "Refine this image with AI" button.
2. **Given** an image file open in the file viewer, **When** the user looks at the toolbar, **Then** the same button
   is there.
3. **Given** the user tapped the button, **When** the prompt input opens, **Then** it shows that the image will be
   sent to an external image service, and confirm is unavailable while the prompt is empty.
4. **Given** a prompt was entered, **When** the user confirms, **Then** the app opens a new chat whose first message
   shows the Source Image and the prompt, and image creation is shown as in progress.
5. **Given** the new chat, **When** the image is ready, **Then** the answer shows a Generated Image that keeps the
   Source Image recognisable apart from the requested change.
6. **Given** the prompt input is open, **When** the user cancels, **Then** nothing is sent, no chat is created and
   they are still on the same image.
7. **Given** the new chat, **When** the user goes back, **Then** they return to the image they started from.

---

### User Story 2 - Carry on as with any generated image (Priority: P2)

In the new chat the user opens the result full screen, saves it to a folder, or writes "a bit less orange". The
next version is based on the previous one.

**Why this priority**: Expected by the request, and mostly provided by spec 007 already.

**Independent Test**: In a chat started by refining, ask for one more change, then save the result.

**Acceptance Scenarios**:

1. **Given** a refined image, **When** the user asks for a further change, **Then** a new version based on it is
   shown, the earlier one stays, and no new confirmation is asked for.
2. **Given** a refined image, **When** the user asks to "start again from the original", **Then** the next version
   is based on the Source Image.
3. **Given** a refined image open full screen, **When** the user saves it, **Then** it behaves as in spec 007: a new
   file, never replacing the original or any other file.
4. **Given** the chat, **When** the user reopens it later or on another device, **Then** the Source Image, prompt and
   all versions are still shown.

---

### User Story 3 - Pick any photo in the chat and use it (Priority: P1)

A user writes "show me photos of the old harbour". From the results they write "take the second one and make it a
watercolour". The agent shows exactly that photo, says it will be sent to the external image service, and waits.
The user taps the confirm button and gets the watercolour. Or the user writes "pick the best one and make it a
watercolour", and the agent chooses which photo to propose.

**Why this priority**: Without it the chat cannot work with a photo the user can see in front of them. This is a
defect in what spec 007 delivered, and it does not depend on the viewer button.

**Independent Test**: Search for photos with no person in them, ask to change the second result, confirm; the
proposal shows that photo and the result is a changed version of it.

**Acceptance Scenarios**:

1. **Given** photo search results in the chat, **When** the user asks to change one they point out ("the second
   one", "the one from the harbour folder"), **Then** the agent proposes exactly that photo and waits.
2. **Given** results, **When** the user asks the agent to choose ("use whichever fits best"), **Then** the agent
   proposes photos from those results and waits.
3. **Given** a proposal, **When** the user taps the confirm button, **Then** exactly the shown photos are sent and
   the answer shows the result and the photos it was based on.
4. **Given** a proposal, **When** the user types "yes" without tapping the button, **Then** nothing is sent.
5. **Given** a proposal, **When** the user says "no, the first one", **Then** a new proposal with that photo replaces
   it and nothing has been sent.
6. **Given** an image file the agent found by name or folder rather than by photo search, **When** the user asks to
   change it, **Then** it can be proposed the same way.
7. **Given** one message that asks for both ("find a photo of my bike and put it on a mountain"), **When** the agent
   answers, **Then** it shows the photo it picked as a proposal; nothing is generated before the click.
8. **Given** "Anna on the moon", **When** the agent has searched for Anna and proposed photos from the results,
   **Then** the user can swap any of them for one they point out, and the agent proposes the new set.

---

### Edge Cases

- Image generation is not set up, or the image model does not accept photos: the button is not offered. If this
  only becomes known after confirming, the chat says why no image was made.
- No connection, or the image cannot be handed over: the user sees a message, stays on the image with their prompt
  intact, and no empty chat is left behind.
- The service refuses or fails after the chat exists: as in spec 007, the chat explains it, keeps the Source Image
  and the prompt, and the user can ask again without going back to the viewer.
- The user presses confirm twice: only one chat and one image are created.
- A photo that exists only on the device: it can be refined; it is not added to any Space or Gallery Source Folder.
- A very large image or a format the image service cannot read: it is converted or downscaled automatically; if
  that is impossible, the user is told and nothing is sent.
- The original is moved or deleted after the chat was started: the chat keeps working from its own copy.
- Videos, and files that are not images: no button.
- Items opened through a Share Link by someone without an account: no button.
- It is unclear which photo the user means: the agent asks, and proposes nothing until it knows.
- The user points at a photo that is no longer there or that they may no longer open: the agent says so and
  proposes nothing.
- More photos are chosen than the image model accepts: the agent says the limit and asks which to keep.
- The agent cannot see pictures. When it chooses, it goes by what the search returned (ranking, file names and
  folders), so the choice can be wrong. The proposal shows the photos before anything is sent.
- A search asks only to see photos: results are shown and nothing is proposed or generated.
- A prompt that asks for no change to the picture ("what is in this photo?"): the agent answers or asks what to
  change, and creates no image.

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: The toolbars of the gallery photo viewer and of the file viewer (when it shows an image) MUST offer
  "Refine this image with AI" to signed-in users, on Android and web.
- **FR-002**: The button MUST NOT be offered when image refinement is unavailable on the server.
- **FR-003**: The button MUST open a prompt input that names the fact that the image is sent to an external image
  service, can be cancelled, and cannot be confirmed empty.
- **FR-004**: Confirming MUST create a new chat containing the Source Image and the prompt, start the agent on it,
  and take the user to it. Each confirmation creates at most one chat.
- **FR-005**: The agent MUST treat the first message as an explicit request to change the Source Image according to
  the prompt, keeping everything the prompt does not ask to change.
- **FR-006**: Confirming the prompt counts as the user's consent for that one Source Image within that chat. No
  second confirmation is asked. All other photos need the confirm button (FR-015).
- **FR-007**: The Source Image MUST be shown in the chat, visually distinct from Generated Images.
- **FR-008**: The chat MUST keep its own copy of the Source Image, visible only to its owner and deleted with the
  chat. It MUST NOT appear in any Space, Gallery Mode or file or photo search.
- **FR-009**: The Source Image MUST be sent without the location and camera data stored in the file.
- **FR-010**: The original file or device photo MUST NOT be changed, moved or deleted.
- **FR-011**: After the first answer the chat MUST behave like any chat under spec 007: further refinement, full
  screen preview, Save, failure handling and one image per request.
- **FR-012**: If the hand-over fails before the chat exists, the user MUST keep their prompt and be able to retry,
  and no empty chat MUST remain.

**Choosing photos in the chat** (User Story 3; extends spec 007 FR-012 to FR-018)

- **FR-013**: The agent MUST be able to propose specific images as Reference Photos: any image the user can access
  that the agent found by photo search, file search or folder listing, with or without people in it.
- **FR-014**: The user MUST be able to choose by pointing out a photo in words, or leave the choice to the agent.
- **FR-015**: Every proposal MUST show the exact images and state that they go to an external service. Nothing is
  sent until the user taps the confirm button, whoever chose the photos. One tap allows one send, in the answer
  that follows it; sending the same photos again needs a new proposal and tap. The system MUST enforce this whatever
  the language model does or the message text says.
- **FR-016**: Only images the user may open MUST be proposable, checked when proposed and again when sent. Anything
  else, including an image the agent made up, MUST be refused.
- **FR-017**: Proposing MUST take only the images. For a named Person the agent MUST first find photos with photo
  search, one search per person, and then propose from the results. It MUST still ask which Person is meant when a
  name is ambiguous, and MUST NOT generate a made-up person when a name is unknown or has no usable photos (spec
  007 FR-017). Who is in which photo is told to the image service in the description.
- **FR-018**: A confirmed photo MUST be usable both as the picture to change and as a reference for a new image, as
  the user's words ask, and stays confirmed for the versions that follow from it (spec 007 FR-013).

### Key Entities

- **Source Image**: The image the user chose to refine. Belongs to one chat as a copy; the starting point of its
  chain of Generated Images. Plays the role of a confirmed Reference Photo, but may also be an image that is not in
  the library (a device-only photo).
- **Generated Image** (spec 007): Its chain starts at the Source Image or at confirmed Reference Photos.
- **Reference Photo** (spec 007, widened): Any image the user confirmed as input, chosen by the user or the agent.
  It need not show a person or be a Gallery Item. It is no longer recorded with a person's name, so the chat shows
  the photos used without names.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: From an open image, a user reaches the new chat with at most one button press, typing the prompt and
  one confirmation.
- **SC-002**: The new chat is shown within 5 seconds of confirming for a photo of up to 15 MB on a home network.
- **SC-003**: 90% of refined images appear within 60 seconds.
- **SC-004**: On a test set of 20 images with a single requested change, at least 16 results show the change and are
  still recognised as the same picture.
- **SC-005**: Across all tests, no original is altered and no image is sent without the user's confirmation.
- **SC-006**: On 20 requests that point out one photo in a list of results, at least 19 proposals show that photo.

## Assumptions

- The viewer button takes one image. In the chat, several images can be proposed together. Either way one image is
  generated per request.
- No masking, brush or crop tools: the change is described in words only.
- A photo that is only on the device cannot be found by the agent; refine it with the viewer button.
- There is no tap-to-select in the chat's search results: photos are pointed out in words. The viewer button also
  works on a result opened from the chat.
- The button is only in the two viewers named. Grid multi-select, the music player and the Generated Image preview
  are out of scope (in a chat, refining is done by typing).
- The chat is named from the prompt the same way other chats are named.
- Accepted exception to FR-012: if the chat is created but the answer never reaches the app, a chat without
  messages remains and the user can delete it.
- Confirming the prompt is sufficient consent because the user picked the exact image themselves; spec 007's
  separate confirmation exists for photos picked inside the conversation.
- This lifts, for the viewer button only, spec 007's exclusion of attaching a photo to a chat message.
- Depends on spec 007 and its configuration (image model, provider). The Angular web app is out of scope.
