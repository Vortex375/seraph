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

// Cover-art resolve integration tests (tasks.md T043): seraph.music.resolve
// with purpose "cover" resolves a song, album or artist id to one file per
// the CoverImage rule in specs/001-subsonic-music-library/data-model.md -
// the first track with Track.hasPicture, else the CoverImage of the
// directory holding its first track - or reports kind "none". A foreign id
// (not visible to the calling user per the data-model.md visibility rule)
// returns Subsonic error 70 (not found), never 50, so foreign ids can't be
// probed.
//
// These tests are written first (test-first, like T026/T029): against the
// current placeholder handleResolve - which always reports kind "none" -
// they fail red, and must pass unchanged once T048 (music/music/resolve.go)
// lands. The seeded documents go straight into Mongo (Track/CoverImage/
// MusicFolder), following access_integration_test.go's pattern, because the
// resolve tests exercise the resolve contract directly rather than the
// ingest pipeline.
package music_test

import (
	"context"
	"path"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/music/music"
)

// resolveCall sends one seraph.music.resolve request through
// MusicResolveTopic, the way api-gateway does (stream, download,
// getCoverArt), and returns the response.
func resolveCall(t *testing.T, nc *nats.Conn, userId, id, purpose string) *music.MusicResolveResponse {
	t.Helper()

	res := music.MusicResolveResponse{}
	err := messaging.Request(context.Background(), nc, music.MusicResolveTopic,
		messaging.Json(&music.MusicResolveRequest{
			UserId:  userId,
			Id:      id,
			Purpose: purpose,
		}),
		messaging.Json(&res))
	require.NoError(t, err)
	return &res
}

// startResolveProvider brings up the music provider for a resolve test: it
// wipes the read model, runs the test's seeding and registers the cleanup,
// so every resolve test starts from an isolated set regardless of what
// earlier tests left behind. The seeding runs AFTER the provider started -
// unlike startAccessProvider's seed-before-start ordering - which is fine
// for resolve: it resolves the user's folders fresh through Spaces per
// request (access.go's visibleTrackFilter), never from a startup cache.
func startResolveProvider(t *testing.T, accessible map[string][]string, seed func(db *mongo.Database)) (*nats.Conn, *mongo.Database) {
	t.Helper()

	nc, db := startMusicProvider(t, accessible)

	clearMusicData(t, db)
	if seed != nil {
		seed(db)
	}
	t.Cleanup(func() {
		clearMusicData(t, db)
	})

	return nc, db
}

// seedResolveFolder inserts a MusicFolder document directly into Mongo for
// (userId, spaceProviderId, folderPath), with the persisted physical
// resolution matching the static stub's convention:
// "physical-"+spaceProviderId at "/mounted/"+spaceProviderId. The
// visibility rule resolves the folder through Spaces fresh per request
// anyway; the persisted resolution only scopes REMOVE's tombstone sweep.
func seedResolveFolder(t *testing.T, db *mongo.Database, userId, spaceProviderId, folderPath string) bson.ObjectID {
	t.Helper()

	id := bson.NewObjectID()
	_, err := db.Collection("musicFolders").InsertOne(context.Background(), bson.M{
		"_id":                id,
		"userId":             userId,
		"spaceProviderId":    spaceProviderId,
		"path":               folderPath,
		"physicalProviderId": "physical-" + spaceProviderId,
		"physicalPath":       path.Join("/mounted/"+spaceProviderId, folderPath),
		"backfillDone":       true,
		"backfillCursor":     "",
		"rescanRunning":      false,
		"createdAt":          time.Now().UnixMilli(),
	})
	require.NoError(t, err)
	return id
}

// seedResolveTrack inserts a live, tag-clean Track document with the given
// song id (the Track's ObjectID, which IS the Subsonic song id) at
// (providerId, filePath), with hasPicture and the album grouping fields
// set by the caller.
func seedResolveTrack(t *testing.T, db *mongo.Database, id bson.ObjectID, providerId, filePath string, hasPicture bool, albumId string, album, title string, trackNumber int) {
	t.Helper()

	track := music.Track{
		Id:          id,
		ProviderId:  providerId,
		Path:        filePath,
		Dir:         path.Dir(filePath),
		Size:        1234,
		ModTime:     time.Now().UnixMilli(),
		Mime:        "audio/mpeg",
		Suffix:      "mp3",
		Title:       title,
		Artist:      "Resolve Artist",
		Album:       album,
		AlbumArtist: "Resolve Artist",
		AlbumId:     albumId,
		ArtistId:    "ar-0000000000000000000a",
		HasPicture:  hasPicture,
		Track:       trackNumber,
		Search:      title + " resolve artist " + album + " resolve artist",
		CreatedAt:   time.Now().UnixMilli(),
	}
	_, err := db.Collection("tracks").InsertOne(context.Background(), track)
	require.NoError(t, err)
}

// seedResolveCoverImage inserts a CoverImage document for the physical
// directory dir on providerId.
func seedResolveCoverImage(t *testing.T, db *mongo.Database, providerId, dir, imagePath string) {
	t.Helper()

	_, err := db.Collection("coverImages").InsertOne(context.Background(), music.CoverImage{
		Id:         bson.NewObjectID(),
		ProviderId: providerId,
		Dir:        dir,
		Path:       imagePath,
	})
	require.NoError(t, err)
}

// TestResolveCoverTrackWithEmbeddedPicture covers: a song id of a visible
// track with hasPicture=true resolves to kind "file" at the track's own
// PHYSICAL path - the stub resolves pino's "music" space to
// "physical-music" at "/mounted/music", so a Space path in the response
// would be wrong.
func TestResolveCoverTrackWithEmbeddedPicture(t *testing.T) {
	requireIntegration(t)

	physicalPath := "/mounted/music/albums/with-art/song.mp3"

	nc, db := startResolveProvider(t, map[string][]string{"pino": {"music"}}, func(db *mongo.Database) {
		seedResolveFolder(t, db, "pino", "music", "/albums")
		seedResolveTrack(t, db, bson.NewObjectID(), "physical-music", physicalPath,
			true, "al-000000000000000000a1", "With Art Album", "Song With Picture", 1)
	})

	// Find the seeded track's song id (its 24-hex ObjectID hex is the
	// Subsonic song id) for the request.
	var track music.Track
	require.NoError(t, db.Collection("tracks").FindOne(context.Background(), bson.M{}).Decode(&track))

	res := resolveCall(t, nc, "pino", track.Id.Hex(), music.MusicResolvePurposeCover)

	require.Nil(t, res.Error)
	require.Equal(t, music.MusicResolveKindFile, res.Kind)
	require.Equal(t, "physical-music", res.ProviderId)
	require.Equal(t, physicalPath, res.Path)
}

// TestResolveCoverAlbumUsesFolderImageWhenNoEmbeddedArt covers: an album
// whose tracks carry no embedded art resolves to kind "file" with the
// CoverImage's path - the folder image of the directory holding the album's
// FIRST track (by track number), even though a later track's directory has
// a CoverImage of its own.
func TestResolveCoverAlbumUsesFolderImageWhenNoEmbeddedArt(t *testing.T) {
	requireIntegration(t)

	albumId := "al-000000000000000000b2"
	firstDir := "/mounted/music/albums/resolve-album/disc-1"
	secondDir := "/mounted/music/albums/resolve-album/disc-2"
	imagePath := firstDir + "/cover.jpg"

	nc, _ := startResolveProvider(t, map[string][]string{"pino": {"music"}}, func(db *mongo.Database) {
		seedResolveFolder(t, db, "pino", "music", "/albums")
		// First track (by track number): no embedded art, its directory
		// carries the folder image.
		seedResolveTrack(t, db, bson.NewObjectID(), "physical-music", firstDir+"/track1.mp3",
			false, albumId, "Folder Album", "Track One", 1)
		// Later track: no embedded art either, but its directory has a
		// CoverImage that must NOT win - the album's cover is the folder
		// image of the directory holding its FIRST track.
		seedResolveTrack(t, db, bson.NewObjectID(), "physical-music", secondDir+"/track2.mp3",
			false, albumId, "Folder Album", "Track Two", 2)
		seedResolveCoverImage(t, db, "physical-music", firstDir, imagePath)
		seedResolveCoverImage(t, db, "physical-music", secondDir, secondDir+"/cover.jpg")
	})

	res := resolveCall(t, nc, "pino", albumId, music.MusicResolvePurposeCover)

	require.Nil(t, res.Error)
	require.Equal(t, music.MusicResolveKindFile, res.Kind)
	require.Equal(t, "physical-music", res.ProviderId)
	require.Equal(t, imagePath, res.Path)
}

// TestResolveCoverNoneWhenNoArtOfAnyKind covers: an item with no embedded
// art and no folder image resolves to kind "none" with an empty
// providerId/path - for both the song id and the album id.
func TestResolveCoverNoneWhenNoArtOfAnyKind(t *testing.T) {
	requireIntegration(t)

	albumId := "al-000000000000000000c3"

	nc, db := startResolveProvider(t, map[string][]string{"pino": {"music"}}, func(db *mongo.Database) {
		seedResolveFolder(t, db, "pino", "music", "/albums")
		seedResolveTrack(t, db, bson.NewObjectID(), "physical-music", "/mounted/music/albums/plain/song.mp3",
			false, albumId, "Plain Album", "Plain Song", 1)
	})

	var track music.Track
	require.NoError(t, db.Collection("tracks").FindOne(context.Background(), bson.M{}).Decode(&track))

	for _, id := range []string{track.Id.Hex(), albumId} {
		res := resolveCall(t, nc, "pino", id, music.MusicResolvePurposeCover)

		require.Nil(t, res.Error)
		require.Equal(t, music.MusicResolveKindNone, res.Kind)
		require.Empty(t, res.ProviderId)
		require.Empty(t, res.Path)
	}
}

// TestResolveCoverForeignIdIsNotFound covers: an id not visible to the
// calling user - here, a track living under ANOTHER user's Music Folder -
// returns Subsonic error 70 (not found), never 50, so foreign ids can't be
// probed; an id that never existed gets the same error 70, indistinguishable
// from the foreign one.
func TestResolveCoverForeignIdIsNotFound(t *testing.T) {
	requireIntegration(t)

	foreignPath := "/mounted/other/secret/song.mp3"
	var foreignId bson.ObjectID

	nc, _ := startResolveProvider(t, map[string][]string{"pino": {"music"}}, func(db *mongo.Database) {
		// pino's own folder - the calling user's visible world.
		seedResolveFolder(t, db, "pino", "music", "/albums")
		// Another user's folder and their track: not visible to pino.
		seedResolveFolder(t, db, "other", "other", "/secret")
		foreignId = bson.NewObjectID()
		seedResolveTrack(t, db, foreignId, "physical-other", foreignPath,
			true, "al-000000000000000000d4", "Secret Album", "Secret Song", 1)
	})

	// The other user's song id, resolved by pino: error 70, never 50.
	res := resolveCall(t, nc, "pino", foreignId.Hex(), music.MusicResolvePurposeCover)
	require.NotNil(t, res.Error)
	require.Equal(t, 70, res.Error.Code)

	// An id that never existed: the same error 70, so the two are
	// indistinguishable.
	res = resolveCall(t, nc, "pino", "ffffffffffffffffffffffff", music.MusicResolvePurposeCover)
	require.NotNil(t, res.Error)
	require.Equal(t, 70, res.Error.Code)
}

// The tests below extend T043 with the cases the cover-art tests do not
// cover (added by the T048 implementor, written red-first against the
// placeholder like the rest of this file): purpose "audio" on a visible
// track, cover resolution of an "ar-" artist id via its first album, and
// the malformed-id / unknown-purpose error surface.

// requireResolveNotFound asserts the response is the plain "not found or
// not visible" error of the resolve contract: Subsonic error 70 - never 50,
// which would confirm the id exists - with no file reported.
func requireResolveNotFound(t *testing.T, res *music.MusicResolveResponse) {
	t.Helper()

	require.NotNil(t, res.Error, "expected a resolve error, got kind %q", res.Kind)
	require.Equal(t, 70, res.Error.Code,
		"expected error 70 (not found / not visible, never 50), got code %d", res.Error.Code)
	require.Empty(t, res.ProviderId, "an error response must carry no providerId")
	require.Empty(t, res.Path, "an error response must carry no path")
	require.Equal(t, music.MusicResolveKindNone, res.Kind,
		"an error response must carry no file")
}

// seedResolveCustomTrack inserts a Track document with full control over
// the fields the resolver selects on. The seedResolveTrack above fixes the
// ArtistId and leaves Year/Disc at their zero values, which the
// artist-cover tests need to vary.
type resolveCustomTrackSeed struct {
	id         bson.ObjectID
	providerId string
	filePath   string
	mime       string
	size       int64
	modTime    int64
	hasPicture bool
	albumId    string
	artistId   string
	year       int
	disc       int
	track      int
}

func seedResolveCustomTrack(t *testing.T, db *mongo.Database, s resolveCustomTrackSeed) {
	t.Helper()

	_, err := db.Collection("tracks").InsertOne(context.Background(), bson.M{
		"_id":        s.id,
		"providerId": s.providerId,
		"path":       s.filePath,
		"dir":        path.Dir(s.filePath),
		"size":       s.size,
		"modTime":    s.modTime,
		"mime":       s.mime,
		"suffix":     "mp3",
		"title":      s.id.Hex(),
		"hasPicture": s.hasPicture,
		"albumId":    s.albumId,
		"artistId":   s.artistId,
		"year":       s.year,
		"disc":       s.disc,
		"track":      s.track,
		"createdAt":  s.modTime,
	})
	require.NoError(t, err)
}

// TestResolveAudioReturnsVisibleTrackFile covers purpose "audio" on a
// visible track: the response names the track's PHYSICAL file with its
// mime, size and modTime (contracts/music-nats.md: the gateway opens the
// file through the File Provider and serves it).
func TestResolveAudioReturnsVisibleTrackFile(t *testing.T) {
	requireIntegration(t)

	songId := bson.NewObjectID()
	physicalPath := "/mounted/music/albums/audio/song.flac"
	const modTime = int64(1700000000000)
	const size = int64(4321)

	nc, _ := startResolveProvider(t, map[string][]string{"pino": {"music"}}, func(db *mongo.Database) {
		seedResolveFolder(t, db, "pino", "music", "/albums")
		seedResolveCustomTrack(t, db, resolveCustomTrackSeed{
			id:         songId,
			providerId: "physical-music",
			filePath:   physicalPath,
			mime:       "audio/flac",
			size:       size,
			modTime:    modTime,
			albumId:    "al-000000000000000000e5",
			artistId:   "ar-000000000000000000f5",
			year:       2020,
			disc:       1,
			track:      1,
		})
	})

	res := resolveCall(t, nc, "pino", songId.Hex(), music.MusicResolvePurposeAudio)

	require.Nil(t, res.Error, "audio resolve must succeed, got %+v", res.Error)
	require.Equal(t, music.MusicResolveKindFile, res.Kind)
	require.Equal(t, "physical-music", res.ProviderId)
	require.Equal(t, physicalPath, res.Path)
	require.Equal(t, "audio/flac", res.Mime)
	require.Equal(t, size, res.Size)
	require.Equal(t, modTime, res.ModTime)
}

// TestResolveAudioForeignOrUnknownIdIsNotFound covers purpose "audio" on
// ids that are not visible or never existed: a foreign user's song id, a
// song id that never existed, an album id (audio resolves songs only) and
// a tombstoned track - all plain error 70, the foreign one
// indistinguishable from the missing one.
func TestResolveAudioForeignOrUnknownIdIsNotFound(t *testing.T) {
	requireIntegration(t)

	var foreignId, deadId bson.ObjectID

	nc, _ := startResolveProvider(t, map[string][]string{"pino": {"music"}}, func(db *mongo.Database) {
		seedResolveFolder(t, db, "pino", "music", "/albums")
		// Another user's folder and their track: not visible to pino.
		seedResolveFolder(t, db, "other", "other", "/secret")
		foreignId = bson.NewObjectID()
		seedResolveCustomTrack(t, db, resolveCustomTrackSeed{
			id:         foreignId,
			providerId: "physical-other",
			filePath:   "/mounted/other/secret/song.mp3",
			mime:       "audio/mpeg",
			size:       1,
			modTime:    1700000000000,
			albumId:    "al-000000000000000000a6",
			artistId:   "ar-000000000000000000b6",
		})
		// A tombstoned track under pino's own folder: deleted tracks are
		// never visible (data-model Visibility rule).
		deadId = bson.NewObjectID()
		_, err := db.Collection("tracks").InsertOne(context.Background(), bson.M{
			"_id":        deadId,
			"providerId": "physical-music",
			"path":       "/mounted/music/albums/dead/song.mp3",
			"dir":        "/mounted/music/albums/dead",
			"size":       1,
			"modTime":    1700000000000,
			"mime":       "audio/mpeg",
			"deleted":    true,
			"deletedAt":  time.Now().UnixMilli(),
		})
		require.NoError(t, err)
	})

	// The album id of pino's world is not a song: audio resolves songs only.
	requireResolveNotFound(t, resolveCall(t, nc, "pino", "al-000000000000000000e5", music.MusicResolvePurposeAudio))

	// A tombstoned track under the caller's own folder: plain 70.
	requireResolveNotFound(t, resolveCall(t, nc, "pino", deadId.Hex(), music.MusicResolvePurposeAudio))

	// A foreign song id: plain 70 ...
	foreign := resolveCall(t, nc, "pino", foreignId.Hex(), music.MusicResolvePurposeAudio)
	requireResolveNotFound(t, foreign)

	// ... indistinguishable from a song id that never existed.
	missing := resolveCall(t, nc, "pino", "ffffffffffffffffffffffff", music.MusicResolvePurposeAudio)
	requireResolveNotFound(t, missing)
	require.Equal(t, foreign.Error.Code, missing.Error.Code,
		"a foreign id and a missing id must not be distinguishable")
}

// TestResolveCoverArtistUsesFirstAlbumCover covers the "ar-" artist id:
// the cover is the FIRST album's cover (lowest year among the artist's
// visible albums, ties broken by albumId - data-model Derived views:
// "Artist: coverArt = artistId (first album's cover)"), NOT the newest
// album that happens to carry embedded art.
func TestResolveCoverArtistUsesFirstAlbumCover(t *testing.T) {
	requireIntegration(t)

	nc, _ := startResolveProvider(t, map[string][]string{"pino": {"music"}}, func(db *mongo.Database) {
		seedResolveFolder(t, db, "pino", "music", "/albums")
		// The artist's FIRST album (year 2010): no embedded art, no folder
		// image - the artist cover is therefore kind "none".
		seedResolveCustomTrack(t, db, resolveCustomTrackSeed{
			id:         bson.NewObjectID(),
			providerId: "physical-music",
			filePath:   "/mounted/music/albums/older/01.mp3",
			mime:       "audio/mpeg",
			size:       1,
			modTime:    1700000000000,
			albumId:    "al-000000000000000000c7",
			artistId:   "ar-000000000000000000d7",
			year:       2010,
			disc:       1,
			track:      1,
		})
		// The artist's LATER album (year 2020) carries embedded art, but
		// it is not the first album and must not provide the cover.
		seedResolveCustomTrack(t, db, resolveCustomTrackSeed{
			id:         bson.NewObjectID(),
			providerId: "physical-music",
			filePath:   "/mounted/music/albums/later/01.mp3",
			mime:       "audio/flac",
			size:       1,
			modTime:    1700000000000,
			hasPicture: true,
			albumId:    "al-000000000000000000e7",
			artistId:   "ar-000000000000000000d7",
			year:       2020,
			disc:       1,
			track:      1,
		})
	})

	res := resolveCall(t, nc, "pino", "ar-000000000000000000d7", music.MusicResolvePurposeCover)

	require.Nil(t, res.Error, "artist cover resolve must succeed, got %+v", res.Error)
	require.Equal(t, music.MusicResolveKindNone, res.Kind,
		"the artist cover follows the first album (lowest year), which has no art")
	require.Empty(t, res.ProviderId)
	require.Empty(t, res.Path)
}

// TestResolveCoverArtistFirstAlbumFolderImage: when the artist's first
// album has no embedded art but a folder image in its first track's
// directory, the artist cover is that image (mime inferred from the
// extension - CoverImage stores no mime).
func TestResolveCoverArtistFirstAlbumFolderImage(t *testing.T) {
	requireIntegration(t)

	artistDir := "/mounted/music/albums/solo"
	imagePath := artistDir + "/cover.webp"

	nc, _ := startResolveProvider(t, map[string][]string{"pino": {"music"}}, func(db *mongo.Database) {
		seedResolveFolder(t, db, "pino", "music", "/albums")
		seedResolveCustomTrack(t, db, resolveCustomTrackSeed{
			id:         bson.NewObjectID(),
			providerId: "physical-music",
			filePath:   artistDir + "/01.mp3",
			mime:       "audio/mpeg",
			size:       1,
			modTime:    1700000000000,
			albumId:    "al-000000000000000000f8",
			artistId:   "ar-000000000000000000a8",
			year:       2005,
			disc:       1,
			track:      1,
		})
		seedResolveCoverImage(t, db, "physical-music", artistDir, imagePath)
	})

	res := resolveCall(t, nc, "pino", "ar-000000000000000000a8", music.MusicResolvePurposeCover)

	require.Nil(t, res.Error, "artist cover resolve must succeed, got %+v", res.Error)
	require.Equal(t, music.MusicResolveKindFile, res.Kind)
	require.Equal(t, "physical-music", res.ProviderId)
	require.Equal(t, imagePath, res.Path)
	require.Equal(t, "image/webp", res.Mime)
}

// TestResolveMalformedIdsAndUnknownPurposeAreNotFound: malformed ids,
// directory ids and purpose values other than "audio"/"cover" are plain
// error 70 - never an internal error (the contract defines only 70;
// probing resistance is the priority).
func TestResolveMalformedIdsAndUnknownPurposeAreNotFound(t *testing.T) {
	requireIntegration(t)

	nc, _ := startResolveProvider(t, map[string][]string{"pino": {"music"}}, func(db *mongo.Database) {
		seedResolveFolder(t, db, "pino", "music", "/albums")
	})

	for _, id := range []string{
		"not-an-id",                   // not an id at all
		"al-xyz",                      // bad album prefix hex
		"ar-0000",                     // too short
		"al-0000000000",               // 10 hex, an album id needs 20
		bson.NewObjectID().Hex()[:23], // 23 hex, a song id needs 24
		"d:whatever",                  // directory ids are not resolvable
	} {
		for _, purpose := range []string{music.MusicResolvePurposeAudio, music.MusicResolvePurposeCover} {
			requireResolveNotFound(t, resolveCall(t, nc, "pino", id, purpose))
		}
	}

	// A bogus purpose is also a plain 70.
	requireResolveNotFound(t, resolveCall(t, nc, "pino", bson.NewObjectID().Hex(), "video"))
}
