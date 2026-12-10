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

// Ingest integration tests (T026): FileChanged events inside a Music Folder
// become Tracks carrying the tags the fake audio-metadata responder returns.
// These tests are written first and must fail until the ingest consumer
// (T033) exists; the Music Folders they need are seeded directly into Mongo
// because folder CRUD (T031) is not implemented yet either.
package music_test

import (
	"context"
	"fmt"
	"path"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"umbasa.net/seraph/audio-metadata/audiometadata"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/music/music"
)

// publishFileChanged publishes a FileChangedEvent for (providerId, filePath)
// on the durable file-change stream the music service consumes, exactly as
// file-indexer does in production.
func publishFileChanged(t *testing.T, nc *nats.Conn, providerId, filePath, change string, size int64, modTime int64, mime string) {
	t.Helper()
	publishFileChangedFull(t, nc, providerId, filePath, change, size, modTime, mime, false)
}

func publishFileChangedFull(t *testing.T, nc *nats.Conn, providerId, filePath, change string, size int64, modTime int64, mime string, isDir bool) {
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
		IsDir:      isDir,
	}
	data, err := ev.Marshal()
	require.NoError(t, err)

	topic := fmt.Sprintf(events.FileChangedTopicPattern, ev.FileID)
	require.NoError(t, nc.Publish(topic, data))
	require.NoError(t, nc.Flush())
}

// tagsKey builds the map key fakeAudioTags looks up: providerId + "/" + path.
func tagsKey(providerId, filePath string) string {
	return providerId + "/" + filePath
}

func findTrack(t *testing.T, db *mongo.Database, providerId, filePath string) *music.Track {
	t.Helper()
	var track music.Track
	err := db.Collection("tracks").FindOne(context.Background(), bson.M{
		"providerId": providerId,
		"path":       filePath,
	}).Decode(&track)
	if err == mongo.ErrNoDocuments {
		return nil
	}
	require.NoError(t, err)
	return &track
}

// waitForTrack polls until a tracks document appears for (providerId, path)
// or the deadline passes. Ingestion is asynchronous (durable JetStream
// consumer, background goroutines), so tests wait rather than assert
// immediately after publish.
func waitForTrack(t *testing.T, db *mongo.Database, providerId, filePath string) *music.Track {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if track := findTrack(t, db, providerId, filePath); track != nil {
			return track
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("track for %s/%s did not appear within the deadline", providerId, filePath)
	return nil
}

// waitForCondition polls cond until it returns true or the deadline passes,
// failing the test otherwise. Used for negative assertions and for waiting on
// state changes that aren't "a document exists".
func waitForCondition(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal(msg)
}

func findCoverImage(t *testing.T, db *mongo.Database, providerId, dir string) *music.CoverImage {
	t.Helper()
	var cover music.CoverImage
	err := db.Collection("coverImages").FindOne(context.Background(), bson.M{
		"providerId": providerId,
		"dir":        dir,
	}).Decode(&cover)
	if err == mongo.ErrNoDocuments {
		return nil
	}
	require.NoError(t, err)
	return &cover
}

func clearMusicData(t *testing.T, db *mongo.Database) {
	t.Helper()
	for _, name := range []string{"musicFolders", "tracks", "coverImages"} {
		_, err := db.Collection(name).DeleteMany(context.Background(), bson.M{})
		require.NoError(t, err)
	}
}

type musicFolderSeed struct {
	userId          string
	spaceProviderId string
	path            string
}

// startIngestProvider brings up the music provider for an ingest test: it
// clears the read model, seeds the given Music Folders directly into Mongo
// (folder CRUD is not implemented yet), installs the stub Space resolver and
// only then starts the provider, so the startup prefix-cache refresh resolves
// the seeded folders. The physical prefix follows the stub resolver's
// convention: "physical-"+spaceProviderId at "/mounted/"+spaceProviderId.
func startIngestProvider(t *testing.T, accessible map[string][]string, folders ...musicFolderSeed) (*nats.Conn, *mongo.Database) {
	t.Helper()

	provider, nc, db := getMusicProvider(t)

	clearMusicData(t, db)
	for _, f := range folders {
		spaceRoot := "/mounted/" + f.spaceProviderId
		_, err := db.Collection("musicFolders").InsertOne(context.Background(), bson.M{
			"userId":             f.userId,
			"spaceProviderId":    f.spaceProviderId,
			"path":               f.path,
			"physicalProviderId": "physical-" + f.spaceProviderId,
			"physicalPath":       path.Join(spaceRoot, f.path),
			"backfillDone":       true,
			"backfillCursor":     "",
			"rescanRunning":      false,
			"createdAt":          time.Now().UnixMilli(),
		})
		require.NoError(t, err)
	}

	subscribeSpaceResolve(t, nc, accessible)

	require.NoError(t, provider.Start())
	t.Cleanup(func() {
		provider.Stop()
		nc.Close()
	})

	return nc, db
}

// albumsFolder is the Music Folder almost every test below runs against:
// pino's "/albums" in the "music" space, resolving to
// physical-music at /mounted/music/albums per the stub resolver.
var albumsFolder = musicFolderSeed{
	userId:          "pino",
	spaceProviderId: "music",
	path:            "/albums",
}

func accessibleMusic() map[string][]string {
	return map[string][]string{"pino": {"music"}}
}

// TestIngestCreatedAudioEventBecomesTrack covers: a "created" event for an
// audio file inside a Music Folder becomes a Track carrying the tags the
// fake audio-metadata responder returns, at its physical location.
func TestIngestCreatedAudioEventBecomesTrack(t *testing.T) {
	requireIntegration(t)

	physicalPath := "/mounted/music/albums/song.mp3"

	nc, db := startIngestProvider(t, accessibleMusic(), albumsFolder)
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		tagsKey("physical-music", physicalPath): {
			Title:               "Track One",
			Artist:              "Some Artist",
			Album:               "Some Album",
			AlbumArtist:         "Some Album Artist",
			Genre:               "Electronic",
			Year:                2001,
			TrackNumber:         3,
			DiscNumber:          1,
			DurationMs:          245000,
			HasPicture:          true,
			BitRateKbps:         320,
			SampleRateHz:        44100,
			Channels:            2,
			MusicBrainzTrackID:  "mb-track-1",
			MusicBrainzAlbumID:  "mb-album-1",
			MusicBrainzArtistID: "mb-artist-1",
		},
	})

	size := int64(4711)
	modTime := time.Now().Unix()
	publishFileChanged(t, nc, "physical-music", physicalPath, events.FileChangedEventCreated, size, modTime, "audio/mpeg")

	track := waitForTrack(t, db, "physical-music", physicalPath)

	assert.Equal(t, "physical-music", track.ProviderId)
	assert.Equal(t, physicalPath, track.Path)
	assert.Equal(t, "/mounted/music/albums", track.Dir)
	assert.Equal(t, size, track.Size)
	assert.Equal(t, "audio/mpeg", track.Mime)
	assert.Equal(t, "mp3", track.Suffix)

	// the tags from the fake responder land on the track verbatim
	assert.Equal(t, "Track One", track.Title)
	assert.Equal(t, "Some Artist", track.Artist)
	assert.Equal(t, "Some Album", track.Album)
	assert.Equal(t, "Some Album Artist", track.AlbumArtist)
	assert.Equal(t, "Electronic", track.Genre)
	assert.Equal(t, 2001, track.Year)
	assert.Equal(t, 3, track.Track)
	assert.Equal(t, 1, track.Disc)
	assert.Equal(t, int64(245000), track.DurationMs)
	assert.Equal(t, 320, track.BitRateKbps)
	assert.Equal(t, 44100, track.SampleRateHz)
	assert.Equal(t, 2, track.Channels)
	assert.True(t, track.HasPicture)
	assert.Equal(t, "mb-track-1", track.MbTrackId)
	assert.Equal(t, "mb-album-1", track.MbAlbumId)
	assert.Equal(t, "mb-artist-1", track.MbArtistId)

	// derived fields exist and the track is live
	assert.NotEqual(t, "", track.AlbumId)
	assert.NotEqual(t, "", track.ArtistId)
	assert.NotEqual(t, "", track.Fingerprint)
	assert.NotEqual(t, "", track.Search)
	assert.Greater(t, track.CreatedAt, int64(0))
	assert.Equal(t, "", track.TagError)
	assert.False(t, track.Deleted)
}

// TestIngestEventOutsideEveryFolderIsIgnored covers cheap rejection: an
// event for a path outside every Music Folder produces no Track, and neither
// does a sibling path that merely shares a string prefix with a configured
// folder ("/albums2" vs "/albums", or a different provider entirely).
func TestIngestEventOutsideEveryFolderIsIgnored(t *testing.T) {
	requireIntegration(t)

	nc, db := startIngestProvider(t, accessibleMusic(), albumsFolder)
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{})

	outsidePath := "/mounted/music/elsewhere/song.mp3"
	siblingPath := "/mounted/music/albums2/song.mp3"
	otherProviderPath := "/mounted/other/albums/song.mp3"
	insidePath := "/mounted/music/albums/inside.mp3"

	data := int64(100)
	publishFileChanged(t, nc, "physical-music", outsidePath, events.FileChangedEventCreated, data, time.Now().Unix(), "audio/mpeg")
	publishFileChanged(t, nc, "physical-music", siblingPath, events.FileChangedEventCreated, data, time.Now().Unix(), "audio/mpeg")
	publishFileChanged(t, nc, "physical-other", otherProviderPath, events.FileChangedEventCreated, data, time.Now().Unix(), "audio/mpeg")

	// an in-folder file published last: once it lands, the prior events have
	// already been processed (or correctly ignored) by the consumer
	publishFileChanged(t, nc, "physical-music", insidePath, events.FileChangedEventCreated, data, time.Now().Unix(), "audio/mpeg")

	waitForTrack(t, db, "physical-music", insidePath)

	assert.Nil(t, findTrack(t, db, "physical-music", outsidePath))
	assert.Nil(t, findTrack(t, db, "physical-music", siblingPath))
	assert.Nil(t, findTrack(t, db, "physical-other", otherProviderPath))
}

// TestIngestDotfileAndDirectoryEventsAreIgnored covers: dotfiles (a
// .DS_Store, an editor lock file, an upload staging file) and directory
// entries produce no Track on any of the created/changed/deleted branches,
// while a real in-folder audio file keeps ingesting exactly as before.
func TestIngestDotfileAndDirectoryEventsAreIgnored(t *testing.T) {
	requireIntegration(t)

	nc, db := startIngestProvider(t, accessibleMusic(), albumsFolder)
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{})

	dotfileCreated := "/mounted/music/albums/.DS_Store"
	dotfileChanged := "/mounted/music/albums/.song.mp3.swp"
	dotfileDeleted := "/mounted/music/albums/.gone.mp3.part"
	dirPath := "/mounted/music/albums/subdir"
	insidePath := "/mounted/music/albums/beach.mp3"

	data := int64(100)
	publishFileChanged(t, nc, "physical-music", dotfileCreated, events.FileChangedEventCreated, data, time.Now().Unix(), "application/octet-stream")
	publishFileChanged(t, nc, "physical-music", dotfileChanged, events.FileChangedEventChanged, data, time.Now().Unix(), "audio/mpeg")
	publishFileChanged(t, nc, "physical-music", dotfileDeleted, events.FileChangedEventDeleted, 0, 0, "")
	publishFileChangedFull(t, nc, "physical-music", dirPath, events.FileChangedEventCreated, 0, time.Now().Unix(), "", true)

	// a real in-folder file published last, so once it lands we know the
	// ignored events above have already been processed (or correctly ignored)
	publishFileChanged(t, nc, "physical-music", insidePath, events.FileChangedEventCreated, data, time.Now().Unix(), "audio/mpeg")

	waitForTrack(t, db, "physical-music", insidePath)

	assert.Nil(t, findTrack(t, db, "physical-music", dotfileCreated))
	assert.Nil(t, findTrack(t, db, "physical-music", dotfileChanged))
	assert.Nil(t, findTrack(t, db, "physical-music", dotfileDeleted))
	assert.Nil(t, findTrack(t, db, "physical-music", dirPath))

	track := findTrack(t, db, "physical-music", insidePath)
	require.NotNil(t, track)
	assert.False(t, track.Deleted)
}

// TestIngestChangedEventRetagsAndKeepsId covers: a "changed" event for a
// path that already has a Track re-reads the tags and updates them in place -
// the same document, the same stable Subsonic song id (_id), new tag values.
func TestIngestChangedEventRetagsAndKeepsId(t *testing.T) {
	requireIntegration(t)

	physicalPath := "/mounted/music/albums/song.mp3"

	nc, db := startIngestProvider(t, accessibleMusic(), albumsFolder)
	tags := map[string]audiometadata.TagsResponse{
		tagsKey("physical-music", physicalPath): {
			Title:      "Old Title",
			Artist:     "Old Artist",
			Album:      "Old Album",
			DurationMs: 100000,
		},
	}
	fakeAudioTags(t, nc, tags)

	publishFileChanged(t, nc, "physical-music", physicalPath, events.FileChangedEventCreated, int64(100), time.Now().Unix(), "audio/mpeg")

	first := waitForTrack(t, db, "physical-music", physicalPath)
	require.Equal(t, "Old Title", first.Title)
	firstId := first.Id

	// the file was edited: re-tagging must pick up the new values
	tags[tagsKey("physical-music", physicalPath)] = audiometadata.TagsResponse{
		Title:      "New Title",
		Artist:     "New Artist",
		Album:      "New Album",
		DurationMs: 200000,
	}
	publishFileChanged(t, nc, "physical-music", physicalPath, events.FileChangedEventChanged, int64(150), time.Now().Unix(), "audio/mpeg")

	waitForCondition(t, func() bool {
		track := findTrack(t, db, "physical-music", physicalPath)
		return track != nil && track.Title == "New Title"
	}, "the changed event never re-tagged the track")

	second := findTrack(t, db, "physical-music", physicalPath)
	require.NotNil(t, second)
	assert.Equal(t, firstId, second.Id, "a changed event must keep the same _id (stable Subsonic song id)")
	assert.Equal(t, "New Artist", second.Artist)
	assert.Equal(t, "New Album", second.Album)
	assert.Equal(t, int64(200000), second.DurationMs)
	assert.Equal(t, int64(150), second.Size)

	count, err := db.Collection("tracks").CountDocuments(context.Background(), bson.M{
		"providerId": "physical-music",
		"path":       physicalPath,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), count, "a changed event must update in place, not create a second track")
}

// TestIngestDeletedEventTombstonesTrack covers: a "deleted" event does not
// remove the document but flags it as a tombstone (Track.deleted) with the
// deletion time (Track.deletedAt).
func TestIngestDeletedEventTombstonesTrack(t *testing.T) {
	requireIntegration(t)

	physicalPath := "/mounted/music/albums/song.mp3"

	nc, db := startIngestProvider(t, accessibleMusic(), albumsFolder)
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		tagsKey("physical-music", physicalPath): {
			Title:  "Gone Soon",
			Artist: "Some Artist",
			Album:  "Some Album",
		},
	})

	publishFileChanged(t, nc, "physical-music", physicalPath, events.FileChangedEventCreated, int64(100), time.Now().Unix(), "audio/mpeg")

	track := waitForTrack(t, db, "physical-music", physicalPath)
	assert.False(t, track.Deleted)
	assert.Equal(t, int64(0), track.DeletedAt)

	publishFileChanged(t, nc, "physical-music", physicalPath, events.FileChangedEventDeleted, 0, 0, "")

	waitForCondition(t, func() bool {
		track := findTrack(t, db, "physical-music", physicalPath)
		return track != nil && track.Deleted && track.DeletedAt > 0
	}, "the deleted event never tombstoned the track")

	track = findTrack(t, db, "physical-music", physicalPath)
	require.NotNil(t, track)
	assert.True(t, track.Deleted)
	assert.Greater(t, track.DeletedAt, int64(0))
}

// TestIngestUnreadableFileSetsTagErrorWithoutStalling covers: when
// audio-metadata cannot read a file, the track is stored with a non-empty
// TagError (hidden from every listing) and the consumer keeps processing
// later events - one bad file never stalls the rest of the library.
func TestIngestUnreadableFileSetsTagErrorWithoutStalling(t *testing.T) {
	requireIntegration(t)

	badPath := "/mounted/music/albums/broken.mp3"
	goodPath := "/mounted/music/albums/working.mp3"

	nc, db := startIngestProvider(t, accessibleMusic(), albumsFolder)
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		tagsKey("physical-music", badPath): {
			Error:      "permission denied",
			ErrorClass: audiometadata.ErrorClassUnreadable,
		},
		tagsKey("physical-music", goodPath): {
			Title:  "Working",
			Artist: "Some Artist",
			Album:  "Some Album",
		},
	})

	// the bad file is published first, so if it stalls the consumer the good
	// file behind it never ingests
	publishFileChanged(t, nc, "physical-music", badPath, events.FileChangedEventCreated, int64(100), time.Now().Unix(), "audio/mpeg")
	publishFileChanged(t, nc, "physical-music", goodPath, events.FileChangedEventCreated, int64(200), time.Now().Unix(), "audio/mpeg")

	// the good file must ingest regardless of the unreadable one
	good := waitForTrack(t, db, "physical-music", goodPath)
	assert.Equal(t, "Working", good.Title)
	assert.Equal(t, "", good.TagError)

	// the unreadable file is stored too, marked with the tagError reason -
	// it must not be silently dropped either
	waitForCondition(t, func() bool {
		track := findTrack(t, db, "physical-music", badPath)
		return track != nil && track.TagError != ""
	}, "the unreadable file never got a tagError")

	bad := findTrack(t, db, "physical-music", badPath)
	require.NotNil(t, bad)
	assert.NotEqual(t, "", bad.TagError)
	assert.False(t, bad.Deleted)
}

// TestIngestNonAudioIgnoredExceptCoverImage covers: a non-audio file produces
// no Track, except folder images matching cover|folder|front.(jpg|jpeg|png|webp)
// (case-insensitive), which upsert a CoverImage - one per directory, the
// first in name order.
func TestIngestNonAudioIgnoredExceptCoverImage(t *testing.T) {
	requireIntegration(t)

	coversFolder := musicFolderSeed{
		userId:          "pino",
		spaceProviderId: "music",
		path:            "/covers",
	}

	nc, db := startIngestProvider(t, accessibleMusic(), albumsFolder, coversFolder)
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{})

	albumsDir := "/mounted/music/albums"
	coversDir := "/mounted/music/covers"

	notesPath := albumsDir + "/lin notes.txt"
	coverPath := albumsDir + "/cover.jpg"
	// a second candidate in the same directory: the CoverImage for the
	// directory must be the first one in name order ("cover" < "front")
	frontPath := albumsDir + "/front.png"
	// case-insensitive match: FRONT.JPG counts as front.jpg
	upperCoverPath := coversDir + "/FRONT.JPG"
	otherPath := coversDir + "/readme.txt"

	data := int64(100)
	publishFileChanged(t, nc, "physical-music", notesPath, events.FileChangedEventCreated, data, time.Now().Unix(), "text/plain")
	publishFileChanged(t, nc, "physical-music", otherPath, events.FileChangedEventCreated, data, time.Now().Unix(), "text/plain")
	publishFileChanged(t, nc, "physical-music", coverPath, events.FileChangedEventCreated, data, time.Now().Unix(), "image/jpeg")
	publishFileChanged(t, nc, "physical-music", frontPath, events.FileChangedEventCreated, data, time.Now().Unix(), "image/png")
	publishFileChanged(t, nc, "physical-music", upperCoverPath, events.FileChangedEventCreated, data, time.Now().Unix(), "image/jpeg")

	// wait for the case-insensitive cover to land, so all events published
	// above have been processed by now
	waitForCondition(t, func() bool {
		return findCoverImage(t, db, "physical-music", coversDir) != nil
	}, "FRONT.JPG never became a CoverImage")

	// one CoverImage per directory, the first in name order
	albumsCover := findCoverImage(t, db, "physical-music", albumsDir)
	require.NotNil(t, albumsCover)
	assert.Equal(t, coverPath, albumsCover.Path, "the CoverImage for a directory is the first one in name order")

	coversCover := findCoverImage(t, db, "physical-music", coversDir)
	require.NotNil(t, coversCover)
	assert.Equal(t, upperCoverPath, coversCover.Path)

	count, err := db.Collection("coverImages").CountDocuments(context.Background(), bson.M{
		"providerId": "physical-music",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), count, "exactly one CoverImage per directory")

	// non-audio files produce no Track
	assert.Nil(t, findTrack(t, db, "physical-music", notesPath))
	assert.Nil(t, findTrack(t, db, "physical-music", otherPath))

	// and none of the images are mistaken for tracks, either
	trackCount, err := db.Collection("tracks").CountDocuments(context.Background(), bson.M{})
	require.NoError(t, err)
	assert.Equal(t, int64(0), trackCount, "images and text files must not become tracks")
}
