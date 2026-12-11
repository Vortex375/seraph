// Copyright © 2024 Benjamin Schmitz

// This file is part of Seraph <https://github.com/Vortex375/seraph>.

// Seraph is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License
// as published by the Free Software Foundation,
// either version 3 of the License, or (at your option)
// any later version.

// Seraph is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.

// You should have received a copy of the GNU Affero General Public License
// along with Seraph.  If not, see <http://www.gnu.org/licenses/>.

package music_test

import (
	"context"
	"path"
	"strconv"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"umbasa.net/seraph/audio-metadata/audiometadata"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/music/music"
)

// The tag sweep runs at provider boot, so these tests seed the read model
// (and the audio-metadata responder's tag map) BEFORE the provider starts -
// unlike the live-ingestion tests, which drive everything through events
// after Start. startTagSweepProvider wires exactly that sequence.

// startTagSweepProvider brings up the provider with the space-resolve stub,
// the file-change stream, a seeded folder, a cleanup guard and the fake
// audio-metadata responder, after seeding the database - then starts the
// provider, which launches the tag sweep. It returns the connection, the
// database, the physical provider id of the test's own space, and a stop
// function that shuts this boot down (safe to call more than once, and
// already wired into the test cleanup).
func startTagSweepProvider(t *testing.T, spaceProviderId string, tags map[string]audiometadata.TagsResponse, seed func(db *mongo.Database)) (*nats.Conn, *mongo.Database, string, func()) {
	t.Helper()

	requireIntegration(t)

	physicalProviderId := "physical-" + spaceProviderId
	mountRoot := "/mounted/" + spaceProviderId

	provider, nc, db := getMusicProvider(t)
	subscribeSpaceResolve(t, nc, map[string][]string{identityTestUser: {spaceProviderId}})
	ensureFileChangedStream(t, nc)
	cleanupMusicDocs(t, db, identityTestUser, spaceProviderId, physicalProviderId)
	// The folder live events are matched against; it must exist before
	// Start so the boot-time prefix cache picks it up. backfillDone keeps
	// the folder backfill from touching it. A re-boot of the same space
	// (retry tests) finds the folder already seeded, so drop any leftover
	// first - the unique index would otherwise reject the insert.
	_, err := db.Collection("musicFolders").DeleteMany(context.Background(), bson.M{
		"userId":          identityTestUser,
		"spaceProviderId": spaceProviderId,
	})
	require.NoError(t, err)
	seedMusicFolder(t, db, identityTestUser, spaceProviderId, "/", physicalProviderId, mountRoot)
	fakeAudioTags(t, nc, tags)

	if seed != nil {
		seed(db)
	}

	if err := provider.Start(); err != nil {
		t.Fatal(err)
	}

	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		provider.Stop()
		nc.Close()
	}
	t.Cleanup(stop)

	return nc, db, physicalProviderId, stop
}

// insertStaleTrack inserts a tracks document the way it looked before the
// tag sweep existed: stale tag fields, derived fields derived from them, and
// a tagVersion below currentTagVersion - or, when tagVersion is nil, no
// tagVersion field at all (pre-feature documents have none, and Mongo range
// queries do not match a missing field).
func insertStaleTrack(t *testing.T, db *mongo.Database, providerId, filePath string, tagVersion *int, extra bson.M) bson.ObjectID {
	t.Helper()

	doc := bson.M{
		"providerId":  providerId,
		"path":        filePath,
		"dir":         path.Dir(filePath),
		"size":        int64(1234),
		"modTime":     int64(1600000000),
		"mime":        "audio/mpeg",
		"suffix":      "mp3",
		"title":       "Stale Title",
		"artist":      "Stale Artist",
		"album":       "Stale Album",
		"albumArtist": "Stale Artist",
		"year":        1999,
		"track":       1,
		"disc":        1,
		"durationMs":  int64(100000),
		"albumId":     "al-stale",
		"artistId":    "ar-stale",
		"fingerprint": "stale-fingerprint",
		"search":      "stale search",
		"createdAt":   int64(1600000000),
	}
	if tagVersion != nil {
		doc["tagVersion"] = *tagVersion
	}
	for k, v := range extra {
		doc[k] = v
	}

	res, err := db.Collection("tracks").InsertOne(context.Background(), doc)
	require.NoError(t, err)
	return res.InsertedID.(bson.ObjectID)
}

func tagVersionAt(v int) *int { return &v }

// tagSweepTags is the tag response the fake responder answers with: full
// T011/T012 coverage, so a swept track must end up carrying every one of
// those fields.
func tagSweepTags(title string) audiometadata.TagsResponse {
	return audiometadata.TagsResponse{
		Title:               title,
		Artist:              "Swept Artists",
		Album:               "Swept Album",
		AlbumArtist:         "Swept Album Artist",
		Genre:               "Folk",
		Year:                2021,
		TrackNumber:         7,
		DiscNumber:          1,
		DurationMs:          187000,
		BitRateKbps:         320,
		SampleRateHz:        48000,
		Channels:            2,
		Compilation:         false,
		HasPicture:          true,
		MusicBrainzTrackID:  "mb-track-id",
		MusicBrainzAlbumID:  "mb-album-id",
		MusicBrainzArtistID: "mb-artist-id",
	}
}

// waitForTagVersion polls until the track at (providerId, path) carries the
// given tagVersion, or fails after the deadline. The sweep runs in a
// background goroutine at boot, so tests wait rather than assert
// immediately after Start.
func waitForTagVersion(t *testing.T, db *mongo.Database, providerId, filePath string, version int) *music.Track {
	t.Helper()

	deadline := time.Now().Add(15 * time.Second)
	var last *music.Track
	for time.Now().Before(deadline) {
		last = findTrack(t, db, providerId, filePath)
		if last != nil && last.TagVersion == version {
			return last
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("track %s/%s never reached tagVersion %d; last: %+v", providerId, filePath, version, last)
	return nil
}

// TestTagSweepRetagsStaleTracks covers the sweep's reason to exist: tracks
// seeded at tagVersion 0, 1 or with no tagVersion at all - as they looked
// before the T011/T012 audio-metadata fields existed - are re-tagged at
// boot: the new fields come from the current extraction, the derived ids
// are recomputed (verified against what live ingestion derives for the same
// tags), and the track ends at the current version.
func TestTagSweepRetagsStaleTracks(t *testing.T) {
	const spaceProviderId = "tagsweep-stale"
	const physicalProviderId = "physical-" + spaceProviderId

	tags := tagSweepTags("Reborn")
	stalePaths := []struct {
		filePath string
		version  *int
	}{
		{"/music/v1.mp3", tagVersionAt(1)},
		{"/music/v0.mp3", tagVersionAt(0)},
		{"/music/noversion.mp3", nil}, // pre-feature document: no field at all
	}

	tagMap := map[string]audiometadata.TagsResponse{}

	nc, db, _, _ := startTagSweepProvider(t, spaceProviderId, tagMap,
		func(db *mongo.Database) {
			for _, s := range stalePaths {
				tagMap[tagsKey(physicalProviderId, s.filePath)] = tags
				insertStaleTrack(t, db, physicalProviderId, s.filePath, s.version, nil)
			}
		})

	for _, s := range stalePaths {
		track := waitForTagVersion(t, db, physicalProviderId, s.filePath, 2)

		// The stale raw fields are replaced by the responder's tags...
		assert.Equal(t, "Reborn", track.Title, s.filePath)
		assert.Equal(t, "Swept Artists", track.Artist, s.filePath)
		assert.Equal(t, "Swept Album", track.Album, s.filePath)
		assert.Equal(t, "Swept Album Artist", track.AlbumArtist, s.filePath)
		assert.Equal(t, "Folk", track.Genre, s.filePath)
		assert.Equal(t, 2021, track.Year, s.filePath)
		assert.Equal(t, 7, track.Track, s.filePath)
		assert.Equal(t, 1, track.Disc, s.filePath)
		assert.Equal(t, int64(187000), track.DurationMs, s.filePath)
		assert.True(t, track.HasPicture, s.filePath)

		// ...and the T011/T012 fields that version 2 exists for are filled.
		assert.Equal(t, 320, track.BitRateKbps, s.filePath)
		assert.Equal(t, 48000, track.SampleRateHz, s.filePath)
		assert.Equal(t, 2, track.Channels, s.filePath)
		assert.False(t, track.Compilation, s.filePath)
		assert.Equal(t, "mb-track-id", track.MbTrackId, s.filePath)
		assert.Equal(t, "mb-album-id", track.MbAlbumId, s.filePath)
		assert.Equal(t, "mb-artist-id", track.MbArtistId, s.filePath)

		// The derived fields are recomputed, not left at their stale seeds.
		assert.NotEqual(t, "al-stale", track.AlbumId, s.filePath)
		assert.NotEqual(t, "ar-stale", track.ArtistId, s.filePath)
		assert.NotEqual(t, "stale-fingerprint", track.Fingerprint, s.filePath)
		assert.NotEqual(t, "stale search", track.Search, s.filePath)
		assert.True(t, len(track.Fingerprint) > 0, s.filePath)
	}

	// The sweep must reuse applyTags, never re-derive: a live event for the
	// SAME tags and size must land on exactly the same derived ids and
	// fingerprint the sweep computed. The path sits under the folder's
	// physical mount root - ingest only accepts events inside a folder.
	livePath := "/mounted/" + spaceProviderId + "/music/live.mp3"
	tagMap[tagsKey(physicalProviderId, livePath)] = tags
	publishFileChanged(t, nc, physicalProviderId, livePath,
		events.FileChangedEventCreated, int64(1234), time.Now().Unix(), "audio/mpeg")
	live := waitForTrack(t, db, physicalProviderId, livePath)
	swept := findTrack(t, db, physicalProviderId, "/music/v1.mp3")
	require.NotNil(t, swept)
	assert.Equal(t, live.AlbumId, swept.AlbumId)
	assert.Equal(t, live.ArtistId, swept.ArtistId)
	assert.Equal(t, live.Fingerprint, swept.Fingerprint)
	assert.Equal(t, live.Search, swept.Search)
}

// TestTagSweepDoesNotTouchTombstones covers: deleted tracks are not swept -
// their stale bookkeeping is never resurrected, even though the fake
// responder could happily serve their tags.
func TestTagSweepDoesNotTouchTombstones(t *testing.T) {
	const spaceProviderId = "tagsweep-tomb"
	const physicalProviderId = "physical-" + spaceProviderId

	tombstonePath := "/music/deleted.mp3"
	siblingPath := "/music/sibling.mp3"

	tags := tagSweepTags("Ghosted")
	_, db, _, _ := startTagSweepProvider(t, spaceProviderId,
		map[string]audiometadata.TagsResponse{
			tagsKey(physicalProviderId, tombstonePath): tags,
			tagsKey(physicalProviderId, siblingPath):   tags,
		},
		func(db *mongo.Database) {
			insertStaleTrack(t, db, physicalProviderId, tombstonePath, tagVersionAt(1),
				bson.M{"deleted": true, "deletedAt": int64(1600000001)})
			insertStaleTrack(t, db, physicalProviderId, siblingPath, tagVersionAt(1), nil)
		})

	// The sibling gives the sweep a completion signal: once it converged,
	// the sweep has visited the tombstone's page (same page, or the cursor
	// has moved beyond it), so any wrongful write would already be visible.
	waitForTagVersion(t, db, physicalProviderId, siblingPath, 2)
	time.Sleep(500 * time.Millisecond)

	tomb := findTrack(t, db, physicalProviderId, tombstonePath)
	require.NotNil(t, tomb)
	assert.Equal(t, 1, tomb.TagVersion, "a deleted track must not be re-tagged by the sweep")
	assert.Equal(t, "Stale Title", tomb.Title)
	assert.True(t, tomb.Deleted, "a deleted track must stay deleted")
}

// TestTagSweepSkipsFetchFailuresWithoutStalling covers the per-item rule:
// a track whose tags cannot be fetched (here: the fake responder answers
// NotFound, like the real service does for a missing file) keeps its old
// version and never stalls the tracks behind it - not even a whole page of
// failures deep - and is retried on the next boot.
func TestTagSweepSkipsFetchFailuresWithoutStalling(t *testing.T) {
	const spaceProviderId = "tagsweep-stall"
	const physicalProviderId = "physical-" + spaceProviderId
	const unreadableCount = 55 // more than one sweep page of failures

	// The stale documents are seeded first: a full page (and more) of paths
	// the responder does NOT know (unmapped -> NotFound), then ONE known
	// path. A re-query-the-same-filter sweep would retry the same failing
	// page forever and never reach it.
	unreadablePaths := make([]string, unreadableCount)
	for i := range unreadablePaths {
		unreadablePaths[i] = "/music/missing-" + strconv.Itoa(i) + ".mp3"
	}
	readablePath := "/music/readable.mp3"

	_, db, _, stopFirst := startTagSweepProvider(t, spaceProviderId,
		map[string]audiometadata.TagsResponse{
			tagsKey(physicalProviderId, readablePath): tagSweepTags("Readable"),
		},
		func(db *mongo.Database) {
			for _, filePath := range unreadablePaths {
				insertStaleTrack(t, db, physicalProviderId, filePath, tagVersionAt(1), nil)
			}
			insertStaleTrack(t, db, physicalProviderId, readablePath, tagVersionAt(1), nil)
		})

	// The readable track behind a full page of unfetchable ones still got
	// swept: the cursor advances past failures instead of re-fetching them.
	readable := waitForTagVersion(t, db, physicalProviderId, readablePath, 2)
	assert.Equal(t, "Readable", readable.Title)

	// The unfetchable ones keep their old version - retried on the next
	// boot, not silently promoted.
	for _, filePath := range []string{unreadablePaths[0], unreadablePaths[unreadableCount-1]} {
		track := findTrack(t, db, physicalProviderId, filePath)
		require.NotNil(t, track)
		assert.Equal(t, 1, track.TagVersion, "a track whose tags cannot be fetched keeps its version")
	}

	// ...and a later boot DOES retry them: the failed tracks stay in the
	// stale pool, so a restart with the files now readable re-tags them.
	// Stopping this boot also kills its responder (its NATS connection
	// goes down with it), so the second boot serves only the second map.
	stopFirst()

	tagMap := map[string]audiometadata.TagsResponse{tagsKey(physicalProviderId, readablePath): tagSweepTags("Readable")}
	for _, filePath := range unreadablePaths {
		tagMap[tagsKey(physicalProviderId, filePath)] = tagSweepTags("Recovered")
	}
	_, _, _, _ = startTagSweepProvider(t, spaceProviderId, tagMap, nil)

	recovered := waitForTagVersion(t, db, physicalProviderId, unreadablePaths[0], 2)
	assert.Equal(t, "Recovered", recovered.Title)
}

// TestTagSweepConvergesWithLiveEvent covers the race rule: a live event and
// the boot sweep both targeting the same stale track end in exactly one
// document at the current version carrying the LIVE event's facts - the
// sweep's guarded write (still-stale AND not-deleted) can never overwrite a
// live event's fresher data, and never doubles the document.
func TestTagSweepConvergesWithLiveEvent(t *testing.T) {
	const spaceProviderId = "tagsweep-race"
	const physicalProviderId = "physical-" + spaceProviderId

	// Under the folder's physical mount root, so the live event is inside
	// the seeded Music Folder and gets ingested.
	racedPath := "/mounted/" + spaceProviderId + "/music/raced.mp3"
	const racedSize int64 = 9999
	tags := tagSweepTags("Raced")

	nc, db, _, _ := startTagSweepProvider(t, spaceProviderId,
		map[string]audiometadata.TagsResponse{tagsKey(physicalProviderId, racedPath): tags},
		func(db *mongo.Database) {
			// The stale document carries size 1234; the live event below
			// carries a DIFFERENT size, and only the live event writes
			// size - so the final Size tells which facts the document
			// ended up carrying.
			insertStaleTrack(t, db, physicalProviderId, racedPath, tagVersionAt(1), nil)
		})

	// A live event for the same path, published right after boot - while
	// the sweep is (or was just) working on the same document.
	publishFileChanged(t, nc, physicalProviderId, racedPath,
		events.FileChangedEventCreated, racedSize, time.Now().Unix(), "audio/mpeg")

	// Convergence: the live event's size AND the current version. Waiting
	// for the version alone is not enough - the sweep may reach version 2
	// first, with the live event still in flight.
	deadline := time.Now().Add(15 * time.Second)
	var track *music.Track
	for time.Now().Before(deadline) {
		track = findTrack(t, db, physicalProviderId, racedPath)
		if track != nil && track.TagVersion == 2 && track.Size == racedSize {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Whatever order the two writers committed in, the end state is the
	// live event's data: its size survived (the sweep never writes size,
	// and a stale sweep write could not land once the live event had set
	// the current version), and there is exactly one document.
	require.NotNil(t, track, "the raced track never converged")
	assert.Equal(t, 2, track.TagVersion)
	assert.Equal(t, racedSize, track.Size)
	assert.Equal(t, "Raced", track.Title)
	count := countTracks(t, db, physicalProviderId)
	assert.EqualValues(t, 1, count, "the race must produce one document, not two")
}

// TestTagSweepLeavesCurrentTracksAlone covers: tracks already at the
// current tagVersion are not re-tagged, even when the responder would
// answer their paths with different tags.
func TestTagSweepLeavesCurrentTracksAlone(t *testing.T) {
	const spaceProviderId = "tagsweep-current"
	const physicalProviderId = "physical-" + spaceProviderId

	currentPath := "/music/current.mp3"
	siblingPath := "/music/sibling.mp3"

	// The responder would give this path a DIFFERENT title than the
	// document carries - a re-tag would be visible.
	_, db, _, _ := startTagSweepProvider(t, spaceProviderId,
		map[string]audiometadata.TagsResponse{
			tagsKey(physicalProviderId, currentPath): tagSweepTags("Must Not Land"),
			tagsKey(physicalProviderId, siblingPath): tagSweepTags("Swept Sibling"),
		},
		func(db *mongo.Database) {
			insertStaleTrack(t, db, physicalProviderId, currentPath, tagVersionAt(2), nil)
			insertStaleTrack(t, db, physicalProviderId, siblingPath, tagVersionAt(1), nil)
		})

	// The sibling's convergence proves the sweep ran over both positions
	// of its page; give it a moment more, then the current track must be
	// exactly as it was seeded.
	waitForTagVersion(t, db, physicalProviderId, siblingPath, 2)
	time.Sleep(500 * time.Millisecond)

	track := findTrack(t, db, physicalProviderId, currentPath)
	require.NotNil(t, track)
	assert.Equal(t, 2, track.TagVersion)
	assert.Equal(t, "Stale Title", track.Title, "a current track must not be re-tagged")
	assert.Equal(t, "stale-fingerprint", track.Fingerprint)
	assert.Equal(t, "al-stale", track.AlbumId)
}

// TestTagSweepResumesFromDocumentState covers: progress lives on the
// documents themselves - a second boot after a converged sweep finds an
// empty stale pool, terminates, and leaves every document exactly as the
// first boot left it (same _id, same fields). There is no external
// progress marker to lose.
func TestTagSweepResumesFromDocumentState(t *testing.T) {
	const spaceProviderId = "tagsweep-resume"
	const physicalProviderId = "physical-" + spaceProviderId

	tags := tagSweepTags("Once Swept")
	filePaths := []string{"/music/a.mp3", "/music/b.mp3"}
	tagMap := map[string]audiometadata.TagsResponse{}

	_, db, _, stopFirst := startTagSweepProvider(t, spaceProviderId, tagMap,
		func(db *mongo.Database) {
			for _, filePath := range filePaths {
				tagMap[tagsKey(physicalProviderId, filePath)] = tags
				insertStaleTrack(t, db, physicalProviderId, filePath, tagVersionAt(1), nil)
			}
		})

	before := make([]*music.Track, len(filePaths))
	for i, filePath := range filePaths {
		before[i] = waitForTagVersion(t, db, physicalProviderId, filePath, 2)
	}

	// Second boot with everything already current: no external progress
	// marker exists, so the sweep has to discover by itself that the stale
	// pool is empty and terminate without touching anything.
	stopFirst()
	_, _, _, _ = startTagSweepProvider(t, spaceProviderId, tagMap, nil)

	time.Sleep(2 * time.Second)
	for i, filePath := range filePaths {
		after := findTrack(t, db, physicalProviderId, filePath)
		require.NotNil(t, after)
		assert.Equal(t, before[i].Id, after.Id, filePath)
		assert.Equal(t, 2, after.TagVersion, filePath)
		assert.Equal(t, before[i].Title, after.Title, filePath)
		assert.Equal(t, before[i].Fingerprint, after.Fingerprint, filePath)
		assert.Equal(t, before[i].Search, after.Search, filePath)
	}
}
