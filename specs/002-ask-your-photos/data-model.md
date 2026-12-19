# Data Model: Ask Your Photos

See [research.md](research.md) for why each piece exists. Wire formats are in [contracts/](contracts/).

## Photo Query (new domain term — add to `CONTEXT.md` first)

What a user is looking for in their photos, in structured form. Two shapes:

**PhotoQueryDraft** (names, produced by the model or passed to the chat tool)

| Field | Type | Rule |
|---|---|---|
| `text` | string? | visual description only; no person names, place names or dates (FR-004). Empty → null |
| `people` | string[] | person names as typed; duplicates removed |
| `place` | string? | `"Lisbon"` or `"Paris, France"` |
| `captured_from`, `captured_to` | date? | inclusive wall days; `from ≤ to`; a lone season/month is NOT a date (FR-003) |
| `tag` | string? | must be one of the server's tags, otherwise dropped |

**ResolvedPhotoQuery** (ids, returned to the app; what the chat tool searches with)

| Field | Type | Rule |
|---|---|---|
| `text`, `tag`, `capturedFrom`, `capturedTo` | as above | |
| `persons` | `{id, name}[]` | every Person a typed name matched (exact full name wins, else all whole-word matches; R5); same-name Persons collapse to one; no Person twice |
| `place` | `PlaceFilter?` | see below, with `label` e.g. "Paris, France" |
| `unresolved.people` | string[] | names with no matching Person (User Story 4) |
| `unresolved.place` | string? | place name with no matching Place |
| `ambiguous` | `{name, persons: {id, name}[]}[]` | typed names that matched more than one Person, for the warning (FR-002); each listed person is also in `persons` |

Empty query (all null/empty, nothing unresolved) → the app falls back to plain text (FR-015).

## PlaceFilter

| Field | Type | Rule |
|---|---|---|
| `level` | `country` \| `admin1` \| `locality` | |
| `countryCode` | string | always set |
| `admin1Code` | string? | set for `admin1` and `locality` |
| `localityId` | int64? | set for `locality` |

Matches the app's existing `GalleryPlaceFilter` one-to-one. A filter at one level matches every photo inside it.

## gallery-ai `photos` (migration `000004_photo_metadata`, additive)

New nullable columns: `captured_at bigint`, `captured_at_offset int`, `country_code text`, `country text`,
`admin1_code text`, `admin1 text`, `locality_id bigint`, `locality text`, `meta_seq bigint`.
Indexes: `captured_at`, `country_code`, `(country_code, admin1_code)`, `locality_id`.

- `captured_at`/`captured_at_offset`: copied from the gallery photo (ADR 0003 semantics, offset in seconds,
  NULL = true instant with unknown offset).
- Wall day of a row = `captured_at + COALESCE(captured_at_offset, request.utcOffset)`, as whole UTC days.
- Place columns are all NULL for a photo with no Place; such a photo never matches a Place filter.
- `meta_seq`: gallery `seq` of the version the metadata came from. A metadata write applies when
  `meta_seq IS NULL OR meta_seq <= event.seq`; it never changes `seq`, `model` or the analysis.

State: a photo row can have analysis without metadata (until the metadata replay reaches it) and, briefly,
metadata on an un-analysed row is impossible (metadata on an unknown row is a no-op).

## GalleryPhotoChangedEvent (events module, JSON)

Adds `meta *GalleryPhotoMeta` (`capturedAt int64`, `capturedAtOffset *int`, `place *Place`) and change
kind `metadata`. `upserted` carries `meta`; `metadata` always carries it; `deleted` never does.

## Chat citation (app only)

`ChatCitation` unchanged on the wire. `isPhoto` = path extension is one the gallery shows (jpg, jpeg,
png, heic, heif, webp, gif, avif, dng and the gallery's other supported raw types).

## GalleryAiFilter (app)

`person: GalleryPerson?` → `persons: List<GalleryPerson>` (all required); adds `query: String?` (the typed
query, refills the search field) and `label: String?` ("From chat" for a chat result set, which has no
text/tag/persons but has keys). `activeCount` counts each person.

The parsed answer (`GalleryParsedQuery` in `gallery_mirror.dart`) adds `ambiguousPeople`: the typed name and
the matched Persons' names, read from `ambiguous`, for the snackbar.
