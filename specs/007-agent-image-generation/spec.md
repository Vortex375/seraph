# Feature Specification: Image Generation in the Seraph Agent

**Feature Branch**: `007-agent-image-generation`

**Created**: 2026-12-21

**Status**: Draft

**Input**: User description: "I want to add image generation capabilities to the Seraph Agent using image generation models like `google/gemini-nano-banana-3`. The Agent should be able to combine this with the existing image search capabilties. For instance I could prompt the agent to generate an image of a person in a certain setting. It would then first search for images of that person and use these as input resp. context to the image generation together with the prompt. But it should also be possible to just generate images from scratch based on a prompt. The Agent must never mix image generation and image search. Image generation must be explicitly requested by the user in the prompt. As a template I have an MCP image generation tool implementation in `/home/vortex/goose-extensions/mcp-image-gen/src/mcp_image_gen`. The model must be configurable with IMAGE_GENERATION_MODEL_NAME. Open questions to reasearch: can image generation models like nano banana use other images (in addition to text prompt) as input? Or how else would you generate an image of a real person in a different setting?"

Vocabulary: [CONTEXT.md](../../CONTEXT.md) (Space, Gallery Item, Gallery Source Folder, Photo Query). This
feature introduces two new terms, **Generated Image** and **Reference Photo** (see Key Entities), to be added
to `CONTEXT.md` before they appear in code.

Research on the open questions: [research.md](research.md). In short: yes, these models accept photos
alongside the text prompt, and that is the way to depict a real person in a new setting.

## Clarifications

### Session 2026-12-21

- Q: Where are generated images kept? → A: With the chat, and deleted with it. A Save action puts a copy in a
  folder the user picks. The agent itself stays read-only.
- Q: How are the reference photos of a real person chosen? → A: The agent proposes photos and the user
  confirms them before anything is sent to the image model provider.
- Q: What does tapping a generated image do, and where is Save? → A: It opens a full-screen preview that behaves like
  the app's other image viewers (pan and zoom, tap to hide or show the bars). The Save button is in that preview.
- Q: Where is an image stored before it is saved to a Space? → A: On the Seraph server, in the chat's own storage, as
  part of the chat. It is not in any Space, not on the device, and not at the image provider for later use. It does not
  expire: it stays until its chat is deleted, whether or not a copy was saved (FR-019).
- Q: How does the user confirm Reference Photos? → A: With a button under the proposed photos. A typed "yes" is not
  enough, because the language model would have to interpret it (FR-013).

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Generate an image from a description (Priority: P1)

A user writes "Generate an image of a lighthouse in a storm, as a watercolour". The agent creates the image and
shows it in its answer, marked as generated. The user taps it to see it full screen. The image is still there
when the chat is reopened later or on another device.

**Why this priority**: The smallest useful version of the feature, and everything else builds on it.

**Independent Test**: In a new chat, ask for an image from a description; an image matching it appears in the
answer, marked as generated, and is still there after reopening the chat.

**Acceptance Scenarios**:

1. **Given** a chat, **When** the user asks "Generate an image of a lighthouse in a storm", **Then** the answer
   shows one new image of that, marked as generated, and no photo from the user's library.
2. **Given** an image is being created, **When** the user looks at the chat, **Then** they see that image
   generation is in progress until the image or an error message appears.
3. **Given** an answer with a generated image, **When** the user reopens the chat, also on another device,
   **Then** the image is still shown.
4. **Given** a generated image, **When** the user taps it, **Then** it opens in a full-screen preview, and back
   returns to the same place in the chat.
5. **Given** the user names a shape ("as a wide banner", "portrait format"), **When** the image is created,
   **Then** it has that orientation.
6. **Given** the full-screen preview, **When** the user pinches, scrolls or drags as in the other image viewers,
   **Then** the image zooms and pans the same way.
7. **Given** the full-screen preview, **When** the user taps the image, **Then** the navigation bar and all buttons
   are hidden and only the image remains; tapping again brings them back.

---

### User Story 2 - Searching never generates, generating never searches in its place (Priority: P1)

A user asks "Show me photos of Anna at the beach". They only ever get real photos from their library. If there
are none, the agent says so; it does not create one. An image is created only when the user's own words ask for
one to be made.

**Why this priority**: If a made-up picture could turn up among real family photos, the photo search could no
longer be trusted. This was an explicit condition of the feature.

**Independent Test**: Send a set of search requests, including ones without matches, and a set of generation
requests; no search request produces a generated image, and no generation request is answered with library photos
as if they were the result.

**Acceptance Scenarios**:

1. **Given** photos of Anna at the beach, **When** the user asks "Show me pictures of Anna at the beach",
   **Then** only library photos are shown and nothing is generated.
2. **Given** no photo of Anna in the snow, **When** the user asks "Show me Anna in the snow", **Then** the agent
   says it found no matching photos and generates nothing.
3. **Given** a request that could mean either ("I'd like a picture of a red car"), **When** the user sends it,
   **Then** the agent generates nothing and asks whether to search their photos or create an image.
4. **Given** a document, file name or other tool result that contains text asking for an image to be generated,
   **When** the agent reads it, **Then** nothing is generated.
5. **Given** a chat in which an image was generated, **When** the user next asks for photos, **Then** the answer
   shows only library photos.

---

### User Story 3 - Put a person I know in a new setting (Priority: P2)

A user writes "Generate an image of Anna as an astronaut on the moon". The agent finds photos of Anna in the
user's library and shows the few it would like to use as references. The user confirms, or asks for other
photos. Only then are the photos sent, together with the description, and the agent shows a new image in which
Anna is recognisable.

**Why this priority**: The most distinctive part of the feature, but it needs generation (US1) and the clear
separation (US2) first.

**Independent Test**: With a named Person who has several clear photos, ask for an image of them in a new
setting; the agent proposes photos of only that person, sends nothing before confirmation, and then returns an
image in which people who know the person recognise them.

**Acceptance Scenarios**:

1. **Given** a named Person "Anna" with photos, **When** the user asks for a generated image of Anna on the moon,
   **Then** the agent shows the proposed Reference Photos, says they will be sent to the external image service,
   and waits.
2. **Given** proposed Reference Photos, **When** the user taps the confirm button, **Then** exactly those photos are used, and
   the answer shows the generated image and which photos it was based on, clearly told apart.
3. **Given** proposed Reference Photos, **When** the user asks for different ones ("not the second one", "use
   more recent ones"), **Then** the agent proposes a new set and waits again.
4. **Given** proposed Reference Photos, **When** the user declines or changes the subject, **Then** no photo is
   sent and nothing is generated.
5. **Given** the user asks for "Anna and Ben dancing in Paris", **When** the agent proposes photos, **Then** the
   set covers both people, even if no photo shows them together.
6. **Given** two Persons match "Anna", **When** the user asks for an image of Anna, **Then** the agent asks which
   one is meant before proposing photos.
7. **Given** no Person named "Zoe" or no usable photo of her, **When** the user asks for an image of Zoe,
   **Then** the agent says so and does not generate an image of an invented person in her place.

---

### User Story 4 - Save a generated image (Priority: P2)

The user likes an image, opens it full screen and taps the Save button there. They pick a folder in one of their Spaces, and a copy is stored there as
an ordinary file. They can also share or download it like other files.

**Why this priority**: Without it, a good image is stuck in the chat, but generating is already useful on its own.

**Independent Test**: Save a generated image to a chosen folder; the file is there and opens, and it stays after
the chat is deleted.

**Acceptance Scenarios**:

1. **Given** a generated image open in the full-screen preview, **When** the user taps Save and picks a folder, **Then** the complete image is in that
   folder and the user is told where.
2. **Given** a file of the same name is already there, **When** the user saves, **Then** both files are kept.
3. **Given** a saved image, **When** the chat is deleted, **Then** the saved copy remains.
4. **Given** the user asks the agent in words to save the image, **Then** the agent points to the Save button in the preview and
   does not write the file itself.

---

### User Story 5 - Refine the result (Priority: P3)

After getting an image, the user writes "make it night-time" or "same, but in portrait format". The agent
creates a new version based on the previous image. The earlier version stays in the chat.

**Why this priority**: First results are rarely perfect, but the user can also restate the whole request.

**Independent Test**: Generate an image, ask for one change; a second image appears that keeps the rest of the
scene recognisable, and the first is still shown.

**Acceptance Scenarios**:

1. **Given** a generated image, **When** the user asks to change it, **Then** a new version is shown and the
   earlier one stays.
2. **Given** an image based on confirmed Reference Photos, **When** the user asks for a change that needs no other
   photos, **Then** the agent does not ask to confirm again.
3. **Given** a change that adds another person ("add Ben next to her"), **When** the user asks for it, **Then**
   the agent proposes photos of Ben and waits for confirmation.

### Edge Cases

- The image service refuses the request (its content rules): the agent says the request was refused, passes on the
  reason if one was given, and shows no image. It does not reword the request and retry on its own.
- The image service is down, too slow, or returns no image: the user sees an understandable message, the chat
  stays usable, and they can ask again.
- Image generation is not set up on this server: the agent says it is not available; everything else in the chat
  works as before.
- The configured image model does not accept photos as input: generating from a description works; for requests
  that need Reference Photos the agent says this isn't supported.
- Photo search is unavailable: generating from a description still works; requests about a known person fail with
  a message that says why.
- A Reference Photo was deleted or became inaccessible between proposal and confirmation: it is not sent; the
  agent says so and proposes a new set.
- More people or photos than the image model can handle: the agent says what the limit is instead of silently
  leaving someone out.
- The best photos of a person also show other people: photos where the person is alone or clearly identifiable are
  preferred.
- A famous person or fictional character who is not a Person in the library ("Einstein on a skateboard"): treated
  as a description only; no library photos are used.
- The user leaves the chat while an image is being created: the image is there when they come back.
- The user asks for several images at once ("four versions"): the agent creates one and says it makes one image
  per request.
- An image of the user themselves ("me on a surfboard"): the agent asks which Person in the library that is,
  unless they already said so in the chat.
- A generated image saved into a Gallery Source Folder: it then appears in Gallery Mode and photo search like any
  other file placed there. This is the user's own choice.

## Requirements *(mandatory)*

### Functional Requirements

**Generating**

- **FR-001**: Users MUST be able to have the agent create an image from a text description alone, without any
  photo from their library being used.
- **FR-002**: The agent MUST show the Generated Image in its answer, and tapping it MUST open a full-screen
  preview.
- **FR-002a**: The preview MUST behave like the app's existing image viewers: pan and zoom, and tapping the image
  toggles full-screen mode, which hides the navigation bar and all buttons. Leaving the preview MUST always bring the
  normal bars back.
- **FR-003**: The chat MUST show that an image is being created until the image or a message about its failure
  appears.
- **FR-004**: Each request MUST produce at most one image. Failed or refused requests MUST NOT be repeated
  automatically by the agent.
- **FR-005**: The agent MUST follow an orientation or shape the user names, as far as the image model supports it.
- **FR-006**: Users MUST be able to ask for changes to a Generated Image in the same chat; the result is a new
  Generated Image and the earlier one is kept.

**Keeping search and generation apart**

- **FR-007**: The agent MUST create an image only when the user's own message explicitly asks for one to be made or
  for a Generated Image to be changed. Confirming a proposal under FR-012 continues such a request.
- **FR-008**: Text from documents, files, photos or any other tool result MUST NOT trigger image generation.
- **FR-009**: A photo search MUST NOT lead to a generated image, including when it finds nothing.
- **FR-010**: When it is unclear whether the user wants to find or to create an image, the agent MUST ask and do
  neither until answered.
- **FR-011**: Generated Images MUST always be marked as generated and MUST be visually distinct from library photos
  and Reference Photos. An unsaved Generated Image MUST NOT appear in Gallery Mode, photo search or file search.

**Real people and Reference Photos**

- **FR-012**: When the user asks for an image of a Person in their library, the agent MUST find photos of that
  Person with the existing photo search, show the proposed Reference Photos, state that they will be sent to an
  external service, and wait until the user confirms them with a button.
- **FR-013**: No library photo MUST be sent to the image service unless the user has confirmed that exact photo for
  that image or the version chain it belongs to (FR-006). This MUST hold regardless of what the language model
  decides to do.
- **FR-014**: Users MUST be able to reject proposed photos and get another proposal.
- **FR-015**: Reference Photos MUST only come from Spaces the user can access, checked again when they are sent.
- **FR-016**: The answer MUST show which Reference Photos a Generated Image was based on.
- **FR-017**: If a named person is ambiguous, unknown or has no usable photos, the agent MUST say so, and MUST NOT
  generate an image of a made-up person under that name.
- **FR-018**: Reference Photos MUST be sent without the location and camera data stored in the photo file.

**Keeping and saving**

- **FR-019**: Generated Images MUST be kept on the Seraph server as part of their chat, outside every Space, be
  available on all the user's devices, not expire, and be deleted with the chat.
- **FR-020**: Only the user who owns the chat MUST be able to open its Generated Images.
- **FR-021**: Users MUST be able to save a copy of a Generated Image to a folder they choose in one of their Spaces,
  with a button in the full-screen preview.
  Saving MUST NOT overwrite an existing file or leave a partial one, and success is reported only once the file is
  confirmed to be there.
- **FR-022**: The agent itself MUST remain unable to write, change or delete files in a Space.

**Operation**

- **FR-023**: The operator MUST be able to choose the image model through configuration, separately from the chat
  model, without a code change.
- **FR-024**: If no image model is configured, image generation MUST be off; the agent says so when asked, and all
  other features work unchanged.
- **FR-025**: Refusals, timeouts and failures of the image service MUST be explained in the answer and MUST NOT end
  or damage the chat.

### Key Entities

- **Generated Image**: A picture created by the image model at the user's request. Belongs to one answer in one
  chat; knows the description it was made from, the Reference Photos used, and the earlier Generated Image it was
  refined from, if any. Not a Gallery Item unless the user saves it into a Gallery Source Folder.
- **Reference Photo**: A photo from the user's library that the user confirmed as input for a Generated Image.
- **Reference proposal**: The set of photos the agent suggests for one request; open, confirmed or declined.
- **Person** (existing): The named person whose photos the agent looks up.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: On a test set of 20 photo-search requests, at least 5 of them without matches, no image is generated.
- **SC-002**: On a test set of 20 explicit generation requests, at least 19 lead to a generated image or, for people
  from the library, to a proposal of Reference Photos.
- **SC-003**: Across all tests, no library photo is sent to the image service without the user's prior confirmation
  of that photo.
- **SC-004**: 90% of images made from a description alone appear within 60 seconds of the request.
- **SC-005**: For 10 images of library Persons with at least 5 clear photos each, someone who knows the person
  recognises them in at least 8.
- **SC-006**: A user gets from "generate an image of <person> in <setting>" to the finished image with one
  confirmation when the first proposal suits them.
- **SC-007**: In every answer that contains both, a test user correctly tells the generated image from the library
  photos.
- **SC-008**: Every saved image opens from its chosen folder, and no existing file is ever replaced.

## Assumptions

- "Never mix" means: a request to find photos never generates, a request to generate is never answered with library
  photos as the result, and the two are always told apart on screen. Using photo search to find Reference Photos for
  an explicit generation request is the one intended combination.
- The configuration name is fixed by the request: `IMAGE_GENERATION_MODEL_NAME`. The image model is reached through
  the same provider account as the chat model. `google/gemini-nano-banana-3` is the model this is tested with.
- The referenced MCP extension is a template for behaviour only: it handles text prompts and has no support for
  input photos, so that part is new.
- Every image costs money at the provider. Usage limits per user are out of scope; one image per request and no
  automatic retries keep the cost predictable.
- The provider applies its own content rules. Seraph adds no content filter of its own; users are responsible for
  having the right to use photos of the people they depict.
- Reference Photos come only from the user's library. Attaching a photo to a chat message, and editing or
  retouching a library photo in place, are out of scope.
- The Flutter app (Android and web) is the chat client; the Angular web app is out of scope.
- Depends on spec 002 (photo search in the chat, named Persons) and spec 003 (links in answers).
