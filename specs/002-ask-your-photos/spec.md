# Feature Specification: Ask Your Photos

**Feature Branch**: `002-ask-your-photos`

**Created**: 2026-12-19

**Status**: Draft

**Input**: User description: "Ask your photos: natural-language photo search, shared by the Gallery Mode search bar and the document-chat agent. One typed query such as \"Anna and Ben at the beach in Lisbon last summer\" is turned into a structured photo query: a visual description (matched with CLIP embeddings), people (named Persons, all of them must appear), a Place (city, region or country), a Capture Date range, and optionally a content tag. Decisions already made: (1) Parsing is done by an LLM in the agents service, which returns the structured query; the same structure is the argument of a new search_photos tool for the chat agent. If parsing fails or the agents service is unavailable, the search bar falls back to treating the whole query as visual text (today's behaviour). (2) Date and Place filtering must work on the server, because the agent has no device mirror: gallery-ai keeps a copy of each photo's capture wall day and Place, delivered with the gallery photo-changed event, and existing photos are filled in by the existing photo replay. (3) Queries are English only. In the app, the parsed parts become the existing removable filter pills (text, person(s), Place, date range, tag), so the user sees how their query was understood and can correct it. In chat, the agent's photo results are citations shown as thumbnails that open the photo. Access is limited to the user's Spaces, as with all gallery search."

Vocabulary: [CONTEXT.md](../../CONTEXT.md) (Gallery Item, Capture Date, Place, Space). This feature introduces
one new term, **Photo Query** (see Key Entities), to be added to `CONTEXT.md` before it appears in code.

## Clarifications

### Session 2026-12-19

- Q: When a partial name like "Anna" matches more than one Person (Anna Smith, Anna Jones), which photos
  should the search return? → A: Every matching Person is added as a required person (one pill each) and
  the user is warned; they remove the pills of the people they did not mean. No new choosing flow.
- Q: Which typed names count as a partial match for a Person's name? → A: Whole words, ignoring case:
  every typed word must equal a whole word of the name, in any order ("anna", "smith", "smith anna" →
  Anna Smith; "an" matches nothing). When any Person's full name equals the typed name, only those exact
  matches are used.
- Q: Should a partial name that matches exactly one Person still warn the user? → A: No. The warning
  fires only when a name matched more than one Person; a single match just shows the full name on its
  pill.
- Q: In the chat, how does the agent handle a name that matched several Persons? → A: It searches the
  same way as the Gallery (all matches required); the tool result lists the Persons the name matched,
  and the reply names them and offers to narrow the search to one.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Type one sentence in the Gallery search bar (Priority: P1)

A user opens Gallery Mode, taps search and types "Anna at the beach in Lisbon last summer". The gallery
shows only photos of Anna, taken in Lisbon between June and August of last year, that look like a beach.
The query is shown back as separate filter pills (text "beach", person Anna, Place Lisbon, date range
Jun–Aug last year), so the user can see how it was understood and remove or change any one of them.

**Why this priority**: The search bar is where users look for photos every day. Today they must build
the same result by hand from four separate filter menus, if they know those menus exist.

**Independent Test**: With a library containing tagged people and photos from several places and years,
type a query naming a person, a place and a time; check that the right pills appear and the grid shows
exactly the photos matching all of them.

**Acceptance Scenarios**:

1. **Given** a library with a named Person "Anna" and photos from Lisbon, **When** the user searches
   "Anna in Lisbon", **Then** a person pill "Anna" and a Place pill "Lisbon" appear, no text pill
   appears, and the grid shows only photos of Anna taken in Lisbon.
2. **Given** the same library, **When** the user searches "sunset over the sea in 2023", **Then** a
   text pill (the visual description) and a date-range pill (1 Jan – 31 Dec 2023) appear, and the grid
   shows photos from 2023 that look like a sunset over the sea.
3. **Given** snowy photos of houses from several years, **When** the user searches "house in winter",
   **Then** only a text pill appears (no date-range pill), and snowy house photos from every year are
   shown.
4. **Given** a search was applied, **When** the user removes the Place pill, **Then** the grid shows the
   photos matching the remaining pills, without the user retyping anything.
5. **Given** a search was applied, **When** the user taps the search field again, **Then** it shows the
   query they typed, ready to edit.
6. **Given** the query understanding is unavailable (service down, slow or failing), **When** the user
   searches "dog in the snow", **Then** the whole query is applied as a single text pill, as search
   works today, and the user is told the query was searched as plain text.

---

### User Story 2 - Several people in one search (Priority: P1)

A user searches "Anna and Ben at Christmas" and sees only photos in which both Anna and Ben appear.

**Why this priority**: "Photos of us together" is one of the most common things people look for; today
only one person can be chosen at a time.

**Independent Test**: With photos of Anna alone, Ben alone and both together, search "Anna and Ben";
only the photos with both are shown.

**Acceptance Scenarios**:

1. **Given** photos of Anna alone, Ben alone and both together, **When** the user searches "Anna and
   Ben", **Then** two person pills appear and only photos containing both are shown.
2. **Given** two person pills, **When** the user removes Ben's pill, **Then** all photos of Anna are
   shown.
3. **Given** the People… filter menu, **When** the user picks a second person while one is already
   chosen, **Then** both are required, the same as a typed query naming both.

---

### User Story 3 - Ask the chat agent for photos (Priority: P2)

In the chat, a user asks "Show me photos from our trip to Portugal last year where the kids are at the
beach". The agent answers in text and attaches the matching photos as thumbnails. Tapping a thumbnail
opens the photo.

**Why this priority**: It extends the chat from documents to photos and lets users ask follow-ups
("only the ones with Ben"), but users can already find photos through the Gallery, so it ranks below it.

**Independent Test**: In a chat session, ask for photos by person, place and time; check that the
answer cites matching photos only, shows them as thumbnails, and that each thumbnail opens the photo.

**Acceptance Scenarios**:

1. **Given** photos from Portugal last year, **When** the user asks the agent for "photos from Portugal
   last year", **Then** the reply includes photo thumbnails, all of them taken in Portugal last year.
2. **Given** a reply with photo thumbnails, **When** the user taps one, **Then** that photo opens full
   screen.
3. **Given** a previous answer with photos, **When** the user asks "only the ones with Ben", **Then**
   the agent searches again with Ben added and shows the narrower set.
6. **Given** Persons "Anna Smith" and "Anna Jones", **When** the user asks for "photos of Anna", **Then**
   the agent searches for photos with both, its reply says "Anna" matched Anna Smith and Anna Jones, and
   it offers to show only one of them.
4. **Given** no photo matches, **When** the user asks, **Then** the agent says it found no matching
   photos and shows no thumbnails.
5. **Given** the user has no access to a Space, **When** they ask for photos, **Then** no photo from
   that Space is ever returned, cited or shown.

---

### User Story 4 - Corrections when a name or place is not known (Priority: P3)

A user searches "Zoe in Paris", but no Person is named Zoe. The search still runs for Paris, and the
user is told that no person called "Zoe" was found, so they can go and name that person.

**Why this priority**: Improves trust in the parsing, but the main flows work without it.

**Independent Test**: Search for an unknown name and a known place; the Place filter is applied and a
message names the unknown person.

**Acceptance Scenarios**:

1. **Given** no Person named "Zoe", **When** the user searches "Zoe in Paris", **Then** the Paris pill
   is applied and a message says no person called "Zoe" was found.
2. **Given** no photo was taken in "Atlantis", **When** the user searches "beach in Atlantis", **Then**
   the text pill is applied and a message says no photos were taken in a place called "Atlantis".
3. **Given** Persons "Anna Smith" and "Anna Jones", **When** the user searches "Anna at the beach",
   **Then** person pills "Anna Smith" and "Anna Jones" are both applied and a message says "Anna"
   matched Anna Smith and Anna Jones; removing one pill shows the photos of the other.

### Edge Cases

- A query with only visual words ("red car") gives only a text pill and behaves exactly like today's
  text search, including the "Newest first / Best match" sort pill.
- A query with no visual words ("Anna in 2022") gives no text pill, so results are in Capture Date order
  and no sort pill appears.
- A relative date ("last summer", "two years ago", "yesterday") is resolved against today's date where
  the user is, and the resulting range is shown as concrete dates in the pill.
- A season on its own ("house in winter", "summer picnic") describes how the photo looks, not when it
  was taken: it stays in the visual description and sets no date range, so a snowy house from any year
  is found. Only a season tied to a specific time ("last summer", "winter 2022") becomes a date range,
  using northern-hemisphere months (summer = June–August, winter = December–February); the pill shows
  the exact dates, so the user can see and change them.
- A place name that exists at more than one level or in more than one country ("Paris" in France and in
  Texas, "Georgia") resolves to the one the user has the most photos from; the pill shows the full name
  (e.g. "Paris, France").
- Photos with no Place never match a Place filter; photos are always dated (Capture Date falls back to
  file time) so every photo can match a date filter.
- Photos not yet analysed cannot match a text, person or tag filter; while analysis is still running the
  existing "Analysing photos… N left" notice shows.
- Photos whose Capture Date or Place changes after the fact (a re-read of the photo, a new place
  dataset) are found under the new value from then on.
- Two Persons with the same name count as one person, as they already do in search today.
- A typed name that matches several differently named Persons ("Anna" → Anna Smith, Anna Jones) adds
  all of them as required people, one pill each, and a warning names them; this usually narrows the
  results to few or no photos until the user removes the pills of the people they did not mean.
- The query understanding returns something unusable (empty, malformed, names a person not in the
  library): unusable parts are dropped, unknown names and places are reported (User Story 4), and if
  nothing usable is left the whole query is searched as text.
- A query in another language is not translated; it is searched as best it can be (no error).

## Requirements *(mandatory)*

### Functional Requirements

**Understanding a query**

- **FR-001**: System MUST turn one typed English query into a Photo Query with any combination of: a
  visual description, zero or more people, at most one Place, at most one Capture Date range, and at
  most one content tag.
- **FR-002**: System MUST resolve people named in the query only against the user's own named Persons,
  and Places only against Places of photos the user can see; anything it cannot resolve MUST be reported
  to the user by the name they typed, not silently dropped. A typed name matches a Person when, ignoring
  case, it equals the Person's full name, or else when every typed word equals a whole word of the
  Person's name, in any order (so a first or last name alone is enough); when any full name equals the
  typed name, only those exact matches count. A name that matches more than one Person
  MUST add every matching Person as a required person, and the user MUST be warned which Persons the
  name matched; a name that matches exactly one Person (partially or exactly) raises no warning, its
  pill shows the Person's full name.
- **FR-003**: System MUST resolve relative dates against the current date and return them as a range of
  whole days, inclusive, in capture wall time (ADR 0003). A season, month or time of day MUST only become
  a date range when it is tied to a specific year or a relative time ("last summer", "March 2021");
  otherwise it stays part of the visual description ("house in winter", "beach at sunset").
- **FR-004**: The visual description MUST contain only what the photo should look like, with people's
  names, place names and dates removed, so that those words do not distort the visual match.
- **FR-005**: The Gallery search bar and the chat agent MUST use the same Photo Query and the same search
  behaviour, so the same question gives the same photos in both.

**Searching**

- **FR-006**: Search MUST return only photos that match every part of the Photo Query: visual
  description above the existing minimum match score, all listed people present, taken in the Place
  (or any place inside it, for a region or country), and taken within the date range.
- **FR-007**: Place and date filtering MUST be done by the server, so the chat agent, which has no copy
  of the gallery on a device, gets the same results as the Gallery.
- **FR-008**: The server MUST know the Capture Date (as the wall day) and the Place of every photo it
  searches, including photos that existed before this feature; existing photos MUST be filled in
  without user action.
- **FR-009**: When a photo's Capture Date or Place changes, search MUST use the new value.
- **FR-010**: Search MUST only ever return photos from Spaces the requesting user is assigned.
- **FR-011**: Results with a visual description MUST be orderable newest first (default) or best match
  first; results without one MUST be in Capture Date order, newest first.

**Gallery search bar**

- **FR-012**: Submitting a query in the Gallery search bar MUST apply its Photo Query as the existing
  removable filter pills: one text pill, one pill per person, one Place pill, one date-range pill, one
  tag pill, replacing any of those filters already set.
- **FR-013**: Each pill MUST be removable on its own, and removing it MUST update the results without
  retyping the query.
- **FR-014**: Reopening the search field MUST show the last typed query.
- **FR-015**: If the query cannot be understood within 5 seconds, or understanding fails, the Gallery
  MUST apply the whole query as one text pill (today's behaviour) and tell the user it searched the
  query as plain text.
- **FR-016**: The Gallery MUST show that a query is being understood while it waits.
- **FR-017**: The People… filter MUST allow choosing more than one person; all chosen people are
  required.

**Chat agent**

- **FR-018**: The chat agent MUST be able to search photos with a Photo Query when the user asks for
  photos, and refine an earlier photo search in follow-up turns.
- **FR-018a**: When a name in the agent's photo search matched more than one Person (FR-002), the agent's
  reply MUST name the Persons it matched and offer to narrow the search to one of them.
- **FR-019**: Photos the agent found MUST be attached to its reply as photo citations, taken only from
  what the search returned, never from the model's own text.
- **FR-020**: The chat MUST show photo citations as thumbnails; tapping one MUST open the photo full
  screen, with swiping through the other photos of that reply.
- **FR-021**: A reply MUST show at most 50 photo thumbnails; the agent MUST say when more photos matched
  than are shown.
- **FR-022**: Photo search MUST be offered to the agent only when photo analysis is available on the
  server; otherwise the agent says it cannot search photos.

### Key Entities

- **Photo Query**: What a user is looking for in their photos, in structured form: an optional visual
  description, a set of required people, an optional Place, an optional Capture Date range and an
  optional content tag. Produced by understanding a typed query, or chosen directly by the agent; shown
  in the Gallery as filter pills. Also carries, for reporting, the names that could not be resolved and
  the names that matched more than one Person (with the Persons each matched).
- **Gallery Item** (existing): searched by the Photo Query; for searching, the server keeps each item's
  Capture Date wall day and Place alongside its visual and face analysis.
- **Person** (existing): a named face cluster; a Photo Query names one or more Persons.
- **Place** (existing): city, region or country; a Place filter at one level matches every photo inside
  it.
- **Photo Citation**: a photo the agent attached to a reply; shown as a thumbnail that opens the photo.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: A user can find "photos of a named person in a named place in a named year" with one typed
  query, instead of setting three filters from menus.
- **SC-002**: On a test set of at least 30 representative queries (people, places, absolute and relative
  dates, visual words, combinations), the shown pills match the intended meaning for at least 90% of
  queries.
- **SC-003**: For 95% of searches, the user sees the pills within 3 seconds of submitting the query.
- **SC-004**: The same Photo Query returns the same set of photos in the Gallery and in the chat (up to
  the chat's display limit), on every query of the SC-002 test set.
- **SC-005**: No search, in the Gallery or the chat, ever returns a photo from a Space the user is not
  assigned (verified with a test user restricted to one of two Spaces).
- **SC-006**: When query understanding is unavailable, 100% of Gallery searches still return results,
  as plain text search.
- **SC-007**: After the feature is deployed, every existing photo can be found by Place and date without
  any user action, once the existing photo replay has completed.

## Assumptions

- Queries are English only; other languages are not translated (decided).
- The query understanding runs on the server's configured chat model; a search costs one model call. The
  Gallery does not cache parsed queries.
- Seasons tied to a specific time use northern-hemisphere months; the date pill shows the exact range so
  users can correct it. Seasons on their own are visual (FR-003).
- Partial (whole-word) name matching applies to people only; Places and tags still match the full name,
  ignoring case. Typos are not corrected.
- A Photo Query holds at most one Place and one date range; "Lisbon or Porto", "2019 and 2021" and
  negations ("without Ben") are out of scope.
- The existing search result cap (1000 photos per search) stays; because Place and date are now applied
  on the server, the cap applies after them, which removes today's ceiling where a narrow local filter
  could hide matches beyond the first 1000.
- Place and date pills chosen from the existing menus, without typing a query, keep working as they do
  today.
- Thumbnails in the chat use the existing thumbnail service and the same access rules as the Gallery.
- Search by camera, file type or Availability (Device only / Synced / Cloud only) from a typed query is
  out of scope; the existing Availability filter still applies on top.
- The web app (Angular) is out of scope; the Flutter app is both the Gallery and the chat client.
- Depends on the existing gallery-ai analysis (visual embeddings, tags, faces and Persons), the Place
  resolution in the gallery service, the existing photo replay, and the document-chat agent.
