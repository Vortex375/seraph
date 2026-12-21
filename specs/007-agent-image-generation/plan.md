# Implementation Plan: Image Generation in the Seraph Agent

**Branch**: `007-agent-image-generation` | **Date**: 2026-12-21 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/007-agent-image-generation/spec.md`

## Summary

The agent gets two tools. `generate_image` creates an image through OpenRouter's Image API, from a description, an earlier
Generated Image, or confirmed Reference Photos. `propose_reference_photos` searches photos of the named people and stores
them as a proposal, which only a button in the app can confirm.

**Unsaved images are stored in the agents' Postgres database as part of their chat.** They stay until the chat is deleted
and are never in a Space. Save makes the app copy an image to a Space with the user's own rights. The reasoning and the
rejected alternatives are in [research.md](research.md) R3.

## Technical Context

**Language/Version**: Python 3.12 (agents); Dart ≥3.4.3 / Flutter (app)

**Primary Dependencies**: existing only: FastAPI, Pydantic AI, SQLAlchemy, `nats-py`, `fastavro`, `httpx` (agents); GetX,
Dio, `webdav_client` (app). No new dependency.

**Storage**: agents Postgres, two new tables: `generated_images` (with the image bytes) and `reference_proposals`.
`create_all` creates them at startup; no existing table changes, so no migration. No new volume.

**Testing**: pytest with `FunctionModel` and an `httpx.MockTransport` for the image API; the dev stack for thumbnails,
Postgres cascade and a real request; `flutter test`; an opt-in eval for intent.

**Target Platform**: Linux containers; Flutter Android and web.

**Project Type**: microservices + mobile/web client.

**Performance Goals**: 90% of images from a description within 60 s (SC-004); request timeout 180 s.

**Constraints**: at most one image request per turn; no library photo leaves without a confirmed proposal; the agents
service writes nothing to Spaces; `OPENAI_BASE_URL` must point to OpenRouter for this feature.

**Scale/Scope**: a household: hundreds to a few thousand images, an estimated 1 to 2 MB each.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Status | Notes |
|---|---|---|
| I. User data is never lost | ✅ | Save never overwrites, uses the server's atomic PUT, and reports success only after checking the stored size. Images go only when the user deletes the chat. |
| II. Service boundaries over NATS | ✅ | Photos, Spaces and Thumbnails are reached over existing topics, with trace context, through Spaces. No contract changes. |
| III. Build gates | ✅ planned | agents ruff/mypy/pytest; Flutter analyze (zero issues), test, web release build. No Go and no `android/` change. Quickstart §1. |
| IV. Real dependencies in integration tests | ✅ planned | Thumbnail request and cascade delete are tested against the dev services; `FunctionModel` for the agent. The paid image API is faked in tests and checked by hand in quickstart §2. |
| V. Simplicity, localized change | ✅ | Agents and app only. The gateway already forwards `/v1/chat/*`. Search, thumbnailer, folder picker, upload backend and viewers are reused. |
| Tech & security | ✅ | "Generated Image" and "Reference Photo" go into `CONTEXT.md` first. Storing image bytes in Postgres is recorded as ADR 0005. The API key is never logged, nor are image bytes. |

**Post-design re-check**: unchanged, no violations.

## Project Structure

### Documentation (this feature)

```text
specs/007-agent-image-generation/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── agent-tools.md
│   ├── http.md
│   ├── image-api.md
│   └── app.md
├── checklists/requirements.md
└── tasks.md             # /speckit-tasks
```

### Source Code (repository root)

```text
CONTEXT.md                                  # + Generated Image, Reference Photo
docs/adr/0005-generated-images-live-with-the-chat.md
docker-compose.yml, docker-compose.dev.yml  # IMAGE_GENERATION_MODEL_NAME
agents/compose.yaml                         # same
AGENTS.md                                   # settings and new modules
agents/
├── app/settings.py, app/main.py            # setting; build the image client when it is set
├── images/client.py                        # OpenRouter Image API: capabilities, generate
├── images/references.py                    # pick photos, load their Thumbnails
├── images/store.py                         # generated_images, reference_proposals
├── chat/image_tools.py                     # generate_image, propose_reference_photos
├── chat/tools.py                           # ChatDeps fields; search_photos marks the turn
├── chat/prompts.py                         # image rules; "not set up" text when off
├── chat/agent_factory.py                   # tools, session id, tool-start event
├── chat/turns.py                           # events: status, images, proposal
├── chat/session_service.py                 # images and proposals per message; delete
├── api/chat.py, api/models.py              # confirm_proposal_id, image endpoint, keep-alive
├── documents/models.py                     # two new models
├── scripts/eval_image_intent.py            # opt-in eval for SC-001 and SC-002
└── tests/
app/seraph_app/lib/src/
├── chat/chat_models.dart, chat_service.dart, chat_controller.dart
├── chat/chat_widgets.dart                  # image card, proposal card, progress text
├── chat/chat_image_view.dart               # full-screen preview with Save
└── app.dart                                # route /chat/image
```

**Structure Decision**: existing modules only. Order: storage, image client and `generate_image` with the image card and
preview (US1) → turn guard, prompts and eval (US2) → proposals (US3) → Save (US4, needs only US1) → refining (US5).

## Complexity Tracking

No violations.
