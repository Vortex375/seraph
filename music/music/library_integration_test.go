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

// Library aggregation integration tests:
// getArtists, getArtist, getAlbum and getGenres group visible tracks by
// albumId/artistId (data-model.md "Derived views"), every getAlbumList2 type
// from contracts/subsonic-api.md returns the right order and honours
// musicFolderId, search3 returns artist/album/song results, and untagged
// tracks group under "Unknown Artist" / "Unknown Album" (spec.md Edge
// Cases).

import (
	"context"
	"encoding/json"
	"path"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"umbasa.net/seraph/music/music"
	"umbasa.net/seraph/subsonic/spec"
)

// libraryBaseMs is the fixed time base every seeded timestamp derives from,
// so the seeded createdAt/lastPlayedAt values are deterministic and the
// expected orders below hold without wall-clock flakiness.
const libraryBaseMs = int64(1700000000000)

// libraryMusicProviderId is the physical provider the stub space resolver
// maps the "music" space to (subscribeSpaceResolve's convention).
const libraryMusicProviderId = "physical-music"

// ---------------------------------------------------------------------------
// Seeding helpers
// ---------------------------------------------------------------------------

// libraryTrackSeed describes one Track document to seed: the physical path
// plus the tag fields the aggregations group and display by. Empty
// albumArtist falls back to artist, empty title falls back to the file name,
// per data-model.md Track.
type libraryTrackSeed struct {
	file        string // file name below the folder's physical root
	title       string
	artist      string
	album       string
	albumArtist string
	genre       string
	year        int
	trackNumber int
	compilation bool
	createdAt   int64
}

// libraryTrack is what a seeded track came back as: the stable song id and
// the derived group ids the aggregations key on.
type libraryTrack struct {
	songId   bson.ObjectID
	albumId  string
	artistId string
}

// libraryTrackIds computes the albumId/artistId pair of the real ingest
// pipeline for the seeded tags.
func libraryTrackIds(albumArtist, artist, album string, compilation bool) (albumId, artistId string) {
	return music.AlbumIdFor(albumArtist, artist, album, compilation), music.ArtistIdFor(albumArtist, artist, compilation)
}

// seedLibraryTrack inserts a live, tag-clean Track document under
// providerId/physicalPath with the derived albumId/artistId and returns the
// seeded ids.
func seedLibraryTrack(t *testing.T, db *mongo.Database, providerId, physicalPath string, s libraryTrackSeed) libraryTrack {
	t.Helper()

	albumArtist := s.albumArtist
	if albumArtist == "" {
		albumArtist = s.artist
	}
	title := s.title
	if title == "" {
		title = path.Base(physicalPath)
	}
	albumId, artistId := libraryTrackIds(albumArtist, s.artist, s.album, s.compilation)
	createdAt := s.createdAt
	if createdAt == 0 {
		createdAt = time.Now().UnixMilli()
	}

	track := music.Track{
		Id:           bson.NewObjectID(),
		ProviderId:   providerId,
		Path:         physicalPath,
		Dir:          path.Dir(physicalPath),
		Size:         1234,
		ModTime:      time.Now().UnixMilli(),
		Mime:         "audio/mpeg",
		Suffix:       "mp3",
		Title:        title,
		Artist:       s.artist,
		Album:        s.album,
		AlbumArtist:  albumArtist,
		Genre:        s.genre,
		Year:         s.year,
		Track:        s.trackNumber,
		Disc:         1,
		DurationMs:   245000,
		BitRateKbps:  320,
		SampleRateHz: 44100,
		Channels:     2,
		Compilation:  s.compilation,
		AlbumId:      albumId,
		ArtistId:     artistId,
		SearchTokens: music.SearchTokensFor(title, s.artist, s.album, albumArtist),
		CreatedAt:    createdAt,
	}
	_, err := db.Collection("tracks").InsertOne(context.Background(), track)
	require.NoError(t, err)
	require.NoError(t, music.RebuildViews(context.Background(), db))

	return libraryTrack{songId: track.Id, albumId: albumId, artistId: artistId}
}

func seedLibraryAnnotation(t *testing.T, db *mongo.Database, userId, itemId string, starredAt int64, rating, playCount int, lastPlayedAt int64) {
	t.Helper()

	doc := bson.M{
		"userId":       userId,
		"itemId":       itemId,
		"rating":       rating,
		"playCount":    playCount,
		"lastPlayedAt": lastPlayedAt,
	}
	if starredAt != 0 {
		doc["starredAt"] = starredAt
	}
	_, err := db.Collection("annotations").InsertOne(context.Background(), doc)
	require.NoError(t, err)
}

// startLibraryProvider brings up the music provider for a library test: it
// wipes the read model (tracks, folders, cover images AND annotations - the
// starred/frequent/recent/highest types read annotations), seeds the given
// Music Folders directly into Mongo (folder CRUD is not implemented
// yet), installs the stub Space resolver and only then starts the provider.
// It returns the connection, the database and the ObjectIDs of the seeded
// Music Folder documents - the musicFolderId values the getAlbumList2
// filter test passes.
func startLibraryProvider(t *testing.T, accessible map[string][]string, folders ...musicFolderSeed) (*nats.Conn, *mongo.Database, []bson.ObjectID) {
	t.Helper()

	provider, nc, db := getMusicProvider(t)

	clearMusicData(t, db)
	_, err := db.Collection("annotations").DeleteMany(context.Background(), bson.M{})
	require.NoError(t, err)

	folderIds := make([]bson.ObjectID, 0, len(folders))
	for _, f := range folders {
		id := bson.NewObjectID()
		_, err := db.Collection("musicFolders").InsertOne(context.Background(), bson.M{
			"_id":                id,
			"userId":             f.userId,
			"spaceProviderId":    f.spaceProviderId,
			"path":               f.path,
			"physicalProviderId": "physical-" + f.spaceProviderId,
			"physicalPath":       path.Join("/mounted/"+f.spaceProviderId, f.path),
			"backfillDone":       true,
			"backfillCursor":     "",
			"rescanRunning":      false,
			"createdAt":          time.Now().UnixMilli(),
		})
		require.NoError(t, err)
		folderIds = append(folderIds, id)
	}

	subscribeSpaceResolve(t, nc, accessible)

	require.NoError(t, provider.Start())
	t.Cleanup(func() {
		provider.Stop()
		nc.Close()
	})

	return nc, db, folderIds
}

// ---------------------------------------------------------------------------
// Call/decode helpers
// ---------------------------------------------------------------------------

// libraryParams builds the raw multi-valued parameter map subsonicCall takes.
func libraryParams(kv ...string) map[string][]string {
	p := map[string][]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		p[kv[i]] = []string{kv[i+1]}
	}
	return p
}

func libraryCall(t *testing.T, nc *nats.Conn, userId, method string, params map[string][]string) spec.Response {
	t.Helper()

	res := subsonicCall(t, nc, userId, method, params)
	require.NotNil(t, res, "%s returned no response", method)

	if res.Error != nil {
		require.FailNowf(t, "unexpected Subsonic error",
			"%s must be implemented, got error %d: %s",
			method, res.Error.Code, res.Error.Message)
	}

	body := spec.Response{}
	require.NoErrorf(t, json.Unmarshal(res.Body, &body),
		"decoding %s body: %s", method, res.Body)
	return body
}

// libraryAlbumIds extracts the album ids of a response list, in order.
func libraryAlbumIds(albums []*spec.Album) []string {
	ids := make([]string, 0, len(albums))
	for _, a := range albums {
		id := ""
		if a.ID != nil {
			id = *a.ID
		}
		ids = append(ids, id)
	}
	return ids
}

// libraryAlbumNames extracts the display names of a response list, in order.
func libraryAlbumNames(albums []*spec.Album) []string {
	names := make([]string, 0, len(albums))
	for _, a := range albums {
		names = append(names, libraryAlbumName(a))
	}
	return names
}

// libraryAlbumName is the album's display name; implementations may fill
// either the OpenSubsonic name or the legacy title attribute.
func libraryAlbumName(a *spec.Album) string {
	if a.Name != "" {
		return a.Name
	}
	return a.Title
}

// libraryAlbumArtistName is the album's album-artist display name, legacy
// artist or OpenSubsonic displayArtist.
func libraryAlbumArtistName(a *spec.Album) string {
	if a.DisplayArtist != "" {
		return a.DisplayArtist
	}
	return a.Artist
}

// libraryArtists flattens the getArtists index structure into the artists.
func libraryArtists(a *spec.Artists) []*spec.Artist {
	out := make([]*spec.Artist, 0)
	if a == nil {
		return out
	}
	for _, index := range a.List {
		out = append(out, index.Artists...)
	}
	return out
}

// libraryArtistByName looks an artist up by display name in a flattened
// artist list; nil when absent.
func libraryArtistByName(artists []*spec.Artist, name string) *spec.Artist {
	for _, a := range artists {
		if a.Name == name {
			return a
		}
	}
	return nil
}

// libraryAlbumByName looks an album up by display name in a response list;
// nil when absent.
func libraryAlbumByName(albums []*spec.Album, name string) *spec.Album {
	for _, a := range albums {
		if libraryAlbumName(a) == name {
			return a
		}
	}
	return nil
}

func libraryTrackId(tr *spec.TrackChild) string {
	if tr == nil || tr.ID == nil {
		return ""
	}
	return *tr.ID
}

func libraryStarredAtMs() int64 {
	return libraryBaseMs + 5000
}

// ---------------------------------------------------------------------------
// The album-set fixture
// ---------------------------------------------------------------------------

// libraryAlbumSet is the shared fixture for the getAlbumList2 type tests:
// three one-track albums whose attributes are arranged so every list type
// has a DIFFERENT expected order and none of them tie:
//
//	name            Apple   Banana  Cherry
//	artist          Mona    Zed     Alice
//	year            1999    2001    2003
//	genre           Rock    Jazz    Rock
//	createdAt       base    base+1s base+2s   -> newest:      Cherry Banana Apple
//	rating          5       3       1         -> highest:     Apple  Banana Cherry
//	playCount       1       10      5         -> frequent:    Banana Cherry Apple
//	lastPlayedAt    +1s     +3s     +2s       -> recent:      Banana Cherry Apple
//	starred         no      yes     yes       -> starred:     {Banana, Cherry}
//
// alphabeticalByName gives Apple Banana Cherry, alphabeticalByArtist gives
// Cherry (Alice) Apple (Mona) Banana (Zed) - both differ from each other.
type libraryAlbumSet struct {
	apple  libraryTrack
	banana libraryTrack
	cherry libraryTrack
}

// seedLibraryAlbumSet seeds the fixture under root (a physical directory
// inside pino's "music" space folder) with pino's annotations.
func seedLibraryAlbumSet(t *testing.T, db *mongo.Database, root string) libraryAlbumSet {
	t.Helper()

	set := libraryAlbumSet{
		apple: seedLibraryTrack(t, db, libraryMusicProviderId, root+"/apple/song.mp3", libraryTrackSeed{
			title: "Apple Song", artist: "Mona", album: "Apple", genre: "Rock",
			year: 1999, trackNumber: 1, createdAt: libraryBaseMs,
		}),
		banana: seedLibraryTrack(t, db, libraryMusicProviderId, root+"/banana/song.mp3", libraryTrackSeed{
			title: "Banana Song", artist: "Zed", album: "Banana", genre: "Jazz",
			year: 2001, trackNumber: 1, createdAt: libraryBaseMs + 1000,
		}),
		cherry: seedLibraryTrack(t, db, libraryMusicProviderId, root+"/cherry/song.mp3", libraryTrackSeed{
			title: "Cherry Song", artist: "Alice", album: "Cherry", genre: "Rock",
			year: 2003, trackNumber: 1, createdAt: libraryBaseMs + 2000,
		}),
	}

	// Ratings and stars live on the albums; plays are recorded on songs.
	seedLibraryAnnotation(t, db, "pino", set.apple.albumId, 0, 5, 0, 0)
	seedLibraryAnnotation(t, db, "pino", set.banana.albumId, libraryStarredAtMs(), 3, 0, 0)
	seedLibraryAnnotation(t, db, "pino", set.cherry.albumId, libraryStarredAtMs(), 1, 0, 0)
	seedLibraryAnnotation(t, db, "pino", set.apple.songId.Hex(), 0, 0, 1, libraryBaseMs+1000)
	seedLibraryAnnotation(t, db, "pino", set.banana.songId.Hex(), 0, 0, 10, libraryBaseMs+3000)
	seedLibraryAnnotation(t, db, "pino", set.cherry.songId.Hex(), 0, 0, 5, libraryBaseMs+2000)

	return set
}

// libraryAccessibleMusic is the stub-space access list every library test
// uses: pino may see the "music" space.
func libraryAccessibleMusic() map[string][]string {
	return map[string][]string{"pino": {"music"}}
}

// ---------------------------------------------------------------------------
// getArtists / getArtist / getAlbum / getGenres
// ---------------------------------------------------------------------------

// TestLibraryGetArtistsGroupsByArtistId covers the first task bullet:
// getArtists groups visible tracks by artistId - an artist with several
// albums is ONE artist entry carrying the album count, artists stay
// separate, and tracks outside the user's folders are invisible (the
// visibleTrackFilter semantics of data-model.md).
func TestLibraryGetArtistsGroupsByArtistId(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	root := "/mounted/music/albums"

	seedLibraryAlbumSet(t, db, root)

	// Alpha Band: two albums under ONE artistId, so getArtists must list
	// her once with albumCount 2.
	seedLibraryTrack(t, db, libraryMusicProviderId, root+"/alpha/one.mp3", libraryTrackSeed{
		title: "Alpha One", artist: "Alpha Band", album: "Alpha One", year: 2000,
	})
	seedLibraryTrack(t, db, libraryMusicProviderId, root+"/alpha/two.mp3", libraryTrackSeed{
		title: "Alpha Two", artist: "Alpha Band", album: "Alpha Two", year: 2001,
	})

	// A track on a provider pino has no folder on: invisible, its artist
	// must not appear at all.
	seedLibraryTrack(t, db, "physical-somewhere-else", "/somewhere/else/ghost.mp3", libraryTrackSeed{
		title: "Ghost Song", artist: "Ghost Band", album: "Ghost Album", year: 1990,
	})

	body := libraryCall(t, nc, "pino", "getArtists", libraryParams("size", "50"))
	require.NotNil(t, body.Artists, "getArtists must return an artists payload")

	artists := libraryArtists(body.Artists)
	byName := make(map[string]*spec.Artist, len(artists))
	for _, a := range artists {
		byName[a.Name] = a
	}

	require.Contains(t, byName, "Alpha Band")
	require.Contains(t, byName, "Mona")
	require.Contains(t, byName, "Zed")
	require.Contains(t, byName, "Alice")

	// The two Alpha Band albums group under one artist entry.
	assert.Equal(t, 2, byName["Alpha Band"].AlbumCount,
		"both Alpha Band albums must group under the single artistId")

	// Distinct artist ids for distinct artists, in the contract's format.
	for name, a := range byName {
		require.NotNil(t, a.ID, "artist %s must carry an id", name)
		assert.True(t, strings.HasPrefix(*a.ID, "ar-"),
			"artist id %q must use the ar- format", *a.ID)
	}
	require.NotEqual(t, byName["Mona"].ID, byName["Zed"].ID,
		"different artists must not share an artistId")

	// The track outside every folder is invisible.
	assert.NotContains(t, byName, "Ghost Band",
		"tracks outside the user's Music Folders must not be visible")
}

// TestLibraryGetArtistReturnsAlbums covers getArtist: the artist by id,
// with her albums.
func TestLibraryGetArtistReturnsAlbums(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	body := libraryCall(t, nc, "pino", "getArtist", libraryParams("id", set.cherry.artistId))
	require.NotNil(t, body.Artist, "getArtist must return an artist payload")

	artist := body.Artist
	require.NotNil(t, artist.ID)
	assert.Equal(t, set.cherry.artistId, *artist.ID)
	assert.Equal(t, "Alice", artist.Name)
	assert.Equal(t, 1, artist.AlbumCount)

	require.Len(t, artist.Albums, 1, "Alice's one album must be listed")
	require.NotNil(t, artist.Albums[0].ID)
	assert.Equal(t, set.cherry.albumId, *artist.Albums[0].ID)
	assert.Equal(t, "Cherry", libraryAlbumName(artist.Albums[0]))
}

// TestLibraryGetAlbumGroupsTracksByAlbumId covers getAlbum grouping, the
// same-named-albums edge case of spec.md: two albums named "Shared Name" by
// different artists (so different albumArtists and different albumIds) stay
// SEPARATE - each getAlbum returns only the tracks of its own albumId.
func TestLibraryGetAlbumGroupsTracksByAlbumId(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	root := "/mounted/music/albums"

	// Cara and Dan each released an album called "Shared Name"; because
	// the album artist differs, the albumIds differ and the albums stay
	// separate.
	cara := seedLibraryTrack(t, db, libraryMusicProviderId, root+"/cara/one.mp3", libraryTrackSeed{
		title: "Cara Song", artist: "Cara", album: "Shared Name", year: 2010,
	})
	caraTwo := seedLibraryTrack(t, db, libraryMusicProviderId, root+"/cara/two.mp3", libraryTrackSeed{
		title: "Cara Song Two", artist: "Cara", album: "Shared Name", year: 2010, trackNumber: 2,
	})
	dan := seedLibraryTrack(t, db, libraryMusicProviderId, root+"/dan/one.mp3", libraryTrackSeed{
		title: "Dan Song", artist: "Dan", album: "Shared Name", year: 2011,
	})

	require.NotEqual(t, cara.albumId, dan.albumId,
		"same-named albums by different album artists must get different albumIds")

	// Cara's album: both her tracks, none of Dan's.
	body := libraryCall(t, nc, "pino", "getAlbum", libraryParams("id", cara.albumId))
	require.NotNil(t, body.Album, "getAlbum must return an album payload")

	album := body.Album
	require.NotNil(t, album.ID)
	assert.Equal(t, cara.albumId, *album.ID)
	assert.Equal(t, "Shared Name", libraryAlbumName(album))
	assert.Equal(t, "Cara", libraryAlbumArtistName(album))
	assert.Equal(t, 2, album.TrackCount)
	assert.Len(t, album.Tracks, 2)

	songIds := []string{libraryTrackId(album.Tracks[0]), libraryTrackId(album.Tracks[1])}
	assert.ElementsMatch(t, []string{cara.songId.Hex(), caraTwo.songId.Hex()}, songIds,
		"getAlbum must return exactly the tracks of the requested albumId")

	// Dan's same-named album: his track only.
	danBody := libraryCall(t, nc, "pino", "getAlbum", libraryParams("id", dan.albumId))
	require.NotNil(t, danBody.Album)
	require.NotNil(t, danBody.Album.ID)
	assert.Equal(t, dan.albumId, *danBody.Album.ID)
	assert.Equal(t, "Shared Name", libraryAlbumName(danBody.Album))
	assert.Equal(t, 1, danBody.Album.TrackCount)
	require.Len(t, danBody.Album.Tracks, 1)
	assert.Equal(t, dan.songId.Hex(), libraryTrackId(danBody.Album.Tracks[0]),
		"a same-named album by another artist must not absorb the other album's tracks")
}

// TestLibraryGetAlbumCompilationStaysOneAlbum covers the compilations edge
// case of spec.md: a compilation album - several track artists under one
// album artist - stays ONE album grouped under the album artist, and is not
// split into one album per track artist.
func TestLibraryGetAlbumCompilationStaysOneAlbum(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	root := "/mounted/music/albums"

	one := seedLibraryTrack(t, db, libraryMusicProviderId, root+"/comp/one.mp3", libraryTrackSeed{
		title: "Festival One", artist: "Artist One", album: "Festival Hits",
		albumArtist: "Various Artists", compilation: true, year: 2020,
	})
	two := seedLibraryTrack(t, db, libraryMusicProviderId, root+"/comp/two.mp3", libraryTrackSeed{
		title: "Festival Two", artist: "Artist Two", album: "Festival Hits",
		albumArtist: "Various Artists", compilation: true, year: 2020, trackNumber: 2,
	})

	// Both tracks share the compilation's albumId ("Various Artists" in
	// the id computation), so the album is one.
	require.Equal(t, one.albumId, two.albumId,
		"both compilation tracks must carry the same albumId")

	body := libraryCall(t, nc, "pino", "getAlbum", libraryParams("id", one.albumId))
	require.NotNil(t, body.Album, "getAlbum must return an album payload")

	album := body.Album
	assert.True(t, album.IsCompilation, "the album must be flagged as a compilation")
	assert.Equal(t, 2, album.TrackCount, "a compilation stays one album, not one per track artist")
	assert.Equal(t, "Various Artists", libraryAlbumArtistName(album),
		"a compilation is grouped under the album artist")
	assert.Equal(t, "Festival Hits", libraryAlbumName(album))

	songIds := []string{libraryTrackId(album.Tracks[0]), libraryTrackId(album.Tracks[1])}
	assert.ElementsMatch(t, []string{one.songId.Hex(), two.songId.Hex()}, songIds)

	// And it stays one album in the lists too: getArtists groups the whole
	// compilation under "Various Artists" with exactly this one album.
	artistsBody := libraryCall(t, nc, "pino", "getArtists", libraryParams("size", "50"))
	require.NotNil(t, artistsBody.Artists)
	various := libraryArtistByName(libraryArtists(artistsBody.Artists), "Various Artists")
	require.NotNil(t, various, "the compilation must appear under Various Artists")
	assert.Equal(t, 1, various.AlbumCount)
}

// TestLibraryGetGenresCounts covers getGenres: genres grouped over visible
// tracks, with song and album counts.
func TestLibraryGetGenresCounts(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	body := libraryCall(t, nc, "pino", "getGenres", nil)
	require.NotNil(t, body.Genres, "getGenres must return a genres payload")

	byName := make(map[string]*spec.Genre, len(body.Genres.List))
	for _, g := range body.Genres.List {
		byName[g.Name] = g
	}

	// Apple and Cherry are Rock, Banana is Jazz (one track per album).
	require.Contains(t, byName, "Rock")
	require.Contains(t, byName, "Jazz")
	assert.Equal(t, 2, byName["Rock"].SongCount)
	assert.Equal(t, 2, byName["Rock"].AlbumCount)
	assert.Equal(t, 1, byName["Jazz"].SongCount)
	assert.Equal(t, 1, byName["Jazz"].AlbumCount)
}

// ---------------------------------------------------------------------------
// getAlbumList2
// ---------------------------------------------------------------------------

// TestLibraryGetAlbumList2Newest: newest orders by most recently added,
// i.e. the album's createdAt (min track createdAt per data-model.md),
// descending.
func TestLibraryGetAlbumList2Newest(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	body := libraryCall(t, nc, "pino", "getAlbumList2", libraryParams("type", "newest", "size", "50"))
	require.NotNil(t, body.AlbumsTwo, "getAlbumList2 must return an albumList2 payload")

	assert.Equal(t, []string{set.cherry.albumId, set.banana.albumId, set.apple.albumId},
		libraryAlbumIds(body.AlbumsTwo.List), "newest must order by createdAt descending")
}

// TestLibraryGetAlbumList2Highest: highest orders by rating, descending.
func TestLibraryGetAlbumList2Highest(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	body := libraryCall(t, nc, "pino", "getAlbumList2", libraryParams("type", "highest", "size", "50"))
	require.NotNil(t, body.AlbumsTwo)

	assert.Equal(t, []string{set.apple.albumId, set.banana.albumId, set.cherry.albumId},
		libraryAlbumIds(body.AlbumsTwo.List), "highest must order by rating descending")
}

// TestLibraryGetAlbumList2Frequent: frequent orders by play count,
// descending.
func TestLibraryGetAlbumList2Frequent(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	body := libraryCall(t, nc, "pino", "getAlbumList2", libraryParams("type", "frequent", "size", "50"))
	require.NotNil(t, body.AlbumsTwo)

	assert.Equal(t, []string{set.banana.albumId, set.cherry.albumId, set.apple.albumId},
		libraryAlbumIds(body.AlbumsTwo.List), "frequent must order by play count descending")
}

// TestLibraryGetAlbumList2Recent: recent orders by most recently played,
// i.e. the annotation's lastPlayedAt, descending.
func TestLibraryGetAlbumList2Recent(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	body := libraryCall(t, nc, "pino", "getAlbumList2", libraryParams("type", "recent", "size", "50"))
	require.NotNil(t, body.AlbumsTwo)

	assert.Equal(t, []string{set.banana.albumId, set.cherry.albumId, set.apple.albumId},
		libraryAlbumIds(body.AlbumsTwo.List), "recent must order by lastPlayedAt descending")
}

// TestLibraryGetAlbumList2AlphabeticalByName: alphabeticalByName sorts by
// album name.
func TestLibraryGetAlbumList2AlphabeticalByName(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	body := libraryCall(t, nc, "pino", "getAlbumList2",
		libraryParams("type", "alphabeticalByName", "size", "50"))
	require.NotNil(t, body.AlbumsTwo)

	assert.Equal(t, []string{set.apple.albumId, set.banana.albumId, set.cherry.albumId},
		libraryAlbumIds(body.AlbumsTwo.List))
	assert.Equal(t, []string{"Apple", "Banana", "Cherry"},
		libraryAlbumNames(body.AlbumsTwo.List))
}

// TestLibraryGetAlbumList2AlphabeticalByArtist: alphabeticalByArtist sorts
// by artist name - a DIFFERENT order from alphabeticalByName on the same
// fixture, so the two types are told apart.
func TestLibraryGetAlbumList2AlphabeticalByArtist(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	body := libraryCall(t, nc, "pino", "getAlbumList2",
		libraryParams("type", "alphabeticalByArtist", "size", "50"))
	require.NotNil(t, body.AlbumsTwo)

	// Alice (Cherry), Mona (Apple), Zed (Banana).
	assert.Equal(t, []string{set.cherry.albumId, set.apple.albumId, set.banana.albumId},
		libraryAlbumIds(body.AlbumsTwo.List),
		"alphabeticalByArtist must order by artist name")
}

// TestLibraryGetAlbumList2Starred: starred returns exactly the starred
// albums (the annotation's starredAt), unstarred ones stay out.
func TestLibraryGetAlbumList2Starred(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	body := libraryCall(t, nc, "pino", "getAlbumList2", libraryParams("type", "starred", "size", "50"))
	require.NotNil(t, body.AlbumsTwo)

	assert.ElementsMatch(t, []string{set.banana.albumId, set.cherry.albumId},
		libraryAlbumIds(body.AlbumsTwo.List),
		"starred must return the starred albums only")
}

// TestLibraryGetAlbumList2ByYear: byYear returns the albums from the given
// year on, newest year first.
func TestLibraryGetAlbumList2ByYear(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	body := libraryCall(t, nc, "pino", "getAlbumList2",
		libraryParams("type", "byYear", "fromYear", "2001", "size", "50"))
	require.NotNil(t, body.AlbumsTwo)

	assert.Equal(t, []string{set.cherry.albumId, set.banana.albumId},
		libraryAlbumIds(body.AlbumsTwo.List),
		"byYear fromYear=2001 must return 2003 then 2001, and exclude Apple (1999)")
}

// TestLibraryGetAlbumList2ByGenre: byGenre returns only the albums of the
// given genre.
func TestLibraryGetAlbumList2ByGenre(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	body := libraryCall(t, nc, "pino", "getAlbumList2",
		libraryParams("type", "byGenre", "genre", "Rock", "size", "50"))
	require.NotNil(t, body.AlbumsTwo)

	assert.ElementsMatch(t, []string{set.apple.albumId, set.cherry.albumId},
		libraryAlbumIds(body.AlbumsTwo.List),
		"byGenre=Rock must return the Rock albums only")

	// And the other genre returns the other album.
	jazzBody := libraryCall(t, nc, "pino", "getAlbumList2",
		libraryParams("type", "byGenre", "genre", "Jazz", "size", "50"))
	require.NotNil(t, jazzBody.AlbumsTwo)
	assert.Equal(t, []string{set.banana.albumId}, libraryAlbumIds(jazzBody.AlbumsTwo.List))
}

// TestLibraryGetAlbumList2Random: random over the seeded set returns a
// subset of the set; with a size covering the whole set it returns exactly
// the seeded set. The order is not asserted - random is random (the
// implementation uses $sample), only membership is.
func TestLibraryGetAlbumList2Random(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	all := []string{set.apple.albumId, set.banana.albumId, set.cherry.albumId}

	whole := libraryCall(t, nc, "pino", "getAlbumList2", libraryParams("type", "random", "size", "50"))
	require.NotNil(t, whole.AlbumsTwo)
	assert.ElementsMatch(t, all, libraryAlbumIds(whole.AlbumsTwo.List),
		"random with a size covering the library must return the whole seeded set")

	partial := libraryCall(t, nc, "pino", "getAlbumList2", libraryParams("type", "random", "size", "2"))
	require.NotNil(t, partial.AlbumsTwo)
	require.Len(t, partial.AlbumsTwo.List, 2, "random must honour size")
	for _, a := range partial.AlbumsTwo.List {
		assert.Contains(t, all, libraryAlbumIdOf(a), "random must return albums of the seeded set")
	}
}

func libraryAlbumIdOf(a *spec.Album) string {
	if a.ID == nil {
		return ""
	}
	return *a.ID
}

// TestLibraryGetAlbumList2MusicFolderFilter covers the musicFolderId
// filter: with it, only the albums whose tracks live under that Music
// Folder are returned. The id is the Music Folder document's ObjectID hex -
// the same string the directory ids encode as musicFolderId
// (contracts/subsonic-api.md, Id formats).
func TestLibraryGetAlbumList2MusicFolderFilter(t *testing.T) {
	requireIntegration(t)

	folderOne := musicFolderSeed{userId: "pino", spaceProviderId: "music", path: "/one"}
	folderTwo := musicFolderSeed{userId: "pino", spaceProviderId: "music", path: "/two"}

	nc, db, folderIds := startLibraryProvider(t, libraryAccessibleMusic(), folderOne, folderTwo)

	inOne := seedLibraryTrack(t, db, libraryMusicProviderId, "/mounted/music/one/song.mp3", libraryTrackSeed{
		title: "One Song", artist: "Folder One Artist", album: "In One", year: 2001,
		createdAt: libraryBaseMs + 2000,
	})
	inTwo := seedLibraryTrack(t, db, libraryMusicProviderId, "/mounted/music/two/song.mp3", libraryTrackSeed{
		title: "Two Song", artist: "Folder Two Artist", album: "In Two", year: 2002,
		createdAt: libraryBaseMs,
	})

	// Without the filter, both albums are there.
	unfiltered := libraryCall(t, nc, "pino", "getAlbumList2", libraryParams("type", "newest", "size", "50"))
	require.NotNil(t, unfiltered.AlbumsTwo)
	assert.ElementsMatch(t, []string{inOne.albumId, inTwo.albumId},
		libraryAlbumIds(unfiltered.AlbumsTwo.List))

	// Filtered to the first folder: only its album.
	one := libraryCall(t, nc, "pino", "getAlbumList2", libraryParams(
		"type", "newest", "size", "50", "musicFolderId", folderIds[0].Hex()))
	require.NotNil(t, one.AlbumsTwo)
	assert.Equal(t, []string{inOne.albumId}, libraryAlbumIds(one.AlbumsTwo.List),
		"musicFolderId must restrict the list to that Music Folder's albums")

	// And to the second: only its album.
	two := libraryCall(t, nc, "pino", "getAlbumList2", libraryParams(
		"type", "newest", "size", "50", "musicFolderId", folderIds[1].Hex()))
	require.NotNil(t, two.AlbumsTwo)
	assert.Equal(t, []string{inTwo.albumId}, libraryAlbumIds(two.AlbumsTwo.List))
}

// ---------------------------------------------------------------------------
// search3
// ---------------------------------------------------------------------------

// TestLibrarySearch3ReturnsArtistsAlbumsSongs: search3 returns artist,
// album and song results for a matching query, and nothing for a
// non-matching one.
func TestLibrarySearch3ReturnsArtistsAlbumsSongs(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	seedLibraryTrack(t, db, libraryMusicProviderId, "/mounted/music/albums/sunny/side.mp3", libraryTrackSeed{
		title: "Sunny Side Up", artist: "Sunny Rays", album: "Sunny Days", genre: "Pop", year: 2015,
	})

	body := libraryCall(t, nc, "pino", "search3", libraryParams("query", "sunny", "size", "50"))
	require.NotNil(t, body.SearchResultThree, "search3 must return a searchResult3 payload")

	result := body.SearchResultThree

	require.NotNil(t, libraryArtistByName(result.Artists, "Sunny Rays"),
		"search3 must return matching artist results")

	album := libraryAlbumByName(result.Albums, "Sunny Days")
	require.NotNil(t, album, "search3 must return matching album results")

	require.Len(t, result.Tracks, 1, "search3 must return matching song results")
	assert.Equal(t, "Sunny Side Up", result.Tracks[0].Title)
	assert.NotNil(t, result.Tracks[0].ID)

	// A query nothing matches returns nothing anywhere.
	empty := libraryCall(t, nc, "pino", "search3", libraryParams("query", "zzz-no-such-thing", "size", "50"))
	require.NotNil(t, empty.SearchResultThree)
	assert.Empty(t, empty.SearchResultThree.Artists)
	assert.Empty(t, empty.SearchResultThree.Albums)
	assert.Empty(t, empty.SearchResultThree.Tracks)
}

// ---------------------------------------------------------------------------
// Untagged tracks
// ---------------------------------------------------------------------------

// TestLibraryUntaggedTracksGroupUnderUnknownArtistAndAlbum covers the
// spec.md Edge Cases: a file with missing tags still appears, using its
// file name as title and grouping under "Unknown Artist" / "Unknown Album".
func TestLibraryUntaggedTracksGroupUnderUnknownArtistAndAlbum(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)

	// A file with no artist, album or album artist tags at all (the title
	// falls back to the file name).
	seedLibraryTrack(t, db, libraryMusicProviderId, "/mounted/music/albums/untagged.mp3", libraryTrackSeed{
		year: 2005,
	})

	// getArtists groups it under "Unknown Artist".
	artistsBody := libraryCall(t, nc, "pino", "getArtists", libraryParams("size", "50"))
	require.NotNil(t, artistsBody.Artists)
	unknown := libraryArtistByName(libraryArtists(artistsBody.Artists), "Unknown Artist")
	require.NotNil(t, unknown, "untagged tracks must group under Unknown Artist")
	assert.Equal(t, 1, unknown.AlbumCount)

	// getAlbumList2 shows the album as "Unknown Album".
	albumsBody := libraryCall(t, nc, "pino", "getAlbumList2",
		libraryParams("type", "alphabeticalByName", "size", "50"))
	require.NotNil(t, albumsBody.AlbumsTwo)
	unknownAlbum := libraryAlbumByName(albumsBody.AlbumsTwo.List, "Unknown Album")
	require.NotNil(t, unknownAlbum, "untagged tracks must group under Unknown Album")
	assert.Equal(t, 1, unknownAlbum.TrackCount)
	assert.Equal(t, "Unknown Artist", libraryAlbumArtistName(unknownAlbum),
		"the unknown album's artist display must be Unknown Artist")
}

// TestLibraryGetAlbumList2ByYearRange: fromYear/toYear are inclusive bounds in
// either order; from < to lists oldest first, from > to newest first, and 0 is
// a real bound (the app's fromYear=<now>&toYear=0 means everything, newest first).
func TestLibraryGetAlbumList2ByYearRange(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")

	for _, tc := range []struct {
		name     string
		from, to string
		want     []string
	}{
		{"ascending", "1999", "2001", []string{set.apple.albumId, set.banana.albumId}},
		{"descending", "2003", "2001", []string{set.cherry.albumId, set.banana.albumId}},
		{"toYear zero", "2026", "0", []string{set.cherry.albumId, set.banana.albumId, set.apple.albumId}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := libraryCall(t, nc, "pino", "getAlbumList2",
				libraryParams("type", "byYear", "fromYear", tc.from, "toYear", tc.to, "size", "50"))
			require.NotNil(t, body.AlbumsTwo)
			assert.Equal(t, tc.want, libraryAlbumIds(body.AlbumsTwo.List))
		})
	}
}

// TestLibrarySongCreated: a song carries its created time.
func TestLibrarySongCreated(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")
	body := libraryCall(t, nc, "pino", "getAlbum", libraryParams("id", set.apple.albumId))
	require.NotNil(t, body.Album)
	require.Len(t, body.Album.Tracks, 1)
	song := body.Album.Tracks[0]
	assert.Equal(t, libraryBaseMs, song.CreatedAt.UnixMilli())
}

// TestLibraryGetStarredV1HasAlbumsAndArtists: legacy getStarred lists starred
// albums (as directory entries) and artists like getStarred2.
func TestLibraryGetStarredV1HasAlbumsAndArtists(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	set := seedLibraryAlbumSet(t, db, "/mounted/music/albums")
	seedLibraryAnnotation(t, db, "pino", set.banana.artistId, libraryStarredAtMs(), 0, 0, 0)

	body := libraryCall(t, nc, "pino", "getStarred", nil)
	require.NotNil(t, body.Starred)
	assert.ElementsMatch(t, []string{set.banana.albumId, set.cherry.albumId}, libraryAlbumIds(body.Starred.Albums))
	for _, a := range body.Starred.Albums {
		assert.True(t, a.IsDir)
	}
	require.Len(t, body.Starred.Artists, 1)
	assert.Equal(t, set.banana.artistId, *body.Starred.Artists[0].ID)
}

// ---------------------------------------------------------------------------
// getSongsByPath (Seraph Subsonic extension, contracts/subsonic-
// get-songs-by-path.md)
// ---------------------------------------------------------------------------

// songsByPathParams builds the getSongsByPath parameter map: one repeated
// "path" field per requested path (libraryParams only holds single values).
func songsByPathParams(paths ...string) map[string][]string {
	if len(paths) == 0 {
		return nil
	}
	return map[string][]string{"path": paths}
}

// TestGetSongsByPath covers the Seraph extension getSongsByPath: visible
// space paths come back as TrackChildren carrying the requested path, while
// paths that are outside the caller's folders, foreign (another user's),
// tombstoned or malformed are all silently omitted - omission never
// distinguishes the cases. A duplicate path yields one entry, no path at all
// is error 10, and more than 5000 paths is error 0 "too many paths".
func TestGetSongsByPath(t *testing.T) {
	requireIntegration(t)

	nc, db, _ := startLibraryProvider(t, libraryAccessibleMusic(), albumsFolder)
	root := "/mounted/music/albums"

	live := seedLibraryTrack(t, db, libraryMusicProviderId, root+"/Music/A/01.flac", libraryTrackSeed{
		title: "By Path One", artist: "Mona", album: "Apple", year: 1999,
	})
	gone := seedLibraryTrack(t, db, libraryMusicProviderId, root+"/Music/A/02.flac", libraryTrackSeed{
		title: "By Path Two", artist: "Mona", album: "Apple", year: 1999,
	})
	// Another user's track: on a provider no folder of pino's resolves to.
	seedLibraryTrack(t, db, "physical-lula", "/mounted/lula/Music/B/01.flac", libraryTrackSeed{
		title: "Lula Song", artist: "Lula", album: "Lula", year: 2000,
	})

	// Tombstone the second track: deleted tracks are invisible.
	_, err := db.Collection("tracks").UpdateOne(context.Background(),
		bson.M{"_id": gone.songId},
		bson.M{"$set": bson.M{"deleted": true, "deletedAt": time.Now().UnixMilli()}})
	require.NoError(t, err)

	livePath := "music/albums/Music/A/01.flac"

	t.Run("visible paths resolve and duplicates collapse", func(t *testing.T) {
		body := libraryCall(t, nc, "pino", "getSongsByPath", songsByPathParams(livePath, livePath))
		require.NotNil(t, body.SongsByPath, "getSongsByPath must return a songsByPath payload")
		require.Len(t, body.SongsByPath.List, 1, "a duplicated path must yield exactly one entry")

		song := body.SongsByPath.List[0]
		assert.Equal(t, live.songId.Hex(), libraryTrackId(song))
		assert.Equal(t, livePath, song.Path, "the entry must carry back the requested space path")
	})

	t.Run("invisible, foreign, tombstoned and malformed paths are omitted", func(t *testing.T) {
		body := libraryCall(t, nc, "pino", "getSongsByPath", songsByPathParams(
			livePath,
			"music/Other/x.flac",            // inside the space, outside the caller's folder
			"lula/Music/B/01.flac",          // another user's path
			"music/albums/Music/A/02.flac",  // tombstoned
			"elsewhere/Music/x.flac",        // a provider nobody has a folder on
			"no-slash-here",                 // malformed: no "/"
			"/music/albums/Music/A/01.flac", // malformed: leading "/"
			"music/",                        // malformed: empty path part
			"",                              // malformed: empty
		))
		require.NotNil(t, body.SongsByPath)
		require.Len(t, body.SongsByPath.List, 1,
			"only the visible live path may come back; omission never distinguishes the rest")
		assert.Equal(t, live.songId.Hex(), libraryTrackId(body.SongsByPath.List[0]))
		assert.Equal(t, livePath, body.SongsByPath.List[0].Path)
	})

	t.Run("no matching path is an empty list, not an error", func(t *testing.T) {
		body := libraryCall(t, nc, "pino", "getSongsByPath", songsByPathParams("music/albums/nope.flac"))
		require.NotNil(t, body.SongsByPath, "a request without matches must still report songsByPath")
		assert.NotNil(t, body.SongsByPath.List)
		assert.Empty(t, body.SongsByPath.List)
	})

	t.Run("missing path is error 10", func(t *testing.T) {
		res := subsonicCall(t, nc, "pino", "getSongsByPath", nil)
		require.NotNil(t, res.Error, "a call without any path must fail")
		assert.Equal(t, 10, res.Error.Code)
	})

	t.Run("more than 5000 paths is error 0", func(t *testing.T) {
		paths := make([]string, 0, 5001)
		for i := 0; i < 5001; i++ {
			paths = append(paths, "music/albums/Music/A/"+strconv.Itoa(i)+".flac")
		}
		res := subsonicCall(t, nc, "pino", "getSongsByPath", songsByPathParams(paths...))
		require.NotNil(t, res.Error, "more than 5000 paths must fail")
		assert.Equal(t, 0, res.Error.Code)
		assert.Equal(t, "too many paths", res.Error.Message)
	})
}
