# Quickstart: validating Recent Playlist Actions

## Prerequisites

- Docker (Rancher socket: export `DOCKER_HOST` for testcontainers; integration tests skip silently without it,
  and a skipped run is not a pass).
- Flutter at `/home/vortex/Development/flutter/flutter/bin/flutter`.
- Dev stack: `docker compose -f docker-compose.dev.yml up -d --build`, a user with a Music Folder holding at
  least 5 tracks, and one audio file in a space outside every Music Folder.

## Automated gates

Run each line from the repository root.

```bash
cd subsonic && go build ./... && go test ./...
cd music && go build ./... && go test ./... -run 'SongsByPath' -v   # must show the test ran, not skipped
cd api-gateway && go build ./... && go test ./subsonic/...
cd app/seraph_app && flutter analyze          # zero issues
cd app/seraph_app && flutter test test/media_player test/music
cd app/seraph_app && flutter build web --release --base-href=/app/
```

No `android/` changes are planned, so no APK build is needed; if one sneaks in, add `flutter build apk`.

## Manual scenarios (web build or device)

1. **Tap to play (US1)**: play an album from Music, stop in track 2 at ~1:30, play something else so it is
   archived. In Recent playlists expand it and tap track 4 → track 4 plays from 0:00, the entry is now
   "Current", and no extra entry appeared. Press Play on another archived entry → it resumes where it stopped.
2. **Save a recent playlist (US2)**: expand an entry → Save as playlist → New playlist… (name prefilled) →
   OK. Music → Playlists shows it with the same tracks in order.
3. **Skipped tracks**: build a queue from Music plus the out-of-library file (file browser → add to queue),
   save it → snack bar says 1 track was skipped; the playlist holds the rest in order.
4. **Nothing matches**: queue only the out-of-library file and save → "None of these tracks…", no playlist.
5. **Queue drawer (US3)**: reorder and remove a row in the queue drawer, save to an existing playlist →
   entries appended in the queue's shown order; playback did not pause.
6. **Long playlist (SC-004)**: save a 500+ track queue → succeeds, order preserved.
