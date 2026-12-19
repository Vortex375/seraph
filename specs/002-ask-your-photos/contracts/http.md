# HTTP contracts (app ↔ api-gateway)

All under the authenticated API group; the user is the token's user.

## `POST /api/v1/photos/query` — understand a typed query (new; proxied to agents `POST /v1/photos/query`)

Request:

```json
{ "q": "Anna and Ben at the beach in Lisbon last summer", "today": "2026-12-19", "utcOffset": 3600 }
```

`today` and `utcOffset` are the device's; relative dates resolve against `today`.

200:

```json
{
  "text": "beach",
  "tag": null,
  "persons": [{ "id": "6f1c…", "name": "Anna" }, { "id": "a90e…", "name": "Ben" }],
  "place": { "level": "locality", "countryCode": "PT", "admin1Code": "14", "localityId": 2267057, "label": "Lisbon, Portugal" },
  "capturedFrom": "2026-06-01",
  "capturedTo": "2026-08-31",
  "unresolved": { "people": [], "place": null },
  "ambiguous": []
}
```

`ambiguous` (added 2026-12-19, FR-002): one entry per typed name that matched more than one Person, e.g.
`{ "name": "Anna", "persons": [{ "id": "6f1c…", "name": "Anna Smith" }, { "id": "c3d2…", "name": "Anna Jones" }] }`.
Every listed person is also in `persons` (all required). A name matching exactly one Person, partially or
exactly, is never listed. Absent and `[]` mean the same; older apps ignore the field.

Errors: `400` empty `q`; `503 {"error":"ai-unavailable"}` when gallery AI is down; `502` when the model
fails or returns unusable output. The app treats every non-200, and no answer within 5 s, as "search as
plain text" (FR-015).

## `GET /api/gallery/search` — extended

New/changed query parameters (all optional, combinable):

| Param | Meaning |
|---|---|
| `person` | repeatable; every listed person must appear (replaces single `person`) |
| `from`, `to` | `YYYY-MM-DD`, inclusive capture wall days |
| `utcOffset` | seconds; used for photos whose capture offset is unknown (default 0) |
| `country`, `admin1`, `locality` | Place filter; the most specific one given sets the level |

Response unchanged: `{ "items": [{ "providerId", "path", "score" }] }`, Space coordinates, max 1000.

## `GET /api/gallery/places` — not added

Place resolution happens inside agents (R5); the app keeps reading Places from its mirror.
