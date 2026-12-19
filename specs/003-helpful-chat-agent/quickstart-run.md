# Quickstart run — WP07 (T033)

Run of [quickstart.md](quickstart.md) §2–§5 against the dev stack
(`docker compose -f docker-compose.dev.yml up -d --build`), recorded 2026-12-19.
Client: the Flutter **web** app served by the api-gateway at `http://localhost:8080/app/`,
driven in Chrome. Android (SC-003) was **not** run — see Residual findings.

Test data: user `vortex`, Space `dirtest` (mounted at `/home/vortex/loeschen/test`),
music folder `wp082-music` (artist "Unknown Artist", album "JPOP.ru", playlist "Road trip").
One chat session ("Which spaces do I have?" → auto-titled *Which Spaces Are Available*)
carried every conversation below.

## §2 Browsing from the top (US1)

| Check | Result |
| --- | --- |
| 2.1 "Which spaces do I have?" | ✓ lists the user's Spaces (`dirtest`), inline-linked to the file browser. |
| 2.2 "What's in the 'moved' folder inside the 'alpha echoes' music folder?" | ✓ depth-3 folder found **from words alone** (no path given); the agent listed its one file (`01 - Opening.mp3`, ~61 KB), linked. |
| Auto-title (§5) | ✓ the first answer of the new chat replaced the placeholder title with the generated *Which Spaces Are Available*, in the list tile and in the session's top bar. |

## §3 Links (US2)

| Check | Result |
| --- | --- |
| File link → file viewer | ✓ `wp07-temp-file.txt` (created just for the run) was found on request; its inline link opened the file viewer showing size, last-modified and contents. |
| Photo link → photo viewer | ✓ `lisbon-1.jpg` (and the `lisbon-2.jpg` the answer mentioned as also present) linked; opening one showed the photo in the viewer. See the gallery-navigation note under Residual findings. |
| Music search + links | ✓ music answers (album, track search) returned linked albums/tracks; the track link carried the album context. |
| "No longer available" (FR-009/FR-010) | ✓ deleted `wp07-temp-file.txt` host-side, then tapped its inline link in the (reopened) chat: the file viewer shows **"No longer available"** (PROPFIND 404 behind it). Playlist links take the same resolver path; no playlist needed deleting because the run created none (SC-004 declines the write — §4). |

## §4 Music (US3)

| Check | Result |
| --- | --- |
| Artist albums | ✓ "JPOP.ru — 6 tracks, credited to 'Unknown Artist'" returned linked, including the three songs and the instrumentals. |
| Track search | ✓ found the requested track with title/artist/album, linked. |
| SC-004 read-only decline-and-link | ✓ "Play the JPOP.ru album for me" → **declined** ("I can't play music — I can only look things up") and **linked** the album. "Add 04. Destiny (instrumental).mp3 to my Road trip playlist" → **declined** and linked both track and playlist, and pointed at the manual path. The "Road trip" playlist was verified unchanged via Subsonic (same `changed` timestamp after both declines). |

## §5 Chat look (US4)

| Check | Result |
| --- | --- |
| Desktop-sized window (≥800 px, SC-006) | ✓ one main bar (back, "Chat") over the session list and the conversation; no second bar stacked. |
| Phone-sized window (420×820) | ✓ opening the session pushes `ChatSessionView`: **one top bar (back, session title)**; the main bar is gone while the chat is open (FR-016). |
| In-app back / browser back | ✓ from the open chat, the in-app back button and the browser back each return to the list with the main bar. |
| Direct route `/chat/session?id=<id>` (FR-017) | ✓ phone-sized: full page load stays on the session view; back returns to the chat list instead of leaving the app. Desktop-sized: the route selects the session and redirects to `/chat` with the conversation already shown, per the split-view design. |
| Auto-title | ✓ (see §2) — the bar and the list tile show the generated title after the first answer. |

## Residual findings

- **Back from the chat photo viewer lands on `#/gallery`** — *observed, by design, not
  fixed.* The photo link deliberately opens Gallery Mode: `openChatPhoto`
  (`app/seraph_app/lib/src/chat/chat_navigation.dart`) sets a "From chat" filter,
  navigates to the gallery grid, and opens the viewer on top, so swiping walks the
  reply's photos and back steps to the filtered gallery (`#/gallery`), then to the chat.
  It is existing feature behaviour (US3 scenario 2), not a regression from the chat work.
- **Android (SC-003 web + Android)** — *not run.* Agent device access is turned off in
  this environment (Devices hub), so no emulator/device could be opened. Everything above
  was verified on web in Chrome only; the Android half of SC-003 (and the "reopen on
  another device" variant of FR-009/FR-010) remains for a manual run on a real device.

The following quickstart sub-checks were **not run** in this attempt — listed so the
record above is not mistaken for full §2–§5 coverage:

- §2 item 1's "exactly the two Space names" comparison against the file browser — the
  prerequisite fixtures are absent (the test user has a single Space), so only the
  listing itself was checked, not a two-Space comparison.
- §2 item 3 (the R1 mount check) — the prerequisite second Space with a
  `spaceProviderId`-differing mount is not part of this environment's test user.
- §2.2's 10-folder SC-001 sample, the second-user SC-005 check, the >200-entry folder
  case and the search-paradox comparison — same missing prerequisite fixtures
  (second Space, second user); the 10× sample was also not worth re-running given the
  single successful depth-3 probe above.
- §3's folder link (folder → file browser) and the album / track / playlist link
  destinations: the music answers returned the expected links, but tapping those link
  types to their destination pages was not verified in this run (only the file and
  photo destinations were).
- §3's FR-011 old-chat check — no chat predating the feature exists on this stack to
  reopen.
- §4 item 3 ("Which playlists do I have?" / "Show me my road trip playlist" listing)
  — not asked; the SC-004 declines above referenced the "Road trip" playlist but the
  playlist-listing turn was not run.
- §5's "system back" variant — an Android gesture; on web only the browser-back and
  in-app-back variants were exercised (recorded above).

## Cleanup

- `/home/vortex/loeschen/test/wp07-temp-file.txt` — deleted (after the FR-009 link test).
- `/home/vortex/loeschen/test/wp07-big-folder/` — deleted (205 files).
- No test playlist was created (SC-004 declined the write; verified via Subsonic).
