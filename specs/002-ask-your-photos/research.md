# Research: Ask Your Photos

Phase 0 of [plan.md](plan.md). Each entry: Decision / Rationale / Alternatives considered. The code facts were
read from the repository on 2026-12-19.

## Current state (what exists)

- **Search path**: app `GET /api/gallery/search?q=&tag=&person=` → api-gateway (`api-gateway/gallery/gallery.go`)
  → gallery `seraph.gallery.search` (`GallerySearchRequest{UserId,...}`; `gallery/gallery/ai_api.go` `aiSearch`
  resolves the user's folders to `Prefixes` and translates hits back to Space coordinates) → gallery-ai
  `seraph.gallery.ai.search` (`gallery-ai/galleryai/api.go` `search`, one SQL query over `photos`,
  `photo_embeddings`, `photo_tags`, `faces`/`persons`). One person only; no date or Place.
- **App filter**: `GalleryFilter{availability, capturedFrom, capturedTo, place, ai}`; Place and date are
  applied locally in the drift mirror; `ai.keys` (≤1000 hits) are intersected locally
  (`gallery_mirror.dart` `_filterPredicate`). `GallerySearchController.applyAi(grid, {text, tag, person})`.
- **Wall-day rule** (ADR 0003, `_dateRangePredicate`): `wall = captured_at + COALESCE(captured_at_offset,
  <device's current offset>)`, compared with whole-day bounds as if UTC.
- **gallery-ai `photos` table** holds only `provider_id, path, seq, deleted, model, analysed_at, error`.
  No Capture Date, no Place.
- **Photo-changed event** (`events/gallery_photo_changed.go`, JSON, JetStream work queue):
  `{providerId, path, change: upserted|deleted, seq}`. Published from `ingest.go` (upsert/delete),
  `backfill.go`, and the one-off `photo_replay.go` (marker `photoReplay`, already done in deployed
  instances). **Not** published by `sweep.go`, which re-extracts metadata and re-resolves Place and bumps
  `seq`. gallery-ai drops an upsert whose `seq` ≤ the stored one, and a newer `seq` triggers a full ML
  re-analysis.
- **Place** (`gallery/geo/geo.go`): `countryCode, country, admin1Code, admin1, localityId, locality`.
- **Agents**: tools in `chat/tools.py` (`ChatDeps.citations` are `{provider_id, path, label}` in Space
  coordinates, persisted as `ChatTurnSource`); the gateway proxies only `/v1/chat*` to agents
  (`api-gateway/agents/agents.go`). Time instruction: `prompts.current_datetime()` (server local zone).
- **App chat**: `openChatCitation` opens `FileViewerView` by path; citations are text links, no thumbnails.

## R1 — Where a typed query becomes a Photo Query

**Decision**: A small Pydantic AI agent in the agents service (`chat/photo_query.py`) with
`output_type=PhotoQueryDraft` (`text`, `people: list[str]`, `place: str | None`, `captured_from/to: date | None`,
`tag: str | None`) and a static `PHOTO_QUERY_PROMPT` that lists the allowed tags and the season/date rule
(spec FR-003). The draft holds **names**; a deterministic resolver (R5) turns them into ids. Exposed as
`POST /v1/photos/query`, proxied by api-gateway as `/api/v1/photos/query`.

**Rationale**: Decided with the user (LLM parsing). Names-then-resolve keeps the prompt small (no list of
every Place) and keeps access control out of the model: the resolver only matches against what the user's
own folders contain. Reuses the chat model, like `AgentFactory.title()`.

**Alternatives**: Deterministic app-side parsing (rejected by user); giving the model the people/places
lists and asking for ids (prompt grows with the library, ids can be hallucinated); a separate cheaper model
setting (no evidence it is needed; add when latency SC-003 fails).

## R2 — Capture Date and Place in gallery-ai

**Decision**: Additive migration `000004_photo_metadata` adds to `photos`: `captured_at bigint`,
`captured_at_offset int NULL`, `country_code`, `country`, `admin1_code`, `admin1`, `locality_id bigint`,
`locality` (all NULL-able), and `meta_seq bigint NULL`, plus btree indexes on `captured_at`,
`country_code`, `(country_code, admin1_code)`, `locality_id`. The photo-changed event gains an optional
`meta` object (`capturedAt`, `capturedAtOffset`, `place`). Metadata is written under its own guard
(`meta_seq IS NULL OR meta_seq <= event seq`), independent of the analysis `seq`.

**Rationale**: Decided with the user (copy into gallery-ai). A separate `meta_seq` lets metadata updates
arrive without touching `seq`, so they never cause, skip or race an ML analysis.

**Alternatives**: Asking gallery for matching keys first and intersecting (two round trips, a large key set
per query); reusing `seq` for metadata (a metadata event would either be dropped as stale or mark a
not-yet-analysed photo as analysed).

## R3 — Delivering metadata: new change kind `metadata`

**Decision**: `events.GalleryPhotoMetadata = "metadata"`. gallery-ai handles it with a single
`UPDATE photos SET <meta>, meta_seq = $seq WHERE … AND (meta_seq IS NULL OR meta_seq <= $seq)`, no ML call;
an unknown photo is a no-op (its later `upserted` carries `meta`). Publishers:
- `ingest.go`/`backfill.go`: `upserted` events carry `meta` (gallery-ai stores it with the analysis).
- `sweep.go`: after a re-extraction or Place re-resolution that bumped `seq`, publish `metadata` (FR-009).
- New one-off replay marker `photoMetadataReplay` in `photo_replay.go`: same batching/resume code,
  publishes `metadata` for every live photo (FR-008, SC-007).

**Rationale**: Equal-`seq` `metadata` is idempotent, so the replay works on already-analysed photos and is
safe to repeat; the sweep no longer forces a re-analysis for a Place change.

**Alternatives**: Re-running the existing replay with `upserted` (dropped as stale: equal `seq`); a
gallery-ai → gallery backfill request (new topic and paging for a one-off job).

## R4 — Server-side date and Place filters, several people

**Decision**: `galleryai.SearchRequest` gains `PersonIDs []string` (replaces `PersonID`), `CapturedFrom`,
`CapturedTo` (`"YYYY-MM-DD"`, inclusive), `UTCOffset int` (seconds, stands in for a NULL
`captured_at_offset`, the mirror's rule), and `Place *PlaceFilter{Level, CountryCode, Admin1Code, LocalityID}`.
One `EXISTS` clause per person (same-name merge kept). `GallerySearchRequest` and the gateway
(`person` repeated, `from`, `to`, `utcOffset`, `country`, `admin1`, `locality`) pass them through.

**Rationale**: Same semantics as the app's local filters, so app and chat return the same set (FR-005,
SC-004) and the 1000 cap applies after them.

**Alternatives**: Keep Place/date app-local only (agent could not filter; cap ceiling stays).

## R5 — Resolving names to Persons and Places

**Decision**: New gallery-ai topic `seraph.gallery.ai.places` (distinct Place triples with photo counts
under the prefixes), wrapped by gallery as `seraph.gallery.places` (user-scoped). The agents
`PhotoQueryResolver` fetches the user's people (`seraph.gallery.people`) and places once per call and
matches case-insensitively:
- person (amended 2026-12-19, spec Clarifications): names compare casefolded with whitespace collapsed.
  If any Person's full name equals the typed name, only those count (exact wins). Otherwise a Person
  matches when every whitespace-separated typed word equals a whole word of its name, in any order
  (`"anna"`, `"smith anna"` → Anna Smith; `"an"` → nothing; a hyphenated name is one word). Matches are
  grouped by full name; same-name Persons are one person (R4 keeps that) and the one with the most photos
  represents the group. Every group becomes a required person. When a typed name yields more than one
  group, it is also reported in `ambiguous` as `{name, persons}` so the app can warn and the agent can
  say so (FR-002, FR-018a). A Person reached by two typed names appears once in `persons`.
- place: `"A, B"` matches A at any level with B equal to an enclosing admin1 or country name; candidates
  are ranked by photo count; the most photos wins (spec edge case). Level = the level A matched at.
Unmatched names go to `unresolved`.

**Rationale**: Deterministic, testable without a model, scoped by the user's folders.

**Alternatives**: Fuzzy matching (surprising matches; add if real queries show typos matter). For
several partial matches: most-photos-wins (opinionated, hides the choice) and an "any of these people"
filter (new search semantics across gallery-ai, NATS and the pills) were rejected in clarification; adding
all as required people needs no new flow, the user removes the pills they did not mean. Word-prefix and
substring matching were rejected as too loose now that every match becomes a required person.

## R6 — Chat tool

**Decision**: `search_photos(ctx, text=None, people=None, place=None, captured_from=None, captured_to=None,
tag=None)` in `chat/tools.py`, wrapped with `_errors_to_model`, added to `BASE_TOOLS`. It resolves via R5,
requests `seraph.gallery.search` with `user_id`, appends at most 50 hits to `ctx.deps.citations`, and
returns `{count, shown, photos: [{provider_id, path}], unresolved, ambiguous}`. `ai-unavailable` raises
`ToolFailed("photo search is not available")`, so the model explains it (FR-022). The system prompt gets one
line about photo questions, plus one saying that when `ambiguous` is non-empty the reply names the Persons
each name matched and offers to search again with one full name (FR-018a); a full name is an exact match,
so the narrowed search needs no new argument.

**Rationale**: Same parameters as `PhotoQueryDraft` (FR-005); citations come only from tool results.

**Alternatives**: Registering the tool only when AI is available (needs a status call per turn; the failed
tool result already gives the required behaviour).

## R7 — Photo citations in the app

**Decision**: No server change. `ChatCitation` is a photo when its path has an image extension the gallery
shows. The chat bubble renders those as a thumbnail strip (≤50) with the gallery's existing cloud
thumbnail loader; tapping one opens Gallery Mode with a `GalleryAiFilter` whose keys are that reply's
photos (pill "From chat") and the viewer at the tapped photo, so swiping walks the reply's photos.

**Rationale**: Reuses the gallery grid, viewer and thumbnails; the deleted list-based viewer is not
brought back.

**Alternatives**: A `kind` column on `ChatTurnSource` (migration for information the path already has);
a chat-only photo viewer (duplicates the gallery viewer).

## R8 — App search flow and fallback

**Decision**: On submit, `GallerySearchController.ask(grid, query)` calls `POST /api/v1/photos/query`
(`{q, today, utcOffset}`) with a 5 s timeout, then sets Place/date on the filter and calls `applyAi` with
text, tag, persons **and** the Place/date (sent to the server too while an AI part exists). On timeout,
error or an empty result it calls `applyAi(text: query)` and shows "Searched as plain text". Unresolved
names and ambiguous names (`"Anna" matched Anna Smith and Anna Jones`) show together as one snackbar;
the ambiguous persons are already pills, so the user removes the ones they did not mean. The last query is kept on `GalleryAiFilter.query` to refill the field.

**Rationale**: FR-012–FR-016; the existing pills and generation guard are reused.

## R9 — Testing approach

**Decision**: gallery-ai: integration tests (Testcontainers Postgres) for metadata storage, `meta_seq`
ordering, date/Place/multi-person filters, places topic. gallery: integration tests for `meta` in events,
sweep `metadata` publish, metadata replay resume. agents: `FunctionModel` tests for the parse endpoint and
`search_photos`, resolver unit tests, a NATS double in `tests/support.py`; an opt-in eval script
(`scripts/eval_photo_query.py`, real model, 30 queries) for SC-002. App: controller tests with a fake
service, widget tests for pills, fallback and chat thumbnails.

## Open items

None. All Technical Context unknowns are resolved above.
