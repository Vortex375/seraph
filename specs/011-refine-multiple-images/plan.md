# Implementation Plan: Refine Several Images with AI

**Branch**: `011-refine-multiple-images` | **Date**: 2026-12-23 | **Spec**: [spec.md](spec.md)

## Summary

The 010 flow with a list instead of one image: the gallery selection bar gets the refine button, tiles show pick
numbers, the upload takes several images, the chat stores them with a position, and `generate_image` accepts several
ids.

## Technical Context

**Language/Version**: Python 3.12 (agents), Dart/Flutter (app)
**Primary Dependencies**: existing only (FastAPI, Pydantic AI, Pillow; Dio, GetX)
**Storage**: Postgres `source_images`, one additive column and a changed unique constraint
**Testing**: pytest with `FunctionModel`; `flutter test`; web release build
**Target Platform**: Linux server; Android and web
**Performance Goals**: chat shown within 10 s for 3 photos of 15 MB (SC-002)
**Constraints**: at most 32 images per upload, 40 MB each
**Scale/Scope**: one family

## Constitution Check

| Principle | Result |
|---|---|
| I User data is never lost | PASS: originals only read; upload is all-or-nothing |
| II Service boundaries | PASS: agents and app only; no Go, NATS or gateway change |
| III Build gates | ruff, mypy, pytest; `flutter analyze`, tests, web release build. No `android/` change |
| IV Real dependencies | migration and ordering tested against real Postgres |
| V Simplicity | PASS: no new endpoint, service, dependency or setting |

Re-checked after design: unchanged.

## Project Structure

Documents: `research.md`, `data-model.md`, `contracts/`, `quickstart.md`, `tasks.md` (next step).

```text
agents/
  documents/models.py, db/migrations.py      position, constraint
  images/store.py                            create a chat with n images; list them
  api/chat.py, api/models.py                 repeated `image` part, `source_images`
  chat/session_service.py, turns.py          ordered list in history and per turn
  chat/prompts.py, image_tools.py, agent_factory.py   numbered instruction, list `based_on`
app/seraph_app/lib/src/
  gallery/gallery_grid_controller.dart       selectedItems() in pick order
  gallery/gallery_tile.dart, gallery_view.dart   number badge, button in the selection bar
  chat/refine_image.dart                     several sources, numbered previews, "picture n" errors
  chat/chat_service.dart, chat_controller.dart, chat_models.dart, chat_image_view.dart, chat_widgets.dart
```

`CONTEXT.md` ("Source Image": one or several, numbered) and `AGENTS.md` are updated with the code.

**Structure Decision**: extend the 010 code in place.

## Order of work and risks

1. Agents first: the response stays usable by the current app. Deploy agents before the app.
2. Send the repeated part with `FormData.files`, so the field name stays `image` for every part.
3. The app holds all originals in memory during the upload; fine for a few photos, heavy for dozens.
4. Whether the image model keeps "first" and "second" apart can only be checked with the real model (SC-003).

## Complexity Tracking

None.
