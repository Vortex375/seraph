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

// Annotation and playlist integration tests (tasks.md T042, US3). They drive
// the music provider exclusively through the NATS-level Subsonic path
// (subsonicCall), covering:
//
//   - star/unstar → Annotation.starredAt (data-model.md "Annotation") and
//     getStarred2 membership;
//   - setRating with values 0-5 persisting to Annotation.rating, and values
//     outside 0-5 rejected with Subsonic error 10;
//   - scrobble with submission=true incrementing Annotation.playCount and
//     setting Annotation.lastPlayedAt (submission=false / NowPlaying is T046
//     scope and not covered here);
//   - getStarred2 listing the caller's starred tracks in the Subsonic
//     response shape;
//   - createPlaylist (name required, non-empty), getPlaylists, getPlaylist
//     (entries in order), updatePlaylist (add/remove by index into the
//     stored Playlist.trackIds) and deletePlaylist;
//   - FR-016 tombstone visibility: a playlist entry whose track is a
//     tombstone is hidden from getPlaylist but kept in the stored trackIds,
//     and returns when the track is revived (data-model.md "Playlist");
//   - a username parameter naming another user on an annotation or playlist
//     call giving Subsonic error 50 (contracts/subsonic-api.md, "Error codes
//     used");
//   - cross-user isolation: annotations and playlists are keyed per user.
//
// These tests are the test-first deliverable of T042 (test-first rule of the
// spec): the production handlers (music/music/annotations.go,
// music/music/playlists.go, tasks T046/T047) do not exist yet, so against the
// current code the dispatcher reports every method below as unsupported
// (error 0, "<method> is not supported by Seraph") and the tests fail red.
// They are written to pass unchanged once T046/T047 land.
//
// Track and folder seeding goes straight into Mongo, the assumption of the
// sibling T029 access tests: the annotation/playlist tests exercise the
// per-user listening state, not ingestion, so a deterministic seeded Track
// document isolates them. The FR-016 tombstone state is likewise set
// directly on the Track document, since tombstoning itself is the move
// identity implementation (T034), not the behaviour under test here.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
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
	// annotTestUser owns the seeded folder and the annotations/playlists
	// under test; annotOtherUser is the stranger whose username parameter
	// must trigger error 50, and whose own views must stay empty.
	annotTestUser  = "annot-test-user"
	annotOtherUser = "annot-other-user"

	// annotWait bounds the polling used by the FR-016 revive step, where a
	// document changes state outside a request/response round trip.
	annotWait = 10 * time.Second
	annotTick = 50 * time.Millisecond
)

// annotationScenario is one isolated annotation/playlist test environment:
// the music provider running against the shared integration environment, one
// user (annotTestUser) with a Music Folder, and a handful of seeded, visible
// tracks with stable song ids.
type annotationScenario struct {
	nc         *nats.Conn
	db         *mongo.Database
	providerId string
	// songs holds the song ids of the seeded tracks, in seed order.
	songs []bson.ObjectID
}

// song returns the hex song id of the i-th seeded track.
func (s *annotationScenario) song(i int) string {
	return s.songs[i].Hex()
}

// call runs one Subsonic method for the given user through the NATS-level
// path (subsonicCall).
func (s *annotationScenario) call(t *testing.T, userId, method string, params map[string][]string) *music.MusicSubsonicResponse {
	t.Helper()
	return subsonicCall(t, s.nc, userId, method, params)
}

// startAnnotationScenario brings up an isolated scenario: the shared
// environment, the mutable Space resolver, a Music Folder for
// annotTestUser, and one visible seeded track per title. The annotations and
// playlists collections are wiped first so tests stay isolated on the shared
// music_test database.
func startAnnotationScenario(t *testing.T, spaceProviderId string, titles ...string) *annotationScenario {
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
		for _, name := range []string{"annotations", "playlists"} {
			_, err := db.Collection(name).DeleteMany(ctx, bson.M{})
			require.NoError(t, err)
		}

		seedAccessFolder(t, db, annotTestUser, spaceProviderId, "/albums", providerId, mountPath)
		for i, title := range titles {
			filePath := mountPath + "/albums/" + fmt.Sprintf("track-%d.mp3", i+1)
			seedAccessTrack(t, db, songIds[i], providerId, filePath, title)
		}
	})

	stub.addSpace(annotTestUser, spaceProviderId, providerId, mountPath)

	return &annotationScenario{nc: nc, db: db, providerId: providerId, songs: songIds}
}

// requireAnnotOK asserts a Subsonic call succeeded and reports the error -
// notably the dispatcher's error 0 "<method> is not supported by Seraph",
// the red state while T046/T047 are missing - when it did not. The nil
// pointer is formatted as a whole (%+v renders <nil>), never dereferenced,
// per the pattern in access_integration_test.go.
func requireAnnotOK(t *testing.T, method string, res *music.MusicSubsonicResponse) {
	t.Helper()

	require.NotNil(t, res, "%s returned no response", method)
	require.Nil(t, res.Error,
		"%s must succeed (annotation/playlist handlers are tasks T046/T047; "+
			"an error 0 here means the handler is not implemented yet), got %+v", method, res.Error)
}

// requireAnnotErrorCode asserts a Subsonic call failed with exactly the
// given error code from the contracts/subsonic-api.md error table.
func requireAnnotErrorCode(t *testing.T, method string, res *music.MusicSubsonicResponse, code int) {
	t.Helper()

	require.NotNil(t, res, "%s returned no response", method)
	require.NotNil(t, res.Error,
		"%s must fail with error %d, but it succeeded with body: %s", method, code, res.Body)
	require.Equal(t, code, res.Error.Code,
		"%s must fail with exactly error %d (contracts/subsonic-api.md error table)", method, code)
}

// decodeAnnotBody decodes a successful response body into the Subsonic
// response shape.
func decodeAnnotBody(t *testing.T, method string, res *music.MusicSubsonicResponse) spec.Response {
	t.Helper()

	body := spec.Response{}
	require.NoError(t, json.Unmarshal(res.Body, &body), "decoding %s body: %s", method, res.Body)
	return body
}

// findAnnotation returns the caller's Annotation document for (userId,
// itemId), or nil when no such document exists.
func findAnnotation(t *testing.T, db *mongo.Database, userId, itemId string) *music.Annotation {
	t.Helper()

	var annotation music.Annotation
	err := db.Collection("annotations").FindOne(context.Background(), bson.M{
		"userId": userId,
		"itemId": itemId,
	}).Decode(&annotation)
	if err == mongo.ErrNoDocuments {
		return nil
	}
	require.NoError(t, err)
	return &annotation
}

// findPlaylistByName returns the user's Playlist document with the given
// name, or nil when no such playlist exists.
func findPlaylistByName(t *testing.T, db *mongo.Database, userId, name string) *music.Playlist {
	t.Helper()

	var playlist music.Playlist
	err := db.Collection("playlists").FindOne(context.Background(), bson.M{
		"userId": userId,
		"name":   name,
	}).Decode(&playlist)
	if err == mongo.ErrNoDocuments {
		return nil
	}
	require.NoError(t, err)
	return &playlist
}

// setTrackTombstone flips the deleted flag on a track document directly in
// Mongo - test setup for FR-016, standing in for a file delete that the
// move identity implementation (T034) would perform.
func setTrackTombstone(t *testing.T, db *mongo.Database, songId bson.ObjectID, deleted bool) {
	t.Helper()

	deletedAt := int64(0)
	if deleted {
		deletedAt = time.Now().UnixMilli()
	}

	_, err := db.Collection("tracks").UpdateOne(context.Background(),
		bson.M{"_id": songId},
		bson.M{"$set": bson.M{"deleted": deleted, "deletedAt": deletedAt}},
	)
	require.NoError(t, err)
}

// starred2TrackIds returns the song ids the caller's getStarred2 lists, in
// response order.
func starred2TrackIds(t *testing.T, s *annotationScenario, userId string) []string {
	t.Helper()

	res := s.call(t, userId, "getStarred2", nil)
	requireAnnotOK(t, "getStarred2", res)

	body := decodeAnnotBody(t, "getStarred2", res)
	if body.StarredTwo == nil {
		return nil
	}

	ids := make([]string, 0, len(body.StarredTwo.Tracks))
	for _, tr := range body.StarredTwo.Tracks {
		require.NotNil(t, tr.ID, "getStarred2 entry must carry an id")
		ids = append(ids, *tr.ID)
	}
	return ids
}

// playlistEntryIds returns the song ids of a playlist's entries, in order.
func playlistEntryIds(t *testing.T, s *annotationScenario, userId, playlistId string) []string {
	t.Helper()

	res := s.call(t, userId, "getPlaylist", map[string][]string{"id": {playlistId}})
	requireAnnotOK(t, "getPlaylist", res)

	body := decodeAnnotBody(t, "getPlaylist", res)
	require.NotNil(t, body.Playlist, "getPlaylist must return the playlist")

	ids := make([]string, 0, len(body.Playlist.List))
	for _, tr := range body.Playlist.List {
		require.NotNil(t, tr.ID, "playlist entry must carry an id")
		ids = append(ids, *tr.ID)
	}
	return ids
}

// createTestPlaylist creates a playlist for the scenario user through the
// API and returns its Subsonic id (the Playlist _id in hex form), asserting
// on success - the red state while T047 is missing.
func createTestPlaylist(t *testing.T, s *annotationScenario, userId, name string) string {
	t.Helper()

	res := s.call(t, userId, "createPlaylist", map[string][]string{"name": {name}})
	requireAnnotOK(t, "createPlaylist", res)

	playlist := findPlaylistByName(t, s.db, userId, name)
	require.NotNil(t, playlist, "createPlaylist must store a Playlist document named %q", name)
	return playlist.Id.Hex()
}

// TestAnnotationStarUnstar covers star/unstar: star sets
// Annotation.starredAt and puts the song into the caller's getStarred2
// (without leaking into the other user's view); unstar clears starredAt and
// removes the song from getStarred2.
func TestAnnotationStarUnstar(t *testing.T) {
	s := startAnnotationScenario(t, "annot-star", "Starred Song", "Unstarred Song")
	songId := s.song(0)

	// Star the track.
	res := s.call(t, annotTestUser, "star", map[string][]string{"id": {songId}})
	requireAnnotOK(t, "star", res)

	annotation := findAnnotation(t, s.db, annotTestUser, songId)
	require.NotNil(t, annotation, "star must create an Annotation document for the caller")
	require.Equal(t, annotTestUser, annotation.UserId)
	require.Equal(t, songId, annotation.ItemId)
	require.NotNil(t, annotation.StarredAt, "star must set Annotation.starredAt")
	require.Greater(t, *annotation.StarredAt, int64(0), "starredAt is milliseconds since the Unix epoch")

	// The starred song shows up in the caller's getStarred2...
	require.Contains(t, starred2TrackIds(t, s, annotTestUser), songId,
		"a starred song must be listed by getStarred2")

	// ...and nowhere in the other user's view: annotations are keyed per
	// user (data-model.md Annotation, unique userId+itemId).
	require.NotContains(t, starred2TrackIds(t, s, annotOtherUser), songId,
		"another user must not see the caller's starred songs (per-user annotations)")
	require.Nil(t, findAnnotation(t, s.db, annotOtherUser, songId),
		"star must not create an Annotation for another user")

	// Unstar clears the star.
	res = s.call(t, annotTestUser, "unstar", map[string][]string{"id": {songId}})
	requireAnnotOK(t, "unstar", res)

	after := findAnnotation(t, s.db, annotTestUser, songId)
	if after != nil {
		require.Nil(t, after.StarredAt, "unstar must clear Annotation.starredAt (nil means not starred)")
	}
	require.NotContains(t, starred2TrackIds(t, s, annotTestUser), songId,
		"an unstarred song must drop out of getStarred2")
}

// TestAnnotationSetRating covers setRating: every value 0-5 persists to the
// caller's Annotation.rating (0 meaning unrated), and a value outside 0-5 is
// rejected with Subsonic error 10 without changing the stored rating.
func TestAnnotationSetRating(t *testing.T) {
	s := startAnnotationScenario(t, "annot-rating", "Rated Song")
	songId := s.song(0)

	for _, rating := range []int{0, 1, 2, 3, 4, 5} {
		t.Run(fmt.Sprintf("rating %d persists", rating), func(t *testing.T) {
			res := s.call(t, annotTestUser, "setRating", map[string][]string{
				"id":     {songId},
				"rating": {strconv.Itoa(rating)},
			})
			requireAnnotOK(t, "setRating", res)

			annotation := findAnnotation(t, s.db, annotTestUser, songId)
			require.NotNil(t, annotation, "setRating must create an Annotation document for the caller")
			require.Equal(t, rating, annotation.Rating,
				"setRating must persist Annotation.rating for the caller")
		})
	}

	// The last persisted rating is 5.
	annotation := findAnnotation(t, s.db, annotTestUser, songId)
	require.NotNil(t, annotation, "setRating must create an Annotation document for the caller")
	require.Equal(t, 5, annotation.Rating)

	for _, invalid := range []int{6, -1} {
		t.Run(fmt.Sprintf("rating %d rejected with error 10", invalid), func(t *testing.T) {
			res := s.call(t, annotTestUser, "setRating", map[string][]string{
				"id":     {songId},
				"rating": {strconv.Itoa(invalid)},
			})
			requireAnnotErrorCode(t, "setRating", res, 10)

			stored := findAnnotation(t, s.db, annotTestUser, songId)
			require.NotNil(t, stored, "setRating must create an Annotation document for the caller")
			require.Equal(t, 5, stored.Rating,
				"a rejected rating must not change the stored rating")
		})
	}
}

// TestAnnotationScrobbleSubmissionTrue covers scrobble with
// submission=true: each call increments the caller's Annotation.playCount
// and sets Annotation.lastPlayedAt (data-model.md Annotation).
func TestAnnotationScrobbleSubmissionTrue(t *testing.T) {
	s := startAnnotationScenario(t, "annot-scrobble", "Scrobbled Song")
	songId := s.song(0)

	scrobble := func() {
		t.Helper()
		res := s.call(t, annotTestUser, "scrobble", map[string][]string{
			"id":         {songId},
			"time":       {strconv.FormatInt(time.Now().UnixMilli(), 10)},
			"submission": {"true"},
		})
		requireAnnotOK(t, "scrobble", res)
	}

	scrobble()

	annotation := findAnnotation(t, s.db, annotTestUser, songId)
	require.NotNil(t, annotation, "scrobble submission=true must create an Annotation document")
	require.Equal(t, 1, annotation.PlayCount, "the first scrobble sets playCount to 1")
	require.Greater(t, annotation.LastPlayedAt, int64(0), "scrobble must set Annotation.lastPlayedAt")
	firstPlayed := annotation.LastPlayedAt

	scrobble()

	annotation = findAnnotation(t, s.db, annotTestUser, songId)
	require.NotNil(t, annotation)
	require.Equal(t, 2, annotation.PlayCount, "a second scrobble increments playCount")
	require.GreaterOrEqual(t, annotation.LastPlayedAt, firstPlayed,
		"lastPlayedAt moves forward with each scrobble")

	// Cross-user isolation: the stranger's play count is untouched.
	require.Nil(t, findAnnotation(t, s.db, annotOtherUser, songId),
		"scrobble must not create an Annotation for another user")
}

// TestAnnotationGetStarred2 covers the getStarred2 response shape: the
// caller's starred tracks come back as child entries with their ids, titles
// and a starred timestamp; a user with nothing starred gets an empty result.
func TestAnnotationGetStarred2(t *testing.T) {
	s := startAnnotationScenario(t, "annot-starred2", "First Starred", "Second Starred")

	for _, i := range []int{0, 1} {
		res := s.call(t, annotTestUser, "star", map[string][]string{"id": {s.song(i)}})
		requireAnnotOK(t, "star", res)
	}

	res := s.call(t, annotTestUser, "getStarred2", nil)
	requireAnnotOK(t, "getStarred2", res)

	body := decodeAnnotBody(t, "getStarred2", res)
	require.NotNil(t, body.StarredTwo, "getStarred2 must return a starred2 element")
	require.Len(t, body.StarredTwo.Tracks, 2, "getStarred2 must list exactly the caller's starred songs")

	seen := map[string]*spec.TrackChild{}
	for _, tr := range body.StarredTwo.Tracks {
		require.NotNil(t, tr.ID, "getStarred2 entry must carry an id")
		seen[*tr.ID] = tr
	}

	first, ok := seen[s.song(0)]
	require.True(t, ok, "the first starred song must be listed")
	require.Equal(t, "First Starred", first.Title)
	require.NotNil(t, first.Starred, "a starred entry must carry its starred timestamp")

	second, ok := seen[s.song(1)]
	require.True(t, ok, "the second starred song must be listed")
	require.Equal(t, "Second Starred", second.Title)
	require.NotNil(t, second.Starred)

	// A user with nothing starred gets an empty view.
	empty := s.call(t, annotOtherUser, "getStarred2", nil)
	requireAnnotOK(t, "getStarred2", empty)
	require.Empty(t, starred2TrackIds(t, s, annotOtherUser),
		"a user with no starred songs must get an empty getStarred2")
}

// TestPlaylistCreateDelete covers the playlist lifecycle basics:
// createPlaylist requires a non-empty name (error 10 otherwise), stores the
// Playlist with owner and timestamps, lists it in getPlaylists, and
// deletePlaylist removes it.
func TestPlaylistCreateDelete(t *testing.T) {
	s := startAnnotationScenario(t, "annot-playlist-crud", "Playlist Song")

	t.Run("name is required", func(t *testing.T) {
		res := s.call(t, annotTestUser, "createPlaylist", nil)
		requireAnnotErrorCode(t, "createPlaylist", res, 10)
	})

	t.Run("name must be non-empty", func(t *testing.T) {
		res := s.call(t, annotTestUser, "createPlaylist", map[string][]string{"name": {""}})
		requireAnnotErrorCode(t, "createPlaylist", res, 10)
	})

	t.Run("create, list and delete", func(t *testing.T) {
		playlistId := createTestPlaylist(t, s, annotTestUser, "Road Trip")

		playlist := findPlaylistByName(t, s.db, annotTestUser, "Road Trip")
		require.NotNil(t, playlist)
		require.Equal(t, annotTestUser, playlist.UserId, "the creator owns the playlist")
		require.Empty(t, playlist.TrackIds, "a fresh playlist has no entries")
		require.Greater(t, playlist.CreatedAt, int64(0))
		require.Greater(t, playlist.ChangedAt, int64(0))
		require.Equal(t, playlistId, playlist.Id.Hex())

		// The playlist is listed in getPlaylists.
		res := s.call(t, annotTestUser, "getPlaylists", nil)
		requireAnnotOK(t, "getPlaylists", res)
		body := decodeAnnotBody(t, "getPlaylists", res)
		require.NotNil(t, body.Playlists, "getPlaylists must return a playlists element")

		var listed bool
		for _, pl := range body.Playlists.List {
			if pl.ID == playlistId {
				listed = true
				require.Equal(t, "Road Trip", pl.Name)
				require.Equal(t, annotTestUser, pl.Owner)
			}
		}
		require.True(t, listed, "getPlaylists must list the caller's playlist")

		// The other user's getPlaylists stays empty: playlists are never
		// shared (data-model.md Playlist).
		other := s.call(t, annotOtherUser, "getPlaylists", nil)
		requireAnnotOK(t, "getPlaylists", other)
		otherBody := decodeAnnotBody(t, "getPlaylists", other)
		if otherBody.Playlists != nil {
			require.Empty(t, otherBody.Playlists.List,
				"another user must not see the caller's playlists")
		}

		// deletePlaylist removes the document.
		res = s.call(t, annotTestUser, "deletePlaylist", map[string][]string{"id": {playlistId}})
		requireAnnotOK(t, "deletePlaylist", res)

		after := s.call(t, annotTestUser, "getPlaylists", nil)
		requireAnnotOK(t, "getPlaylists", after)
		afterBody := decodeAnnotBody(t, "getPlaylists", after)
		if afterBody.Playlists != nil {
			for _, pl := range afterBody.Playlists.List {
				require.NotEqual(t, playlistId, pl.ID, "a deleted playlist must not be listed")
			}
		}
		require.Nil(t, findPlaylistByName(t, s.db, annotTestUser, "Road Trip"),
			"deletePlaylist must remove the Playlist document")
	})
}

// TestPlaylistUpdateAddRemove covers getPlaylist entry order and
// updatePlaylist: songIdToAdd appends in order, getPlaylist returns the
// entries in the stored order, songIndexToRemove removes by index into the
// stored trackIds list, and the stored Playlist.trackIds follows the same
// order.
func TestPlaylistUpdateAddRemove(t *testing.T) {
	s := startAnnotationScenario(t, "annot-playlist-update", "First Track", "Second Track", "Third Track")
	playlistId := createTestPlaylist(t, s, annotTestUser, "Update Mix")

	// Add two songs; the entries come back in the order added.
	res := s.call(t, annotTestUser, "updatePlaylist", map[string][]string{
		"playlistId":  {playlistId},
		"songIdToAdd": {s.song(1), s.song(0)},
	})
	requireAnnotOK(t, "updatePlaylist", res)
	require.Equal(t, []string{s.song(1), s.song(0)}, playlistEntryIds(t, s, annotTestUser, playlistId),
		"getPlaylist must return entries in the stored order")

	stored := findPlaylistByName(t, s.db, annotTestUser, "Update Mix")
	require.NotNil(t, stored)
	require.Equal(t, []string{s.song(1), s.song(0)}, stored.TrackIds,
		"updatePlaylist must store the added song ids in order")

	// Remove by index: index 0 into the stored list is the second song.
	res = s.call(t, annotTestUser, "updatePlaylist", map[string][]string{
		"playlistId":        {playlistId},
		"songIndexToRemove": {"0"},
	})
	requireAnnotOK(t, "updatePlaylist", res)
	require.Equal(t, []string{s.song(0)}, playlistEntryIds(t, s, annotTestUser, playlistId),
		"songIndexToRemove must remove the entry at that index of the stored list")

	stored = findPlaylistByName(t, s.db, annotTestUser, "Update Mix")
	require.NotNil(t, stored)
	require.Equal(t, []string{s.song(0)}, stored.TrackIds,
		"the stored trackIds must follow the removal")

	// A third song can be appended after a removal.
	res = s.call(t, annotTestUser, "updatePlaylist", map[string][]string{
		"playlistId":  {playlistId},
		"songIdToAdd": {s.song(2)},
	})
	requireAnnotOK(t, "updatePlaylist", res)
	require.Equal(t, []string{s.song(0), s.song(2)}, playlistEntryIds(t, s, annotTestUser, playlistId))
}

// TestPlaylistTombstonedEntryHidden covers FR-016 / data-model.md Playlist:
// a playlist entry whose track is a tombstone is left out of the getPlaylist
// response but kept in the stored trackIds, and returns once the track is
// revived - annotations and playlists survive a file move or rescan.
func TestPlaylistTombstonedEntryHidden(t *testing.T) {
	s := startAnnotationScenario(t, "annot-playlist-tombstone", "Live Song", "Doomed Song", "Bystander Song")
	playlistId := createTestPlaylist(t, s, annotTestUser, "Tombstone Mix")

	// Store all three songs.
	res := s.call(t, annotTestUser, "updatePlaylist", map[string][]string{
		"playlistId":  {playlistId},
		"songIdToAdd": {s.song(0), s.song(1), s.song(2)},
	})
	requireAnnotOK(t, "updatePlaylist", res)
	require.Equal(t, []string{s.song(0), s.song(1), s.song(2)},
		playlistEntryIds(t, s, annotTestUser, playlistId))

	// Tombstone the middle track directly on the Track document (the
	// move-identity implementation, T034, is not what this test is about).
	setTrackTombstone(t, s.db, s.songs[1], true)

	// The response hides the tombstoned entry...
	require.Eventually(t, func() bool {
		ids := playlistEntryIds(t, s, annotTestUser, playlistId)
		return len(ids) == 2 && ids[0] == s.song(0) && ids[1] == s.song(2)
	}, annotWait, annotTick,
		"a playlist entry whose track is a tombstone must be hidden from getPlaylist (FR-016)")

	// ...but the stored trackIds keep it, at its original position.
	stored := findPlaylistByName(t, s.db, annotTestUser, "Tombstone Mix")
	require.NotNil(t, stored)
	require.Equal(t, []string{s.song(0), s.song(1), s.song(2)}, stored.TrackIds,
		"a hidden entry must be kept in the stored trackIds, not deleted (FR-016)")

	// Revive the track: the entry comes back in its stored order.
	setTrackTombstone(t, s.db, s.songs[1], false)

	require.Eventually(t, func() bool {
		ids := playlistEntryIds(t, s, annotTestUser, playlistId)
		return len(ids) == 3 && ids[1] == s.song(1)
	}, annotWait, annotTick,
		"a revived track's playlist entry must come back at its stored position (FR-016)")
}

// TestAnnotationUsernameOtherUserError50 covers the ownership rule: passing
// a username parameter naming another user on an annotation or playlist call
// gives Subsonic error 50 ("acting on another user's data",
// contracts/subsonic-api.md), instead of reading or writing the caller's
// data.
func TestAnnotationUsernameOtherUserError50(t *testing.T) {
	s := startAnnotationScenario(t, "annot-username-50", "Owned Song")
	songId := s.song(0)
	playlistId := createTestPlaylist(t, s, annotTestUser, "Protected Playlist")

	other := annotOtherUser

	cases := []struct {
		method string
		params map[string][]string
	}{
		{"star", map[string][]string{"id": {songId}, "username": {other}}},
		{"unstar", map[string][]string{"id": {songId}, "username": {other}}},
		{"setRating", map[string][]string{"id": {songId}, "rating": {"4"}, "username": {other}}},
		{"scrobble", map[string][]string{
			"id": {songId}, "time": {strconv.FormatInt(time.Now().UnixMilli(), 10)},
			"submission": {"true"}, "username": {other},
		}},
		{"getStarred2", map[string][]string{"username": {other}}},
		{"getPlaylists", map[string][]string{"username": {other}}},
		{"getPlaylist", map[string][]string{"id": {playlistId}, "username": {other}}},
		{"updatePlaylist", map[string][]string{
			"playlistId": {playlistId}, "songIdToAdd": {songId}, "username": {other},
		}},
		{"deletePlaylist", map[string][]string{"id": {playlistId}, "username": {other}}},
	}

	for _, tc := range cases {
		t.Run(tc.method+" with another user's username gives error 50", func(t *testing.T) {
			res := s.call(t, annotTestUser, tc.method, tc.params)
			requireAnnotErrorCode(t, tc.method, res, 50)
		})
	}

	// None of the rejected calls may have touched the caller's data: the
	// playlist still exists, untouched, and no rating leaked in.
	protected := findPlaylistByName(t, s.db, annotTestUser, "Protected Playlist")
	require.NotNil(t, protected, "a rejected call must not delete the caller's playlist")
	require.Empty(t, protected.TrackIds,
		"a rejected call must not modify the caller's playlist")
	require.Nil(t, findAnnotation(t, s.db, annotTestUser, songId),
		"a rejected annotation call must not create the caller's Annotation")
}
