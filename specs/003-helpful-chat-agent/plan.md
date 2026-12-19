# Implementation Plan: A More Helpful Chat Agent

**Branch**: `003-helpful-chat-agent` | **Date**: 2026-12-19 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/003-helpful-chat-agent/spec.md`

## Summary

The agent moves to **Space coordinates** for every file tool. It resolves each call with
`seraph.spaces.resolve`, as WebDAV does, which fixes a bug where a Space's mount name was used as a file
provider id. It gets a `list_spaces` tool and a paged `list_folder`, so it can walk from the top. The file
tools are reduced to five with clear roles. New read-only music tools call the existing Subsonic NATS API
through a client with an allowlist of read-only methods. Every item a tool returns becomes a stored
**Agent Link** (file, folder, album, track, playlist) with a short `ref`, which the model uses for inline
`[text](ref:Ln)` links. The app resolves those refs only against the message's own links and opens the
file viewer, the file browser or new Music deep-link routes. The chat conversation becomes its own route
with its own top bar. Details: [research.md](research.md).

## Technical Context

**Language/Version**: Python 3.12 (agents); Go 1.27.4 (file-indexer, one field); Dart ≥3.4.3 / Flutter (app)

**Primary Dependencies**: existing only: FastAPI, Pydantic AI, `nats-py`, SQLAlchemy (agents); GetX,
`flutter_markdown_plus` (app). No new dependency.

**Storage**: agents Postgres: `chat_turn_sources` gains nullable `kind`, `target_id`, `context_id`, `label`
and `ref`, and its unique constraint is widened (additive migration in `db/migrations.py`). Nothing else
changes.

**Testing**: pytest with `FunctionModel` and NATS doubles; `go test` (file-indexer); `flutter test`; the Docker
dev integration test for a real walk from the top.

**Target Platform**: Linux containers; Flutter Android and web.

**Project Type**: microservices + mobile/web client.

**Performance Goals**: a folder walk of depth 3 needs at most 4 tool calls (list_spaces plus 3 list_folder);
each call is one resolve (cached per turn) and one provider request.

**Constraints**: read-only agent; links only from tool results; 200 entries per listing page; 20 hits per
music search category.

**Scale/Scope**: a handful of Spaces per user, folders up to thousands of entries, music libraries of
~10⁴–10⁵ tracks.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Status | Notes |
|---|---|---|
| I. User data is never lost | ✅ | The agent stays read-only. The music client's allowlist makes edits impossible. The migration is additive. |
| II. Service boundaries over NATS | ✅ | Agents reach spaces, search and music only over their existing NATS topics, always with the turn's `userId`. Access through Spaces (`seraph.spaces.resolve`) replaces the agent's own scope matching. The one contract change (`isDir` in the search reply map) is additive to an existing JSON contract. |
| III. Build gates | ✅ planned | agents ruff/mypy/pytest; file-indexer build+test; Flutter analyze (zero issues) + test + web release build. No `android/` change, so no APK build. Quickstart §1. |
| IV. Real dependencies in integration tests | ✅ | `FunctionModel` for agent tests; the Docker dev integration test covers a real top-down walk; migration tested on the DB fixture. |
| V. Simplicity, localized change | ✅ | Mostly agents and app; file-indexer gets one map key. No new service or dependency. Music reuses Subsonic over NATS. Detail pages are reused for deep links. |
| Tech & security | ✅ | "Agent Link" is added to `CONTEXT.md` before code. |

**Post-design re-check**: unchanged, no violations, so Complexity Tracking is empty.

## Project Structure

### Documentation (this feature)

```text
specs/003-helpful-chat-agent/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── agent-tools.md
│   ├── nats.md
│   └── app.md
├── checklists/requirements.md
└── tasks.md             # /speckit-tasks
```

### Source Code (repository root)

```text
CONTEXT.md                                  # + Agent Link
file-indexer/fileindexer/search.go          # reply.isDir
agents/
├── spaces/client.py                        # + resolve(), list_space_names()
├── chat/file_access.py                     # Space coordinates via resolve; list_folder paging
├── chat/search_client.py                   # read isDir
├── chat/links.py                           # AgentLink, ref assignment, de-dup (replaces citation helpers)
├── chat/tools.py                           # 5 file tools; ChatDeps.links
├── music/client.py                         # Subsonic over NATS, read-only allowlist
├── chat/music_tools.py                     # 5 music tools
├── chat/prompts.py                         # walk/link/no-playback rules
├── chat/agent_factory.py, app/main.py      # wiring
├── chat/turns.py, chat/session_service.py  # persist/read link columns
├── documents/models.py, db/migrations.py   # ChatTurnSource columns + constraint
├── api/models.py                           # citation response fields
└── tests/                                  # tools, links, music allowlist, migration
app/seraph_app/lib/src/
├── chat/chat_models.dart                   # ChatLink fields + destination
├── chat/chat_widgets.dart                  # ref: links; kind icons; no own header bar
├── chat/chat_navigation.dart               # open by kind
├── chat/chat_view.dart, chat/chat_session_view.dart  # /chat/session route
├── music/music_view.dart                   # _Actions → MusicActions
├── music/music_routes.dart                 # /music/album, /music/playlist
├── music/music_detail_views.dart           # track highlight; not-found state
└── app.dart                                # register routes
```

**Structure Decision**: Existing modules only. Order: Space coordinates and file tools (US1) → links (US2,
which needs US1's ref'd items) → music (US3) → chat layout (US4, independent and can run any time).

## Complexity Tracking

No violations.
