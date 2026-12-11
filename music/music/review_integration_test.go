// Copyright © 2026 Benjamin Schmitz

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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"umbasa.net/seraph/audio-metadata/audiometadata"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/music/music"
	"umbasa.net/seraph/subsonic/spec"
	"umbasa.net/seraph/subsonic/specid"
)

// Integration tests for the review fixes: protocol behaviors a client sees
// that the earlier suites did not pin down.

func callOK(t *testing.T, s *annotationScenario, method string, params map[string][]string) spec.Response {
	t.Helper()
	res := s.call(t, annotTestUser, method, params)
	requireAnnotOK(t, method, res)
	return plDecode(t, method, res)
}

// The index a client names in updatePlaylist is a position in the list it
// was shown: hidden entries must not shift it.
func TestPlaylistRemoveIndexIsVisibleIndex(t *testing.T) {
	s := startAnnotationScenario(t, "pl-visidx", "One", "Two", "Three")
	pl := plCreate(t, s, annotTestUser, "Mix", s.song(0), s.song(1), s.song(2))

	setTrackTombstone(t, s.db, s.songs[1], true) // Two is hidden
	body := callOK(t, s, "updatePlaylist", map[string][]string{
		"playlistId": {pl.ID}, "songIndexToRemove": {"1"},
	})
	assert.Equal(t, []string{s.song(0)}, plEntryIDs(t, body.Playlist), "visible index 1 is Three")
	stored := plStored(t, s, annotTestUser, "Mix")
	require.NotNil(t, stored)
	assert.Equal(t, []string{s.song(0), s.song(1)}, stored.TrackIds, "the hidden entry stays stored")

	res := s.call(t, annotTestUser, "updatePlaylist", map[string][]string{
		"playlistId": {pl.ID}, "songIndexToRemove": {"5"},
	})
	plRequireErr(t, "updatePlaylist(out of range)", res, 10)
}

// createPlaylist with a playlistId replaces that playlist's songs.
func TestPlaylistCreateWithPlaylistIdReplacesSongs(t *testing.T) {
	s := startAnnotationScenario(t, "pl-replace", "One", "Two", "Three")
	pl := plCreate(t, s, annotTestUser, "Mix", s.song(0), s.song(1))

	body := callOK(t, s, "createPlaylist", map[string][]string{
		"playlistId": {pl.ID}, "songId": {s.song(2), s.song(0)},
	})
	assert.Equal(t, pl.ID, body.Playlist.ID)
	assert.Equal(t, "Mix", body.Playlist.Name, "the name is kept when none is given")
	assert.Equal(t, []string{s.song(2), s.song(0)}, plEntryIDs(t, body.Playlist))

	res := s.call(t, annotOtherUser, "createPlaylist", map[string][]string{
		"playlistId": {pl.ID}, "songId": {s.song(0)},
	})
	plRequireErr(t, "createPlaylist(foreign playlistId)", res, 70)
}

// scrobble without submission is a submission; submission=false only
// announces now-playing.
func TestScrobbleSubmissionDefaultsToTrue(t *testing.T) {
	s := startAnnotationScenario(t, "scrobble-default", "One")

	callOK(t, s, "scrobble", map[string][]string{"id": {s.song(0)}})
	ann := findAnnotation(t, s.db, annotTestUser, s.song(0))
	require.NotNil(t, ann)
	assert.Equal(t, 1, ann.PlayCount, "an omitted submission counts as a play")

	callOK(t, s, "scrobble", map[string][]string{"id": {s.song(0)}, "submission": {"false"}})
	ann = findAnnotation(t, s.db, annotTestUser, s.song(0))
	assert.Equal(t, 1, ann.PlayCount, "submission=false is only now-playing")
}

// ID3 clients star albums and artists through albumId/artistId.
func TestStarAcceptsAlbumIdAndArtistId(t *testing.T) {
	s := startAnnotationScenario(t, "star-ids", "One")
	body := callOK(t, s, "getSong", map[string][]string{"id": {s.song(0)}})
	albumId, artistId := *body.Track.AlbumID, *body.Track.ArtistID

	callOK(t, s, "star", map[string][]string{"albumId": {albumId}, "artistId": {artistId}})
	for _, id := range []string{albumId, artistId} {
		ann := findAnnotation(t, s.db, annotTestUser, id)
		require.NotNil(t, ann, id)
		assert.NotNil(t, ann.StarredAt, id)
	}
	starred := callOK(t, s, "getStarred2", nil).StarredTwo
	require.Len(t, starred.Albums, 1)
	al := starred.Albums[0]
	assert.Equal(t, 1, al.TrackCount, "a starred album is rendered like a listed one")
	assert.False(t, al.Created.IsZero())
	require.NotNil(t, al.CoverID)
	require.Len(t, starred.Artists, 1)
	assert.Equal(t, 1, starred.Artists[0].AlbumCount)

	callOK(t, s, "unstar", map[string][]string{"albumId": {albumId}})
	assert.Nil(t, findAnnotation(t, s.db, annotTestUser, albumId).StarredAt)
}

// Annotations are decorated onto songs everywhere, songs carry coverArt, and
// a request resolves the caller's folders once however many ids it names.
func TestSongsCarryAnnotationsAndCoverAndStarResolvesOnce(t *testing.T) {
	s := startAnnotationScenario(t, "decorate", "One", "Two", "Three")
	callOK(t, s, "star", map[string][]string{"id": {s.song(0)}})
	callOK(t, s, "setRating", map[string][]string{"id": {s.song(0)}, "rating": {"4"}})
	callOK(t, s, "scrobble", map[string][]string{"id": {s.song(0)}})

	song := callOK(t, s, "getSong", map[string][]string{"id": {s.song(0)}}).Track
	require.NotNil(t, song)
	assert.NotNil(t, song.Starred)
	assert.Equal(t, 4, song.UserRating)
	assert.Equal(t, 1, song.PlayCount)
	require.NotNil(t, song.CoverID, "a song names the cover to render")

	album := callOK(t, s, "getAlbum", map[string][]string{"id": {*song.AlbumID}}).Album
	require.NotNil(t, album)
	var found bool
	for _, c := range album.Tracks {
		require.NotNil(t, c.CoverID)
		if *c.ID == s.song(0) {
			found = true
			assert.NotNil(t, c.Starred, "getAlbum decorates its songs")
			assert.Equal(t, 4, c.UserRating)
		}
	}
	assert.True(t, found)

	search := callOK(t, s, "search3", map[string][]string{"query": {"one"}})
	require.NotNil(t, search.SearchResultThree)
	require.NotEmpty(t, search.SearchResultThree.Tracks)
	assert.NotNil(t, search.SearchResultThree.Tracks[0].Starred, "search decorates songs")

	before := s.stub.resolves.Load()
	callOK(t, s, "star", map[string][]string{"id": {s.song(0), s.song(1), s.song(2)}})
	assert.Equal(t, int32(1), s.stub.resolves.Load()-before, "star resolves the folders once per request")
}

// getStarred pages after the visibility filter, so hidden stars leave no
// short page.
func TestGetStarredFiltersBeforePaging(t *testing.T) {
	s := startAnnotationScenario(t, "starred-page", "One", "Two", "Three")
	for i := range 3 {
		callOK(t, s, "star", map[string][]string{"id": {s.song(i)}})
		// distinct starredAt so the order is stable
		_, err := s.db.Collection("annotations").UpdateOne(context.Background(),
			bson.M{"userId": annotTestUser, "itemId": s.song(i)}, bson.M{"$set": bson.M{"starredAt": int64(1000 + i)}})
		require.NoError(t, err)
	}
	setTrackTombstone(t, s.db, s.songs[2], true) // the newest star is hidden

	body := callOK(t, s, "getStarred2", map[string][]string{"count": {"2"}})
	require.NotNil(t, body.StarredTwo)
	assert.Len(t, body.StarredTwo.Tracks, 2, "the hidden star must not eat a page slot")
}

// Paging: album lists default to 10 and everything is capped at 500.
func TestPagingDefaultsAndCap(t *testing.T) {
	s := startAnnotationScenario(t, "paging", "One")
	root := "/mounted/paging/albums"
	for i := range 12 {
		seedLibraryTrack(t, s.db, s.providerId, root+"/gen/"+string(rune('a'+i))+".mp3", libraryTrackSeed{
			title: "T", artist: "Gen", album: "Album " + string(rune('A'+i)), trackNumber: 1,
		})
	}
	body := callOK(t, s, "getAlbumList2", map[string][]string{"type": {"alphabeticalByName"}})
	assert.Len(t, body.AlbumsTwo.List, 10, "album lists default to 10")
	body = callOK(t, s, "getAlbumList2", map[string][]string{"type": {"alphabeticalByName"}, "size": {"100000"}})
	assert.Len(t, body.AlbumsTwo.List, 13, "a huge size is capped, not rejected")

	search := callOK(t, s, "search3", map[string][]string{"query": {"t"}})
	assert.LessOrEqual(t, len(search.SearchResultThree.Tracks), 20, "search defaults to 20 per group")
}

// One album with one album artist and three different track artists is ONE
// album under ONE artist.
func TestAlbumWithSeveralTrackArtistsIsOneAlbum(t *testing.T) {
	requireIntegration(t)
	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	root := "/mounted/music/albums/duets"
	var albumId string
	for i, guest := range []string{"Guest A", "Guest B", "Guest C"} {
		tr := seedLibraryTrack(t, db, libraryMusicProviderId, root+"/"+guest+".mp3", libraryTrackSeed{
			title: guest, artist: guest, albumArtist: "The Band", album: "Duets", trackNumber: i + 1,
		})
		albumId = tr.albumId
	}

	album := libraryCall(t, nc, "pino", "getAlbum", libraryParams("id", albumId)).Album
	require.NotNil(t, album)
	assert.Len(t, album.Tracks, 3)
	assert.Equal(t, "The Band", album.Artist)

	list := libraryCall(t, nc, "pino", "getAlbumList2", libraryParams("type", "alphabeticalByName"))
	assert.Len(t, list.AlbumsTwo.List, 1, "three track artists must not split the album")
	artists := libraryCall(t, nc, "pino", "getArtists", nil)
	require.Len(t, libraryArtists(artists.Artists), 1)
	assert.Equal(t, "The Band", libraryArtists(artists.Artists)[0].Name)
}

// getIndexes lists the top-level directories under letters, and
// getMusicDirectory of the folder root lists them with the direct tracks,
// without ever reading the subtree.
func TestFolderBrowsingIndexesAndRootDirectory(t *testing.T) {
	requireIntegration(t)
	nc, db, folderIds := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	root := "/mounted/music/albums"
	seedLibraryAlbumSet(t, db, root)
	seedLibraryTrack(t, db, libraryMusicProviderId, root+"/loose.mp3", libraryTrackSeed{
		title: "Loose", artist: "Mona", album: "Loose", trackNumber: 1,
	})

	idx := libraryCall(t, nc, "pino", "getIndexes", nil).Indexes
	require.NotNil(t, idx)
	assert.NotZero(t, idx.LastModified)
	assert.NotEmpty(t, idx.IgnoredArticles)
	var names []string
	for _, group := range idx.Index {
		for _, a := range group.Artists {
			names = append(names, a.Name)
			assert.Equal(t, indexLetterOf(a.Name), group.Name)
		}
	}
	assert.Equal(t, []string{"apple", "banana", "cherry"}, names)

	rootId, err := specid.NewDirectoryID(folderIds[0].Hex(), "")
	require.NoError(t, err)
	dir := libraryCall(t, nc, "pino", "getMusicDirectory", libraryParams("id", rootId.String())).Directory
	require.NotNil(t, dir)
	var dirs, songs int
	for _, c := range dir.Children {
		if c.IsDir {
			dirs++
		} else {
			songs++
		}
	}
	assert.Equal(t, 3, dirs)
	assert.Equal(t, 1, songs, "only the direct track, not the subtree's")

	// The getMusicFolders id opens the same root.
	byFolder := libraryCall(t, nc, "pino", "getMusicDirectory", libraryParams("id", folderIds[0].Hex())).Directory
	require.NotNil(t, byFolder)
	assert.Equal(t, folderIds[0].Hex(), *byFolder.ID)
	assert.Len(t, byFolder.Children, len(dir.Children))
}

func indexLetterOf(name string) string {
	return string(name[0] - 'a' + 'A')
}

// Search matches word prefixes, normalized; two quote characters mean "no
// query".
func TestSearchMatchesWordPrefixes(t *testing.T) {
	requireIntegration(t)
	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	titles := func(q string) []string {
		var out []string
		for _, tr := range libraryCall(t, nc, "pino", "search3", libraryParams("query", q)).SearchResultThree.Tracks {
			out = append(out, tr.Title)
		}
		return out
	}
	assert.Equal(t, []string{"Apple Song"}, titles("APP son"))
	assert.Empty(t, titles("pple"), "a token matches from its start only")
	assert.Len(t, titles(`""`), 3, "two quote characters list everything")
	assert.Len(t, titles(""), 3)
	assert.Empty(t, titles("!!!"))
}

// A page past the end of a real genre is an empty list, not error 70.
func TestSongsByGenrePastTheEndIsEmpty(t *testing.T) {
	requireIntegration(t)
	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	body := libraryCall(t, nc, "pino", "getSongsByGenre", libraryParams("genre", "Rock", "offset", "100"))
	require.NotNil(t, body.TracksByGenre)
	assert.Empty(t, body.TracksByGenre.List)
	assert.Equal(t, 70, extrasErrorCode(t, nc, "pino", "getSongsByGenre", libraryParams("genre", "Nope")))
}

// The albums and artists views follow ingest: a delete empties them, and
// RebuildViews repairs a drifted collection.
func TestViewsFollowTheTracks(t *testing.T) {
	requireIntegration(t)
	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	ctx := context.Background()
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	n, err := db.Collection("albums").CountDocuments(ctx, bson.M{})
	require.NoError(t, err)
	assert.EqualValues(t, 3, n)

	_, err = db.Collection("albums").DeleteMany(ctx, bson.M{})
	require.NoError(t, err)
	_, err = db.Collection("artists").DeleteMany(ctx, bson.M{})
	require.NoError(t, err)
	require.NoError(t, music.RebuildViews(ctx, db))
	list := libraryCall(t, nc, "pino", "getAlbumList2", libraryParams("type", "alphabeticalByName"))
	assert.Equal(t, []string{set.apple.albumId, set.banana.albumId, set.cherry.albumId}, libraryAlbumIds(list.AlbumsTwo.List))
}

// A move whose create arrives BEFORE its delete (parallel ingest workers do
// not keep order) keeps the track's stars and playlist entries.
func TestMoveIdentityCreateBeforeDelete(t *testing.T) {
	nc, db, physicalProviderId, mountRoot := startIdentityScenario(t, "identity-create-first")
	ctx := context.Background()

	tags := identityTags()
	oldPath, newPath := mountRoot+"/p1/a.flac", mountRoot+"/p2/a.flac"
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		physicalProviderId + "/" + oldPath: tags,
		physicalProviderId + "/" + newPath: tags,
	})
	const size int64 = 777

	publishFileChanged(t, nc, physicalProviderId, oldPath, events.FileChangedEventCreated, size, time.Now().Unix(), identityAudioMime)
	oldId := requireTrackAt(t, db, physicalProviderId, oldPath).Id

	_, err := db.Collection("annotations").InsertOne(ctx, bson.M{"userId": identityTestUser, "itemId": oldId.Hex(), "rating": 5, "playCount": 2})
	require.NoError(t, err)
	_, err = db.Collection("playlists").InsertOne(ctx, bson.M{"userId": identityTestUser, "name": "move-mix",
		"trackIds": bson.A{oldId.Hex()}, "createdAt": 1, "changedAt": 1})
	require.NoError(t, err)

	// The copy appears first, then the original goes away.
	publishFileChanged(t, nc, physicalProviderId, newPath, events.FileChangedEventCreated, size, time.Now().Unix(), identityAudioMime)
	newId := requireTrackAt(t, db, physicalProviderId, newPath).Id
	require.NotEqual(t, oldId, newId)
	publishFileChanged(t, nc, physicalProviderId, oldPath, events.FileChangedEventDeleted, 0, 0, "")

	require.Eventually(t, func() bool {
		n, _ := db.Collection("annotations").CountDocuments(ctx, bson.M{"userId": identityTestUser, "itemId": newId.Hex(), "rating": 5})
		return n == 1
	}, identityWait, identityTick, "the star/rating moves to the surviving track")
	var pl struct {
		TrackIds []string `bson:"trackIds"`
	}
	require.Eventually(t, func() bool {
		if db.Collection("playlists").FindOne(ctx, bson.M{"name": "move-mix"}).Decode(&pl) != nil {
			return false
		}
		return len(pl.TrackIds) == 1 && pl.TrackIds[0] == newId.Hex()
	}, identityWait, identityTick, "the playlist entry follows")
}

// Delete and re-create events only ever act on the live document at a path,
// never on a tombstone parked there.
func TestIngestIgnoresTombstonesAtTheSamePath(t *testing.T) {
	nc, db, physicalProviderId, mountRoot := startIdentityScenario(t, "identity-tomb-path")
	ctx := context.Background()
	p := mountRoot + "/p1/a.flac"
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{physicalProviderId + "/" + p: identityTags()})

	tombId := bson.NewObjectID()
	_, err := db.Collection("tracks").InsertOne(ctx, bson.M{
		"_id": tombId, "providerId": physicalProviderId, "path": p, "dir": mountRoot + "/p1",
		"size": int64(1), "deleted": true, "deletedAt": time.Now().UnixMilli(), "fingerprint": "other", "tagVersion": 1,
	})
	require.NoError(t, err)

	publishFileChanged(t, nc, physicalProviderId, p, events.FileChangedEventCreated, 2, time.Now().Unix(), identityAudioMime)
	require.Eventually(t, func() bool {
		n, _ := db.Collection("tracks").CountDocuments(ctx, bson.M{"providerId": physicalProviderId, "path": p, "deleted": false})
		return n == 1
	}, identityWait, identityTick, "the create makes a live document next to the tombstone")

	publishFileChanged(t, nc, physicalProviderId, p, events.FileChangedEventDeleted, 0, 0, "")
	require.Eventually(t, func() bool {
		n, _ := db.Collection("tracks").CountDocuments(ctx, bson.M{"providerId": physicalProviderId, "path": p, "deleted": true})
		return n == 2
	}, identityWait, identityTick, "the delete tombstones the live one")
	tomb := findTrackById(t, db, tombId)
	require.NotNil(t, tomb)
	assert.Equal(t, int64(1), tomb.Size, "the parked tombstone was not rewritten")
}
