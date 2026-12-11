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

// Bookmark and play queue integration tests (tasks.md T068, US2). They drive
// the music provider exclusively through the NATS-level Subsonic path
// (subsonicCall), covering:
//
//   - createBookmark (id, position, comment) persisting a Bookmark keyed by
//     userId+trackId (data-model.md "Bookmark");
//   - getBookmarks listing the caller's bookmarks with position, comment,
//     created and changed;
//   - deleteBookmark removing the bookmark, and re-creating after a delete
//     working (unique userId+trackId, not a stale row);
//   - savePlayQueue/getPlayQueue round trip: trackIds order, currentId and
//     positionMs preserved, one PlayQueue per user (a second save overwrites
//     the first), and changedBy set to the client name carried in the request
//     (seraph-test, data-model.md "PlayQueue");
//   - FR-016 tombstone visibility: a play-queue entry or bookmark whose track
//     is a tombstone is hidden from the response but kept in the stored
//     state, and comes back when the track is revived (data-model.md
//     "Bookmark"/"PlayQueue", following the polling pattern of
//     TestPlaylistTombstonedEntryHidden).
//
// These tests are the test-first deliverable of T068 (test-first rule of the
// spec): the production handlers (music/music/bookmarks.go, task T074) do not
// exist yet, so against the current code the dispatcher reports every method
// below as unsupported (error 0, "<method> is not supported by Seraph") and
// the tests fail red. They are written to pass unchanged once T074 lands.
//
// Track and folder seeding goes straight into Mongo, the assumption of the
// sibling T029 access tests: the bookmark/play-queue tests exercise the
// per-user listening state, not ingestion, so a deterministic seeded Track
// document isolates them. The FR-016 tombstone state is likewise set
// directly on the Track document (setTrackTombstone from the annotations
// tests), since tombstoning itself is the move identity implementation
// (T034), not the behaviour under test here. The bookmarks and playQueues
// collections are wiped in the scenario setup so the tests stay isolated on
// the shared music_test database.

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"umbasa.net/seraph/music/music"
	"umbasa.net/seraph/subsonic/spec"
)

const (
	// bmTestUser owns the seeded folder and the bookmarks/play queues under
	// test; the unique name keeps the scenarios isolated on the shared
	// music_test database.
	bmTestUser = "bm-queue-test-user"

	// bmWait/bmTick bound the polling used by the FR-016 revive steps, where
	// a document changes state outside a request/response round trip.
	bmWait = 10 * time.Second
	bmTick = 50 * time.Millisecond
)

// bookmarkScenario is one isolated bookmark/play-queue test environment: the
// music provider running against the shared integration environment, one
// user (bmTestUser) with a Music Folder, and a handful of seeded, visible
// tracks with stable song ids.
type bookmarkScenario struct {
	nc         *nats.Conn
	db         *mongo.Database
	providerId string
	// songs holds the song ids of the seeded tracks, in seed order.
	songs []bson.ObjectID
}

// song returns the hex song id of the i-th seeded track.
func (s *bookmarkScenario) song(i int) string {
	return s.songs[i].Hex()
}

// call runs one Subsonic method for the given user through the NATS-level
// path (subsonicCall).
func (s *bookmarkScenario) call(t *testing.T, userId, method string, params map[string][]string) *music.MusicSubsonicResponse {
	t.Helper()
	return subsonicCall(t, s.nc, userId, method, params)
}

// startBookmarkScenario brings up an isolated scenario: the shared
// environment, the mutable Space resolver, a Music Folder for bmTestUser,
// and one visible seeded track per title. The bookmarks and playQueues
// collections are wiped first so tests stay isolated on the shared
// music_test database.
func startBookmarkScenario(t *testing.T, spaceProviderId string, titles ...string) *bookmarkScenario {
	t.Helper()

	requireIntegration(t)

	providerId := "phys-" + spaceProviderId
	mountPath := "/mounted/" + spaceProviderId

	songIds := make([]bson.ObjectID, len(titles))
	for i := range songIds {
		songIds[i] = bson.NewObjectID()
	}

	nc, db, stub := startAccessProvider(t, func(db *mongo.Database) {
		ctx := context.Background()
		for _, name := range []string{"bookmarks", "playQueues"} {
			_, err := db.Collection(name).DeleteMany(ctx, bson.M{})
			require.NoError(t, err)
		}

		seedAccessFolder(t, db, bmTestUser, spaceProviderId, "/albums", providerId, mountPath)
		for i, title := range titles {
			filePath := mountPath + "/albums/" + fmt.Sprintf("track-%d.mp3", i+1)
			seedAccessTrack(t, db, songIds[i], providerId, filePath, title)
		}
	})

	stub.addSpace(bmTestUser, spaceProviderId, providerId, mountPath)

	return &bookmarkScenario{nc: nc, db: db, providerId: providerId, songs: songIds}
}

// requireBookmarkOK asserts a Subsonic call succeeded and reports the error -
// notably the dispatcher's error 0 "<method> is not supported by Seraph",
// the red state while T074 is missing - when it did not. The nil pointer is
// formatted as a whole (%+v renders <nil>), never dereferenced, per the
// pattern in access_integration_test.go.
func requireBookmarkOK(t *testing.T, method string, res *music.MusicSubsonicResponse) {
	t.Helper()

	require.NotNil(t, res, "%s returned no response", method)
	require.Nil(t, res.Error,
		"%s must succeed (bookmark/play-queue handlers are task T074; "+
			"an error 0 here means the handler is not implemented yet), got %+v", method, res.Error)
}

// decodeBookmarkBody decodes a successful response body into the Subsonic
// response shape.
func decodeBookmarkBody(t *testing.T, method string, res *music.MusicSubsonicResponse) spec.Response {
	t.Helper()

	body := spec.Response{}
	require.NoError(t, json.Unmarshal(res.Body, &body), "decoding %s body: %s", method, res.Body)
	return body
}

// findBookmarkByTrack returns the caller's Bookmark document for
// (userId, trackId), or nil when no such document exists.
func findBookmarkByTrack(t *testing.T, db *mongo.Database, userId, trackId string) *music.Bookmark {
	t.Helper()

	var bookmark music.Bookmark
	err := db.Collection("bookmarks").FindOne(context.Background(), bson.M{
		"userId":  userId,
		"trackId": trackId,
	}).Decode(&bookmark)
	if err == mongo.ErrNoDocuments {
		return nil
	}
	require.NoError(t, err)
	return &bookmark
}

// findPlayQueueForUser returns the user's PlayQueue document, or nil when no
// such queue exists.
func findPlayQueueForUser(t *testing.T, db *mongo.Database, userId string) *music.PlayQueue {
	t.Helper()

	var queue music.PlayQueue
	err := db.Collection("playQueues").FindOne(context.Background(), bson.M{
		"userId": userId,
	}).Decode(&queue)
	if err == mongo.ErrNoDocuments {
		return nil
	}
	require.NoError(t, err)
	return &queue
}

// countPlayQueuesForUser counts the stored PlayQueue documents of a user.
func countPlayQueuesForUser(t *testing.T, db *mongo.Database, userId string) int64 {
	t.Helper()

	count, err := db.Collection("playQueues").CountDocuments(context.Background(), bson.M{
		"userId": userId,
	})
	require.NoError(t, err)
	return count
}

// bookmarkedTrackIds returns the song ids the caller's getBookmarks lists,
// in response order.
func bookmarkedTrackIds(t *testing.T, s *bookmarkScenario, userId string) []string {
	t.Helper()

	res := s.call(t, userId, "getBookmarks", nil)
	requireBookmarkOK(t, "getBookmarks", res)

	body := decodeBookmarkBody(t, "getBookmarks", res)
	if body.Bookmarks == nil {
		return nil
	}

	ids := make([]string, 0, len(body.Bookmarks.List))
	for _, bm := range body.Bookmarks.List {
		require.NotNil(t, bm.Entry, "getBookmarks entry must carry an entry")
		require.NotNil(t, bm.Entry.ID, "getBookmarks entry must carry an id")
		ids = append(ids, *bm.Entry.ID)
	}
	return ids
}

// playQueueEntryIds returns the song ids of the caller's play queue entries,
// in response order.
func playQueueEntryIds(t *testing.T, s *bookmarkScenario, userId string) []string {
	t.Helper()

	res := s.call(t, userId, "getPlayQueue", nil)
	requireBookmarkOK(t, "getPlayQueue", res)

	body := decodeBookmarkBody(t, "getPlayQueue", res)
	require.NotNil(t, body.PlayQueue, "getPlayQueue must return the play queue")

	ids := make([]string, 0, len(body.PlayQueue.List))
	for _, tr := range body.PlayQueue.List {
		require.NotNil(t, tr.ID, "play queue entry must carry an id")
		ids = append(ids, *tr.ID)
	}
	return ids
}

// TestBookmarkCreateGetDelete covers the bookmark lifecycle: createBookmark
// persists a Bookmark keyed by userId+trackId with position, comment and
// timestamps, getBookmarks lists it in the Subsonic response shape,
// deleteBookmark removes it, and re-creating after a delete works (the
// unique userId+trackId key must not block a fresh bookmark).
func TestBookmarkCreateGetDelete(t *testing.T) {
	s := startBookmarkScenario(t, "bm-crud", "First Bookmark", "Second Bookmark")
	songId := s.song(0)

	// Create a bookmark on the first track.
	res := s.call(t, bmTestUser, "createBookmark", map[string][]string{
		"id":       {songId},
		"position": {"45000"},
		"comment":  {"Around the chorus"},
	})
	requireBookmarkOK(t, "createBookmark", res)

	stored := findBookmarkByTrack(t, s.db, bmTestUser, songId)
	require.NotNil(t, stored, "createBookmark must store a Bookmark document")
	require.Equal(t, bmTestUser, stored.UserId, "the caller owns the bookmark")
	require.Equal(t, songId, stored.TrackId, "the bookmark is keyed by the song id (Subsonic bookmark id)")
	require.Equal(t, int64(45000), stored.PositionMs, "the position is stored in milliseconds")
	require.Equal(t, "Around the chorus", stored.Comment)
	require.Greater(t, stored.CreatedAt, int64(0), "createdAt is milliseconds since the Unix epoch")
	require.Greater(t, stored.ChangedAt, int64(0), "changedAt is milliseconds since the Unix epoch")

	// getBookmarks lists the caller's bookmark.
	getRes := s.call(t, bmTestUser, "getBookmarks", nil)
	requireBookmarkOK(t, "getBookmarks", getRes)

	body := decodeBookmarkBody(t, "getBookmarks", getRes)
	require.NotNil(t, body.Bookmarks, "getBookmarks must return a bookmarks element")
	require.Len(t, body.Bookmarks.List, 1, "getBookmarks must list exactly the caller's bookmark")

	bm := body.Bookmarks.List[0]
	require.NotNil(t, bm.Entry, "the bookmark must carry the entry it points into")
	require.NotNil(t, bm.Entry.ID, "the bookmark entry must carry an id")
	require.Equal(t, songId, *bm.Entry.ID, "the bookmark entry is the bookmarked track")
	require.Equal(t, 45000, bm.Position, "getBookmarks reports the bookmark position")
	require.Equal(t, "Around the chorus", bm.Comment)
	require.Equal(t, bmTestUser, bm.Username, "getBookmarks reports the owner")
	require.False(t, bm.Created.IsZero(), "getBookmarks reports the created timestamp")
	require.False(t, bm.Changed.IsZero(), "getBookmarks reports the changed timestamp")

	// Delete the bookmark: the document is gone and getBookmarks is empty.
	res = s.call(t, bmTestUser, "deleteBookmark", map[string][]string{"id": {songId}})
	requireBookmarkOK(t, "deleteBookmark", res)

	require.Nil(t, findBookmarkByTrack(t, s.db, bmTestUser, songId),
		"deleteBookmark must remove the Bookmark document")
	require.NotContains(t, bookmarkedTrackIds(t, s, bmTestUser), songId,
		"a deleted bookmark must drop out of getBookmarks")

	// Re-creating a bookmark on the same track after the delete works: the
	// unique userId+trackId key must not keep the fresh bookmark out.
	res = s.call(t, bmTestUser, "createBookmark", map[string][]string{
		"id":       {songId},
		"position": {"12000"},
		"comment":  {"Second take"},
	})
	requireBookmarkOK(t, "createBookmark", res)

	recreated := findBookmarkByTrack(t, s.db, bmTestUser, songId)
	require.NotNil(t, recreated, "re-creating a bookmark after a delete must store a new Bookmark document")
	require.Equal(t, int64(12000), recreated.PositionMs, "the re-created bookmark carries the new position")
	require.Equal(t, "Second take", recreated.Comment)
	require.Contains(t, bookmarkedTrackIds(t, s, bmTestUser), songId,
		"a re-created bookmark must be listed by getBookmarks")
}

// TestPlayQueueSaveGetRoundTrip covers the play queue round trip:
// savePlayQueue stores trackIds order, currentId, positionMs and changedBy
// (the client name carried in the request), getPlayQueue returns them in the
// Subsonic response shape, and a second save overwrites the first - there is
// exactly one PlayQueue per user (data-model.md "PlayQueue").
func TestPlayQueueSaveGetRoundTrip(t *testing.T) {
	s := startBookmarkScenario(t, "bm-queue", "Queue First", "Queue Second", "Queue Third")
	first, second, third := s.song(0), s.song(1), s.song(2)

	// Save a queue: entries in id order, the second track current at 42 s.
	res := s.call(t, bmTestUser, "savePlayQueue", map[string][]string{
		"id":       {second, first, third},
		"current":  {second},
		"position": {"42000"},
	})
	requireBookmarkOK(t, "savePlayQueue", res)

	stored := findPlayQueueForUser(t, s.db, bmTestUser)
	require.NotNil(t, stored, "savePlayQueue must store a PlayQueue document")
	require.Equal(t, bmTestUser, stored.UserId)
	require.Equal(t, []string{second, first, third}, stored.TrackIds,
		"the saved queue stores the track ids in request order")
	require.Equal(t, second, stored.CurrentId, "the current track is stored")
	require.Equal(t, int64(42000), stored.PositionMs, "the playback position is stored in milliseconds")
	require.Greater(t, stored.ChangedAt, int64(0), "changedAt is milliseconds since the Unix epoch")
	require.Equal(t, "seraph-test", stored.ChangedBy,
		"changedBy is the client name carried in the request (data-model.md)")
	require.EqualValues(t, 1, countPlayQueuesForUser(t, s.db, bmTestUser),
		"there is exactly one PlayQueue per user")

	// getPlayQueue returns the queue in the Subsonic response shape.
	getRes := s.call(t, bmTestUser, "getPlayQueue", nil)
	requireBookmarkOK(t, "getPlayQueue", getRes)

	body := decodeBookmarkBody(t, "getPlayQueue", getRes)
	require.NotNil(t, body.PlayQueue, "getPlayQueue must return a playQueue element")
	require.NotNil(t, body.PlayQueue.Current, "getPlayQueue reports the current track")
	require.Equal(t, second, *body.PlayQueue.Current)
	require.Equal(t, 42000, body.PlayQueue.Position, "getPlayQueue reports the playback position")
	require.Equal(t, "seraph-test", body.PlayQueue.ChangedBy,
		"getPlayQueue reports which client last changed the queue")
	require.Len(t, body.PlayQueue.List, 3, "getPlayQueue must return every stored entry")

	got := make([]string, 0, len(body.PlayQueue.List))
	for _, tr := range body.PlayQueue.List {
		require.NotNil(t, tr.ID, "play queue entry must carry an id")
		got = append(got, *tr.ID)
	}
	require.Equal(t, []string{second, first, third}, got,
		"getPlayQueue returns the entries in the stored order")

	// A second save overwrites the first: one document, new content.
	res = s.call(t, bmTestUser, "savePlayQueue", map[string][]string{
		"id":       {third},
		"current":  {third},
		"position": {"1000"},
	})
	requireBookmarkOK(t, "savePlayQueue", res)

	require.EqualValues(t, 1, countPlayQueuesForUser(t, s.db, bmTestUser),
		"a second save overwrites the first, keeping one PlayQueue per user")

	require.Equal(t, []string{third}, playQueueEntryIds(t, s, bmTestUser),
		"getPlayQueue reflects the overwritten queue")

	overwritten := findPlayQueueForUser(t, s.db, bmTestUser)
	require.NotNil(t, overwritten)
	require.Equal(t, []string{third}, overwritten.TrackIds)
	require.Equal(t, third, overwritten.CurrentId)
	require.Equal(t, int64(1000), overwritten.PositionMs)
}

// TestPlayQueueTombstonedEntryHidden covers FR-016 / data-model.md
// PlayQueue: a play-queue entry whose track is a tombstone is left out of
// the getPlayQueue response but kept in the stored trackIds, and returns
// once the track is revived - the queue survives a file move or rescan.
func TestPlayQueueTombstonedEntryHidden(t *testing.T) {
	s := startBookmarkScenario(t, "bm-queue-tombstone", "Live Song", "Doomed Song", "Bystander Song")
	live, doomed, bystander := s.song(0), s.song(1), s.song(2)

	res := s.call(t, bmTestUser, "savePlayQueue", map[string][]string{
		"id":       {live, doomed, bystander},
		"current":  {live},
		"position": {"0"},
	})
	requireBookmarkOK(t, "savePlayQueue", res)
	require.Equal(t, []string{live, doomed, bystander}, playQueueEntryIds(t, s, bmTestUser))

	// Tombstone the middle track directly on the Track document (the
	// move-identity implementation, T034, is not what this test is about).
	setTrackTombstone(t, s.db, s.songs[1], true)

	// The response hides the tombstoned entry...
	require.Eventually(t, func() bool {
		ids := playQueueEntryIds(t, s, bmTestUser)
		return len(ids) == 2 && ids[0] == live && ids[1] == bystander
	}, bmWait, bmTick,
		"a play queue entry whose track is a tombstone must be hidden from getPlayQueue (FR-016)")

	// ...but the stored trackIds keep it, at its original position.
	stored := findPlayQueueForUser(t, s.db, bmTestUser)
	require.NotNil(t, stored)
	require.Equal(t, []string{live, doomed, bystander}, stored.TrackIds,
		"a hidden entry must be kept in the stored trackIds, not deleted (FR-016)")

	// Revive the track: the entry comes back in its stored order.
	setTrackTombstone(t, s.db, s.songs[1], false)

	require.Eventually(t, func() bool {
		ids := playQueueEntryIds(t, s, bmTestUser)
		return len(ids) == 3 && ids[1] == doomed
	}, bmWait, bmTick,
		"a revived track's play queue entry must come back at its stored position (FR-016)")
}

// TestBookmarkTombstonedEntryHidden covers FR-016 for bookmarks: every id
// passes the visibility check before it reaches the response, so a bookmark
// on a tombstoned track is hidden from getBookmarks while the Bookmark
// document stays stored, and the bookmark reappears when the track is
// revived.
func TestBookmarkTombstonedEntryHidden(t *testing.T) {
	s := startBookmarkScenario(t, "bm-bookmark-tombstone", "Live Song", "Doomed Song")
	live, doomed := s.song(0), s.song(1)

	for _, songId := range []string{live, doomed} {
		res := s.call(t, bmTestUser, "createBookmark", map[string][]string{
			"id":       {songId},
			"position": {"5000"},
			"comment":  {"Check this"},
		})
		requireBookmarkOK(t, "createBookmark", res)
	}
	require.Len(t, bookmarkedTrackIds(t, s, bmTestUser), 2,
		"both bookmarks are listed while both tracks are visible")

	// Tombstone the second track directly on the Track document.
	setTrackTombstone(t, s.db, s.songs[1], true)

	// The response hides the tombstoned bookmark...
	require.Eventually(t, func() bool {
		ids := bookmarkedTrackIds(t, s, bmTestUser)
		return len(ids) == 1 && ids[0] == live
	}, bmWait, bmTick,
		"a bookmark on a tombstoned track must be hidden from getBookmarks (FR-016)")

	// ...but the stored Bookmark documents keep both entries.
	require.NotNil(t, findBookmarkByTrack(t, s.db, bmTestUser, live),
		"a hidden bookmark must be kept stored, not deleted (FR-016)")
	require.NotNil(t, findBookmarkByTrack(t, s.db, bmTestUser, doomed),
		"a hidden bookmark must be kept stored, not deleted (FR-016)")

	// Revive the track: the bookmark comes back.
	setTrackTombstone(t, s.db, s.songs[1], false)

	require.Eventually(t, func() bool {
		ids := bookmarkedTrackIds(t, s, bmTestUser)
		return len(ids) == 2
	}, bmWait, bmTick,
		"a revived track's bookmark must come back (FR-016)")
}
