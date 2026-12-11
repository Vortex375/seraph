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
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"umbasa.net/seraph/music/music"
	"umbasa.net/seraph/subsonic/spec"
)

// Playlist integration tests (tasks.md T047), covering the Subsonic playlist
// methods against the Playlist section of data-model.md: creation with and
// without initial songs, per-caller listing, stored-index update semantics,
// deletion, FR-016 hiding (tombstones, purged files, revoked access, entries
// invisible to the caller) and the error codes 10/50/70. The annotation
// scenario harness of annotations_integration_test.go provides the shared
// environment: annotTestUser owns a Music Folder over "/albums" with one
// visible seeded track per title, annotOtherUser has no Space at all.

// plDecode decodes a response body into spec.Response.
func plDecode(t *testing.T, method string, res *music.MusicSubsonicResponse) spec.Response {
	t.Helper()

	body := spec.Response{}
	require.NoError(t, json.Unmarshal(res.Body, &body), "decoding %s body: %s", method, res.Body)
	return body
}

// plRequireOK asserts a Subsonic call succeeded.
func plRequireOK(t *testing.T, method string, res *music.MusicSubsonicResponse) {
	t.Helper()

	require.NotNil(t, res, "%s returned no response", method)
	require.Nil(t, res.Error, "%s must succeed, got %+v", method, res.Error)
}

// plRequireErr asserts the response carries the given Subsonic error code.
func plRequireErr(t *testing.T, method string, res *music.MusicSubsonicResponse, code int) {
	t.Helper()

	require.NotNil(t, res, "%s returned no response", method)
	require.NotNil(t, res.Error, "%s must fail with error %d, got body: %s", method, code, res.Body)
	require.Equal(t, code, res.Error.Code, "%s: expected error %d, got %+v", method, code, res.Error)
}

// plCreate creates a playlist for the user through the API and returns the
// decoded playlist from the response.
func plCreate(t *testing.T, s *annotationScenario, userId, name string, songIds ...string) *spec.Playlist {
	t.Helper()

	params := map[string][]string{"name": {name}}
	for _, id := range songIds {
		params["songId"] = append(params["songId"], id)
	}

	res := s.call(t, userId, "createPlaylist", params)
	plRequireOK(t, "createPlaylist", res)

	body := plDecode(t, "createPlaylist", res)
	require.NotNil(t, body.Playlist, "createPlaylist must return the playlist")
	return body.Playlist
}

// plStored loads the stored Playlist document of the user by name straight
// from Mongo, so tests can prove hidden entries stay in the stored list.
func plStored(t *testing.T, s *annotationScenario, userId, name string) *music.Playlist {
	t.Helper()
	return findPlaylistByName(t, s.db, userId, name)
}

// TestPlaylistCreateWithInitialSongs covers createPlaylist with and without
// initial song ids, getPlaylists listing only the caller's playlists newest
// first, and getPlaylist returning the entries as spec.TrackChild children
// with Space paths - never physical ones.
func TestPlaylistCreateWithInitialSongs(t *testing.T) {
	s := startAnnotationScenario(t, "pl-create", "Alpha Song", "Beta Song")

	// Without songs.
	empty := plCreate(t, s, annotTestUser, "Empty Mix")
	_, err := bson.ObjectIDFromHex(empty.ID)
	require.NoError(t, err, "playlist id must be a 24-hex ObjectID, got %q", empty.ID)
	require.Equal(t, "Empty Mix", empty.Name)
	require.Equal(t, annotTestUser, empty.Owner)
	require.False(t, empty.Public, "playlists are never public")
	require.Equal(t, 0, empty.SongCount)
	require.Empty(t, empty.List)
	require.WithinDuration(t, time.Now(), empty.Created, time.Minute)
	require.WithinDuration(t, time.Now(), empty.Changed, time.Minute)

	time.Sleep(10 * time.Millisecond) // keep changedAt strictly ordered

	// With initial songs, in the order given.
	full := plCreate(t, s, annotTestUser, "Road Trip", s.song(1), s.song(0))
	require.Equal(t, 2, full.SongCount)
	require.Len(t, full.List, 2)
	require.NotNil(t, full.List[0].ID)
	require.NotNil(t, full.List[1].ID)
	require.Equal(t, []string{s.song(1), s.song(0)},
		[]string{*full.List[0].ID, *full.List[1].ID})

	// Entries are spec.TrackChild with the SPACE path (namespaced by the
	// space provider id, see trackChildOf), never a physical one: the folder
	// is "/albums" over "/mounted/pl-create", so the path carries neither
	// the mount nor the physical provider.
	require.Equal(t, "pl-create/albums/track-2.mp3", full.List[0].Path)
	require.NotContains(t, full.List[0].Path, "/mounted/")
	require.NotContains(t, full.List[0].Path, s.providerId)
	require.Equal(t, "Beta Song", full.List[0].Title)

	// getPlaylists lists only the caller's playlists, newest change first.
	res := s.call(t, annotTestUser, "getPlaylists", nil)
	plRequireOK(t, "getPlaylists", res)
	body := plDecode(t, "getPlaylists", res)
	require.NotNil(t, body.Playlists)
	require.Len(t, body.Playlists.List, 2)
	require.Equal(t, "Road Trip", body.Playlists.List[0].Name)
	require.Equal(t, "Empty Mix", body.Playlists.List[1].Name)
	require.Equal(t, 2, body.Playlists.List[0].SongCount, "songCount comes from the visible entries")

	// Another user's getPlaylists stays empty: playlists are never shared.
	other := s.call(t, annotOtherUser, "getPlaylists", nil)
	plRequireOK(t, "getPlaylists", other)
	otherBody := plDecode(t, "getPlaylists", other)
	if otherBody.Playlists != nil {
		require.Empty(t, otherBody.Playlists.List,
			"another user must not see the caller's playlists")
	}

	// getPlaylist returns the caller's playlist with its entries...
	res = s.call(t, annotTestUser, "getPlaylist", map[string][]string{"id": {full.ID}})
	plRequireOK(t, "getPlaylist", res)
	body = plDecode(t, "getPlaylist", res)
	require.NotNil(t, body.Playlist)
	require.Equal(t, full.ID, body.Playlist.ID)
	require.Len(t, body.Playlist.List, 2)

	// ...while a foreign, an unknown and a malformed id are all the plain
	// error 70 - existence is never distinguished (contracts/subsonic-api.md).
	res = s.call(t, annotOtherUser, "getPlaylist", map[string][]string{"id": {full.ID}})
	plRequireErr(t, "getPlaylist(foreign)", res, 70)

	res = s.call(t, annotTestUser, "getPlaylist", map[string][]string{"id": {bson.NewObjectID().Hex()}})
	plRequireErr(t, "getPlaylist(unknown)", res, 70)

	res = s.call(t, annotTestUser, "getPlaylist", map[string][]string{"id": {"not-an-id"}})
	plRequireErr(t, "getPlaylist(malformed)", res, 70)

	// An initial song id invisible to the caller is a plain error 70.
	res = s.call(t, annotTestUser, "createPlaylist", map[string][]string{
		"name":   {"Nope"},
		"songId": {bson.NewObjectID().Hex()},
	})
	plRequireErr(t, "createPlaylist(invisible song)", res, 70)
}

// TestPlaylistStoredIndexSemantics covers updatePlaylist: songIdToAdd appends
// (or inserts at songIdOffset), songIndexToRemove removes by index into the
// STORED list, name renames, and a foreign playlist gives 70 without being
// touched.
func TestPlaylistStoredIndexSemantics(t *testing.T) {
	s := startAnnotationScenario(t, "pl-update", "One", "Two", "Three")

	pl := plCreate(t, s, annotTestUser, "Mix", s.song(1))
	id := pl.ID

	// Insert at songIdOffset: [One] + Two at offset 0 -> [Two, One].
	res := s.call(t, annotTestUser, "updatePlaylist", map[string][]string{
		"playlistId":   {id},
		"songIdToAdd":  {s.song(0)},
		"songIdOffset": {"0"},
	})
	plRequireOK(t, "updatePlaylist", res)
	body := plDecode(t, "updatePlaylist", res)
	require.NotNil(t, body.Playlist)
	require.Equal(t, []string{s.song(0), s.song(1)}, plEntryIDs(t, body.Playlist),
		"songIdOffset inserts at that position of the stored list")

	// Append without an offset: [Two, One, Three].
	res = s.call(t, annotTestUser, "updatePlaylist", map[string][]string{
		"playlistId":  {id},
		"songIdToAdd": {s.song(2)},
	})
	plRequireOK(t, "updatePlaylist", res)
	body = plDecode(t, "updatePlaylist", res)
	require.NotNil(t, body.Playlist)
	require.Equal(t, []string{s.song(0), s.song(1), s.song(2)}, plEntryIDs(t, body.Playlist))

	// Remove by 0-based index into the STORED list: index 1 drops One.
	res = s.call(t, annotTestUser, "updatePlaylist", map[string][]string{
		"playlistId":        {id},
		"songIndexToRemove": {"1"},
	})
	plRequireOK(t, "updatePlaylist", res)
	body = plDecode(t, "updatePlaylist", res)
	require.NotNil(t, body.Playlist)
	require.Equal(t, []string{s.song(0), s.song(2)}, plEntryIDs(t, body.Playlist))

	// Rename.
	res = s.call(t, annotTestUser, "updatePlaylist", map[string][]string{
		"playlistId": {id},
		"name":       {"Renamed"},
	})
	plRequireOK(t, "updatePlaylist", res)
	stored := plStored(t, s, annotTestUser, "Renamed")
	require.NotNil(t, stored, "rename must update the stored name")
	require.Equal(t, []string{s.song(0), s.song(2)}, stored.TrackIds,
		"the stored trackIds follow the removal and insertion")

	// An update with only the id succeeds as a no-op (conformance suite).
	res = s.call(t, annotTestUser, "updatePlaylist", map[string][]string{"playlistId": {id}})
	plRequireOK(t, "updatePlaylist(noop)", res)

	// A foreign playlist gives 70 and stays untouched.
	res = s.call(t, annotOtherUser, "updatePlaylist", map[string][]string{
		"playlistId":  {id},
		"songIdToAdd": {s.song(0)},
		"name":        {"Taken"},
	})
	plRequireErr(t, "updatePlaylist(foreign)", res, 70)
	still := plStored(t, s, annotTestUser, "Renamed")
	require.NotNil(t, still)
	require.Equal(t, "Renamed", still.Name)

	// Adding a song that does not exist / is not visible gives 70.
	res = s.call(t, annotTestUser, "updatePlaylist", map[string][]string{
		"playlistId":  {id},
		"songIdToAdd": {bson.NewObjectID().Hex()},
	})
	plRequireErr(t, "updatePlaylist(invisible song)", res, 70)
}

// TestPlaylistDeleteRemovesRecord covers deletePlaylist: the record goes
// away, and the deleted playlist's id gives 70 on every method afterwards.
func TestPlaylistDeleteRemovesRecord(t *testing.T) {
	s := startAnnotationScenario(t, "pl-delete", "Doomed Song")

	pl := plCreate(t, s, annotTestUser, "Doomed")
	id := pl.ID

	res := s.call(t, annotTestUser, "deletePlaylist", map[string][]string{"id": {id}})
	plRequireOK(t, "deletePlaylist", res)
	require.Nil(t, plStored(t, s, annotTestUser, "Doomed"),
		"deletePlaylist must remove the Playlist document")

	res = s.call(t, annotTestUser, "getPlaylist", map[string][]string{"id": {id}})
	plRequireErr(t, "getPlaylist(deleted)", res, 70)

	res = s.call(t, annotTestUser, "updatePlaylist", map[string][]string{
		"playlistId":  {id},
		"songIdToAdd": {s.song(0)},
	})
	plRequireErr(t, "updatePlaylist(deleted)", res, 70)

	res = s.call(t, annotTestUser, "deletePlaylist", map[string][]string{"id": {id}})
	plRequireErr(t, "deletePlaylist(again)", res, 70)

	// A foreign delete does not remove the owner's playlist.
	keep := plCreate(t, s, annotTestUser, "Keep")
	res = s.call(t, annotOtherUser, "deletePlaylist", map[string][]string{"id": {keep.ID}})
	plRequireErr(t, "deletePlaylist(foreign)", res, 70)
	require.NotNil(t, plStored(t, s, annotTestUser, "Keep"))
}

// TestPlaylistHiddenEntriesNeverLeak covers FR-016 for the visibility side:
// an entry whose track is tombstoned is hidden from getPlaylist but kept in
// the stored list and returns on revive, and an entry that is not visible to
// the caller (a track outside their folders, legacy-stored) never appears in
// any response - another caller cannot pass the id and see anything at all.
func TestPlaylistHiddenEntriesNeverLeak(t *testing.T) {
	s := startAnnotationScenario(t, "pl-hidden", "Live One", "Doomed One")

	// A track OUTSIDE the user's folder: invisible to them, though it exists.
	ghost := bson.NewObjectID()
	seedAccessTrack(t, s.db, ghost, s.providerId,
		"/mounted/pl-hidden/elsewhere/ghost.mp3", "Ghost")

	pl := plCreate(t, s, annotTestUser, "Mixed")
	id := pl.ID

	// Legacy-style stored list mixing a visible and an invisible entry (an
	// add through the API would reject the invisible one with 70).
	_, err := s.db.Collection("playlists").UpdateOne(context.Background(),
		bson.M{"_id": mustPLObjectID(t, id)},
		bson.M{"$set": bson.M{"trackIds": []string{s.song(0), ghost.Hex()}}})
	require.NoError(t, err)

	// The invisible entry never appears, though its id is stored.
	res := s.call(t, annotTestUser, "getPlaylist", map[string][]string{"id": {id}})
	plRequireOK(t, "getPlaylist", res)
	body := plDecode(t, "getPlaylist", res)
	require.NotNil(t, body.Playlist)
	require.Equal(t, []string{s.song(0)}, plEntryIDs(t, body.Playlist))
	require.Equal(t, 1, body.Playlist.SongCount)

	stored := plStored(t, s, annotTestUser, "Mixed")
	require.NotNil(t, stored)
	require.Equal(t, []string{s.song(0), ghost.Hex()}, stored.TrackIds,
		"invisible entries are kept stored, never deleted")

	// Tombstone the live track: hidden too, still stored...
	setTrackTombstone(t, s.db, mustPLObjectID(t, s.song(0)), true)

	res = s.call(t, annotTestUser, "getPlaylist", map[string][]string{"id": {id}})
	plRequireOK(t, "getPlaylist", res)
	body = plDecode(t, "getPlaylist", res)
	require.NotNil(t, body.Playlist)
	require.Empty(t, body.Playlist.List, "a tombstoned entry must be hidden (FR-016)")

	// ...and it returns on revive, in its stored position.
	setTrackTombstone(t, s.db, mustPLObjectID(t, s.song(0)), false)

	res = s.call(t, annotTestUser, "getPlaylist", map[string][]string{"id": {id}})
	plRequireOK(t, "getPlaylist", res)
	body = plDecode(t, "getPlaylist", res)
	require.NotNil(t, body.Playlist)
	require.Equal(t, []string{s.song(0)}, plEntryIDs(t, body.Playlist),
		"a revived entry returns at its stored position")

	// Another caller cannot read the playlist at all, even with the id.
	res = s.call(t, annotOtherUser, "getPlaylist", map[string][]string{"id": {id}})
	plRequireErr(t, "getPlaylist(other caller)", res, 70)
}

// TestPlaylistUsernameOtherUserError50 gives error 50 on all five methods
// when the username parameter names someone other than the caller, before
// anything is read or written.
func TestPlaylistUsernameOtherUserError50(t *testing.T) {
	s := startAnnotationScenario(t, "pl-username", "Owned Song")

	pl := plCreate(t, s, annotTestUser, "Mine")

	cases := []struct {
		method string
		params map[string][]string
	}{
		{"getPlaylists", map[string][]string{"username": {annotOtherUser}}},
		{"getPlaylist", map[string][]string{"username": {annotOtherUser}, "id": {pl.ID}}},
		{"createPlaylist", map[string][]string{"username": {annotOtherUser}, "name": {"Sneaky"}}},
		{"updatePlaylist", map[string][]string{
			"username": {annotOtherUser}, "playlistId": {pl.ID}, "songIdToAdd": {s.song(0)},
		}},
		{"deletePlaylist", map[string][]string{"username": {annotOtherUser}, "id": {pl.ID}}},
	}
	for _, tc := range cases {
		res := s.call(t, annotTestUser, tc.method, tc.params)
		plRequireErr(t, tc.method+"(username)", res, 50)
	}

	// Nothing was touched: the playlist is still there, unchanged.
	stored := plStored(t, s, annotTestUser, "Mine")
	require.NotNil(t, stored, "a rejected call must not delete the caller's playlist")
	require.Empty(t, stored.TrackIds, "a rejected call must not modify the caller's playlist")
}

// TestPlaylistNameRequired gives error 10 when the name is missing or empty
// on create, and when it is present-but-empty on update.
func TestPlaylistNameRequired(t *testing.T) {
	s := startAnnotationScenario(t, "pl-name", "")

	res := s.call(t, annotTestUser, "createPlaylist", nil)
	plRequireErr(t, "createPlaylist(no name)", res, 10)

	res = s.call(t, annotTestUser, "createPlaylist", map[string][]string{"name": {""}})
	plRequireErr(t, "createPlaylist(empty name)", res, 10)

	seed := bson.NewObjectID()
	seedAccessTrack(t, s.db, seed, s.providerId,
		"/mounted/pl-name/albums/name-song.mp3", "Name Song")

	pl := plCreate(t, s, annotTestUser, "Keep", seed.Hex())
	res = s.call(t, annotTestUser, "updatePlaylist", map[string][]string{
		"playlistId": {pl.ID},
		"name":       {""},
	})
	plRequireErr(t, "updatePlaylist(empty name)", res, 10)

	stored := plStored(t, s, annotTestUser, "Keep")
	require.NotNil(t, stored)
	require.Equal(t, "Keep", stored.Name, "a rejected rename must not touch the name")
}

// TestPlaylistAccessRevokedHidesEntries covers FR-016 for the access case:
// an entry whose Space access is revoked is hidden from responses but kept in
// the stored list, and returns when the access returns. It drives the
// mutable resolver stub of the access tests directly.
func TestPlaylistAccessRevokedHidesEntries(t *testing.T) {
	requireIntegration(t)

	spaceID := "pl-revoke"
	providerID := "physical-" + spaceID
	mountPath := "/mounted/" + spaceID

	// The same bring-up order as startAccessProvider - clear, mutable stub,
	// spaces.changed stream, seed, then start - with the seeding inlined so
	// it can register the Space on the stub.
	provider, nc, db := getMusicProvider(t)
	clearAccessData(t, db)
	stub := newAccessResolveStub(t, nc)
	ensureSpaceChangedStream(t, nc)

	_, err := db.Collection("playlists").DeleteMany(context.Background(), bson.M{})
	require.NoError(t, err)

	stub.addSpace("revoker", spaceID, providerID, mountPath)
	seedAccessFolder(t, db, "revoker", spaceID, "/music", providerID, mountPath)

	trackID := bson.NewObjectID()
	seedAccessTrack(t, db, trackID, providerID, mountPath+"/music/song.mp3", "song")

	require.NoError(t, provider.Start())
	t.Cleanup(func() {
		provider.Stop()
		nc.Close()
	})

	// Create the playlist while the access is live.
	res := subsonicCall(t, nc, "revoker", "createPlaylist", map[string][]string{
		"name":   {"Away"},
		"songId": {trackID.Hex()},
	})
	plRequireOK(t, "createPlaylist", res)
	body := plDecode(t, "createPlaylist", res)
	require.NotNil(t, body.Playlist)
	require.Equal(t, 1, body.Playlist.SongCount)
	playlistID := body.Playlist.ID

	// Revoke the Space access: the entry disappears from every response.
	stub.revokeUser("revoker")

	res = subsonicCall(t, nc, "revoker", "getPlaylist", map[string][]string{"id": {playlistID}})
	plRequireOK(t, "getPlaylist", res)
	body = plDecode(t, "getPlaylist", res)
	require.NotNil(t, body.Playlist)
	require.Equal(t, 0, body.Playlist.SongCount, "a revoked-access entry must be hidden")
	require.Empty(t, body.Playlist.List)

	res = subsonicCall(t, nc, "revoker", "getPlaylists", nil)
	plRequireOK(t, "getPlaylists", res)
	body = plDecode(t, "getPlaylists", res)
	require.NotNil(t, body.Playlists)
	require.Len(t, body.Playlists.List, 1)
	require.Equal(t, 0, body.Playlists.List[0].SongCount)

	// The stored list keeps the entry.
	doc := struct {
		TrackIds []string `bson:"trackIds"`
	}{}
	err = db.Collection("playlists").FindOne(context.Background(),
		bson.M{"_id": mustPLObjectID(t, playlistID)}).Decode(&doc)
	require.NoError(t, err)
	require.Equal(t, []string{trackID.Hex()}, doc.TrackIds,
		"a hidden entry must be kept stored, never deleted (FR-016)")

	// Access returns: the entry reappears in its stored position.
	stub.addSpace("revoker", spaceID, providerID, mountPath)

	res = subsonicCall(t, nc, "revoker", "getPlaylist", map[string][]string{"id": {playlistID}})
	plRequireOK(t, "getPlaylist", res)
	body = plDecode(t, "getPlaylist", res)
	require.NotNil(t, body.Playlist)
	require.Equal(t, 1, body.Playlist.SongCount)
	require.Len(t, body.Playlist.List, 1)
	require.NotNil(t, body.Playlist.List[0].ID)
	require.Equal(t, trackID.Hex(), *body.Playlist.List[0].ID)
	require.Equal(t, "pl-revoke/music/song.mp3", body.Playlist.List[0].Path)
}

// plEntryIDs collects the entry ids of a playlist response in order.
func plEntryIDs(t *testing.T, pl *spec.Playlist) []string {
	t.Helper()

	ids := make([]string, 0, len(pl.List))
	for _, tr := range pl.List {
		require.NotNil(t, tr.ID, "playlist entry must carry an id")
		ids = append(ids, *tr.ID)
	}
	return ids
}

// mustPLObjectID parses a hex id for direct Mongo access.
func mustPLObjectID(t *testing.T, hex string) bson.ObjectID {
	t.Helper()

	id, err := bson.ObjectIDFromHex(hex)
	require.NoError(t, err)
	return id
}
