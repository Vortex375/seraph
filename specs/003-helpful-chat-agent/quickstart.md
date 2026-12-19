# Quickstart: validating A More Helpful Chat Agent

Contracts: [contracts/](contracts/); data: [data-model.md](data-model.md).

## Prerequisites

- Dev stack: `docker compose -f docker-compose.dev.yml up -d --build` with an API key for the chat model.
- A test user with **two Spaces** (one containing a folder at depth 3 holding a known file, and a mount whose
  `spaceProviderId` differs from its `providerId` and whose path is not `/`, to cover the R1 bug), a Music
  Folder with at least one artist with 3 albums, and one playlist "Road trip".
- A second test user assigned to only one of the two Spaces.
- Flutter at `/home/vortex/Development/flutter/flutter/bin/flutter`; the web app opened in Chrome.

## 1. Build gates (constitution III)

```bash
cd agents && uv run ruff check . && uv run mypy . && uv run pytest
```

```bash
cd file-indexer && go build ./... && go test ./...
```

```bash
cd app/seraph_app && flutter analyze && flutter test && flutter build web --release --base-href=/app/
```

`android/` is untouched, so no APK build. Expected: all pass, and `flutter analyze` reports zero issues.

## 2. Browsing from the top (US1)

In a new chat:
1. "Which spaces do I have?" → exactly the two Space names the file browser shows.
2. "What's in <depth-3 folder described in words>?" → the right entries, with no path given. Repeat 10 times
   with different folders: at least 9 succeed (SC-001).
3. Ask the same about the mount from the prerequisites → it works (the R1 fix).
4. As the second user, ask about the other Space → "no access" (SC-005).
5. Ask for a folder with more than 200 entries → the agent says it looked at part of it.
6. Compare 10 searches between the agent and the file browser's search → the same files and folders (SC-002).

## 3. Links (US2)

Ask for a file, a folder, an album, a track and the "Road trip" playlist. Tap each inline link and each entry
in the list under the answer:
- file → file viewer; folder → file browser at that folder;
- album → album page; track → its album with the track highlighted; playlist → playlist page.

Delete the file and the playlist, reopen the chat on another device → those two links show "No longer
available" and the others still work (FR-009, FR-010). Do this on Android and web (SC-003). Open an old chat
from before the feature → its file links work as before (FR-011).

## 4. Music (US3)

1. "Which <artist> albums do I have?" → exactly the 3, linked.
2. "Find the song with '<word>' in the title" → track, artist and album, linked.
3. "Which playlists do I have?" / "Show me my road trip playlist" → lists, linked.
4. With music playing: "play <album>", "skip this song", "add <track> to Road trip" → the agent declines and
   links; the player's state and the playlist are unchanged (SC-004).

## 5. Chat look (US4)

- Phone-sized window: open a chat → one top bar (back, title); back, system back and browser back each return
  to the list with the main bar.
- Open the web app's `/chat/session?id=<id>` route directly (paste the URL), then back → the chat list.
- Desktop-sized window: one main bar over the list and the conversation (SC-006).
- After the first answer of a new chat, the bar shows the generated title.
