# Quickstart: validating Ask Your Photos

Runnable checks that prove the feature end to end. Contracts: [contracts/](contracts/); data:
[data-model.md](data-model.md).

## Prerequisites

- Docker; for Go integration tests on this machine `DOCKER_HOST` must point at the Rancher socket, or the
  tests skip silently (a skipped run is not a pass, constitution III).
- `OPENAI_API_KEY` (or the dev stack's OpenRouter key) for the agents dev container and the eval.
- Flutter at `/home/vortex/Development/flutter/flutter/bin/flutter`.
- Full stack: `docker compose -f docker-compose.dev.yml up -d --build` with `gallery.ai.enabled` set.

## 1. Build gates (constitution III)

```bash
for m in events gallery gallery-ai api-gateway; do (cd $m && go build ./... && go test ./...); done
```

```bash
cd agents && uv run ruff check . && uv run mypy . && uv run pytest
```

```bash
cd app/seraph_app && flutter analyze && flutter test && flutter build web --release --base-href=/app/
```

Expected: all pass, `flutter analyze` reports zero issues, and the Go integration test output shows the
gallery-ai metadata/search tests ran (not skipped).

## 2. Metadata reaches gallery-ai (FR-008, SC-007)

1. Start the stack on an existing library; wait for the gallery log line that the metadata replay finished.
2. `docker compose -f docker-compose.dev.yml exec agents-db psql -U ai -d gallery_ai -c "select count(*) filter (where meta_seq is null) from photos where not deleted"`

Expected: `0`. Restart gallery mid-replay once: it resumes, it does not start over.

## 3. Server-side filters (FR-006, FR-007)

With a token for a test user:

```bash
curl -s -H "Authorization: Bearer $T" "$API/api/gallery/search?country=PT&from=2025-06-01&to=2025-08-31" | jq '.items | length'
```

Expected: the same count the app's grid shows with the Place "Portugal" and the date range set from the
menus.

## 4. Query understanding (FR-001–FR-004)

```bash
curl -s -H "Authorization: Bearer $T" -H 'Content-Type: application/json' \
  -d '{"q":"Anna at the beach in Lisbon last summer","today":"2026-12-19","utcOffset":3600}' \
  "$API/api/v1/photos/query" | jq
```

Expected: `text` ≈ "beach", one person Anna, Place Lisbon, `2026-06-01`..`2026-08-31`. Then
`"house in winter"` → `text` contains "winter", no dates. `"Zoe in Paris"` → `unresolved.people == ["Zoe"]`.
With Persons "Anna Smith" and "Anna Jones": `"Anna at the beach"` → both in `persons`, `ambiguous ==
[{name: "Anna", persons: [both]}]`; `"Anna Smith"` → one person, `ambiguous == []`; with only Anna Smith
named, `"anna"` → Anna Smith, `ambiguous == []`.

Eval for SC-002 (real model, opt-in): `cd agents && uv run python scripts/eval_photo_query.py` → prints
the pass rate over the 30-query set; expected ≥ 90%.

## 5. App (User Stories 1, 2, 4) — in Chrome, not the browser pane

Web gallery hangs in the in-app browser pane (drift shared worker), so open `http://localhost:…/app/` in
Chrome.

1. Search "Anna in Lisbon" → person and Place pills, no text pill; grid shows only those photos.
2. Remove the Place pill → grid widens without a new query. Reopen search → field shows the query.
3. Search "Anna and Ben" → two person pills, only photos with both.
4. Stop the agents container, search "dog in the snow" → one text pill and "Searched as plain text".
5. Search "Zoe in Paris" → Paris pill and "No person called Zoe".
6. With Persons "Anna Smith" and "Anna Jones", search "Anna" → two person pills and a snackbar saying
   "Anna" matched Anna Smith and Anna Jones; remove one pill → the other's photos.

## 6. Chat (User Story 3)

1. In chat ask "photos from Portugal last year" → reply shows thumbnails, all from Portugal last year.
2. Tap a thumbnail → Gallery opens with a "From chat" pill at that photo; swiping stays within the reply's photos.
3. Ask "only the ones with Ben" → a narrower set.
4. Log in as a user restricted to one of two Spaces; ask for photos only in the other → none (SC-005).
5. With Persons "Anna Smith" and "Anna Jones", ask "photos of Anna" → the reply says "Anna" matched both
   and offers to show only one; answering "Anna Smith" searches again for her alone.
