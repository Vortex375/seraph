# Feature Specification: Refine Several Images with AI

**Feature Branch**: `011-refine-multiple-images`

**Created**: 2026-12-23

**Status**: Draft

**Input**: User description: "I'd like to have the functionality also for multi-image selection. From the gallery, I
want to select multiple images and then have the same "refine with AI" button available. Same flow (and just a single
prompt), just that I can provide multiple images as context. If it makes sense (and if possible), the images should be
ordered (1, 2, 3, ...) so that I can refer to them in the prompt, e.g. "use the cat from the first picture and put it
in the scenery of the second picture"."

Follow-up decision, from the user, on disabling the button above the image model's limit: "let's not add this as a
requirement. If I select too many images the request will fail (or be truncated). Otherwise the feature comes too
complicated, I think."

Extends [spec 010](../010-refine-image-with-ai/spec.md) (refine one image with AI). Everything in that spec still
holds; where it speaks of "the Source Image", a chat may now have several, in a fixed order.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Refine several selected photos (Priority: P1)

A user selects a photo of their cat and then a photo of a mountain lake in the gallery. They tap "Refine this image
with AI" in the selection bar, see the two photos numbered 1 and 2, and type "use the cat from the first picture and
put it in the scenery of the second picture". A new chat opens with both photos, the words and the combined image.

**Why this priority**: This is the feature.

**Independent Test**: Select two photos in the gallery, use the button with a prompt that names them by position; a
new chat shows both numbered photos, the prompt and one image combining them as asked.

**Acceptance Scenarios**:

1. **Given** one or more photos selected in the gallery, **When** the user looks at the selection bar, **Then** there
   is a "Refine this image with AI" button.
2. **Given** photos selected one after another, **When** the user looks at the selected tiles, **Then** each shows its
   number in the order it was picked.
3. **Given** three selected photos, **When** the user deselects the second, **Then** the third becomes number 2.
4. **Given** the user tapped the button, **When** the prompt input opens, **Then** it shows the selected photos with
   their numbers and says that they will be sent to an external image service.
5. **Given** a prompt was entered, **When** the user confirms, **Then** the app opens a new chat whose first message
   shows all the photos, numbered as before, and the prompt.
6. **Given** a prompt that refers to "the first picture" and "the second picture", **When** the image is made,
   **Then** the image service receives the photos in that order.
7. **Given** the prompt input is open, **When** the user cancels, **Then** nothing is sent and the selection is
   unchanged.

---

### User Story 2 - Carry on using any of the pictures (Priority: P2)

After the first result the user writes "use the dog from the third picture instead of the cat". The agent makes a new
version from the previous result and the third photo.

**Why this priority**: A combination rarely comes out right the first time.

**Independent Test**: In a chat started with three photos, ask for a change that needs one of the originals.

**Acceptance Scenarios**:

1. **Given** a result, **When** the user asks for a change that names one of the pictures by number, **Then** the new
   version is based on the result and that picture, and no new confirmation is asked for.
2. **Given** a result, **When** the user asks for a change that names no picture, **Then** the new version is based on
   the previous result, as in spec 010.
3. **Given** the chat, **When** the user asks to start again from the originals, or from some of them, **Then** the
   next version is based on those.
4. **Given** the chat, **When** the user reopens it later or on another device, **Then** all photos are shown with the
   same numbers.

---

### Edge Cases

- More photos than the image model accepts: the chat is created, no image is made, and the answer says how many the
  model takes. The user can then say which numbers to use, in the same chat. Photos are never left out silently.
- One selected photo cannot be read or converted, or is too large: the user is told which number, no chat is created,
  and the selection and prompt are kept.
- The connection is lost while the photos are handed over: as above; no chat with only some of the photos remains.
- The selection includes something that is not a photo: the button is not offered.
- A mix of photos in the library and photos only on the device: all can be used.
- Exactly one photo selected: behaves like the button in the viewer.
- The user names a number that does not exist: the agent asks which picture is meant and creates no image.
- More than 32 photos: the server refuses the hand-over and no chat is created. This is a fixed bound against
  accidental bulk uploads, far above what image models take, and not the model's limit.
- A follow-up needs the previous result plus more photos than the model accepts: the answer says so and asks which
  to leave out.

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: The gallery's selection bar MUST offer "Refine this image with AI" when the selection holds only photos,
  on Android and web, under the same availability rules as spec 010 (FR-001, FR-002).
- **FR-002**: While photos are selected, each selected tile MUST show its number in pick order; numbers MUST close up
  when a photo is deselected.
- **FR-003**: The prompt input MUST show the selected photos with their numbers and take a single prompt.
- **FR-004**: Confirming MUST create one chat holding all selected photos in that order, or none of them and no chat.
- **FR-005**: The chat MUST show the photos with their numbers, the same numbers the user saw when picking, and they
  MUST NOT change for the life of the chat.
- **FR-006**: "Picture n" in the user's words MUST mean photo n of the selection, and the image service MUST be told
  which picture is which.
- **FR-007**: Confirming the prompt counts as the user's consent for exactly the selected photos within that chat, as
  in spec 010 FR-006. Any other picture still needs a proposal and the confirm button (spec 010 FR-015).
- **FR-008**: A follow-up MUST be able to use an earlier result together with any of the chat's original photos, or
  several originals without a result.
- **FR-009**: The app MUST NOT check the image model's limit on input pictures. When a request exceeds it, no image
  is made and the answer MUST say so; the system MUST NOT drop pictures to make it fit.
- **FR-010**: Spec 010's rules for the copy of a photo (FR-008 to FR-010: private to the chat, deleted with it,
  without location and camera data, original untouched) apply to every selected photo.

### Key Entities

- **Source Image** (spec 010, now several per chat): each has a position, 1 upwards, fixed when the chat is created.
- **Generated Image** (spec 007): may be made from several Source Images, an earlier result, or both.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: With photos selected, a user reaches the new chat with one button press, typing the prompt and one
  confirmation.
- **SC-002**: The new chat is shown within 10 seconds of confirming for 3 photos of up to 15 MB each on a home
  network.
- **SC-003**: On a test set of 20 requests that name two pictures by number, at least 16 results take the right thing
  from the right picture.
- **SC-004**: In all tests no photo outside the selection is sent without the confirm button, and no original changes.

## Assumptions

- How well "the first" and "the second" are kept apart depends on the image model; SC-003 is checked with the model
  in use.
- Too many photos fail rather than being cut off, because cutting off would silently ignore pictures the prompt may
  name.
- The order can only be changed by deselecting and picking again. No drag to reorder.
- Only the gallery grid gets multi-selection refining. The file browser's selection is out of scope.
- The agent still cannot see pictures; it passes the user's description on to the image service.
- One image is generated per request, as before.
- Depends on spec 010. The Angular web app is out of scope.
