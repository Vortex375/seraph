# NATS contracts

JSON request/reply, matching the existing gallery and gallery-ai topics (`gallery/gallery/messages.go`,
`gallery-ai/galleryai/messages.go`). Tracing context is propagated on every hop.

## `seraph.gallery.photo.changed` work queue — `events.GalleryPhotoChangedEvent` (extended)

```json
{ "providerId": "p1", "path": "/DCIM/a.jpg", "change": "upserted|deleted|metadata", "seq": 812,
  "meta": { "capturedAt": 1719835200, "capturedAtOffset": 3600,
            "place": { "countryCode": "PT", "country": "Portugal", "admin1Code": "14", "admin1": "Lisbon",
                       "localityId": 2267057, "locality": "Lisbon" } } }
```

- `meta` is present on `upserted` and `metadata`, absent on `deleted`. `place` is null when the photo has none.
- `metadata`: gallery-ai updates the metadata columns only (no analysis), guarded by `meta_seq`.
- Old consumers ignore unknown fields; gallery-ai ignores `metadata` for an unknown photo.

## `seraph.gallery.ai.search` / `seraph.gallery.search` (extended)

`galleryai.SearchRequest` (gallery fills `prefixes`); `gallery.GallerySearchRequest` carries the same fields
plus `userId` and no `prefixes`:

```json
{ "prefixes": [...], "text": "beach", "tag": "", "personIds": ["6f1c…", "a90e…"],
  "capturedFrom": "2026-06-01", "capturedTo": "2026-08-31", "utcOffset": 3600,
  "place": { "level": "locality", "countryCode": "PT", "admin1Code": "14", "localityId": 2267057 },
  "limit": 50 }
```

`personId` (single) is removed; the app and gateway are the only callers and change together.
Response unchanged.

## `seraph.gallery.ai.places` (new) / `seraph.gallery.places` (new, user-scoped wrapper)

Request: `{ "prefixes": [...] }` / `{ "userId": "u1" }`.

Response:

```json
{ "error": "", "places": [
  { "countryCode": "PT", "country": "Portugal", "admin1Code": "14", "admin1": "Lisbon",
    "localityId": 2267057, "locality": "Lisbon", "count": 412 } ] }
```

One entry per distinct locality (or per admin1/country for photos resolved only that far), non-deleted
photos under the prefixes. Errors as the other topics (`ai-unavailable` from gallery when gallery-ai
does not answer).

## Agents → gallery

Agents use `seraph.gallery.people`, `seraph.gallery.places` and `seraph.gallery.search`, always with the
turn's `userId`, never gallery-ai directly, so access stays scoped to the user's folders (FR-010).
