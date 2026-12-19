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

package gallery_test

import (
	"context"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/gallery/geo"
)

func seedReplayPhoto(t *testing.T, db *mongo.Database, path string, seq int64, deleted bool) bson.ObjectID {
	t.Helper()
	return seedReplayPhotoWith(t, db, path, seq, deleted, bson.M{
		"capturedAt": int64(0), "capturedAtSource": "indexed", "unsupported": "",
	})
}

// seedReplayPhotoWith inserts a galleryPhotos document carrying full
// capture-time metadata - the fields the metadata replay's projection
// reads (capturedAt, capturedAtOffset, place).
func seedReplayPhotoWith(t *testing.T, db *mongo.Database, path string, seq int64, deleted bool, extra bson.M) bson.ObjectID {
	t.Helper()
	doc := bson.M{
		"providerId": "physical-photos", "path": path, "seq": seq, "deleted": deleted,
		"unsupported": "",
	}
	for k, val := range extra {
		doc[k] = val
	}
	res, err := db.Collection("galleryPhotos").InsertOne(context.Background(), doc)
	require.NoError(t, err)
	return res.InsertedID.(bson.ObjectID)
}

func replayMarkerFor(t *testing.T, db *mongo.Database, id string) (bson.M, bool) {
	t.Helper()
	m := bson.M{}
	err := db.Collection("gallerySequenceCounters").FindOne(context.Background(), bson.M{"_id": id}).Decode(&m)
	if err == mongo.ErrNoDocuments {
		return nil, false
	}
	require.NoError(t, err)
	return m, true
}

func replayMarker(t *testing.T, db *mongo.Database) (bson.M, bool) {
	t.Helper()
	return replayMarkerFor(t, db, "photoReplay")
}

func metadataReplayMarker(t *testing.T, db *mongo.Database) (bson.M, bool) {
	t.Helper()
	return replayMarkerFor(t, db, "photoMetadataReplay")
}

func waitReplayDoneFor(t *testing.T, db *mongo.Database, id string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if m, ok := replayMarkerFor(t, db, id); ok && m["done"] == true {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("replay %s did not finish", id)
}

func waitReplayDone(t *testing.T, db *mongo.Database) {
	t.Helper()
	waitReplayDoneFor(t, db, "photoReplay")
}

func waitMetadataReplayDone(t *testing.T, db *mongo.Database) {
	t.Helper()
	waitReplayDoneFor(t, db, "photoMetadataReplay")
}

// startReplay seeds nothing itself: it starts a provider over the current
// database state (with a fresh watcher) and returns the watcher.
func startReplay(t *testing.T) (*changeWatcher, *mongo.Database, func()) {
	t.Helper()
	provider, nc, db := getGalleryProvider(t)
	w := watchPhotoChanged(t, nc)
	subscribeSpaceResolve(t, nc, map[string][]string{"pino": {"photos"}})
	require.NoError(t, provider.Start())
	stop := func() { provider.Stop(); nc.Close() }
	t.Cleanup(stop)
	return w, db, stop
}

func resetReplay(t *testing.T) *mongo.Database {
	t.Helper()
	_, _, db := getGalleryProvider(t)
	clearSourceFolders(t, db)
	clearPhotos(t, db)
	for _, id := range []string{"photoReplay", "photoMetadataReplay"} {
		_, err := db.Collection("gallerySequenceCounters").DeleteMany(context.Background(), bson.M{"_id": id})
		require.NoError(t, err)
	}
	return db
}

func TestPhotoReplayPublishesNonDeletedOnceThenNothingOnRestart(t *testing.T) {
	requireIntegration(t)
	enableAI(t)
	db := resetReplay(t)
	seedReplayPhoto(t, db, "/a.jpg", 7, false)
	seedReplayPhoto(t, db, "/gone.jpg", 8, true)
	seedReplayPhoto(t, db, "/b.jpg", 9, false)

	w, _, stop := startReplay(t)
	waitReplayDone(t, db)
	waitMetadataReplayDone(t, db)
	time.Sleep(300 * time.Millisecond)

	got := w.ofType(events.GalleryPhotoUpserted)
	require.Len(t, got, 2)
	assert.Equal(t, "/a.jpg", got[0].Path)
	assert.Equal(t, int64(7), got[0].Seq)
	assert.Equal(t, "upserted", got[0].Change)
	assert.Equal(t, "/b.jpg", got[1].Path)
	assert.Equal(t, int64(9), got[1].Seq)
	assert.Empty(t, w.forPath("/gone.jpg"))

	// done: a restart publishes nothing
	stop()
	w2, _, _ := startReplay(t)
	time.Sleep(500 * time.Millisecond)
	assert.Empty(t, w2.snapshot())

	// deleting the marker replays again
	_, err := db.Collection("gallerySequenceCounters").DeleteOne(context.Background(), bson.M{"_id": "photoReplay"})
	require.NoError(t, err)
	w3, _, _ := startReplay(t)
	waitReplayDone(t, db)
	time.Sleep(300 * time.Millisecond)
	assert.Len(t, w3.ofType(events.GalleryPhotoUpserted), 2)
}

func TestPhotoReplayResumesAfterLastId(t *testing.T) {
	requireIntegration(t)
	enableAI(t)
	db := resetReplay(t)
	seedReplayPhoto(t, db, "/a.jpg", 1, false)
	b := seedReplayPhoto(t, db, "/b.jpg", 2, false)
	seedReplayPhoto(t, db, "/c.jpg", 3, false)
	_, err := db.Collection("gallerySequenceCounters").InsertOne(context.Background(),
		bson.M{"_id": "photoReplay", "lastId": b})
	require.NoError(t, err)

	w, _, _ := startReplay(t)
	waitReplayDone(t, db)
	waitMetadataReplayDone(t, db)
	time.Sleep(300 * time.Millisecond)

	got := w.ofType(events.GalleryPhotoUpserted)
	require.Len(t, got, 1)
	assert.Equal(t, "/c.jpg", got[0].Path)
}

func TestPhotoReplayDisabledPublishesNothingAndWritesNoMarker(t *testing.T) {
	requireIntegration(t)
	db := resetReplay(t)
	seedReplayPhoto(t, db, "/a.jpg", 1, false)

	w, _, _ := startReplay(t)
	time.Sleep(700 * time.Millisecond)

	assert.Empty(t, w.snapshot())
	_, ok := replayMarker(t, db)
	assert.False(t, ok)
	_, metaOk := metadataReplayMarker(t, db)
	assert.False(t, metaOk)
}

func TestPhotoReplayDoesNotAdvancePastFailedPublish(t *testing.T) {
	requireIntegration(t)
	enableAI(t)
	db := resetReplay(t)

	provider, nc, _ := getGalleryProvider(t)
	require.NoError(t, provider.Start())
	t.Cleanup(func() { provider.Stop(); nc.Close() })
	waitReplayDone(t, db) // empty replay finished

	seedReplayPhoto(t, db, "/a.jpg", 1, false)
	seedReplayPhoto(t, db, "/b.jpg", 2, false)
	_, err := db.Collection("gallerySequenceCounters").DeleteOne(context.Background(), bson.M{"_id": "photoReplay"})
	require.NoError(t, err)

	js, err := jetstream.New(nc)
	require.NoError(t, err)
	require.NoError(t, js.DeleteStream(context.Background(), events.GalleryPhotoChangedStream))

	require.Error(t, provider.RunPhotoReplay(context.Background()))
	m, ok := replayMarker(t, db)
	if ok {
		assert.NotEqual(t, true, m["done"])
		assert.Nil(t, m["lastId"])
	}

	w := watchPhotoChanged(t, nc)
	_, err = js.CreateStream(context.Background(), jetstream.StreamConfig{
		Name:      events.GalleryPhotoChangedStream,
		Subjects:  []string{events.GalleryPhotoChangedTopic},
		Retention: jetstream.WorkQueuePolicy,
	})
	require.NoError(t, err)
	require.NoError(t, provider.RunPhotoReplay(context.Background()))
	waitReplayDone(t, db)
	time.Sleep(300 * time.Millisecond)
	assert.Len(t, w.ofType(events.GalleryPhotoUpserted), 2)
}

// TestPhotoMetadataReplayPublishesMetaPerNonDeletedPhoto covers the
// one-off metadata replay: every non-deleted photo gets exactly one
// metadata event carrying its stored meta and current seq; deleted photos
// get nothing; the marker is set done and a restart publishes nothing.
func TestPhotoMetadataReplayPublishesMetaPerNonDeletedPhoto(t *testing.T) {
	requireIntegration(t)
	enableAI(t)
	db := resetReplay(t)

	lisbon := &geo.Place{
		CountryCode: "PT",
		Country:     "Portugal",
		Admin1Code:  "PT.14",
		Admin1:      "Lisbon",
		LocalityId:  2267057,
		Locality:    "Lisbon",
	}
	seedReplayPhotoWith(t, db, "/a.jpg", 7, false, bson.M{
		"capturedAt": int64(1600000000), "capturedAtSource": "exif",
		"capturedAtOffset": 7200, "place": lisbon,
	})
	seedReplayPhotoWith(t, db, "/b.jpg", 9, false, bson.M{
		"capturedAt": int64(1500000000), "capturedAtSource": "exif",
	})
	seedReplayPhotoWith(t, db, "/gone.jpg", 11, true, bson.M{
		"capturedAt": int64(1400000000), "capturedAtSource": "exif",
	})

	w, _, stop := startReplay(t)
	waitMetadataReplayDone(t, db)
	time.Sleep(300 * time.Millisecond)

	got := w.ofType(events.GalleryPhotoMetadata)
	require.Len(t, got, 2, "one metadata event per non-deleted photo")

	a := got[0]
	assert.Equal(t, "/a.jpg", a.Path)
	assert.Equal(t, "physical-photos", a.ProviderID)
	assert.Equal(t, int64(7), a.Seq, "the current seq")
	require.NotNil(t, a.Meta)
	assert.Equal(t, int64(1600000000), a.Meta.CapturedAt)
	require.NotNil(t, a.Meta.CapturedAtOffset)
	assert.Equal(t, 7200, *a.Meta.CapturedAtOffset)
	require.NotNil(t, a.Meta.Place)
	assert.Equal(t, "PT", a.Meta.Place.CountryCode)
	assert.Equal(t, "Portugal", a.Meta.Place.Country)
	assert.Equal(t, "PT.14", a.Meta.Place.Admin1Code)
	assert.Equal(t, "Lisbon", a.Meta.Place.Admin1)
	assert.Equal(t, int64(2267057), a.Meta.Place.LocalityId)
	assert.Equal(t, "Lisbon", a.Meta.Place.Locality)

	b := got[1]
	assert.Equal(t, "/b.jpg", b.Path)
	assert.Equal(t, int64(9), b.Seq)
	require.NotNil(t, b.Meta)
	assert.Equal(t, int64(1500000000), b.Meta.CapturedAt)
	assert.Nil(t, b.Meta.CapturedAtOffset, "no offset in the document gives a null offset")
	assert.Nil(t, b.Meta.Place, "no Place in the document gives a null place")

	assert.Empty(t, w.forPath("/gone.jpg"), "deleted photos are never replayed")

	// done: a restart publishes nothing more
	stop()
	w2, _, _ := startReplay(t)
	time.Sleep(500 * time.Millisecond)
	assert.Empty(t, w2.snapshot(), "both replays done: a restart stays silent")
}

// TestPhotoMetadataReplayResumesAfterLastId: stopped mid-run, the metadata
// replay resumes after its persisted lastId and republishes nothing behind it.
func TestPhotoMetadataReplayResumesAfterLastId(t *testing.T) {
	requireIntegration(t)
	enableAI(t)
	db := resetReplay(t)

	seedReplayPhotoWith(t, db, "/a.jpg", 1, false, bson.M{"capturedAt": int64(1600000000)})
	b := seedReplayPhotoWith(t, db, "/b.jpg", 2, false, bson.M{"capturedAt": int64(1600000100)})
	seedReplayPhotoWith(t, db, "/c.jpg", 3, false, bson.M{"capturedAt": int64(1600000200)})
	_, err := db.Collection("gallerySequenceCounters").InsertOne(context.Background(),
		bson.M{"_id": "photoMetadataReplay", "lastId": b})
	require.NoError(t, err)

	w, _, _ := startReplay(t)
	waitMetadataReplayDone(t, db)
	time.Sleep(300 * time.Millisecond)

	got := w.ofType(events.GalleryPhotoMetadata)
	require.Len(t, got, 1)
	assert.Equal(t, "/c.jpg", got[0].Path)
	assert.Equal(t, int64(3), got[0].Seq)
}

// TestPhotoMetadataReplayRunsWhenUpsertReplayAlreadyDone: the two replays
// are independent one-offs - a done photoReplay marker never suppresses
// the metadata replay.
func TestPhotoMetadataReplayRunsWhenUpsertReplayAlreadyDone(t *testing.T) {
	requireIntegration(t)
	enableAI(t)
	db := resetReplay(t)

	seedReplayPhotoWith(t, db, "/a.jpg", 5, false, bson.M{
		"capturedAt": int64(1600000000), "capturedAtSource": "exif",
	})
	_, err := db.Collection("gallerySequenceCounters").InsertOne(context.Background(),
		bson.M{"_id": "photoReplay", "done": true})
	require.NoError(t, err)

	w, _, _ := startReplay(t)
	waitMetadataReplayDone(t, db)
	time.Sleep(300 * time.Millisecond)

	got := w.ofType(events.GalleryPhotoMetadata)
	require.Len(t, got, 1)
	assert.Equal(t, "/a.jpg", got[0].Path)
	assert.Equal(t, int64(5), got[0].Seq)
	assert.Empty(t, w.ofType(events.GalleryPhotoUpserted),
		"the upserted replay stayed done: no upserted events")
}
