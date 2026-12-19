# Quickstart run: 2026-12-19, branch `factory/002-ask-your-photos/WP12-a1` (attempt 1)

Run of [quickstart.md](quickstart.md) §1–§6 plus the eval, on the dev stack rebuilt from this
branch (`docker compose -p seraph -f docker-compose.dev.yml up -d --build`; the previously running
stack was built 2026-12-11 and predated the feature, and its containers were pinned to a stale
image, so the whole stack was force-recreated from the fresh build). Dev library: 6 test photos
(`dirtest`, 3 Portugal — 2 Lisbon + 1 Cascais in May 2024 — 1 Kehl/DE June 2024, 2 without Place;
all analysed; **no named people**, no Paris).

## §1 Build gates (constitution III)

Go (`DOCKER_HOST=unix:///home/vortex/.rd/docker.sock TESTCONTAINERS_RYUK_DISABLED=true`, run
sequentially; `/tmp/gallery-ai-test-nats` removed before the gallery-ai run):

| Module | `go build ./... && go test ./...` | Integration tests |
|---|---|---|
| events | ok | no Testcontainers tests in this module (unit only); all pass |
| api-gateway | ok | `./e2e ./auth ./subsonic` re-run with `-v`: 60 PASS, **0 SKIP** — Testcontainers integration tests ran |
| gallery | ok (62s) | `-v` re-run: 127 PASS, **0 SKIP/FAIL** |
| gallery-ai | ok | `-v` re-run: 45 PASS, 0 FAIL; only `TestMLContract` and `TestTagCalibration` SKIP — the permitted env-gated opt-ins |

Agents (`uv run ruff check . && uv run mypy . && uv run pytest`):

- `ruff check .` — All checks passed.
- `mypy .` — Success, no issues in 76 source files.
- `pytest tests/` (with the dev DB/NATS env) — **141 passed, 0 failed**. Two passes were needed:
  - With the agents container **stopped** (it otherwise consumes `SERAPH_FILE_CHANGED` from the
    shared dev NATS and the ingestion integration test loses its messages): 141 passed, 4 skipped
    (only the docker-API tests, skipped because the API was deliberately stopped). With
    `OPENAI_API_KEY` set, the ingestion integration tests ran, including
    `test_ingestion_create_update_delete`; without isolation the same test failed twice —
    environment contention, not a code regression (it passes in isolation).
  - With the agents container **up** and the key set: `tests/test_chat_docker_integration.py`
    4/4 passed, including the real end-to-end agent reply with persistence.

Flutter (`app/seraph_app`):

- `flutter analyze` — **No issues found** (zero-issue gate met).
- `flutter test` — **628 passed**.
- `flutter build web --release --base-href=/app/` — **✓ Built build/web** (44s).
- `android/` untouched → no APK build required.

## §2 Metadata reaches gallery-ai (FR-008, SC-007)

Gallery log: `photo replay complete (marker=photoMetadataReplay published=6)`.
`select count(*) filter (where meta_seq is null) from photos where not deleted` → **0**. ✓

The "restart mid-replay resumes" step was not exercised live: the library has 6 photos and the
replay finishes in well under a second, so there is no window to interrupt. Resume semantics are
covered by `gallery/gallery/photo_replay_integration_test.go`, which ran in the §1 gate.

## §3 Server-side filters (FR-006, FR-007)

Through the gateway (`http://localhost:8080`, dev auth off, so no bearer needed):

| Query | Result |
|---|---|
| `country=PT&from=2024-05-01&to=2024-05-31` | 3 items — cascais, lisbon-1, lisbon-2 ✓ |
| `country=PT&from=2024-06-01&to=2024-06-30` | 0 ✓ |
| `country=DE&from=2024-05-01&to=2024-05-31` | 0 ✓ |
| `country=DE&from=2024-06-01&to=2024-06-30` | 1 — kehl.jpg ✓ |
| `country=PT` alone | 3 ✓ |
| `from=foo` (invalid date) | 400 ✓ |

Counts match the `gallery_ai.photos` rows exactly; the app grid reads the same server search, so
"same count as the grid" holds. ✓

## §4 Query understanding (FR-001–FR-004)

`POST /api/v1/photos/query` via the gateway (note: the route is `/api/v1/photos/query`, the
gateway does not strip the prefix):

| q | Result |
|---|---|
| "Anna at the beach in Lisbon last summer" | text `beach`, Place Lisbon (PT/PT.14/locality 2267057), `2026-06-01`..`2026-08-31`, unresolved people `["Anna"]` — the dev library has no person Anna, so `unresolved` is correct instead of a resolved person ✓ |
| "house in winter" | text contains "winter", no dates ✓ |
| "Zoe in Paris" | `unresolved.people == ["Zoe"]` ✓ (place "Paris" also unresolved — none in the library) |

## §4 Eval (SC-002): ran, but below the ≥ 90% expectation

`uv run python scripts/eval_photo_query.py` with the dev stack's configured model
(`deepseek/deepseek-v4.1-flash-1214` from the root `.env`): **23/30 (76.7%)** on two consecutive
runs (pass count stable, individual failures vary with model non-determinism). Typical misses:
spurious `tag` values ('birthday', 'beach', 'snow') where the expected draft has none, a missed
place ('Bangkok'), 'grandma reading a book' not resolved to person 'Grandma'. `--offline` mode:
30/30 (100%) — the parser wiring is correct; the shortfall is model prompt adherence.
`CHAT_MODEL_NAME=gpt-5.4` (the compose fallback): 15/30 (50%), worse. **The ≥ 90% gate is not met
with the configured model.** Whether to tune `PHOTO_QUERY_PROMPT`/cases or accept this is a
product decision; recorded, not fabricated.

## §5 App (US 1, 2, 4) — Chrome (`http://localhost:8080/app/`), not the browser pane

- "Anna in Lisbon" → Place pill "Lisbon, Portugal", **no text pill**, grid shows only the 2 Lisbon
  photos (May 2024). Person pill impossible here: the library has no named people, so "Anna" is
  reported unresolved rather than turned into a pill. ✓ (data caveat)
- Remove the Place pill → grid widens to all 6 photos, no new search request. Reopen search: the
  field is empty — correct for this query, because nothing the server searches by was resolved
  (no text/person/tag), and per `gallery_search_controller.ask` such a query is deliberately not
  remembered. With a query that does resolve ("beach" → text pill), reopening the search field
  prefills it with the typed query (FR-014 verified live: field reopened showing "beach"). ✓
- "beach" → one text pill + the sort pill ("Newest first"/"Change sort order"); removing the pill
  restores the full grid and the sort pill disappears. ("No photos match this filter" — none of
  the 6 test images score above the CLIP min-score for "beach"; expected for placeholder images.)
- "Anna and Ben" (two person pills) **not exercised**: the library has no people, so this cannot
  produce person pills here. Covered by `gallery_view_test.dart` ("a parse result naming two
  persons shows two person pills and sends both ids"), which ran in §1.
- Agents container stopped, search "dog in the snow" → exactly one text pill with the whole query
  and the plain-text fallback ("Searched as plain text" snackbar, `gallery_view.dart:570`; the
  parse call 502s). ✓ (agents container restarted afterwards)
- "Zoe in Paris" → whole query as one text pill, snackbar: *No person called "Zoe" and no photos
  taken in a place called "Paris"*. The quickstart expected a Paris **pill** — that presumes Paris
  exists in the library; with neither Zoe nor Paris present, unresolved reporting is the correct
  behaviour (FR-002). ✓ (data caveat)

## §6 Chat (US 3)

- "photos from Portugal in May 2024" (instead of "last year" — the library's photos are from 2024,
  not 2025) → reply lists exactly the 3 Portugal photos (cascais, lisbon-1, lisbon-2) with
  thumbnails. ✓
- Tap a thumbnail → Gallery opens at `#/gallery/photo?index=0` on the tapped photo (12 May 2024,
  Cascais); behind it the grid carries the **"From chat"** pill filtered to the reply's 3 photos,
  so the viewer swipes within the reply's set. ✓
- "only the ones with Ben" → the agent reports Ben as unresolved (no such person in the library)
  and honestly says the filter did not apply, instead of pretending to narrow. A narrower set is
  impossible without a named person in the library. ✓ (data caveat)
- SC-005 (user restricted to one of two Spaces) **not exercised**: the dev stack runs with
  `SERAPH_AUTH_ENABLED=false` and no second restricted user exists; the scoping path is covered by
  `agents/tests/test_spaces_access.py` (9 tests, ran in §1). Recorded as not runnable here.
---

# Quickstart re-validation: 2026-12-19, branch `factory/002-ask-your-photos/WP04-a1` (WP04, attempt 1)

Convergence re-validation (T051/T052) of the whole amendment (WP01 resolver/ambiguous, WP02
`search_photos` ambiguous, WP03 app snackbar) on the branch base `december-feature-enhancements`
(commit `8934ba0`). Dev stack force-rebuilt from this branch
(`docker compose -p seraph --env-file <repo>/.env -f docker-compose.dev.yml up -d --build` after
removing a stray non-compose `seraph-agents-api-1` container); same 6-photo `dirtest` library as
the 2026-12-19 run above.

## T051 — build gates (constitution III, touched modules only)

No Go module and no `android/` was touched by the amendment.

Agents (`agents/`):

- `uv run ruff check .` — **All checks passed.**
- `uv run mypy .` — **Success, no issues in 83 source files.**
- `uv run pytest tests/` (dev env: `RUNTIME_ENV=dev`, DB/NATS per AGENTS.md, `OPENAI_API_KEY` from
  the repo `.env`; agents container **stopped** so the ingestion integration tests are not stolen
  from): **209 passed, 5 skipped** (only the 5 docker-API tests, skipped because the API was
  deliberately stopped). One run of the same suite showed a single failed test that did not
  reproduce in 5 consecutive re-runs (environment contention, not a code regression; the earlier
  run above recorded the same ingestion-contention flake).
- `uv run pytest tests/test_chat_docker_integration.py -v` (agents container **up**, key set):
  **5 passed**, including the real end-to-end agent reply with persistence.

Flutter (`app/seraph_app`, flutter at `/home/vortex/Development/flutter/flutter/bin`):

- `flutter analyze` — **No issues found!** (zero-issue gate met).
- `flutter test` — **683 passed, All tests passed.**
- `flutter build web --release --base-href=/app/` — **✓ Built build/web**.
- `android/` untouched → no APK build required.

## T052 — quickstart checks on the rebuilt dev stack

Fixture: the dev library has no detected faces, so Persons "Anna Smith" and "Anna Jones" were
created directly in `gallery_ai` for the check (two `persons` rows + one `manual`, `clustered`
face each on `/holidays/cascais.jpg` (Anna Smith) and `/holidays/kehl.jpg` (Anna Jones) with
zero 512-dim embeddings — persons only need a face on a live photo to be listed; name matching
never touches the embedding). Fixture removed afterwards; the library is back to its pre-run
state (0 persons, 0 faces).

### §4 query understanding — new parse checks (all via `POST /api/v1/photos/query`, gateway, `today=2026-12-19`)

| q | Expected | Result |
|---|---|---|
| "Anna at the beach" (both Persons present) | both in `persons`, `ambiguous == [{name:"Anna", persons:[both]}]` | ✓ text `beach`, persons = Anna Smith + Anna Jones, ambiguous exactly that entry |
| "Anna Smith" | one person, `ambiguous == []` | ✓ only Anna Smith, `ambiguous: []` |
| "anna" (with only Anna Smith named, after removing Anna Jones) | Anna Smith, `ambiguous == []` | ✓ only Anna Smith, `ambiguous: []` |

Baseline §4 queries re-checked (regression): "Anna at the beach in Lisbon last summer" → text
`beach`, Place Lisbon (locality 2267057), `2026-06-01`..`2026-08-31` ✓ (now also resolves Anna to
both Persons + the ambiguous entry, as designed — previously unresolved because no Anna existed);
"house in winter" → text contains "winter", no dates ✓; "Zoe in Paris" → `unresolved.people ==
["Zoe"]` ✓.

### §4 eval (SC-002): no regression

`uv run python scripts/eval_photo_query.py` with the dev stack's configured model
(`deepseek/deepseek-v4.1-flash-1214` from the repo `.env`): **23/30 (76.7%)** — identical to the
recorded 2026-12-19 rate; same typical misses (spurious `birthday`/`snow` tags, missed place,
'grandma reading a book'). `--offline`: **30/30 (100%)** — parser wiring intact. The ≥ 90% product
decision recorded in the earlier run stands; nothing regressed.

### §5 step 6 (app, Chrome at `http://localhost:8080/app/#/gallery`, not the browser pane)

With Persons "Anna Smith" and "Anna Jones", search "Anna" → **two person pills** ("Anna Smith",
"Anna Jones") and ONE snackbar: **"Anna" matched Anna Smith and Anna Jones** ✓. Removed the Anna
Jones pill → the grid shows Anna Smith's photo (cascais.jpg, May 2024) ✓. (Grid shows no photos
while both pills are set: person filters combine with AND — no photo contains both fixture
Persons — consistent with §5 step 3 semantics, verified server-side: `?person=<smith>` → 1 item,
`?person=<smith>&person=<jones>` → 0 items.)

### §6 step 5 (chat, Chrome)

"photos of Anna" → reply: *""Anna" could refer to two different people in your photos: Anna Smith
and Anna Jones. … Which one would you like me to look for — Anna Smith or Anna Jones?"* ✓ (matched
both, offered to show only one). Answering "Anna Smith" → searched again for her alone: *"Here's
the one photo I found with Anna Smith: cascais.jpg"* ✓.
