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

// Integration tests for the RESCAN operation (WP-036 / T036), covering the
// parts of rescan.go that the T028 rescan test (backfill_integration_test.go)
// does not pin down:
//
//   - a RESCAN while a rescan of the same folder is already running refuses
//     with errorClass Busy and starts no second walk (the music contract,
//     unlike gallery's piggyback-on-the-running-walk behaviour);
//   - a folder left with rescanRunning=true when the provider starts is
//     re-walked from scratch and the flag clears when done (FR-005);
//   - the walk's tombstoneMissing pass tombstones live Tracks whose files
//     vanished from disk, and leaves everything else alone.
//
// These tests assert walk-side effects only (FileInfoEvents observed by the
// stub file indexer, the rescanRunning flag, tombstone flags on seeded Track
// documents). The live ingest consumer is running in these tests (the
// provider's Start starts it) and ingests what the walk's events carry, so
// they install an empty tags responder - every tag lookup answers NotFound -
// to keep that side path deterministic and quick; the assertions themselves
// never look at the ingested Tracks.
//
// All helpers used here are defined in backfill_integration_test.go /
// music_integration_test.go (same package); nothing new is shared.

package music_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"umbasa.net/seraph/audio-metadata/audiometadata"
	"umbasa.net/seraph/music/music"
)

// seedMusicFolderRunning flips rescanRunning on a musicFolders document
// directly - used to simulate state that only exists between a RESCAN and
// its walk finishing (rescanRunning=true) without racing a real walk.
func seedMusicFolderRunning(t *testing.T, db *mongo.Database, folderId any) {
	t.Helper()
	_, err := db.Collection("musicFolders").UpdateByID(context.Background(), folderId, bson.M{
		"$set": bson.M{"rescanRunning": true},
	})
	require.NoError(t, err)
}

// rescanMusicFolder sends one RESCAN op and returns the response.
func rescanMusicFolder(t *testing.T, nc *nats.Conn, folderId string) *music.MusicFolderCrudResponse {
	t.Helper()
	return musicFolderCrud(t, nc, &music.MusicFolderCrudRequest{
		Operation: music.MusicFolderOperationRescan,
		UserId:    backfillUserId,
		Folder:    music.MusicFolderRef{Id: folderId},
	})
}

// rescanBusyRaceSubdirs is how many subdirectories the quick-succession test
// puts under the folder root: each subdirectory costs the walk an OpenFile +
// Readdir round trip through the File Provider, so a couple hundred of them
// run long enough that the second RESCAN provably lands while the first walk
// is still in flight (the same sizing gallery's race test uses).
const rescanBusyRaceSubdirs = 200

// TestRescanRefusesBusyWhileRescanRunning covers the contract's core guard
// deterministically: with rescanRunning already true for the folder (a
// rescan in flight - here seeded directly instead of raced for), a RESCAN
// refuses with errorClass Busy and - because the refusal happens before any
// goroutine is spawned - starts no walk at all: the stub file indexer sees
// zero FileInfoEvents.
func TestRescanRefusesBusyWhileRescanRunning(t *testing.T) {
	requireIntegration(t)

	nc, db := startMusicProvider(t, map[string][]string{
		backfillUserId: {backfillSpaceId},
	})
	clearMusicState(t, db)

	dir := startMusicRescanFileProvider(t, backfillPhysicalPid)
	indexer := newMusicStubFileIndexer(t, nc)

	// keep any backfill from paging the index and noise from it
	newMusicStubFileIndex(t, nc, 0)

	writeMusicFixture(t, dir, backfillPhysicalRoot+"/jazz/song.mp3", []byte("audio bytes"))

	folderId := musicAddFolder(t, nc, backfillUserId, backfillSpaceId, "/jazz")
	folderOid, err := bson.ObjectIDFromHex(folderId)
	require.NoError(t, err)

	// simulate a rescan already in flight for this folder; clear the seeded
	// flag on the way out so it does not leak into later tests (a folder
	// with rescanRunning=true gets its walk resumed by the next provider
	// Start - see resumeIncompleteRescans)
	t.Cleanup(func() {
		_, err := db.Collection("musicFolders").UpdateByID(context.Background(), folderOid, bson.M{
			"$set": bson.M{"rescanRunning": false},
		})
		require.NoError(t, err)
	})
	seedMusicFolderRunning(t, db, folderOid)

	res := rescanMusicFolder(t, nc, folderId)
	require.NotEqual(t, "", res.Error)
	assert.Equal(t, music.MusicFolderErrorClassBusy, res.ErrorClass)

	// the refusal must not have started a walk: no file was ever opened or
	// listed through the File Provider
	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, 0, indexer.fileInfoEventCount(), "a refused RESCAN must not start a walk")

	// and the flag is untouched: still running (the in-flight rescan owns it)
	running, present := musicFolderFlag(t, db, folderOid, "rescanRunning")
	require.True(t, present)
	assert.True(t, running)
}

// TestRescanTwiceInQuickSuccessionRefusesBusy covers the real race: firing
// RESCAN twice back to back for the same folder. The first call starts the
// walk and reports scanState "rescanning"; the second lands while that walk
// is still in flight and refuses with Busy. The stub file indexer's event
// count is the observable that COUNTS walks: a walk of the wide, shallow
// tree lists the root once (one event per subdirectory) and every
// subdirectory once (one event per file), so exactly
// 2*rescanBusyRaceSubdirs FileInfoEvents means one walk - without the
// markRescanRunning guard a second walk would double that.
func TestRescanTwiceInQuickSuccessionRefusesBusy(t *testing.T) {
	requireIntegration(t)

	nc, db := startMusicProvider(t, map[string][]string{
		backfillUserId: {backfillSpaceId},
	})
	clearMusicState(t, db)

	dir := startMusicRescanFileProvider(t, backfillPhysicalPid)
	indexer := newMusicStubFileIndexer(t, nc)
	newMusicStubFileIndex(t, nc, 0)
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{})

	// a wide, shallow tree: one file per subdirectory, so the walk spends
	// most of its time on directory round trips
	for i := 0; i < rescanBusyRaceSubdirs; i++ {
		writeMusicFixture(t, dir, fmt.Sprintf("/mounted/music/jazz/sub%03d/song.mp3", i), []byte("audio bytes"))
	}

	folderId := musicAddFolder(t, nc, backfillUserId, backfillSpaceId, "/jazz")
	folderOid, err := bson.ObjectIDFromHex(folderId)
	require.NoError(t, err)

	first := rescanMusicFolder(t, nc, folderId)
	require.Equal(t, "", first.Error)
	require.Len(t, first.Folders, 1)
	assert.Equal(t, music.MusicScanStateRescanning, first.Folders[0].ScanState,
		"the accepted RESCAN must report the folder as rescanning")

	// the first walk has listed the root and is now descending into the
	// subdirectories - it is unambiguously in flight
	waitForMusicCondition(t, func() bool {
		return indexer.fileInfoEventCount() > 0
	}, "the first rescan never started walking")

	second := rescanMusicFolder(t, nc, folderId)
	require.NotEqual(t, "", second.Error)
	assert.Equal(t, music.MusicFolderErrorClassBusy, second.ErrorClass,
		"a RESCAN while one runs must refuse with Busy, not piggyback")

	// let the first walk finish, then settle so a wrongly-started second
	// walk has time to show up
	waitForMusicCondition(t, func() bool {
		running, present := musicFolderFlag(t, db, folderOid, "rescanRunning")
		return present && !running
	}, "rescan never finished (rescanRunning stayed true)")
	time.Sleep(500 * time.Millisecond)

	// the root was listed exactly once and every subdirectory exactly once:
	// one walk, never two
	assert.Equal(t, 2*rescanBusyRaceSubdirs, indexer.fileInfoEventCount(),
		"the folder tree was walked more than once: a second concurrent walk was started")
}

// TestRescanResumesIncompleteRescanOnStart covers FR-005: a folder left with
// rescanRunning=true when the provider last stopped had its walk interrupted;
// Start must re-run the walk from scratch (the flag is not merely cleared)
// and clear it when the re-walk is done.
func TestRescanResumesIncompleteRescanOnStart(t *testing.T) {
	requireIntegration(t)

	provider, nc, db := getMusicProvider(t)
	clearMusicState(t, db)

	dir := startMusicRescanFileProvider(t, backfillPhysicalPid)
	indexer := newMusicStubFileIndexer(t, nc)
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{})

	// a small tree under the folder's physical prefix, including a
	// subdirectory so the walk has something to recurse into
	writeMusicFixture(t, dir, backfillPhysicalRoot+"/jazz/resume-song.mp3", []byte("audio bytes"))
	writeMusicFixture(t, dir, backfillPhysicalRoot+"/jazz/sub/deep-song.mp3", []byte("audio bytes"))

	// seed the folder exactly as a crash mid-rescan would have left it:
	// persisted, rescanRunning=true, no walk running to finish it
	folderOid := bson.NewObjectID()
	_, err := db.Collection("musicFolders").InsertOne(context.Background(), bson.M{
		"_id":                folderOid,
		"userId":             backfillUserId,
		"spaceProviderId":    backfillSpaceId,
		"path":               "/jazz",
		"physicalProviderId": backfillPhysicalPid,
		"physicalPath":       backfillPhysicalRoot + "/jazz",
		"backfillDone":       true,
		"backfillCursor":     "",
		"rescanRunning":      true,
		"createdAt":          time.Now().UnixMilli(),
	})
	require.NoError(t, err)

	subscribeSpaceResolve(t, nc, map[string][]string{
		backfillUserId: {backfillSpaceId},
	})

	// Start is what must pick the interrupted rescan up
	require.NoError(t, provider.Start())
	t.Cleanup(func() {
		provider.Stop()
		nc.Close()
	})
	require.NoError(t, nc.Flush())

	// the resumed walk genuinely went through the File Provider tree
	waitForMusicCondition(t, func() bool {
		return indexer.fileInfoEventCount() > 0
	}, "the resumed rescan never walked the File Provider tree")

	// and it ran to completion: the flag cleared
	waitForMusicCondition(t, func() bool {
		running, present := musicFolderFlag(t, db, folderOid, "rescanRunning")
		return present && !running
	}, "the resumed rescan never finished (rescanRunning stayed true)")

	// the walk covered the whole tree: the root's two entries plus the
	// subdirectory's one entry
	assert.GreaterOrEqual(t, indexer.fileInfoEventCount(), 3,
		"the resumed walk did not cover the whole folder tree")
}

// TestRescanTombstonesTracksMissingFromDisk covers the walk's own write -
// the ONLY one rescan.go makes: after the walk, live Tracks under the
// folder's physical prefix that the walk did not see on disk are tombstoned
// (Track.deleted/Track.deletedAt, the same shape the ingest consumer's
// deleted branch writes). Tracks the walk DID see stay live, Tracks outside
// the prefix are untouched, and existing tombstones are left alone.
func TestRescanTombstonesTracksMissingFromDisk(t *testing.T) {
	requireIntegration(t)

	nc, db := startMusicProvider(t, map[string][]string{
		backfillUserId: {backfillSpaceId},
	})
	clearMusicState(t, db)

	dir := startMusicRescanFileProvider(t, backfillPhysicalPid)
	indexer := newMusicStubFileIndexer(t, nc)
	newMusicStubFileIndex(t, nc, 0)
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{})

	// what is actually on disk after the walk
	writeMusicFixture(t, dir, backfillPhysicalRoot+"/jazz/exists.mp3", []byte("audio bytes"))
	writeMusicFixture(t, dir, backfillPhysicalRoot+"/jazz/sub/deep.mp3", []byte("audio bytes"))

	seedTrack := func(trackPath string, deleted bool) {
		_, err := db.Collection("tracks").InsertOne(context.Background(), bson.M{
			"providerId": backfillPhysicalPid,
			"path":       trackPath,
			"title":      "Seeded",
			"deleted":    deleted,
			"deletedAt":  int64(0),
		})
		require.NoError(t, err)
	}

	jazz := backfillPhysicalRoot + "/jazz"
	seedTrack(jazz+"/exists.mp3", false)                            // seen by the walk: stays live
	seedTrack(jazz+"/gone.mp3", false)                              // vanished: tombstoned
	seedTrack(jazz+"/sub/deep.mp3", false)                          // seen by the walk: stays live
	seedTrack(jazz+"/sub/gone-deep.mp3", false)                     // vanished below a listed dir: tombstoned
	seedTrack(backfillPhysicalRoot+"/elsewhere/outside.mp3", false) // outside the prefix: untouched
	seedTrack(jazz+"/already-gone.mp3", true)                       // existing tombstone: left alone

	folderId := musicAddFolder(t, nc, backfillUserId, backfillSpaceId, "/jazz")
	folderOid, err := bson.ObjectIDFromHex(folderId)
	require.NoError(t, err)

	res := rescanMusicFolder(t, nc, folderId)
	require.Equal(t, "", res.Error)

	// the vanished tracks get tombstoned, in the shape ingest writes
	waitForMusicCondition(t, func() bool {
		track := findMusicTrack(t, db, backfillPhysicalPid, jazz+"/gone.mp3")
		return track != nil && track.Deleted && track.DeletedAt > 0
	}, "the vanished track was never tombstoned")

	waitForMusicCondition(t, func() bool {
		track := findMusicTrack(t, db, backfillPhysicalPid, jazz+"/sub/gone-deep.mp3")
		return track != nil && track.Deleted && track.DeletedAt > 0
	}, "the vanished subdirectory track was never tombstoned")

	// the rescan finished
	waitForMusicCondition(t, func() bool {
		running, present := musicFolderFlag(t, db, folderOid, "rescanRunning")
		return present && !running
	}, "rescan never finished (rescanRunning stayed true)")

	// everything else is exactly as it was
	live := findMusicTrack(t, db, backfillPhysicalPid, jazz+"/exists.mp3")
	require.NotNil(t, live)
	assert.False(t, live.Deleted, "a track the walk saw on disk must stay live")

	deep := findMusicTrack(t, db, backfillPhysicalPid, jazz+"/sub/deep.mp3")
	require.NotNil(t, deep)
	assert.False(t, deep.Deleted, "a track the walk saw on disk must stay live")

	outside := findMusicTrack(t, db, backfillPhysicalPid, backfillPhysicalRoot+"/elsewhere/outside.mp3")
	require.NotNil(t, outside)
	assert.False(t, outside.Deleted, "a track outside the folder's prefix must be untouched")

	already := findMusicTrack(t, db, backfillPhysicalPid, jazz+"/already-gone.mp3")
	require.NotNil(t, already)
	assert.True(t, already.Deleted)
	assert.Equal(t, int64(0), already.DeletedAt, "an existing tombstone must be left alone")

	// the walk really happened
	assert.Positive(t, indexer.fileInfoEventCount())
}
