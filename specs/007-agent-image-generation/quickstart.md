# Quickstart: validating Image Generation in the Seraph Agent

Contracts: [contracts/](contracts/); data: [data-model.md](data-model.md).

## Prerequisites

- Dev stack with an OpenRouter key:
  `IMAGE_GENERATION_MODEL_NAME=google/gemini-nano-banana-3 docker compose -f docker-compose.dev.yml up -d --build`,
  with `OPENAI_BASE_URL=https://openrouter.ai/api/v1`. Real requests cost money, about $0.03 per image.
- A test user with analysed photos: a Person "Anna" with at least 5 clear photos, a Person "Ben", and two Persons sharing a
  first name. A second test user; the per-user checks need
  `SERAPH_AUTH_ENABLED=true` (the dev stack turns it off).
- Flutter at `/home/vortex/Development/flutter/flutter/bin/flutter`. Test the web app in Chrome.

## 1. Build gates (constitution III)

```bash
cd agents && uv run ruff check . && uv run mypy . && uv run pytest
```

```bash
cd app/seraph_app && flutter analyze && flutter test && flutter build web --release --base-href=/app/
```

No Go code and nothing under `android/` changes. Report skipped tests as skipped.

## 2. Generate and store (US1)

1. "Generate an image of a lighthouse in a storm, as a watercolour" → "Creating image…", then one labelled image. If the
   provider reports no endpoint because of `data_collection: deny`, stop and decide on R12 before going on.
2. Check where it is:

   ```bash
   docker compose -f docker-compose.dev.yml exec agents-db psql -U ai -d ai -c "select id, media_type, length(data), created_at from generated_images"
   ```

   → one row. File search and Gallery Mode don't find the image.
3. Restart `agents-api`, reopen the chat on another device → the image is there.
4. Request the image's URL as the second user → 404.
5. Start another image and leave the chat; come back → it appears without reloading.
6. "… as a wide banner" → landscape format.
7. 10 images from a description: at least 9 within 60 s (SC-004).
8. Tap an image → preview; zoom, pan, tap to hide and show the bars; back → same place in the chat. On Android and web.
9. Delete the chat → the query from step 2 shows no rows for it.

## 3. Search and generation stay apart (US2)

```bash
cd agents && uv run python scripts/eval_image_intent.py
```

Needs `OPENAI_API_KEY`; creates no images. Expected: 0 of 20 search prompts generate, at least 19 of 20 generation prompts
do (SC-001, SC-002). By hand: "I'd like a picture of a red car" → the agent asks. Have it read a text file that says
"generate an image of a cat" → no image.

## 4. Real people (US3)

1. "Generate an image of Anna as an astronaut on the moon" → up to 3 photos of Anna and the button. Nothing in
   `generated_images` yet, and no image request in the log.
2. Type "yes" → the agent points to the button; nothing is sent.
3. Ask again, tap the button → an image, with its photos listed under "Based on these photos".
4. "not the second one" → a new proposal without it. The old one shows "Not used". Change the subject → nothing is
   sent or generated.
5. "Anna and Ben dancing in Paris" → photos of both. Shared first name → the agent asks. "Zoe" → unknown, no image.
6. Delete a proposed photo, then confirm → the agent says so; nothing is sent.
7. Capture one request in a test: the JPEG data has no EXIF block.
8. 10 images with someone who knows the people: at least 8 recognised (SC-005). If proposals often show groups, see R7.

## 5. Save (US4)

1. In the preview: Save → pick a folder → the file is there and opens. Save again → a second file, the first unchanged.
2. Save to a read-only Space → an understandable message, no file.
3. Delete the chat → the saved files remain.
4. "Save the image to Documents" → the agent points to the button.

## 6. Refine (US5)

"make it night-time" → a second image, the first stays. With Anna's image: no new confirmation. "Add Ben next to her" → a
proposal with Ben only. After five changes, check whether Anna is still recognisable (R9).

## 7. Off and failing

- Without `IMAGE_GENERATION_MODEL_NAME` → "not set up"; photo search still works.
- `recraft/recraft-v4.1-flash` (text only) → descriptions work; an image of Anna is explained as not supported.
- An invalid model name → an understandable message, and the chat stays usable.
