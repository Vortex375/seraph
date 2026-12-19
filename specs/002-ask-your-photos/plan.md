# Implementation Plan: Ask Your Photos

**Branch**: `002-ask-your-photos` | **Date**: 2026-12-19 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/002-ask-your-photos/spec.md`

## Summary

One typed English query becomes a **Photo Query** (visual text, people, Place, date range, tag), used by
both the Gallery search bar and a new `search_photos` chat tool. A small Pydantic AI agent in `agents`
drafts the query with names; a deterministic resolver maps names to the user's own Persons and Places.
gallery-ai gains a copy of each photo's Capture Date and Place (delivered on the photo-changed event,
backfilled by a new one-off metadata replay, kept current by a new `metadata` change kind) so it can
filter by date, Place and several people on the server. The app turns the result into the existing pills,
falls back to plain text search, and shows chat photo citations as thumbnails that open Gallery Mode.
Details: [research.md](research.md).

**Amendment 2026-12-19** (spec Clarifications): person names also match by whole words ("Anna" → Anna
Smith); a name matching several Persons adds all of them and is reported in a new `ambiguous` field, shown
by the app in the existing snackbar and named by the agent in its reply (R5, R6, R8). Changes are confined
to the agents resolver/tool/prompt and the app's parse result and snackbar; no Go, NATS or schema change.

## Technical Context

**Language/Version**: Go 1.27.4 (events, gallery, gallery-ai, api-gateway); Python 3.12 (agents);
Dart ≥3.4.3 / Flutter (app)

**Primary Dependencies**: existing only: `fx`, `nats.go`, `pgx`/pgvector, golang-migrate (gallery-ai);
FastAPI, Pydantic AI, `nats-py` (agents); GetX, Dio, drift (app). No new dependency.

**Storage**: gallery-ai Postgres (`photos` gains metadata columns, additive migration `000004`); gallery
MongoDB unchanged apart from a new replay marker document; agents Postgres unchanged.

**Testing**: `go test` with Testcontainers Postgres and embedded NATS; `pytest` with `FunctionModel` and
the SQLite `session_factory`; `flutter test`; opt-in real-model eval script for SC-002.

**Target Platform**: Linux containers (docker compose); Flutter web and Android.

**Project Type**: microservices + mobile/web client.

**Performance Goals**: pills visible within 3 s for 95% of queries (SC-003): one model call (~1–2 s) plus
two small NATS lookups and one search; date/Place filters use btree indexes alongside the HNSW scan
(`hnsw.iterative_scan = relaxed_order` already set).

**Constraints**: 5 s client timeout then plain-text fallback; search results capped at 1000 (app) / 50
shown (chat); English only; access only through user-scoped gallery topics.

**Scale/Scope**: family libraries of ~10⁴–10⁵ photos, a few hundred distinct Places, tens of Persons.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Status | Notes |
|---|---|---|
| I. User data is never lost | ✅ | Read-only feature. Migration is additive; no write touches user files. |
| II. Service boundaries over NATS | ⚠️ justified | Every hop is NATS with trace propagation; agents reach gallery only through user-scoped gallery topics (Spaces-based access). Contracts are JSON structs, not Avro, following the existing gallery/gallery-ai/photo-changed contracts — see Complexity Tracking. |
| III. Build gates | ✅ planned | Go build+test in `events`, `gallery`, `gallery-ai`, `api-gateway`; agents ruff/mypy/pytest; Flutter analyze (zero issues) + web release build + test. `android/` untouched, so no APK build. Quickstart §1. |
| IV. Real dependencies in integration tests | ✅ | gallery-ai/gallery tests on real Postgres/NATS; agents via `FunctionModel`, no monkeypatching. |
| V. Simplicity, localized change | ✅ justified | Cross-module by nature (data lives in gallery, search in gallery-ai, parsing in agents, UI in app); each module gets the smallest change. No new dependency, no new service, no `kind` column (R7), no new app endpoint for places (R5). |
| Tech & security | ✅ | Stack unchanged; migration additive; **"Photo Query" goes into `CONTEXT.md` before code**. |

**Post-design re-check (after Phase 1)**: unchanged — the design added no service, dependency or
non-additive schema change. The 2026-12-19 amendment adds one optional response field (`ambiguous`) and
touches only agents and the app: no new gate, and `android/` is still untouched.

## Project Structure

### Documentation (this feature)

```text
specs/002-ask-your-photos/
├── plan.md              # this file
├── research.md          # Phase 0
├── data-model.md        # Phase 1
├── quickstart.md        # Phase 1
├── contracts/
│   ├── http.md          # app ↔ api-gateway
│   ├── nats.md          # service ↔ service
│   └── agent-tool.md    # search_photos
├── checklists/requirements.md
└── tasks.md             # Phase 2 (/speckit-tasks)
```

### Source Code (repository root)

```text
CONTEXT.md                                   # + Photo Query
events/gallery_photo_changed.go              # + meta, + "metadata" change kind
gallery/gallery/
├── warm.go                                  # publishPhotoChanged carries meta
├── ingest.go, backfill.go                   # pass meta on upserted
├── sweep.go                                 # publish "metadata" after re-extract / re-resolve
├── photo_replay.go                          # + photoMetadataReplay marker (one-off, resumable)
├── messages.go, ai_api.go                   # search fields, + GalleryPlacesTopic
gallery-ai/galleryai/
├── migrations/000004_photo_metadata.*.sql
├── service.go                               # store meta; handle "metadata"
├── api.go, messages.go                      # date/Place/multi-person filters; + places topic
api-gateway/
├── gallery/gallery.go                       # new search params
└── agents/agents.go                         # proxy /v1/photos/*
agents/
├── chat/photo_query.py                      # PhotoQueryDraft, parse agent, PhotoQueryResolver (+ whole-word match, ambiguous)
├── chat/gallery_client.py                   # NATS: people, places, search (user-scoped)
├── chat/tools.py, chat/prompts.py           # search_photos (+ ambiguous); prompt lines; PHOTO_QUERY_PROMPT
├── chat/agent_factory.py, app/main.py       # wire gallery client + parse agent
├── api/photos.py                            # POST /v1/photos/query
├── scripts/eval_photo_query.py              # SC-002 eval (opt-in)
└── tests/                                   # resolver, parse endpoint, tool
app/seraph_app/lib/src/
├── gallery/gallery_service.dart             # parseQuery(); search() new params
├── gallery/gallery_search_controller.dart   # ask(); applyAi(persons, place, dates)
├── gallery/mirror/gallery_mirror.dart       # GalleryAiFilter.persons/query/label; parse + ambiguousPeople
├── gallery/gallery_view.dart                # search submit → ask; multi-person dialog; messages (+ ambiguous)
└── chat/chat_widgets.dart, chat_navigation.dart  # photo thumbnails; open in Gallery
```

**Structure Decision**: Existing modules only. Order of work: events + gallery-ai storage → gallery
publishing/replay → server filters + places → agents parse/tool → gateway → app search → app chat.
gallery-ai filters (R4) can be built in parallel with agents R1/R5 against the contracts.

## Complexity Tracking

| Violation | Why Needed | Simpler Alternative Rejected Because |
|-----------|------------|-------------------------------------|
| JSON (not Avro) NATS contracts for the extended event and gallery/gallery-ai topics | Every contract being extended is already a hand-written JSON struct (`events/gallery_photo_changed.go`, `gallery/messages.go`, `galleryai/messages.go`) | Converting these to Avro is a separate migration of existing contracts and their consumers, out of scope for this feature; a mixed JSON/Avro event would be worse than either |
| Change spans 6 modules + CONTEXT.md | The data (gallery), the search (gallery-ai), the parsing (agents) and the UI (app) live in different modules by design | A single-module alternative (e.g. agents reading Mongo or Postgres directly) would break service boundaries and Space-scoped access |
