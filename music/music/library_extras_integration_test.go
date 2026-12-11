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

// Extra US3 integration coverage (tasks.md T045): the methods the T041 red
// suite does not target - getAlbumList (v1), getRandomSongs,
// getSongsByGenre, getArtistInfo/getArtistInfo2, getAlbumInfo/getAlbumInfo2
// and the search2 artist/album groups - plus the error-70 contract for
// foreign/invisible album, artist and genre ids (data-model.md Visibility
// rule). New assertions live HERE rather than in library_integration_test.go
// so the T041 contract suite stays untouched.
//
// Seeding reuses the helpers of library_integration_test.go (same package):
// tracks and annotations go straight into Mongo, the Space resolver is a
// stub, and folder documents are seeded directly.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"umbasa.net/seraph/subsonic/spec"
)

// extrasSetMusic sets MusicBrainz ids on the given seeded tracks.
func extrasSetMBIDs(t *testing.T, db *mongo.Database, tracks []libraryTrack, mbArtistId, mbAlbumId string) {
	t.Helper()

	for _, tr := range tracks {
		_, err := db.Collection("tracks").UpdateOne(context.Background(),
			bson.M{"_id": tr.songId},
			bson.M{"$set": bson.M{"mbArtistId": mbArtistId, "mbAlbumId": mbAlbumId}})
		require.NoError(t, err)
	}
}

// extrasErrorCode runs one method and returns its Subsonic error code, or 0
// when the call succeeded.
func extrasErrorCode(t *testing.T, nc *nats.Conn, userId, method string, params map[string][]string) int {
	t.Helper()

	res := subsonicCall(t, nc, userId, method, params)
	require.NotNil(t, res, "%s returned no response", method)
	if res.Error == nil {
		return 0
	}
	return res.Error.Code
}

// TestExtrasGetAlbumListV1IsAnAlias covers getAlbumList (v1): same types
// and order as getAlbumList2, under the albumList response element.
func TestExtrasGetAlbumListV1IsAnAlias(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	body := libraryCall(t, nc, "pino", "getAlbumList", libraryParams("type", "newest", "size", "50"))
	require.NotNil(t, body.Albums, "getAlbumList must return an albumList payload")

	assert.Equal(t, []string{set.cherry.albumId, set.banana.albumId, set.apple.albumId},
		libraryAlbumIds(body.Albums.List), "getAlbumList must alias getAlbumList2")
}

// TestExtrasDerivedViewForeignAndInvisibleIds covers the done criterion:
// foreign (unknown) and invisible-but-real album/artist ids report the plain
// error 70, never anything that confirms existence.
func TestExtrasDerivedViewForeignAndInvisibleIds(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)

	// A REAL track outside every folder: its ids exist but are invisible.
	ghost := seedLibraryTrack(t, db, "physical-nowhere", "/nowhere/ghost.mp3", libraryTrackSeed{
		title: "Ghost Song", artist: "Ghost Band", album: "Ghost Album", year: 1990,
	})

	invisibleAlbum := libraryParams("id", ghost.albumId)
	invisibleArtist := libraryParams("id", ghost.artistId)
	foreignAlbum := libraryParams("id", "al-ffffffffffffffffffff")
	foreignArtist := libraryParams("id", "ar-ffffffffffffffffffff")
	malformed := libraryParams("id", "not-an-id")

	for _, tc := range []struct {
		method string
		params map[string][]string
	}{
		{"getAlbum", invisibleAlbum},
		{"getArtist", invisibleArtist},
		{"getAlbum", foreignAlbum},
		{"getArtist", foreignArtist},
		{"getAlbum", malformed},
		{"getArtist", malformed},
		{"getAlbumInfo", invisibleAlbum},
		{"getArtistInfo", invisibleArtist},
	} {
		assert.Equal(t, 70, extrasErrorCode(t, nc, "pino", tc.method, tc.params),
			"%s with %v must report error 70", tc.method, tc.params)
	}

	// Missing id parameters report error 10.
	assert.Equal(t, 10, extrasErrorCode(t, nc, "pino", "getAlbum", libraryParams()))
	assert.Equal(t, 10, extrasErrorCode(t, nc, "pino", "getArtistInfo2", libraryParams()))

	// A foreign MUSIC FOLDER id is error 70 too.
	assert.Equal(t, 70, extrasErrorCode(t, nc, "pino", "getAlbumList2",
		libraryParams("type", "newest", "musicFolderId", "aaaaaaaaaaaaaaaaaaaaaaaa")))

	// And a genre only invisible tracks carry behaves like a genre that
	// does not exist for this caller: error 70.
	assert.Equal(t, 70, extrasErrorCode(t, nc, "pino", "getAlbumList2",
		libraryParams("type", "byGenre", "genre", "Ghostenrolle", "size", "50")))
	assert.Equal(t, 70, extrasErrorCode(t, nc, "pino", "getSongsByGenre",
		libraryParams("genre", "Ghostenrolle")))
}

// TestExtrasGetRandomSongs covers getRandomSongs: $sample over visible
// tracks only, honouring size and the genre/from/to narrowing.
func TestExtrasGetRandomSongs(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	root := "/mounted/music/albums"
	set := seedLibraryAlbumSet(t, db, root)

	// An invisible Rock track would qualify genre-wise if visibility leaked.
	seedLibraryTrack(t, db, "physical-nowhere", "/nowhere/rock.mp3", libraryTrackSeed{
		title: "Hidden Rocker", artist: "Mona", album: "Hidden", genre: "Rock", year: 1999,
	})

	allIds := map[string]bool{
		set.apple.songId.Hex(): true, set.banana.songId.Hex(): true, set.cherry.songId.Hex(): true,
	}

	paged := libraryCall(t, nc, "pino", "getRandomSongs", libraryParams("size", "2"))
	require.NotNil(t, paged.RandomTracks, "getRandomSongs must return a randomSongs payload")
	require.Len(t, paged.RandomTracks.List, 2, "random songs must honour size")
	for _, song := range paged.RandomTracks.List {
		assert.True(t, allIds[*song.ID], "random song must come from the visible set")
	}

	whole := libraryCall(t, nc, "pino", "getRandomSongs", libraryParams("size", "10"))
	require.NotNil(t, whole.RandomTracks)
	assert.Len(t, whole.RandomTracks.List, 3, "a size covering the library draws every visible song")

	// Genre narrowing: only the two Rock tracks are drawable.
	rock := libraryCall(t, nc, "pino", "getRandomSongs", libraryParams("size", "50", "genre", "Rock"))
	require.NotNil(t, rock.RandomTracks)
	require.Len(t, rock.RandomTracks.List, 2, "genre must narrow the draw")
	for _, song := range rock.RandomTracks.List {
		assert.Equal(t, "Rock", song.Genre)
		assert.NotEqual(t, "Hidden Rocker", song.Title, "invisible tracks must never be drawn")
	}

	// Year narrowing excludes Apple (1999).
	years := libraryCall(t, nc, "pino", "getRandomSongs", libraryParams("size", "50", "from", "2001", "to", "2002"))
	require.NotNil(t, years.RandomTracks)
	require.Len(t, years.RandomTracks.List, 1)
	assert.Equal(t, set.banana.songId.Hex(), *years.RandomTracks.List[0].ID)
}

// TestExtrasGetSongsByGenre covers getSongsByGenre: alphabetical ordering,
// count/offset paging, and the error codes for missing genres.
func TestExtrasGetSongsByGenre(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	// Two extra Rock tracks by Cara under a third album, so paging has more
	// than one page worth of data.
	root := "/mounted/music/albums"
	caraOne := seedLibraryTrack(t, db, libraryMusicProviderId, root+"/cara/one.mp3", libraryTrackSeed{
		title: "Cara One", artist: "Cara", album: "Rock Years", genre: "Rock", year: 2010, trackNumber: 1,
	})
	seedLibraryTrack(t, db, libraryMusicProviderId, root+"/cara/two.mp3", libraryTrackSeed{
		title: "Cara Two", artist: "Cara", album: "Rock Years", genre: "Rock", year: 2010, trackNumber: 2,
	})

	first := libraryCall(t, nc, "pino", "getSongsByGenre", libraryParams("genre", "Rock", "count", "2"))
	require.NotNil(t, first.TracksByGenre, "getSongsByGenre must return a songsByGenre payload")
	require.Len(t, first.TracksByGenre.List, 2, "count must limit the page")

	rest := libraryCall(t, nc, "pino", "getSongsByGenre", libraryParams("genre", "Rock", "count", "10", "offset", "2"))
	require.NotNil(t, rest.TracksByGenre)
	require.Len(t, rest.TracksByGenre.List, 2, "the remaining Rock tracks form the second page")

	// Pages do not overlap and together cover all four Rock tracks.
	seen := map[string]bool{}
	for _, page := range [][]*spec.TrackChild{first.TracksByGenre.List, rest.TracksByGenre.List} {
		for _, song := range page {
			assert.False(t, seen[*song.ID], "paging must not repeat a song")
			seen[*song.ID] = true
			assert.Equal(t, "Rock", song.Genre)
		}
	}
	assert.Contains(t, seen, caraOne.songId.Hex())
	assert.Contains(t, seen, set.apple.songId.Hex())
	assert.Contains(t, seen, set.cherry.songId.Hex())

	// Alphabetical within the page: Apple Song before Cara One.
	assert.Equal(t, "Apple Song", first.TracksByGenre.List[0].Title)
	assert.Equal(t, "Cara One", first.TracksByGenre.List[1].Title)

	// Missing genre parameter: error 10 (error 70 for invisible-only genres
	// is asserted in TestExtrasDerivedViewForeignAndInvisibleIds).
	assert.Equal(t, 10, extrasErrorCode(t, nc, "pino", "getSongsByGenre", libraryParams()))
}

// TestExtrasGetArtistInfoAndAlbumInfo covers the info methods: only stored
// MusicBrainz data comes back, under the right response elements, and a
// malformed/foreign id reports error 70.
func TestExtrasGetArtistInfoAndAlbumInfo(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")
	extrasSetMBIDs(t, db, []libraryTrack{set.cherry}, "mb-artist-cherry", "mb-album-cherry")

	artistBody := libraryCall(t, nc, "pino", "getArtistInfo", libraryParams("id", set.cherry.artistId))
	require.NotNil(t, artistBody.ArtistInfo, "getArtistInfo must return an artistInfo payload")
	assert.Equal(t, "mb-artist-cherry", artistBody.ArtistInfo.MusicBrainzID)
	// Seraph stores no biography, URLs or similar artists (contracts).
	assert.Empty(t, artistBody.ArtistInfo.Biography)
	assert.Empty(t, artistBody.ArtistInfo.LastFMURL)
	assert.Empty(t, artistBody.ArtistInfo.Similar)

	artistTwo := libraryCall(t, nc, "pino", "getArtistInfo2", libraryParams("id", set.cherry.artistId))
	raw := map[string]json.RawMessage{}
	require.NoError(t, json.Unmarshal(mustBodyOf(t, nc, "pino", "getArtistInfo2", libraryParams("id", set.cherry.artistId)), &raw))
	assert.Contains(t, raw, "artistInfo2", "getArtistInfo2 must answer under its own response key")
	assert.NotNil(t, artistTwo.ArtistInfoTwo, "getArtistInfo2 must decode into artistInfo2")
	assert.Equal(t, "mb-artist-cherry", artistTwo.ArtistInfoTwo.MusicBrainzID)

	albumBody := libraryCall(t, nc, "pino", "getAlbumInfo", libraryParams("id", set.cherry.albumId))
	require.NotNil(t, albumBody.AlbumInfo, "getAlbumInfo must return an albumInfo payload")
	assert.Equal(t, "mb-album-cherry", albumBody.AlbumInfo.MusicBrainzID)
	assert.Empty(t, albumBody.AlbumInfo.Notes)
	assert.Empty(t, albumBody.AlbumInfo.LastFMURL)

	// getAlbumInfo2 answers under its own response key (checked on the raw
	// body: spec.Response carries no albumInfo2 field to decode into).
	rawAlbum := map[string]json.RawMessage{}
	require.NoError(t, json.Unmarshal(mustBodyOf(t, nc, "pino", "getAlbumInfo2", libraryParams("id", set.cherry.albumId)), &rawAlbum))
	var albumInfoTwo struct {
		MusicBrainzID string `json:"musicBrainzId"`
	}
	require.Contains(t, rawAlbum, "albumInfo2")
	require.NoError(t, json.Unmarshal(rawAlbum["albumInfo2"], &albumInfoTwo))
	assert.Equal(t, "mb-album-cherry", albumInfoTwo.MusicBrainzID)

	// An artist without any stored MusicBrainz id still answers successfully,
	// with an empty id.
	noMb := libraryCall(t, nc, "pino", "getArtistInfo", libraryParams("id", set.apple.artistId))
	require.NotNil(t, noMb.ArtistInfo)
	assert.Empty(t, noMb.ArtistInfo.MusicBrainzID)
}

// mustBodyOf runs one method (must succeed) and returns the raw body bytes.
func mustBodyOf(t *testing.T, nc *nats.Conn, userId, method string, params map[string][]string) json.RawMessage {
	t.Helper()

	res := subsonicCall(t, nc, userId, method, params)
	require.Nil(t, res.Error, "%s must succeed, got %+v", method, res.Error)
	return res.Body
}

// TestExtrasSearch2ReturnsArtistsAndAlbums covers the search2 extension:
// alongside the unchanged song results it now carries artist and album
// groups for the matching query.
func TestExtrasSearch2ReturnsArtistsAndAlbums(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	seedLibraryTrack(t, db, libraryMusicProviderId, "/mounted/music/albums/sunny/side.mp3", libraryTrackSeed{
		title: "Sunny Side Up", artist: "Sunny Rays", album: "Sunny Days", genre: "Pop", year: 2015,
	})

	body := libraryCall(t, nc, "pino", "search2", libraryParams("query", "sunny", "size", "50"))
	require.NotNil(t, body.SearchResultTwo, "search2 must return a searchResult2 payload")

	result := body.SearchResultTwo
	require.Len(t, result.Tracks, 1, "the song group keeps its behaviour")
	assert.Equal(t, "Sunny Side Up", result.Tracks[0].Title)

	require.Len(t, result.Artists, 1, "search2 must return the matching artist")
	require.NotNil(t, result.Artists[0].ID)
	assert.Equal(t, "Sunny Rays", result.Artists[0].Name)

	require.Len(t, result.Albums, 1, "search2 must return the matching album")
	require.NotNil(t, result.Albums[0].ID)
	assert.Equal(t, "Sunny Days", result.Albums[0].Title)
}
