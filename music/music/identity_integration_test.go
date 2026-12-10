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

// Move-identity integration tests (tasks.md T027, research.md R4): the tests
// drive the music provider exclusively through real SERAPH_FILE_CHANGED
// events on the embedded JetStream - the way the file-indexer does in
// production - and assert on the resulting Mongo track documents.
//
// R4 rule under test: a track's Fingerprint is
// hex(sha1(size, norm(title), norm(artist), norm(album), disc, track,
// durationMs/1000)). A delete tombstones the track; a create event with the
// same fingerprint at a new path revives the tombstone in place (same _id);
// tombstones older than 7 days are not revived and get purged; a file with
// the same tags but a different size does not match.
//
// These tests are the tests-first deliverable of T027: ingest (T033) and
// move identity (T034) are not implemented yet, so against the current code
// they fail red (no track document ever appears). They are written to pass
// unchanged once those land.

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"umbasa.net/seraph/audio-metadata/audiometadata"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/music/music"
)

const (
	identityAudioMime = "audio/flac"
	identityTestUser  = "pino"

	// identityWait is how long a test waits for an async ingest/identity
	// outcome before failing. Ingestion runs through a durable JetStream
	// consumer in a background goroutine, so tests wait rather than assert
	// immediately after publishing.
	identityWait = 10 * time.Second
	identityTick = 50 * time.Millisecond
)

// ensureFileChangedStream creates (or reattaches to) the durable
// file-change stream the music ingest consumer reads from (T033 will own
// this in production; until it lands the tests create it themselves so the
// events published here have somewhere to go).
func ensureFileChangedStream(t *testing.T, nc *nats.Conn) {
	t.Helper()

	js, err := jetstream.New(nc)
	require.NoError(t, err)

	_, err = js.CreateOrUpdateStream(context.Background(), jetstream.StreamConfig{
		Name:     events.FileChangedStream,
		Subjects: []string{events.FileChangedTopic},
	})
	require.NoError(t, err)
}

// publishFileChanged publishes a FileChangedEvent for (providerId, path) on
// the durable file-change stream, exactly as the file-indexer does in
// production (same shape as gallery's publishFileChanged).
func publishFileChanged(t *testing.T, nc *nats.Conn, providerId, filePath, change string, size int64, modTime int64, mime string) {
	t.Helper()

	ev := events.FileChangedEvent{
		Event:      events.Event{ID: uuid.NewString(), Version: 1},
		FileID:     uuid.NewString(),
		ProviderID: providerId,
		Change:     change,
		Path:       filePath,
		Size:       size,
		ModTime:    modTime,
		Mime:       mime,
	}
	data, err := ev.Marshal()
	require.NoError(t, err)

	topic := fmt.Sprintf(events.FileChangedTopicPattern, ev.FileID)
	require.NoError(t, nc.Publish(topic, data))
	require.NoError(t, nc.Flush())
}

// seedMusicFolder inserts a MusicFolder document directly into Mongo: the
// folder CRUD (T031) is not implemented yet, and the tests only need the
// folder record ingest visibility is derived from. The folder sits under the
// stubbed physical mount of subscribeSpaceResolve ('/mounted/'+spaceProviderId
// on 'physical-'+spaceProviderId).
func seedMusicFolder(t *testing.T, db *mongo.Database, userId, spaceProviderId, path, physicalProviderId, physicalPath string) {
	t.Helper()

	_, err := db.Collection("musicFolders").InsertOne(context.Background(), bson.M{
		"userId":             userId,
		"spaceProviderId":    spaceProviderId,
		"path":               path,
		"physicalProviderId": physicalProviderId,
		"physicalPath":       physicalPath,
		"backfillDone":       true,
		"rescanRunning":      false,
		"createdAt":          time.Now().UnixMilli(),
	})
	require.NoError(t, err)
}

// cleanupMusicDocs removes every track and the folder of the test's own
// space, so tests stay isolated on the shared music_test database.
func cleanupMusicDocs(t *testing.T, db *mongo.Database, userId, spaceProviderId, physicalProviderId string) {
	t.Helper()

	t.Cleanup(func() {
		ctx := context.Background()
		_, err := db.Collection("tracks").DeleteMany(ctx, bson.M{"providerId": physicalProviderId})
		require.NoError(t, err)
		_, err = db.Collection("musicFolders").DeleteMany(ctx, bson.M{
			"userId":          userId,
			"spaceProviderId": spaceProviderId,
		})
		require.NoError(t, err)
	})
}

// findTrack returns the track document with the given _id, or nil when no
// such document exists.
func findTrack(t *testing.T, db *mongo.Database, id bson.ObjectID) *music.Track {
	t.Helper()

	var track music.Track
	err := db.Collection("tracks").FindOne(context.Background(), bson.M{"_id": id}).Decode(&track)
	if err == mongo.ErrNoDocuments {
		return nil
	}
	require.NoError(t, err)
	return &track
}

// findTrackAt returns the live-or-tombstone track document at
// (providerId, path), or nil when no document exists there.
func findTrackAt(t *testing.T, db *mongo.Database, providerId, path string) *music.Track {
	t.Helper()

	var track music.Track
	err := db.Collection("tracks").FindOne(context.Background(), bson.M{
		"providerId": providerId,
		"path":       path,
	}).Decode(&track)
	if err == mongo.ErrNoDocuments {
		return nil
	}
	require.NoError(t, err)
	return &track
}

// countTracks counts the track documents for a physical provider.
func countTracks(t *testing.T, db *mongo.Database, providerId string) int64 {
	t.Helper()

	n, err := db.Collection("tracks").CountDocuments(context.Background(), bson.M{"providerId": providerId})
	require.NoError(t, err)
	return n
}

// identityTags returns one tag response; the same value is installed for
// every path of a test, so every file in a test carries identical tags and
// the fingerprint differs between files only when the size does.
func identityTags() audiometadata.TagsResponse {
	return audiometadata.TagsResponse{
		Title:        "Moving Along",
		Artist:       "The Testers",
		Album:        "Integration Albums",
		AlbumArtist:  "The Testers",
		Genre:        "Electronic",
		Year:         2024,
		TrackNumber:  3,
		DiscNumber:   1,
		DurationMs:   210500,
		BitRateKbps:  940,
		SampleRateHz: 44100,
		Channels:     2,
	}
}

// startIdentityScenario brings up the shared environment, the file-change
// stream, the tag stub and a seeded folder for one isolated space, and
// returns the connection, the database, the physical provider id and the
// physical mount root.
func startIdentityScenario(t *testing.T, spaceProviderId string) (*nats.Conn, *mongo.Database, string, string) {
	t.Helper()

	requireIntegration(t)

	physicalProviderId := "physical-" + spaceProviderId
	mountRoot := "/mounted/" + spaceProviderId

	nc, db := startMusicProvider(t, map[string][]string{identityTestUser: {spaceProviderId}})
	ensureFileChangedStream(t, nc)
	cleanupMusicDocs(t, db, identityTestUser, spaceProviderId, physicalProviderId)

	seedMusicFolder(t, db, identityTestUser, spaceProviderId, "/", physicalProviderId, mountRoot)

	return nc, db, physicalProviderId, mountRoot
}

// TestMoveIdentityRevivesTombstone covers R4's revive rule: a delete
// tombstones the track, and a create event for a file with the same size and
// the same tags at a new path revives the SAME document (same _id) at the new
// path, without a second track being created.
func TestMoveIdentityRevivesTombstone(t *testing.T) {
	nc, db, physicalProviderId, mountRoot := startIdentityScenario(t, "identity-revive")

	tags := identityTags()
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		physicalProviderId + "/" + mountRoot + "/p1/a.flac": tags,
		physicalProviderId + "/" + mountRoot + "/p2/a.flac": tags,
	})

	oldPath := mountRoot + "/p1/a.flac"
	newPath := mountRoot + "/p2/a.flac"
	const size = 1234567

	// A file appears inside the folder: it is indexed as a live track.
	publishFileChanged(t, nc, physicalProviderId, oldPath, events.FileChangedEventCreated, size, time.Now().Unix(), identityAudioMime)

	track := requireTrackAt(t, db, physicalProviderId, oldPath)
	require.False(t, track.Deleted, "freshly created track must be live")
	require.Equal(t, size, track.Size)
	originalId := track.Id

	// The file is deleted: the track becomes a tombstone.
	publishFileChanged(t, nc, physicalProviderId, oldPath, events.FileChangedEventDeleted, 0, 0, "")

	require.Eventually(t, func() bool {
		tr := findTrack(t, db, originalId)
		return tr != nil && tr.Deleted && tr.DeletedAt > 0
	}, identityWait, identityTick, "deleted track must become a tombstone with deletedAt set")

	// The same size and tags reappear at a new path: the tombstone is
	// revived in place - same _id, new path, live again.
	publishFileChanged(t, nc, physicalProviderId, newPath, events.FileChangedEventCreated, size, time.Now().Unix(), identityAudioMime)

	require.Eventually(t, func() bool {
		tr := findTrack(t, db, originalId)
		return tr != nil && !tr.Deleted && tr.DeletedAt == 0 && tr.Path == newPath
	}, identityWait, identityTick, "created event with the same fingerprint must revive the tombstone at the new path, keeping the same _id")

	// Revival updates the existing document: no second track exists.
	require.Equal(t, int64(1), countTracks(t, db, physicalProviderId), "reviving must not create a second track document")

	revived := findTrack(t, db, originalId)
	require.NotNil(t, revived)
	require.Equal(t, newPath, revived.Path)
	require.Equal(t, size, revived.Size)
}

// TestMoveIdentityPurgesAfterSevenDays covers R4's expiry rule: a tombstone
// older than 7 days is not revived - a create event with the same fingerprint
// creates a NEW track with a different _id - and the expired tombstone is
// purged from Mongo. The clock seam is backdating deletedAt in Mongo, which
// is the same value the purge/revive logic reads.
func TestMoveIdentityPurgesAfterSevenDays(t *testing.T) {
	nc, db, physicalProviderId, mountRoot := startIdentityScenario(t, "identity-purge")

	tags := identityTags()
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		physicalProviderId + "/" + mountRoot + "/p1/a.flac": tags,
		physicalProviderId + "/" + mountRoot + "/p2/a.flac": tags,
	})

	oldPath := mountRoot + "/p1/a.flac"
	newPath := mountRoot + "/p2/a.flac"
	const size = 7654321

	publishFileChanged(t, nc, physicalProviderId, oldPath, events.FileChangedEventCreated, size, time.Now().Unix(), identityAudioMime)

	track := requireTrackAt(t, db, physicalProviderId, oldPath)
	tombstoneId := track.Id

	publishFileChanged(t, nc, physicalProviderId, oldPath, events.FileChangedEventDeleted, 0, 0, "")

	require.Eventually(t, func() bool {
		tr := findTrack(t, db, tombstoneId)
		return tr != nil && tr.Deleted && tr.DeletedAt > 0
	}, identityWait, identityTick, "deleted track must become a tombstone before it is backdated")

	// Backdate the tombstone beyond the 7-day window (R4: only tombstones
	// deleted within the last 7 days are revived).
	expired := time.Now().Add(-8 * 24 * time.Hour).UnixMilli()
	_, err := db.Collection("tracks").UpdateOne(context.Background(),
		bson.M{"_id": tombstoneId},
		bson.M{"$set": bson.M{"deletedAt": expired}},
	)
	require.NoError(t, err)

	// A file with the same fingerprint appears: it must NOT revive the
	// expired tombstone, but create a new track with a new _id.
	publishFileChanged(t, nc, physicalProviderId, newPath, events.FileChangedEventCreated, size, time.Now().Unix(), identityAudioMime)

	require.Eventually(t, func() bool {
		fresh := findTrackAt(t, db, physicalProviderId, newPath)
		return fresh != nil && !fresh.Deleted && fresh.Id != tombstoneId
	}, identityWait, identityTick, "an expired tombstone must not be revived: a new track with a new _id is created instead")

	// The expired tombstone is purged: its document is gone from Mongo.
	require.Eventually(t, func() bool {
		return findTrack(t, db, tombstoneId) == nil
	}, identityWait, identityTick, "tombstones older than 7 days must be purged")
}

// TestMoveIdentityDifferentSizeNotMatched covers R4's matching rule: the
// fingerprint includes the file size, so a file with identical tags but a
// different size does not match the tombstone. The tombstone stays untouched
// (not revived, not matched), and the differently sized file is indexed as a
// new track with its own _id.
func TestMoveIdentityDifferentSizeNotMatched(t *testing.T) {
	nc, db, physicalProviderId, mountRoot := startIdentityScenario(t, "identity-size")

	tags := identityTags()
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		physicalProviderId + "/" + mountRoot + "/p1/a.flac": tags,
		physicalProviderId + "/" + mountRoot + "/p2/b.flac": tags,
	})

	oldPath := mountRoot + "/p1/a.flac"
	newPath := mountRoot + "/p2/b.flac"
	const size = 1000000

	publishFileChanged(t, nc, physicalProviderId, oldPath, events.FileChangedEventCreated, size, time.Now().Unix(), identityAudioMime)

	track := requireTrackAt(t, db, physicalProviderId, oldPath)
	tombstoneId := track.Id

	publishFileChanged(t, nc, physicalProviderId, oldPath, events.FileChangedEventDeleted, 0, 0, "")

	require.Eventually(t, func() bool {
		tr := findTrack(t, db, tombstoneId)
		return tr != nil && tr.Deleted && tr.DeletedAt > 0
	}, identityWait, identityTick, "deleted track must become a tombstone before the size-mismatched create arrives")

	tombstone := findTrack(t, db, tombstoneId)
	require.NotNil(t, tombstone)
	deletedAt := tombstone.DeletedAt

	// Same tags, different size: a different fingerprint, so no match.
	const otherSize = 2000000
	publishFileChanged(t, nc, physicalProviderId, newPath, events.FileChangedEventCreated, otherSize, time.Now().Unix(), identityAudioMime)

	require.Eventually(t, func() bool {
		fresh := findTrackAt(t, db, physicalProviderId, newPath)
		return fresh != nil && !fresh.Deleted && fresh.Id != tombstoneId
	}, identityWait, identityTick, "a file with the same tags but a different size must be indexed as a new track with a new _id")

	// The tombstone is untouched: still a tombstone at the old path with
	// the original deletedAt, and no documents vanished.
	untouched := findTrack(t, db, tombstoneId)
	require.NotNil(t, untouched, "the size-mismatched create must not match or remove the tombstone")
	require.True(t, untouched.Deleted, "the tombstone must not be revived by a different fingerprint")
	require.Equal(t, oldPath, untouched.Path)
	require.Equal(t, deletedAt, untouched.DeletedAt)

	require.Equal(t, int64(2), countTracks(t, db, physicalProviderId), "the differently sized file is a second track; the tombstone stays")
}

// requireTrackAt waits for a track document at (providerId, path) to appear
// and returns it. Ingestion is asynchronous, so tests wait rather than assert
// immediately after publishing.
func requireTrackAt(t *testing.T, db *mongo.Database, providerId, path string) *music.Track {
	t.Helper()

	var track *music.Track
	require.Eventually(t, func() bool {
		track = findTrackAt(t, db, providerId, path)
		return track != nil
	}, identityWait, identityTick, "track for %s/%s did not appear within the deadline", providerId, path)
	require.NotNil(t, track)
	return track
}
