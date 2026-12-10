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
