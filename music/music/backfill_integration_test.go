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

// Integration tests for US1's backfill and rescan, modelled
// closely on gallery's backfill_integration_test.go and
// rescan_integration_test.go:
//
//   - a Music Folder added after its files already exist is filled with
//     Tracks from a stub seraph.fileindex.list responder, without any live
//     file-change event ever being published for them;
//   - a backfill interrupted midway is resumed by a provider restart from
//     MusicFolder.backfillCursor and ends with no duplicate Tracks;
//   - a RESCAN op finds an audio file the (stubbed) file index does not list,
//     by walking the real File Provider tree.
//
// All stub helpers are defined inside this file with file-specific names so
// parallel US1 test WPs cannot collide on shared identifiers.

package music_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"mime"
	"os"
	"path"
	"sync"
	"testing"
	"time"
	"umbasa.net/seraph/music/musicapi"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"golang.org/x/net/webdav"
	"umbasa.net/seraph/audio-metadata/audiometadata"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/file-provider/fileprovider"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/music/music"
	"umbasa.net/seraph/tracing"
)

// ---------------------------------------------------------------------------
// stub file index (seraph.fileindex.list)
// ---------------------------------------------------------------------------

// musicStubFileIndex answers events.FileIndexListRequest with entries it was
// preloaded with, following the ack-then-one-reply-per-page protocol the real
// file-indexer implements (see file-indexer/fileindexer/list.go): every
// request is acknowledged, then answered with a single page carrying a
// decimal-offset cursor in/out and HasMore, exactly as
// gallery/gallery/backfill_integration_test.go's stubFileIndex does. Tests
// preload entries (see set) and can observe every request received (see
// requestCount) to assert paging/cursor behaviour without a real MongoDB-
// backed file index.
type musicStubFileIndex struct {
	t        *testing.T
	nc       *nats.Conn
	pageSize int
	mu       sync.Mutex
	entries  map[string][]events.FileIndexListEntry // providerId+"\x00"+prefix -> entries, in return order
	requests []events.FileIndexListRequest
	// beforeReply, when set, is called synchronously before the default
	// page reply is sent. Returning a non-nil reply makes the stub send
	// THAT reply instead of a page - how tests simulate an index error
	// mid-walk.
	beforeReply func(req events.FileIndexListRequest) *events.FileIndexListReply
}

// newMusicStubFileIndex starts a stub File Index responder on nc. pageSize
// bounds how many entries are returned per reply, letting tests force
// multi-page backfills with small fixture sets.
func newMusicStubFileIndex(t *testing.T, nc *nats.Conn, pageSize int) *musicStubFileIndex {
	t.Helper()
	s := &musicStubFileIndex{
		t:        t,
		nc:       nc,
		pageSize: pageSize,
		entries:  make(map[string][]events.FileIndexListEntry),
	}

	sub, err := nc.Subscribe(events.FileIndexListRequestTopic, func(msg *nats.Msg) {
		req := events.FileIndexListRequest{}
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			return
		}

		s.mu.Lock()
		s.requests = append(s.requests, req)
		s.mu.Unlock()

		ack := events.FileIndexListAck{RequestId: req.RequestId, ReplyId: uuid.NewString(), Ack: true}
		ackData, _ := json.Marshal(ack)
		nc.Publish(fmt.Sprintf(events.FileIndexListAckTopicPattern, req.RequestId), ackData)

		var reply events.FileIndexListReply
		if s.beforeReply != nil {
			if custom := s.beforeReply(req); custom != nil {
				reply = *custom
			}
		}
		if reply.RequestId == "" {
			reply = s.page(req)
		}
		replyData, _ := json.Marshal(reply)
		nc.Publish(fmt.Sprintf(events.FileIndexListReplyTopicPattern, req.RequestId), replyData)
	})
	require.NoError(t, err)
	t.Cleanup(func() { sub.Unsubscribe() })

	require.NoError(t, nc.Flush())

	return s
}

// musicStubKey identifies one (providerId, prefix path) the stub was given
// entries for; the cursor is an index into that entry list.
func musicStubKey(providerId, prefixPath string) string {
	return providerId + "\x00" + prefixPath
}

// set preloads the entries the stub returns for a (providerId, prefixPath)
// request, in the order they will be paged out.
func (s *musicStubFileIndex) set(providerId, prefixPath string, entries []events.FileIndexListEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[musicStubKey(providerId, prefixPath)] = entries
}

// page implements one FileIndexListRequest -> FileIndexListReply turn: the
// cursor is simply the decimal offset into the preloaded slice, which is all
// a stub needs - it honours the same "cursor in, cursor out, HasMore"
// contract the backfill depends on without reimplementing the real
// path-keyset cursor scheme.
func (s *musicStubFileIndex) page(req events.FileIndexListRequest) events.FileIndexListReply {
	s.mu.Lock()
	defer s.mu.Unlock()

	all := s.entries[musicStubKey(req.ProviderId, req.Path)]

	offset := 0
	if req.Cursor != "" {
		fmt.Sscanf(req.Cursor, "%d", &offset)
	}

	pageSize := s.pageSize
	if pageSize <= 0 {
		pageSize = len(all)
		if pageSize == 0 {
			pageSize = 1
		}
	}

	end := offset + pageSize
	hasMore := end < len(all)
	if end > len(all) {
		end = len(all)
	}

	var entries []events.FileIndexListEntry
	if offset < len(all) {
		entries = all[offset:end]
	}

	nextCursor := ""
	if hasMore {
		nextCursor = fmt.Sprintf("%d", end)
	}

	return events.FileIndexListReply{
		RequestId:  req.RequestId,
		Entries:    entries,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		Last:       true,
	}
}

// requestCount returns how many FileIndexListRequests the stub has answered
// so far, for asserting paging happened (or resumed) as expected.
func (s *musicStubFileIndex) requestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

// musicTrackEntry builds one audio-file entry for the stub fixtures.
func musicTrackEntry(trackPath string, size int64, modTimeMs int64) events.FileIndexListEntry {
	return events.FileIndexListEntry{
		Path:    trackPath,
		Size:    size,
		ModTime: modTimeMs,
		Mime:    "audio/mpeg",
	}
}

// stampMusicTrackProvider stamps ProviderId onto a batch of entries built
// via musicTrackEntry, since FileIndexListEntry carries it per-entry in the
// real protocol even though these fixtures build it once per test.
func stampMusicTrackProvider(providerId string, entries []events.FileIndexListEntry) []events.FileIndexListEntry {
	out := make([]events.FileIndexListEntry, len(entries))
	for i, e := range entries {
		e.ProviderId = providerId
		out[i] = e
	}
	return out
}

// ---------------------------------------------------------------------------
// shared music-test helpers (file-local, so parallel test WPs stay collision-free)
// ---------------------------------------------------------------------------

// const spaceId/userId used by every test in this file: subscribeSpaceResolve
// resolves user "mika"'s Space "music" to providerId "physical-music" with
// physical root "/mounted/music".
const (
	backfillUserId       = "mika"
	backfillSpaceId      = "music"
	backfillPhysicalPid  = "physical-music"
	backfillPhysicalRoot = "/mounted/music"
)

// musicFolderCrud sends one seraph.music.folder.crud request, the way the
// api-gateway does, and returns the response.
func musicFolderCrud(t *testing.T, nc *nats.Conn, req *musicapi.MusicFolderCrudRequest) *musicapi.MusicFolderCrudResponse {
	t.Helper()

	res := musicapi.MusicFolderCrudResponse{}
	err := messaging.Request(context.Background(), nc, musicapi.MusicFolderCrudTopic,
		messaging.Json(req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	return &res
}

// musicAddFolder adds one Music Folder over NATS and asserts the add
// succeeded, returning the folder id.
func musicAddFolder(t *testing.T, nc *nats.Conn, userId, spaceProviderId, folderPath string) string {
	t.Helper()

	res := musicFolderCrud(t, nc, &musicapi.MusicFolderCrudRequest{
		Operation: musicapi.MusicFolderOperationAdd,
		UserId:    userId,
		Folder: musicapi.MusicFolderRef{
			SpaceProviderId: spaceProviderId,
			Path:            folderPath,
		},
	})
	require.Equal(t, "", res.Error)
	require.Len(t, res.Folders, 1)
	return res.Folders[0].Id
}

// clearMusicState empties the read-model collections this file asserts
// against, so tests are isolated from each other and from earlier runs.
func clearMusicState(t *testing.T, db *mongo.Database) {
	t.Helper()
	_, err := db.Collection("musicFolders").DeleteMany(context.Background(), bson.M{})
	require.NoError(t, err)
	_, err = db.Collection("tracks").DeleteMany(context.Background(), bson.M{})
	require.NoError(t, err)
}

// findMusicTrack reads the Track document for (providerId, path), or nil when
// no such document exists.
func findMusicTrack(t *testing.T, db *mongo.Database, providerId, trackPath string) *music.Track {
	t.Helper()
	var track music.Track
	err := db.Collection("tracks").FindOne(context.Background(), bson.M{
		"providerId": providerId,
		"path":       trackPath,
	}).Decode(&track)
	if err == mongo.ErrNoDocuments {
		return nil
	}
	require.NoError(t, err)
	return &track
}

// countMusicTracks counts tracks collection documents for providerId.
func countMusicTracks(t *testing.T, db *mongo.Database, providerId string) int64 {
	t.Helper()
	count, err := db.Collection("tracks").CountDocuments(context.Background(), bson.M{"providerId": providerId})
	require.NoError(t, err)
	return count
}

func waitForMusicTrackCount(t *testing.T, db *mongo.Database, providerId string, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last int64 = -1
	for time.Now().Before(deadline) {
		last = countMusicTracks(t, db, providerId)
		if last == int64(n) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("expected %d tracks for provider %s, got %d after deadline", n, providerId, last)
}

// waitForMusicTrack polls until a Track document appears for
// (providerId, path) or the deadline passes.
func waitForMusicTrack(t *testing.T, db *mongo.Database, providerId, trackPath string) *music.Track {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if track := findMusicTrack(t, db, providerId, trackPath); track != nil {
			return track
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("track for %s/%s did not appear within the deadline", providerId, trackPath)
	return nil
}

// waitForMusicCondition polls cond until it returns true or the deadline
// passes, failing the test otherwise. Used for state changes that aren't
// "a document exists" (e.g. backfillDone flipping, rescanRunning clearing).
func waitForMusicCondition(t *testing.T, cond func() bool, msg string) {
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

// musicFolderFlag reads a boolean field off the raw musicFolders document
// for folderId (used for backfillDone/rescanRunning, which carry no JSON tag
// guarantee in responses).
func musicFolderFlag(t *testing.T, db *mongo.Database, folderId any, field string) (value bool, present bool) {
	t.Helper()
	var doc bson.M
	err := db.Collection("musicFolders").FindOne(context.Background(), bson.M{"_id": folderId}).Decode(&doc)
	if err == mongo.ErrNoDocuments {
		return false, false
	}
	require.NoError(t, err)
	v, ok := doc[field].(bool)
	return v, ok
}

// ---------------------------------------------------------------------------
// Test 1: backfill from the stub file index
// ---------------------------------------------------------------------------

// TestAddMusicFolderBackfillsFromStubFileIndex covers the ticket's core
// requirement: adding a Music Folder containing audio files the File Index
// already knows about fills the folder with Tracks, without any live
// file-change event ever being published for them - backfill pages
// seraph.fileindex.list and upserts through the ingest path, tagging every
// Track via the stubbed seraph.audio.tags responder.
func TestAddMusicFolderBackfillsFromStubFileIndex(t *testing.T) {
	requireIntegration(t)

	nc, db := startMusicProvider(t, map[string][]string{
		backfillUserId: {backfillSpaceId},
	})
	clearMusicState(t, db)

	// pageSize 2 over four entries forces a genuine multi-page walk
	stub := newMusicStubFileIndex(t, nc, 2)
	paths := []string{
		backfillPhysicalRoot + "/greatest-hits/song-one.mp3",
		backfillPhysicalRoot + "/greatest-hits/song-two.mp3",
		backfillPhysicalRoot + "/more-hits/song-three.mp3",
		backfillPhysicalRoot + "/more-hits/song-four.mp3",
	}
	stub.set(backfillPhysicalPid, backfillPhysicalRoot, stampMusicTrackProvider(backfillPhysicalPid, []events.FileIndexListEntry{
		musicTrackEntry(paths[0], 100, 1700000000000),
		musicTrackEntry(paths[1], 200, 1700000001000),
		musicTrackEntry(paths[2], 300, 1700000002000),
		musicTrackEntry(paths[3], 400, 1700000003000),
	}))

	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		backfillPhysicalPid + "/" + paths[0]: {Title: "Song One", Artist: "The Stubs", Album: "Greatest Hits", Year: 2020, TrackNumber: 1},
		backfillPhysicalPid + "/" + paths[1]: {Title: "Song Two", Artist: "The Stubs", Album: "Greatest Hits", Year: 2020, TrackNumber: 2},
		backfillPhysicalPid + "/" + paths[2]: {Title: "Song Three", Artist: "The Doubles", Album: "More Hits", Year: 2021, TrackNumber: 1},
		backfillPhysicalPid + "/" + paths[3]: {Title: "Song Four", Artist: "The Doubles", Album: "More Hits", Year: 2021, TrackNumber: 2},
	})

	folderId := musicAddFolder(t, nc, backfillUserId, backfillSpaceId, "/jazz")

	waitForMusicTrackCount(t, db, backfillPhysicalPid, 4)

	assert.GreaterOrEqual(t, stub.requestCount(), 2, "a four-entry fixture with pageSize 2 must page through the stub index")

	for _, p := range paths {
		track := findMusicTrack(t, db, backfillPhysicalPid, p)
		require.NotNil(t, track, "backfilled track for %s is missing", p)
		assert.False(t, track.Deleted, "backfilled track %s must not be a tombstone", p)
		assert.Equal(t, path.Dir(p), track.Dir)
		assert.NotEmpty(t, track.Title, "backfilled track %s must carry tags from the audio-tags responder", p)
		assert.NotEmpty(t, track.Artist)
		assert.NotEmpty(t, track.Album)
	}

	one := findMusicTrack(t, db, backfillPhysicalPid, paths[0])
	assert.Equal(t, "Song One", one.Title)
	assert.Equal(t, "The Stubs", one.Artist)
	assert.Equal(t, "Greatest Hits", one.Album)
	assert.Equal(t, int64(100), one.Size)

	// and the folder's backfill is marked done
	folderOid, err := bson.ObjectIDFromHex(folderId)
	require.NoError(t, err)
	waitForMusicCondition(t, func() bool {
		done, present := musicFolderFlag(t, db, folderOid, "backfillDone")
		return present && done
	}, "MusicFolder.backfillDone never became true after the backfill completed")
}

// ---------------------------------------------------------------------------
// Test 2: interrupted backfill resumes without duplicates
// ---------------------------------------------------------------------------

// TestInterruptedBackfillResumesWithoutDuplicateTracks covers: a backfill
// interrupted midway (the stub file index errors one mid-paging reply here,
// standing in for the index dying; a provider restart then takes over, as a
// real restart would) resumes from MusicFolder.backfillCursor and produces
// exactly one Track per file, never two.
func TestInterruptedBackfillResumesWithoutDuplicateTracks(t *testing.T) {
	requireIntegration(t)

	nc, db := startMusicProvider(t, map[string][]string{
		backfillUserId: {backfillSpaceId},
	})
	clearMusicState(t, db)

	stub := newMusicStubFileIndex(t, nc, 1)
	paths := []string{
		backfillPhysicalRoot + "/resume/a.mp3",
		backfillPhysicalRoot + "/resume/b.mp3",
		backfillPhysicalRoot + "/resume/c.mp3",
	}
	stub.set(backfillPhysicalPid, backfillPhysicalRoot, stampMusicTrackProvider(backfillPhysicalPid, []events.FileIndexListEntry{
		musicTrackEntry(paths[0], 1, 1700000000000),
		musicTrackEntry(paths[1], 1, 1700000001000),
		musicTrackEntry(paths[2], 1, 1700000002000),
	}))

	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		backfillPhysicalPid + "/" + paths[0]: {Title: "A", Artist: "Resume", Album: "Restart"},
		backfillPhysicalPid + "/" + paths[1]: {Title: "B", Artist: "Resume", Album: "Restart"},
		backfillPhysicalPid + "/" + paths[2]: {Title: "C", Artist: "Resume", Album: "Restart"},
	})

	// Interruption: the FIRST continuation (non-empty cursor) reply errors,
	// like the index becoming unavailable mid-walk. Page one has already
	// been delivered when this fires, so at least one Track exists while the
	// walk is broken.
	var interrupt sync.Once
	stub.beforeReply = func(req events.FileIndexListRequest) *events.FileIndexListReply {
		var failed *events.FileIndexListReply
		// Only CONTINUATION requests (non-empty cursor) get the error - and
		// only the first one, so the resumed walk can make progress.
		if req.Cursor != "" {
			interrupt.Do(func() {
				failed = &events.FileIndexListReply{RequestId: req.RequestId, Error: "file index unavailable"}
			})
		}
		return failed
	}

	folderId := musicAddFolder(t, nc, backfillUserId, backfillSpaceId, "/jazz")

	waitForMusicCondition(t, func() bool {
		return countMusicTracks(t, db, backfillPhysicalPid) >= 1
	}, "expected at least the first page of backfill to have landed before the interruption")

	time.Sleep(300 * time.Millisecond)

	// Simulate the worst case for duplication: the process died before the
	// backfill completed, with progress rolled back to the start, so the
	// resume is guaranteed to RE-PROCESS entries that were already upserted.
	requestsBeforeResume := stub.requestCount()
	folderOid, err := bson.ObjectIDFromHex(folderId)
	require.NoError(t, err)
	_, err = db.Collection("musicFolders").UpdateByID(context.Background(), folderOid, bson.M{
		"$set": bson.M{"backfillDone": false, "backfillCursor": ""},
	})
	require.NoError(t, err)

	// Restart the provider: Start must pick the incomplete backfill up and
	// drive it to completion from the stored cursor.
	provider, resumeNc, resumeDb := getMusicProvider(t)
	require.NoError(t, provider.Start())
	t.Cleanup(func() {
		provider.Stop()
		resumeNc.Close()
	})
	require.NoError(t, resumeNc.Flush())

	waitForMusicTrackCount(t, resumeDb, backfillPhysicalPid, 3)

	// The restarted provider really did re-drive the index: more list
	// requests were issued after the interruption point than before it.
	assert.Greater(t, stub.requestCount(), requestsBeforeResume, "the resumed backfill must page the stub file index again")

	// Settle briefly, then assert the read model holds exactly one document
	// per file, never two, despite the guaranteed re-processing above.
	time.Sleep(300 * time.Millisecond)
	for _, p := range paths {
		count, err := db.Collection("tracks").CountDocuments(context.Background(), bson.M{
			"providerId": backfillPhysicalPid,
			"path":       p,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1), count, "duplicate track document for %s after resumed backfill", p)
	}

	total := countMusicTracks(t, db, backfillPhysicalPid)
	assert.Equal(t, int64(3), total)

	waitForMusicCondition(t, func() bool {
		done, present := musicFolderFlag(t, db, folderOid, "backfillDone")
		return present && done
	}, "MusicFolder.backfillDone never became true after the resumed backfill completed")
}

// ---------------------------------------------------------------------------
// Test 3: transient space-resolution failure retries the backfill
// ---------------------------------------------------------------------------

// TestBackfillRetriesWhenSpaceResolutionFailsTransiently covers the startup
// race where the music service comes up before spaces: resume at Start finds
// an incomplete backfill, the resolve REQUEST fails with a transport error
// ("no responders available for request"), and the backfill must NOT be
// dropped until the next restart - the scheduled retry drives it to
// completion once spaces answers. A folder whose Space answers but does not
// resolve is still skipped without a retry (the permanent case), which the
// other tests' "folder removed / no access" paths already exercise.
func TestBackfillRetriesWhenSpaceResolutionFailsTransiently(t *testing.T) {
	requireIntegration(t)

	restore := music.SetBackfillRetryInterval(200 * time.Millisecond)
	t.Cleanup(restore)

	// Bring the provider up WITHOUT a spaces responder, with an incomplete
	// backfill already on record. The folder is seeded directly because an
	// ADD would correctly be refused while the Space does not resolve - this
	// stands in for a folder added before the outage/restart.
	provider, nc, db := getMusicProvider(t)
	clearMusicState(t, db)

	folderOid := bson.NewObjectID()
	_, err := db.Collection("musicFolders").InsertOne(context.Background(), bson.M{
		"_id":                folderOid,
		"userId":             backfillUserId,
		"spaceProviderId":    backfillSpaceId,
		"path":               "/jazz",
		"physicalProviderId": backfillPhysicalPid,
		"physicalPath":       backfillPhysicalRoot + "/jazz",
		"backfillDone":       false,
		"backfillCursor":     "",
		"rescanRunning":      false,
		"createdAt":          time.Now().UnixMilli(),
	})
	require.NoError(t, err)

	require.NoError(t, provider.Start())
	t.Cleanup(func() {
		provider.Stop()
		nc.Close()
	})

	stub := newMusicStubFileIndex(t, nc, 2)
	trackPath := backfillPhysicalRoot + "/late/a.mp3"
	stub.set(backfillPhysicalPid, backfillPhysicalRoot, stampMusicTrackProvider(backfillPhysicalPid, []events.FileIndexListEntry{
		musicTrackEntry(trackPath, 1, 1700000000000),
	}))
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		backfillPhysicalPid + "/" + trackPath: {Title: "A", Artist: "Late", Album: "Retry"},
	})

	// Let the first (doomed) resolution attempt at Start happen - and likely
	// a retry or two - then bring spaces up: the next scheduled retry must
	// now drive the backfill to completion with no restart and no user
	// action.
	time.Sleep(500 * time.Millisecond)
	assert.Equal(t, int64(0), countMusicTracks(t, db, backfillPhysicalPid),
		"no track may appear while the Space does not resolve")
	subscribeSpaceResolve(t, nc, map[string][]string{
		backfillUserId: {backfillSpaceId},
	})

	waitForMusicTrackCount(t, db, backfillPhysicalPid, 1)
	waitForMusicCondition(t, func() bool {
		done, present := musicFolderFlag(t, db, folderOid, "backfillDone")
		return present && done
	}, "MusicFolder.backfillDone never became true after spaces became available")
}

// ---------------------------------------------------------------------------
// Test 4: rescan finds a file the index missed
// ---------------------------------------------------------------------------

// musicStubFileIndexer is a minimal stand-in for the real file-indexer
// service: it subscribes to the FileInfoEvent topic the File Provider
// publishes on and, for every entry that is new or whose ModTime/Size differs
// from what it last saw, publishes a FileChangedEvent on the durable stream
// the music service consumes - exactly the "new or changed" rule the real
// file-indexer implements. This is what lets the rescan test prove RESCAN's
// walk is a genuine walk of the real File Provider tree: a file written
// straight to disk, listed by no index at all, only becomes visible through
// the FileInfoEvent -> FileChangedEvent chain the walk causes.
type musicStubFileIndexer struct {
	t  *testing.T
	nc *nats.Conn

	mu               sync.Mutex
	known            map[string]musicStubFileIndexerRecord
	fileInfoEventNum int
}

type musicStubFileIndexerRecord struct {
	size    int64
	modTime int64
}

func newMusicStubFileIndexer(t *testing.T, nc *nats.Conn) *musicStubFileIndexer {
	t.Helper()
	s := &musicStubFileIndexer{
		t:     t,
		nc:    nc,
		known: make(map[string]musicStubFileIndexerRecord),
	}

	sub, err := nc.Subscribe(events.FileProviderFileInfoTopic, func(msg *nats.Msg) {
		ev := events.FileInfoEvent{}
		if err := ev.Unmarshal(msg.Data); err != nil {
			return
		}
		s.handle(ev)
	})
	require.NoError(t, err)
	t.Cleanup(func() { sub.Unsubscribe() })

	require.NoError(t, nc.Flush())

	return s
}

func (s *musicStubFileIndexer) handle(ev events.FileInfoEvent) {
	s.mu.Lock()
	s.fileInfoEventNum++
	key := ev.ProviderID + "\x00" + ev.Path
	prior, seen := s.known[key]
	record := musicStubFileIndexerRecord{size: ev.Size, modTime: ev.ModTime}
	s.known[key] = record
	s.mu.Unlock()

	// Only files matter downstream; directories produce no ingestion.
	if ev.IsDir {
		return
	}

	changed := !seen || prior.size != record.size || prior.modTime != record.modTime
	if !changed {
		return
	}

	change := events.FileChangedEventChanged
	if !seen {
		change = events.FileChangedEventCreated
	}

	fileEv := events.FileChangedEvent{
		Event:      events.Event{ID: uuid.NewString(), Version: 1},
		FileID:     uuid.NewString(),
		ProviderID: ev.ProviderID,
		Change:     change,
		Path:       ev.Path,
		Size:       ev.Size,
		ModTime:    ev.ModTime,
		Mime:       mime.TypeByExtension(path.Ext(ev.Path)),
	}
	data, err := fileEv.Marshal()
	if err != nil {
		s.t.Errorf("musicStubFileIndexer: failed to marshal FileChangedEvent: %v", err)
		return
	}
	topic := fmt.Sprintf(events.FileChangedTopicPattern, fileEv.FileID)
	if err := s.nc.Publish(topic, data); err != nil {
		s.t.Errorf("musicStubFileIndexer: failed to publish FileChangedEvent: %v", err)
	}
}

// fileInfoEventCount returns how many FileInfoEvents the stub has observed -
// proof that a rescan really walked the File Provider tree.
func (s *musicStubFileIndexer) fileInfoEventCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fileInfoEventNum
}

// startMusicRescanFileProvider brings up a real fileprovider.FileProviderServer
// backed by a temp directory, on the shared embedded NATS server, mirroring
// gallery's startFileProvider. Its webdav.Dir root maps to the provider's own
// root, so a physical path "/mounted/music/x.mp3" lives at "<dir>/mounted/music/x.mp3".
func startMusicRescanFileProvider(t *testing.T, providerId string) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "seraph-music-test-")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })

	nc, err := nats.Connect(natsServer.ClientURL())
	require.NoError(t, err)
	t.Cleanup(func() { nc.Close() })

	logger := logging.New(logging.Params{})
	logger.SetLevel(slog.LevelDebug)

	srv, err := fileprovider.NewFileProviderServer(fileprovider.ServerParams{
		Nc:      nc,
		Tracing: tracing.NewNoopTracing(),
		Logger:  logger,
	}, providerId, webdav.Dir(dir), true)
	require.NoError(t, err)
	require.NoError(t, srv.Start())
	t.Cleanup(func() { srv.Stop(true) })

	return dir
}

// writeMusicFixture writes data at relativePath under dir, creating parent
// directories as needed. relativePath is provider-relative, matching how
// startMusicRescanFileProvider's webdav.Dir root maps to the provider's own
// root.
func writeMusicFixture(t *testing.T, dir string, relativePath string, data []byte) {
	t.Helper()
	full := path.Join(dir, relativePath)
	require.NoError(t, os.MkdirAll(path.Dir(full), 0777))
	require.NoError(t, os.WriteFile(full, data, 0666))
}

// TestRescanFindsTrackMissingFromFileIndex is the ticket's core rescan
// requirement: an audio file written straight to the File Provider's tree -
// never announced through any FileChangedEvent and listed by no file index
// (the stub index deliberately knows nothing) - is discovered once RESCAN
// walks the real File Provider tree, proving this is a genuine re-scan and
// not a re-read of the (here: entirely empty) index.
func TestRescanFindsTrackMissingFromFileIndex(t *testing.T) {
	requireIntegration(t)

	nc, db := startMusicProvider(t, map[string][]string{
		backfillUserId: {backfillSpaceId},
	})
	clearMusicState(t, db)

	dir := startMusicRescanFileProvider(t, backfillPhysicalPid)
	indexer := newMusicStubFileIndexer(t, nc)

	// The file index stub stays EMPTY on purpose: whatever the rescan finds,
	// it cannot have come from the index. It still gets a responder installed
	// so the folder's backfill completes cleanly with zero tracks instead of
	// timing out.
	emptyIndex := newMusicStubFileIndex(t, nc, 0)
	_ = emptyIndex

	missedPath := backfillPhysicalRoot + "/jazz/missed-song.mp3"
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		backfillPhysicalPid + "/" + missedPath: {Title: "Missed Song", Artist: "The Overlooked", Album: "Unindexed"},
	})

	folderId := musicAddFolder(t, nc, backfillUserId, backfillSpaceId, "/jazz")

	// Written straight to disk: no FileChangedEvent, no File Index entry -
	// exactly "a song copied in over SMB that never showed up" from the
	// ticket's framing.
	writeMusicFixture(t, dir, missedPath, []byte("not really mp3 bytes; the tags responder does not look at contents"))

	// Nothing is visible yet: the walk has not happened.
	assert.Nil(t, findMusicTrack(t, db, backfillPhysicalPid, missedPath))

	res := musicFolderCrud(t, nc, &musicapi.MusicFolderCrudRequest{
		Operation: musicapi.MusicFolderOperationRescan,
		UserId:    backfillUserId,
		Folder:    musicapi.MusicFolderRef{Id: folderId},
	})
	require.Equal(t, "", res.Error)

	track := waitForMusicTrack(t, db, backfillPhysicalPid, missedPath)
	assert.Equal(t, "Missed Song", track.Title)
	assert.Equal(t, "The Overlooked", track.Artist)
	assert.Equal(t, "Unindexed", track.Album)
	assert.False(t, track.Deleted)

	// The walk genuinely went through the File Provider tree.
	assert.Positive(t, indexer.fileInfoEventCount(), "RESCAN must walk the real File Provider tree")

	// And the rescan finishes: rescanRunning clears again.
	folderOid, err := bson.ObjectIDFromHex(folderId)
	require.NoError(t, err)
	waitForMusicCondition(t, func() bool {
		running, present := musicFolderFlag(t, db, folderOid, "rescanRunning")
		return present && !running
	}, "rescan never finished (rescanRunning stayed true)")
}

// TestRescanRetriesWhenSpaceResolutionFailsTransiently covers the same
// startup race as TestBackfillRetriesWhenSpaceResolutionFailsTransiently,
// for the rescan path: the provider starts before spaces, the resumed
// rescan's resolve REQUEST fails with a transport error, and the scheduled
// retry - not a restart, not a new RESCAN request - must still drive the
// walk once spaces answers, keeping rescanRunning set the whole time.
func TestRescanRetriesWhenSpaceResolutionFailsTransiently(t *testing.T) {
	requireIntegration(t)

	restoreRescan := music.SetRescanRetryInterval(200 * time.Millisecond)
	t.Cleanup(restoreRescan)
	restorePrefix := music.SetPrefixCacheRetryInterval(200 * time.Millisecond)
	t.Cleanup(restorePrefix)

	// Bring the provider up WITHOUT a spaces responder, with an interrupted
	// rescan on record (rescanRunning=true, as a crash mid-walk leaves it).
	// backfillDone is true so the backfill resume does not interfere.
	provider, nc, db := getMusicProvider(t)
	clearMusicState(t, db)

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

	require.NoError(t, provider.Start())
	t.Cleanup(func() {
		provider.Stop()
		nc.Close()
	})

	dir := startMusicRescanFileProvider(t, backfillPhysicalPid)
	indexer := newMusicStubFileIndexer(t, nc)

	missedPath := backfillPhysicalRoot + "/jazz/late-rescan.mp3"
	writeMusicFixture(t, dir, missedPath, []byte("not really mp3 bytes; the tags responder does not look at contents"))
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		backfillPhysicalPid + "/" + missedPath: {Title: "Late", Artist: "Retry", Album: "Startup Race"},
	})

	// The resumed rescan cannot resolve yet; a retry is pending and the
	// folder keeps reporting "rescan running" rather than dropping the
	// request.
	time.Sleep(500 * time.Millisecond)
	assert.Nil(t, findMusicTrack(t, db, backfillPhysicalPid, missedPath),
		"no track may appear while the Space does not resolve")
	running, present := musicFolderFlag(t, db, folderOid, "rescanRunning")
	require.True(t, present)
	assert.True(t, running, "rescanRunning must stay set while the rescan is waiting to retry")

	// Spaces comes up: the scheduled retry drives the walk, which discovers
	// the file through the real File Provider tree, and the flag clears.
	subscribeSpaceResolve(t, nc, map[string][]string{
		backfillUserId: {backfillSpaceId},
	})

	track := waitForMusicTrack(t, db, backfillPhysicalPid, missedPath)
	assert.Equal(t, "Late", track.Title)
	assert.Positive(t, indexer.fileInfoEventCount(), "the retried rescan must walk the real File Provider tree")

	waitForMusicCondition(t, func() bool {
		running, present := musicFolderFlag(t, db, folderOid, "rescanRunning")
		return present && !running
	}, "rescanRunning never cleared after spaces became available")
}
