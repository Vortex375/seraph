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
	"encoding/json"
	"fmt"
	"path"
	"sync"
	"testing"
	"time"
	"umbasa.net/seraph/music/musicapi"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"umbasa.net/seraph/audio-metadata/audiometadata"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/music/music"
	"umbasa.net/seraph/spaces/spaces"
)

// folderCrudWireFolder mirrors one entry of MusicFolderCrudResponse.folders
// with pointer fields, so a missing field on the wire is distinguishable from
// a zero value. It asserts the wire shape required by contracts/music-nats.md.
type folderCrudWireFolder struct {
	Id              *string `json:"id"`
	SpaceProviderId *string `json:"spaceProviderId"`
	Path            *string `json:"path"`
	TrackCount      *int64  `json:"trackCount"`
	ScanState       *string `json:"scanState"`
}

// folderCrudWireResponse mirrors MusicFolderCrudResponse with pointer fields,
// distinguishing a missing field on the wire from a zero value.
type folderCrudWireResponse struct {
	Error      *string                `json:"error"`
	ErrorClass *string                `json:"errorClass"`
	Folders    []folderCrudWireFolder `json:"folders"`
}

// folderCrudCall sends one MusicFolderCrudRequest over core NATS request/
// reply and returns both the typed response (for behaviour assertions) and
// the raw wire decoding (for wire-shape assertions).
func folderCrudCall(t *testing.T, nc *nats.Conn, req *musicapi.MusicFolderCrudRequest) (*musicapi.MusicFolderCrudResponse, folderCrudWireResponse) {
	t.Helper()

	data, err := json.Marshal(req)
	require.NoError(t, err)

	msg, err := nc.Request(musicapi.MusicFolderCrudTopic, data, 30*time.Second)
	require.NoError(t, err, "requesting %s", musicapi.MusicFolderCrudTopic)

	resp := &musicapi.MusicFolderCrudResponse{}
	require.NoError(t, json.Unmarshal(msg.Data, resp), "decoding response: %s", msg.Data)

	wire := folderCrudWireResponse{}
	require.NoError(t, json.Unmarshal(msg.Data, &wire), "decoding wire shape: %s", msg.Data)

	// The response type carries no omitempty tags, so error, errorClass and
	// folders are always on the wire (folders as null alongside an error);
	// assert the keys are present rather than their decoded values.
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(msg.Data, &raw), "decoding raw keys: %s", msg.Data)
	for _, key := range []string{"error", "errorClass", "folders"} {
		_, ok := raw[key]
		require.Truef(t, ok, "response on the wire must carry %q: %s", key, msg.Data)
	}

	return resp, wire
}

// requireWireFolderShape asserts every wire field of one folder entry is
// present and the scan state is one of the documented constants.
func requireWireFolderShape(t *testing.T, w folderCrudWireFolder) {
	t.Helper()

	require.NotNil(t, w.Id, "folder entry on the wire must carry \"id\"")
	require.NotNil(t, w.SpaceProviderId, "folder entry on the wire must carry \"spaceProviderId\"")
	require.NotNil(t, w.Path, "folder entry on the wire must carry \"path\"")
	require.NotNil(t, w.TrackCount, "folder entry on the wire must carry \"trackCount\"")
	require.NotNil(t, w.ScanState, "folder entry on the wire must carry \"scanState\"")
	requireValidScanState(t, *w.ScanState)
}

func requireValidScanState(t *testing.T, scanState string) {
	t.Helper()

	require.Contains(t, []string{
		musicapi.MusicScanStateIdle,
		musicapi.MusicScanStateBackfilling,
		musicapi.MusicScanStateRescanning,
	}, scanState, "scanState must be one of the documented constants")
}

// deleteUsersFolders wipes the musicFolders records of the given users, so
// each test starts from an isolated set regardless of shared collections.
func deleteUsersFolders(t *testing.T, db *mongo.Database, userIds ...string) {
	t.Helper()

	_, err := db.Collection("musicFolders").DeleteMany(context.Background(), bson.M{"userId": bson.M{"$in": userIds}})
	require.NoError(t, err)
}

// subjectRecorder counts the messages delivered to a plain subscription on a
// subject, for asserting REMOVE contacts no other service.
type subjectRecorder struct {
	mu sync.Mutex
	n  int
}

func recordSubject(t *testing.T, nc *nats.Conn, subject string) *subjectRecorder {
	t.Helper()

	r := &subjectRecorder{}
	sub, err := nc.Subscribe(subject, func(*nats.Msg) {
		r.mu.Lock()
		r.n++
		r.mu.Unlock()
	})
	require.NoError(t, err)
	t.Cleanup(func() { sub.Unsubscribe() })
	require.NoError(t, nc.Flush())
	return r
}

func (r *subjectRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n
}

// installEmptyFileIndex installs a responder on seraph.fileindex.list that
// always answers with an empty, final page - enough for a backfill start to
// complete without a real file index - and records how often it was hit.
// Full paging behaviour belongs to the backfill tests; here it only
// keeps ADD from failing on a missing responder.
func installEmptyFileIndex(t *testing.T, nc *nats.Conn) *subjectRecorder {
	t.Helper()

	requests := &subjectRecorder{}
	sub, err := nc.Subscribe(events.FileIndexListRequestTopic, func(msg *nats.Msg) {
		req := events.FileIndexListRequest{}
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			return
		}

		requests.mu.Lock()
		requests.n++
		requests.mu.Unlock()

		ackData, _ := json.Marshal(events.FileIndexListAck{
			RequestId: req.RequestId,
			ReplyId:   req.RequestId,
			Ack:       true,
		})
		nc.Publish(fmt.Sprintf(events.FileIndexListAckTopicPattern, req.RequestId), ackData)

		replyData, _ := json.Marshal(events.FileIndexListReply{
			RequestId: req.RequestId,
			ReplyId:   req.RequestId,
			Last:      true,
		})
		nc.Publish(fmt.Sprintf(events.FileIndexListReplyTopicPattern, req.RequestId), replyData)
	})
	require.NoError(t, err)
	t.Cleanup(func() { sub.Unsubscribe() })
	require.NoError(t, nc.Flush())

	return requests
}

// TestMusicFolderCrudAdd covers behavior (1): ADD succeeds when the Spaces
// stub resolves access for the user's Space, and reports Forbidden - changing
// nothing - when access is denied.
func TestMusicFolderCrudAdd(t *testing.T) {
	requireIntegration(t)

	const allowedUser = "folders-add-user"
	const deniedUser = "folders-denied-user"

	nc, db := startMusicProvider(t, map[string][]string{
		allowedUser: {"sp-music"},
	})
	deleteUsersFolders(t, db, allowedUser, deniedUser)
	fileIndex := installEmptyFileIndex(t, nc)

	t.Run("add succeeds with space access", func(t *testing.T) {
		resp, wire := folderCrudCall(t, nc, &musicapi.MusicFolderCrudRequest{
			UserId:    allowedUser,
			Operation: musicapi.MusicFolderOperationAdd,
			Folder:    musicapi.MusicFolderRef{SpaceProviderId: "sp-music", Path: "/Music"},
		})

		require.Empty(t, resp.Error, "ADD with access must succeed")
		require.Empty(t, resp.ErrorClass)
		require.Len(t, resp.Folders, 1, "ADD returns the added folder")

		folder := resp.Folders[0]
		require.NotEmpty(t, folder.Id)
		require.Equal(t, "sp-music", folder.SpaceProviderId)
		require.Equal(t, "/Music", folder.Path)
		require.Zero(t, folder.TrackCount, "a fresh folder has no tracks yet")
		requireValidScanState(t, folder.ScanState)
		requireWireFolderShape(t, wire.Folders[0])

		// The ADD must not error on the backfill start; whether the backfill
		// actually pages seraph.fileindex.list here is asserted in the
		// backfill tests. Log what happened for visibility.
		t.Logf("fileindex.list requests after ADD: %d", fileIndex.count())

		// The folder persisted: LIST shows exactly it.
		listResp, listWire := folderCrudCall(t, nc, &musicapi.MusicFolderCrudRequest{
			UserId:    allowedUser,
			Operation: musicapi.MusicFolderOperationList,
		})
		require.Empty(t, listResp.Error)
		require.Len(t, listResp.Folders, 1)
		require.Equal(t, folder.Id, listResp.Folders[0].Id)
		requireWireFolderShape(t, listWire.Folders[0])
	})

	t.Run("denied without space access", func(t *testing.T) {
		resp, _ := folderCrudCall(t, nc, &musicapi.MusicFolderCrudRequest{
			UserId:    deniedUser,
			Operation: musicapi.MusicFolderOperationAdd,
			Folder:    musicapi.MusicFolderRef{SpaceProviderId: "sp-secret", Path: "/Secret"},
		})

		require.NotEmpty(t, resp.Error, "ADD without Space access must fail")
		require.Equal(t, musicapi.MusicFolderErrorClassForbidden, resp.ErrorClass)

		// Nothing changed on denial: the user still has no folders.
		listResp, _ := folderCrudCall(t, nc, &musicapi.MusicFolderCrudRequest{
			UserId:    deniedUser,
			Operation: musicapi.MusicFolderOperationList,
		})
		require.Empty(t, listResp.Error)
		require.Empty(t, listResp.Folders)

		count, err := db.Collection("musicFolders").CountDocuments(context.Background(), bson.M{"userId": deniedUser})
		require.NoError(t, err)
		require.Zero(t, count, "a denied ADD must not create a folder record")
	})
}

// TestMusicFolderCrudAddDuplicateRejected covers behavior (2): adding the
// same (userId, spaceProviderId, path) twice is rejected. The contract
// defines no Conflict class, so the test primarily asserts rejection; per the
// WP assumption any non-empty error class is accepted (Invalid expected).
func TestMusicFolderCrudAddDuplicateRejected(t *testing.T) {
	requireIntegration(t)

	const userId = "folders-dup-user"

	nc, db := startMusicProvider(t, map[string][]string{
		userId: {"sp-music"},
	})
	deleteUsersFolders(t, db, userId)

	first, _ := folderCrudCall(t, nc, &musicapi.MusicFolderCrudRequest{
		UserId:    userId,
		Operation: musicapi.MusicFolderOperationAdd,
		Folder:    musicapi.MusicFolderRef{SpaceProviderId: "sp-music", Path: "/Music"},
	})
	require.Empty(t, first.Error, "the first ADD must succeed before testing the duplicate")

	dup, dupWire := folderCrudCall(t, nc, &musicapi.MusicFolderCrudRequest{
		UserId:    userId,
		Operation: musicapi.MusicFolderOperationAdd,
		Folder:    musicapi.MusicFolderRef{SpaceProviderId: "sp-music", Path: "/Music"},
	})
	require.NotEmpty(t, dup.Error, "a duplicate ADD must be rejected")
	t.Logf("duplicate ADD reported class %q", dup.ErrorClass)
	require.NotEmpty(t, dupWire.ErrorClass, "a rejected ADD carries a non-empty errorClass")

	// The duplicate created nothing: the user still has exactly one folder.
	listResp, _ := folderCrudCall(t, nc, &musicapi.MusicFolderCrudRequest{
		UserId:    userId,
		Operation: musicapi.MusicFolderOperationList,
	})
	require.Empty(t, listResp.Error)
	require.Len(t, listResp.Folders, 1)
	require.Equal(t, first.Folders[0].Id, listResp.Folders[0].Id)

	count, err := db.Collection("musicFolders").CountDocuments(context.Background(), bson.M{"userId": userId})
	require.NoError(t, err)
	require.Equal(t, int64(1), count, "the duplicate must not add a second record")
}

// TestMusicFolderCrudListOnlyOwnFolders covers behavior (3): LIST returns
// only the caller's folders (FR-002) - two users, no cross-user leakage.
func TestMusicFolderCrudListOnlyOwnFolders(t *testing.T) {
	requireIntegration(t)

	const alice = "folders-list-alice"
	const bob = "folders-list-bob"
	const stranger = "folders-list-stranger"

	nc, db := startMusicProvider(t, map[string][]string{
		alice: {"sp-alice"},
		bob:   {"sp-bob"},
	})
	deleteUsersFolders(t, db, alice, bob, stranger)

	add := func(userId, spaceProviderId, path string) musicapi.MusicFolderInfo {
		resp, wire := folderCrudCall(t, nc, &musicapi.MusicFolderCrudRequest{
			UserId:    userId,
			Operation: musicapi.MusicFolderOperationAdd,
			Folder:    musicapi.MusicFolderRef{SpaceProviderId: spaceProviderId, Path: path},
		})
		require.Empty(t, resp.Error, "setting up %s's folder %s%s", userId, spaceProviderId, path)
		require.Len(t, resp.Folders, 1)
		requireWireFolderShape(t, wire.Folders[0])
		return resp.Folders[0]
	}

	aliceRock := add(alice, "sp-alice", "/Rock")
	aliceJazz := add(alice, "sp-alice", "/Jazz")
	bobClassical := add(bob, "sp-bob", "/Classical")

	listFor := func(userId string) []musicapi.MusicFolderInfo {
		resp, wire := folderCrudCall(t, nc, &musicapi.MusicFolderCrudRequest{
			UserId:    userId,
			Operation: musicapi.MusicFolderOperationList,
		})
		require.Empty(t, resp.Error)
		require.Len(t, wire.Folders, len(resp.Folders))
		for _, f := range wire.Folders {
			requireWireFolderShape(t, f)
		}
		return resp.Folders
	}

	aliceFolders := listFor(alice)
	require.Len(t, aliceFolders, 2, "LIST shows the caller's complete set")
	require.ElementsMatch(t,
		[]string{aliceRock.Id, aliceJazz.Id},
		[]string{aliceFolders[0].Id, aliceFolders[1].Id})
	for _, f := range aliceFolders {
		require.Equal(t, "sp-alice", f.SpaceProviderId, "no cross-user leakage into alice's list")
	}

	bobFolders := listFor(bob)
	require.Len(t, bobFolders, 1, "LIST shows the caller's complete set")
	require.Equal(t, bobClassical.Id, bobFolders[0].Id)
	require.Equal(t, "sp-bob", bobFolders[0].SpaceProviderId)

	// A third user sees no folders at all - neither Alice's nor Bob's.
	strangerFolders := listFor(stranger)
	require.Empty(t, strangerFolders, "LIST never serves another user's folders (FR-002)")
}

// TestMusicFolderCrudRemoveTouchesNothingElse covers behavior (4): REMOVE
// deletes the folder record and refreshes the ingestion prefix cache (a
// spaces resolve), but pages no file index, requests no audio tags and
// touches no file. FR-006.
func TestMusicFolderCrudRemoveTouchesNothingElse(t *testing.T) {
	requireIntegration(t)

	const userId = "folders-remove-user"

	nc, db := startMusicProvider(t, map[string][]string{
		userId: {"sp-remove"},
	})
	deleteUsersFolders(t, db, userId)
	fileIndex := installEmptyFileIndex(t, nc)

	resolveRequests := recordSubject(t, nc, spaces.SpaceResolveTopic)
	audioTagRequests := recordSubject(t, nc, audiometadata.TagsRequestTopic)

	resp, wire := folderCrudCall(t, nc, &musicapi.MusicFolderCrudRequest{
		UserId:    userId,
		Operation: musicapi.MusicFolderOperationAdd,
		Folder:    musicapi.MusicFolderRef{SpaceProviderId: "sp-remove", Path: "/ToRemove"},
	})
	require.Empty(t, resp.Error, "setting up the folder to remove")
	require.Len(t, resp.Folders, 1)
	folderId := resp.Folders[0].Id
	requireWireFolderShape(t, wire.Folders[0])

	// Let anything the ADD kicked off settle before baselining the counters,
	// so late arrivals from the ADD cannot be mistaken for REMOVE traffic.
	time.Sleep(500 * time.Millisecond)
	require.NoError(t, nc.Flush())
	resolveBefore := resolveRequests.count()
	fileIndexBefore := fileIndex.count()
	audioTagRequestsBefore := audioTagRequests.count()

	removeResp, removeWire := folderCrudCall(t, nc, &musicapi.MusicFolderCrudRequest{
		UserId:    userId,
		Operation: musicapi.MusicFolderOperationRemove,
		Folder:    musicapi.MusicFolderRef{Id: folderId},
	})
	require.Empty(t, removeResp.Error, "removing an own folder must succeed")
	require.Empty(t, removeResp.ErrorClass)
	require.Len(t, removeResp.Folders, 1, "REMOVE returns the removed folder")
	require.Equal(t, folderId, removeResp.Folders[0].Id)
	requireWireFolderShape(t, removeWire.Folders[0])

	// Give a hypothetical stray request time to arrive, then assert none did.
	time.Sleep(500 * time.Millisecond)
	require.NoError(t, nc.Flush())
	_ = resolveBefore // REMOVE refreshes the prefix cache, which resolves the remaining folders
	require.Equal(t, fileIndexBefore, fileIndex.count(), "REMOVE must not page the file index")
	require.Equal(t, audioTagRequestsBefore, audioTagRequests.count(), "REMOVE contacts no audio tags service")

	// The Mongo record is gone...
	count, err := db.Collection("musicFolders").CountDocuments(context.Background(), bson.M{"userId": userId})
	require.NoError(t, err)
	require.Zero(t, count, "REMOVE deletes the folder record")

	// ...and LIST no longer reports it. Files are never touched: the music
	// service is read-only towards files by design (CONTEXT.md), so there is
	// nothing file-side left to assert beyond the stubs above staying quiet.
	listResp, _ := folderCrudCall(t, nc, &musicapi.MusicFolderCrudRequest{
		UserId:    userId,
		Operation: musicapi.MusicFolderOperationList,
	})
	require.Empty(t, listResp.Error)
	require.Empty(t, listResp.Folders)
}

// TestMusicFolderCrudRemoveReapsOrphanTracks: REMOVE tombstones the tracks no
// remaining folder covers and leaves the ones another folder still covers.
func TestMusicFolderCrudRemoveReapsOrphanTracks(t *testing.T) {
	requireIntegration(t)

	const userId = "folders-reap-user"

	nc, db := startMusicProvider(t, map[string][]string{userId: {"sp-reap"}})
	deleteUsersFolders(t, db, userId)
	installEmptyFileIndex(t, nc)
	ctx := context.Background()

	add := func(folderPath string) string {
		resp, _ := folderCrudCall(t, nc, &musicapi.MusicFolderCrudRequest{
			UserId:    userId,
			Operation: musicapi.MusicFolderOperationAdd,
			Folder:    musicapi.MusicFolderRef{SpaceProviderId: "sp-reap", Path: folderPath},
		})
		require.Empty(t, resp.Error)
		require.Len(t, resp.Folders, 1)
		return resp.Folders[0].Id
	}
	outer := add("/Music")
	inner := add("/Music/Jazz")

	seed := func(p string) {
		_, err := db.Collection("tracks").InsertOne(ctx, music.Track{
			Id: bson.NewObjectID(), ProviderId: "physical-sp-reap", Path: p, Dir: path.Dir(p),
			Title: "t", Album: "a", Artist: "x", AlbumId: "al-0000000000000000reap", ArtistId: "ar-0000000000000000reap",
		})
		require.NoError(t, err)
	}
	rock := "/mounted/sp-reap/Music/Rock/a.mp3"
	jazz := "/mounted/sp-reap/Music/Jazz/b.mp3"
	seed(rock)
	seed(jazz)

	deleted := func(p string) bool {
		var tr music.Track
		require.NoError(t, db.Collection("tracks").FindOne(ctx, bson.M{"path": p}).Decode(&tr))
		return tr.Deleted
	}
	remove := func(id string) {
		resp, _ := folderCrudCall(t, nc, &musicapi.MusicFolderCrudRequest{
			UserId: userId, Operation: musicapi.MusicFolderOperationRemove, Folder: musicapi.MusicFolderRef{Id: id},
		})
		require.Empty(t, resp.Error)
	}

	remove(outer)
	require.Eventually(t, func() bool { return deleted(rock) }, 10*time.Second, 50*time.Millisecond,
		"no remaining folder covers the rock track")
	require.False(t, deleted(jazz), "the Jazz folder still covers its track")

	remove(inner)
	require.Eventually(t, func() bool { return deleted(jazz) }, 10*time.Second, 50*time.Millisecond,
		"the last folder covering the track is gone")
}
