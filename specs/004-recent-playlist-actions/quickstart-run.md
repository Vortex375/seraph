# Quickstart run — WP05 (T015–T018)

Run of [quickstart.md](quickstart.md) against this worktree
(`factory/004-recent-playlist-actions/WP05-a1` @ `ce3ef86` + the T016 formatting
commit), recorded 2026-12-18/19.

## Automated gates (T015–T017)

| Gate | Command | Result |
| --- | --- | --- |
| gofmt | `gofmt -l subsonic/ music/ api-gateway/` | ✓ empty |
| T015 subsonic | `go build ./... && go test ./...` | ✓ ok (`params`, `spec`, `specid`); **no skipped tests** |
| T015 music | `TESTCONTAINERS_RYUK_DISABLED=true go build ./... && TESTCONTAINERS_RYUK_DISABLED=true go test ./...` | ✓ ok (`umbasa.net/seraph/music/music` 77.3 s, integration tests ran, none skipped). Without `TESTCONTAINERS_RYUK_DISABLED=true` the ryuk reaper fails container startup ("unexpected container status \"removing\"") and the integration tests **fail** (they do not skip). `TestGetSongsByPath` re-run with `-run SongsByPath -v`: all 5 subtests pass. `music`/`musicapi` have no test files. |
| T015 api-gateway | `go build ./... && go test ./subsonic/...` | ✓ ok, no skips |
| T016 format | `dart format` on the 16 files spec 004 touched | ✓ reformatted (commit `9444a1c`) |
| T016 analyze | `flutter analyze` | ✓ "No issues found!" |
| T016 tests | `flutter test` (full suite) | ✓ 674 tests, all passed |
| T017 web build | `flutter build web --release --base-href=/app/` | ✓ exit 0, `✓ Built build/web` |

## Manual scenarios (T018)

Setup: dev stack (`docker-compose.dev.yml`, compose project `seraph`) with the
**music** and **api-gateway** images rebuilt from this worktree
(`docker build -t seraph .` + `docker compose up -d --no-deps --force-recreate`) —
the running images predated the feature merges. The Flutter web release build
from T017 was served through a local static-and-proxy helper at
`http://localhost:8099/` and driven in Chrome, user `anonymous`.

Test data: Space `dirtest`, music folder `/Music` with album *JPOP.ru* /
*Maki Otsuki - Destiny* (6 tracks), playlist "Road trip" (2 tracks), and an
out-of-library file `dirtest/wp082-music/loose/untagged.mp3`.

| # | Scenario | Result |
| --- | --- | --- |
| 1 | Tap to play (US1) | ✓ album played from Music; stopped in track 2 with progress; after playing something else the entry archived; tapping track 4 of the expanded archived entry played it from 0:00 and the entry became "Current" with no extra entry appearing; pressing Play on another archived entry resumed it where it stopped (~35 s in). |
| 2 | Save a recent playlist (US2) | ✓ expanded entry → Save as playlist → New playlist… (name prefilled "Maki Otsuki - Destiny · 6 tracks · …") → Create; `getPlaylists` shows the new playlist with the album's 6 tracks 01–06 in order. |
| 3 | Skipped tracks | ✓ queue rebuilt (6 album tracks + `untagged.mp3` from the file browser, "7 tracks"); saved as "Skip test"; the playlist holds the 6 library tracks in queue order and the out-of-library file was dropped (FR-009 skip). On the review re-run the same flow saved as "Skip bar check" and the success snack bar was captured in a screenshot: **"Added to \"Skip bar check\" (1 track not in your music library was skipped)"**. |
| 4 | Nothing matches | ✓ queue = only `untagged.mp3` ("1 tracks"); Save as playlist → New playlist… → snack bar **"None of these tracks are in your music library"** (captured in a screenshot), no name dialog and no playlist created (`createPlaylist` never fired; `getPlaylists` unchanged). |
| 5 | Queue drawer (US3) | ✓ dragged row 3 (03. RUN!…) to the top and swiped away row 05 (05. memories…instrumental) → queue "[03, 01, 02, 04, 06]"; saved to the existing "Road trip": it went 2 → 7 entries, the five appended **in the queue's shown order**. Playback never paused: during reorder/remove/save the player kept advancing (00:00:53 / 00:04:13 at the save, "playing" row highlighted throughout). |
| 6 | Long playlist (SC-004, 500+ tracks) | ✓ **506-entry queue saved** (review re-run). Duplicates are first-class (FR-008), so the queue was grown by playing the album (6 entries) then tapping a track's "Play next" 500 times in a 1–6 rotation → "506 tracks" in the queue drawer. Saved as the playlist **"500 track test"**: `getPlaylist` returns **506 entries**; per-track counts are exactly 85/85/84/84/84/84 (matching the 6 + 500 taps), and the entry order matches the queue drawer's shown order (first 12 entries verified position-by-position). No truncation, no failure. |

### Notes from the run

- The first scenario-2 attempt failed with "None of these tracks are in your
  music library" against the **old** api-gateway image (its `spec.Response`
  has no `SongsByPath`, so the payload was dropped). After rebuilding the
  gateway from this worktree everything resolves; not an app defect.
- `untagged.mp3` logs `preview` 500s in the console (no cover art for a
  tag-less file); cosmetic, pre-existing, unrelated to this spec.
- Playback auto-stops after 5 minutes idle, which resets the queue; noted so
  a re-runner does not mistake it for a bug.
- Scenario 6 artifacts: the "500 track test" playlist (506 entries) is left on
  the dev stack for inspection; an accidental duplicate append during the run
  (a mistapped sheet row put the 506 tracks into "Skip bar check" too) was
  deleted again via `deletePlaylist`.