# Quickstart: validating Refine an Image with AI

## Prerequisites

Dev stack with an OpenRouter key and `IMAGE_GENERATION_MODEL_NAME` set
(`docker compose -f docker-compose.dev.yml up -d --build`). Real generations cost money.

## Gates

```bash
cd agents && uv run ruff check . && uv run mypy .
```

`uv run pytest tests/` with the environment from `AGENTS.md` ("Test infrastructure").

```bash
cd app/seraph_app && /home/vortex/Development/flutter/flutter/bin/flutter analyze && /home/vortex/Development/flutter/flutter/bin/flutter test && /home/vortex/Development/flutter/flutter/bin/flutter build web --release --base-href=/app/
```

## Scenarios (web and Android)

| # | Do | Expect |
|---|---|---|
| 1 | Gallery photo → Refine → "make the sky pink" | New chat with photo and prompt, then a refined image in the same orientation |
| 2 | Same from an image in the file viewer | Same |
| 3 | Cancel the dialog; confirm with empty prompt | Nothing created; confirm disabled |
| 4 | "Less pink", then "start again from the original" | New versions, no confirmation asked |
| 5 | Back from the chat, wide and narrow window | Returns to the image; reply keeps streaming |
| 6 | Save a result; check the original | New file; original unchanged |
| 7 | Android, device-only photo | Works; nothing appears in any Space |
| 8 | Download the Source Image of a geotagged photo from the chat route, run `exiftool` | No GPS or camera tags |
| 9 | Delete the chat | Image route returns 404 |
| 10 | Unset `IMAGE_GENERATION_MODEL_NAME`, restart agents and app | No button |
| 11 | Stop agents after opening the dialog, confirm | Error shown, prompt kept |

SC-004 (16 of 20 single-change edits recognisable) is judged by hand with real photos.
