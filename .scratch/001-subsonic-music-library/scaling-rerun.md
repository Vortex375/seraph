# Scaling re-run after the album/artist views

Command: `go test -tags scaling -v ./music -run TestScalingPageCostFlatAndIndexed` in `music/`
(mongo:8 testcontainer, one NATS, synthetic library: 10 tracks per album, 64 artists, tracks bulk-inserted,
then `music.RebuildViews`). Median of 5 iterations after a warm-up, one page of 20 where paged.

| Call | 1k | 10k | 100k | 100k / 1k | Before (WP-082): 1k -> 100k |
|---|---|---|---|---|---|
| getAlbumList2 (newest, 20) | 3.8 ms | 4.2 ms | 4.8 ms | 1.3x | 5.9 -> 346 ms (59x) |
| getArtists (20) | 2.4 ms | 3.3 ms | 9.9 ms | 4.1x | 3.5 -> 140 ms (40x) |
| getMusicDirectory (leaf album dir) | 1.4 ms | 1.3 ms | 1.4 ms | 1.0x | 0.9 -> 1.0 ms |
| getMusicDirectory (folder root) | 23.4 ms | 21.9 ms | 25.3 ms | 1.1x | not measured |
| getIndexes | 22.8 ms | 25.3 ms | 24.1 ms | 1.1x | not measured |
| search3 (selective query) | 4.1 ms | 4.2 ms | 4.0 ms | 1.0x | 8.2 -> 724 ms (88x) |
| getSong | 1.3 ms | 1.2 ms | 1.2 ms | 0.9x | 0.85 -> 1.2 ms |
| resolve (audio) | 0.85 ms | 0.96 ms | 0.89 ms | 1.1x | flat |

Target: growth well under 10x from 1k to 100k. Met for every call.

Notes on the numbers:

- getArtists is the only one that grows (4.1x). The synthetic library has a fixed 64 artists, so at 100k
  each artist has about 156 albums instead of 1.6, and the page's per-artist album count (an aggregation
  over the albums of the 20 artists on the page) counts that many. It follows albums per artist, not the
  library size.
- The folder root costs about 23 ms at every size: a skip-scan with one indexed lookup per top-level
  directory (64), independent of how many directories lie below them. A single `distinct("dir")` over
  the prefix range was the first design; it reads every directory of the subtree (10k at 100k), so the
  skip-scan replaced it.
- Plans at every size are all IXSCAN: `tracks_providerId_dir_idx` (both getMusicDirectory steps),
  `albums_provider_createdAt_idx`, `artists_provider_sortName_idx`, `tracks_searchTokens_idx` (songs) and
  `albums_searchTokens_idx` (albums).
- Seeding the 100k fixture: 18 s for the insert; the view rebuild is part of the fixture.
- What still scales with the library by design: `getRandomSongs` (`$sample` over visible tracks),
  `getGenres` (aggregates the visible tracks), `getSongsByGenre` (title sort of one genre). They are not part
  of the benchmark and carry `ponytail:` comments with their ceilings.

Indexing (real ingest path, views maintained per event, `TestScalingIndexingGrowsRoughlyLinearly`):
batch 1 (1k) 756 tracks/s, batch 2 (9k) 729 tracks/s, marginal-throughput ratio 0.96 (before: 571 and 296,
ratio 0.52); projected 100k ingest 137 s (before: 337 s).

Subfolder case (a user whose Music Folder is one artist's directory, about 1.5k of the 100k tracks, on the
100k library): getAlbumList2 newest 14.9 ms, alphabeticalByName 7.5 ms, getArtists 4.8 ms. Against the 1k
baseline (3.8 ms and 2.4 ms) that is 3.9x at worst, under the 10x line, so no extra index was added. The
cost is the scan of the provider's albums in sort order until the page fills; a `ponytail:` comment at
`visibleViewsFilter` names this ceiling and the upgrade (index `locations.providerId + dir`, query per folder).
