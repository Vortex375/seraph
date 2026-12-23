# Implementation Plan: Refine an Image with AI

**Branch**: `010-refine-image-with-ai` | **Date**: 2026-12-23 | **Spec**: [spec.md](spec.md)

## Summary

The viewer uploads the image it is showing to a new agents endpoint, which creates a chat holding a
sanitized copy (the Source Image). The app then opens that chat and sends the prompt as an ordinary first
message. The agent is told the chat has a Source Image and edits it with the existing `generate_image`
tool through `based_on`. Saving, further versions and failure handling come from spec 007 unchanged.

Second part (User Story 3): `propose_reference_photos` takes only a list of images. The person-based picker is
deleted; the agent finds photos with the existing search and file tools and proposes the ones it or the user
chose. The confirm button and the load path are unchanged.
Decisions: [research.md](research.md).

## Technical Context

**Language/Version**: Python 3.12 (agents), Dart/Flutter (app)

**Primary Dependencies**: FastAPI, Pydantic AI, SQLAlchemy; new: Pillow (and `python-multipart`, already
installed transitively, becomes a direct dependency). Flutter: dio, get (nothing new)

**Storage**: agents PostgreSQL, one new table `source_images`

**Testing**: pytest (`FunctionModel`, Postgres for the store), `flutter test`, manual web and Android run

**Target Platform**: agents container; Flutter Android and web

**Project Type**: mobile/web app + web service

**Performance Goals**: chat shown within 5 s of confirming for a 15 MB photo (SC-002)

**Constraints**: no location or camera metadata stored or sent; originals untouched

**Scale/Scope**: family-sized server; one image per refinement

## Constitution Check

| Principle | Result |
|---|---|
| I. User data is never lost | Pass. Only reads originals; Save is spec 007's no-overwrite path. |
| II. Service boundaries | Pass. Agents and app only; no NATS contract, schema or gateway change (`/v1/chat/*path` is already proxied). |
| III. Build gates | Agents: ruff, mypy, pytest. App: analyze (zero issues) and web release build. `android/` is not touched. |
| IV. Real dependencies | Pass. New table tested on Postgres; agent behaviour with `FunctionModel`. |
| V. Simplicity | Pass. Reuses `generate_image`, the image endpoint, the chat route and controller. New dependency justified in research R3. |
| Additive data model | Pass. One new table, no migration. New `reference_photos` JSON entries no longer carry `person`; old rows and old apps stay readable (research R10). |

Re-check after design: unchanged, no violations.

## Project Structure

```text
specs/010-refine-image-with-ai/
├── spec.md, plan.md, research.md, data-model.md, quickstart.md, tasks.md
└── contracts/http.md, agent-tools.md

agents/
├── documents/models.py      # SourceImage
├── images/source.py         # new: decode, orient, downscale, strip
├── images/store.py          # create chat + source, read either kind of image
├── images/references.py     # delete the person picker; check the given images
├── app/main.py              # pipeline no longer takes the gallery
├── scripts/eval_image_intent.py, image_intent_eval.json  # search, then propose
├── api/chat.py, models.py   # capabilities, refinements, source on the image route and history
├── chat/session_service.py  # source_image on the first user message; delete with chat
├── chat/turns.py, agent_factory.py, prompts.py  # per-chat Source Image instruction
├── chat/image_tools.py      # based_on accepts the Source Image; proposal takes images
└── pyproject.toml, uv.lock, requirements.txt

app/seraph_app/lib/src/
├── chat/refine_image.dart   # new: toolbar button, prompt dialog, hand-over
├── chat/chat_service.dart, chat_controller.dart, chat_models.dart, chat_widgets.dart
├── chat/chat_session_view.dart            # do not reselect the active chat
├── chat/chat_navigation.dart              # open a reference image that is not a Gallery Item
├── gallery/gallery_photo_viewer.dart      # button; share the original-bytes loader
└── file_viewer/file_viewer_view.dart      # button

CONTEXT.md                   # add Source Image; widen Reference Photo
docs/adr/0005-*.md           # note that Source Images are kept the same way
```

**Structure Decision**: extend the two existing projects in place.

## Complexity Tracking

None.
