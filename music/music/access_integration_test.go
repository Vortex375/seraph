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

// Access integration tests (tasks.md T029), covering the visibility rule of
// specs/001-subsonic-music-library/data-model.md ("Derived views →
// Visibility rule"): a track is visible to a user if and only if it isn't
// deleted, has no tagError, and its (providerId, path) lies under one of the
// user's Music Folders, as freshly resolved through Spaces for this request.
// A miss returns Subsonic error 70 (not found), never 50, so foreign ids
// can't be probed (contracts/subsonic-api.md, "Error codes used").
//
// The three scenarios are:
//
//  1. access revoked (FR-003, SC-006): after the user's Space access is
//     revoked - the resolve stub no longer resolves the Space for the user -
//     search3 returns no tracks and getSong for a previously visible song id
//     returns error 70;
//  2. cross-user isolation (FR-002, SC-006): a second user with no Music
//     Folders gets a plain error 70 for the first user's ids - never 50,
//     never data, and no probeable difference from an id that never existed;
//  3. spaces.changed re-point (FR-003, contracts/music-nats.md): a Space
//     re-pointed at a new physical location via a real spaces.changed event
//     makes the tracks follow the new prefix.
//
// These tests are written first (test-first, like T026/T027): against the
// current code they fail red - the dispatcher reports search3/getSong as
// unsupported (error 0) and no spaces.changed consumer exists yet - and they
// must pass unchanged once T031-T038 (in particular the T037 spaces.changed
// consumer and the T038 browse handlers) land.
//
// Track seeding goes straight into Mongo (the assumption of T029): folder
// CRUD (T031) and ingest (T033) are not implemented yet either, and the
// access tests exercise the read side only, so a deterministic seeded Track
// document isolates them from the ingest pipeline. The re-point scenario
// additionally drives the ingest pipeline through a real FileChanged event,
// because "tracks follow the new prefix" is only observable at the boundary
// where indexed tracks meet the Subsonic responses.

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"umbasa.net/seraph/audio-metadata/audiometadata"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/music/music"
	"umbasa.net/seraph/spaces/spaces"
	"umbasa.net/seraph/subsonic/spec"
	"umbasa.net/seraph/subsonic/specid"
)

// accessStubSpace is one stubbed Space of the access tests: which users may
// see it and where it currently points.
type accessStubSpace struct {
	// id is the Space's id in hex ObjectID form - the form
	// events.SpaceChangedEvent.SpaceID carries in production - so the
	// published spaces.changed events are shaped exactly like the real
	// spaces service's.
	id              string
	spaceProviderId string
	users           []string
	providerId      string
	path            string
}

// accessResolveStub is a MUTABLE stand-in for the `spaces` service: unlike
// the static subscribeSpaceResolve stub, its tests mutate the Space records
// mid-test (revoking access, re-pointing a Space) and publish real
// spaces.changed events - the pattern of
// gallery/gallery/spaceschanged_integration_test.go's stubSpaces. It answers
// spaces.resolve (the per-request visibility resolution), spaces.crud READ
// (so a spaces.changed handler can look a Space's fileProviders up by id,
// the way gallery's reactToSpaceChanged does), and publishes on the
// SERAPH_SPACES_CHANGED stream.
type accessResolveStub struct {
	t  *testing.T
	nc *nats.Conn

	mu     sync.Mutex
	spaces map[string]*accessStubSpace // by spaceProviderId

	// crudFailures makes the next N spaces.crud READs answer with an error
	// instead of the Space record - a transient spaces-service failure for
	// the spaces.changed handler's reference check (see
	// spaceschanged_integration_test.go).
	crudFailures int
	// crudReads counts every spaces.crud READ the stub has seen, so tests
	// can observe redelivery of an unacked spaces.changed message.
	crudReads atomic.Int32
}

func newAccessResolveStub(t *testing.T, nc *nats.Conn) *accessResolveStub {
	t.Helper()

	s := &accessResolveStub{
		t:      t,
		nc:     nc,
		spaces: make(map[string]*accessStubSpace),
	}

	resolveSub, err := nc.Subscribe(spaces.SpaceResolveTopic, s.handleResolve)
	require.NoError(t, err)
	t.Cleanup(func() { resolveSub.Unsubscribe() })

	crudSub, err := nc.Subscribe(spaces.SpaceCrudTopic, s.handleCrud)
	require.NoError(t, err)
	t.Cleanup(func() { crudSub.Unsubscribe() })

	require.NoError(t, nc.Flush())

	return s
}

// handleResolve answers a SpaceResolveRequest from the current records: a
// user who may see the Space gets its current physical mount, anyone else
// gets the empty response - the same "no access" shape the static stub and
// the real service use.
func (s *accessResolveStub) handleResolve(msg *nats.Msg) {
	req := spaces.SpaceResolveRequest{}
	json.Unmarshal(msg.Data, &req)

	resp := spaces.SpaceResolveResponse{}

	s.mu.Lock()
	for _, rec := range s.spaces {
		if rec.spaceProviderId != req.SpaceProviderId {
			continue
		}
		for _, u := range rec.users {
			if u == req.UserId {
				resp.ProviderId = rec.providerId
				resp.Path = rec.path
				break
			}
		}
	}
	s.mu.Unlock()

	data, _ := json.Marshal(&resp)
	msg.Respond(data)
}

// handleCrud answers the spaces.crud READ shape a spaces.changed handler
// sends to look up a Space's fileProviders by id (see
// gallery/gallery/spaceschanged.go's reactToSpaceChanged).
func (s *accessResolveStub) handleCrud(msg *nats.Msg) {
	var req struct {
		Operation string `json:"operation"`
		Space     struct {
			Id string `json:"id"`
		} `json:"space"`
	}
	json.Unmarshal(msg.Data, &req)

	type wireFileProvider struct {
		SpaceProviderId string `json:"spaceProviderId"`
		ProviderId      string `json:"providerId"`
		Path            string `json:"path"`
	}
	type wireSpace struct {
		Id            string             `json:"id"`
		FileProviders []wireFileProvider `json:"fileProviders"`
	}
	resp := struct {
		Error string      `json:"error"`
		Space []wireSpace `json:"space"`
	}{}

	if req.Operation == "READ" && req.Space.Id != "" {
		s.crudReads.Add(1)

		s.mu.Lock()
		if s.crudFailures > 0 {
			// inject the transient failure: answer with an error, exactly
			// like the real service reports an unreachable database
			s.crudFailures--
			s.mu.Unlock()

			data, _ := json.Marshal(&struct {
				Error string `json:"error"`
			}{Error: "injected transient failure"})
			msg.Respond(data)
			return
		}

		for _, rec := range s.spaces {
			if rec.id == req.Space.Id {
				resp.Space = []wireSpace{{
					Id: rec.id,
					FileProviders: []wireFileProvider{{
						SpaceProviderId: rec.spaceProviderId,
						ProviderId:      rec.providerId,
						Path:            rec.path,
					}},
				}}
			}
		}
		s.mu.Unlock()
	}

	data, _ := json.Marshal(&resp)
	msg.Respond(data)
}

// addSpace registers a Space the given user may see, mounted at
// (providerId, mountPath), and returns its hex ObjectID. It does not publish
// spaces.changed, matching real CREATE.
func (s *accessResolveStub) addSpace(userId, spaceProviderId, providerId, mountPath string) string {
	s.t.Helper()

	id := bson.NewObjectID().Hex()

	s.mu.Lock()
	s.spaces[spaceProviderId] = &accessStubSpace{
		id:              id,
		spaceProviderId: spaceProviderId,
		users:           []string{userId},
		providerId:      providerId,
		path:            mountPath,
	}
	s.mu.Unlock()

	return id
}

// rePoint moves the Space to a new physical provider/mount - an
// administrator re-pointing a Space at a different location while keeping
// its spaceProviderId - and publishes the spaces.changed "updated" event the
// real spaces service publishes for the same UPDATE.
func (s *accessResolveStub) rePoint(spaceProviderId, providerId, mountPath string) {
	s.t.Helper()

	s.mu.Lock()
	rec := s.spaces[spaceProviderId]
	require.NotNil(s.t, rec, "unknown space %q", spaceProviderId)
	rec.providerId = providerId
	rec.path = mountPath
	spaceId := rec.id
	s.mu.Unlock()

	s.publishSpaceChanged(spaceId, events.SpaceChangedEventUpdated)
}

// revokeUser removes the user from every Space's users list - access being
// revoked - and publishes spaces.changed "updated" for each affected Space.
// The query path needs no event (visibility resolves fresh per request), but
// publishing mirrors what the real spaces service does.
func (s *accessResolveStub) revokeUser(userId string) {
	s.t.Helper()

	s.mu.Lock()
	var affected []string
	for _, rec := range s.spaces {
		kept := rec.users[:0:0]
		for _, u := range rec.users {
			if u != userId {
				kept = append(kept, u)
			}
		}
		if len(kept) != len(rec.users) {
			rec.users = kept
			affected = append(affected, rec.id)
		}
	}
	s.mu.Unlock()

	for _, spaceId := range affected {
		s.publishSpaceChanged(spaceId, events.SpaceChangedEventUpdated)
	}
}

// deleteSpace removes the Space record entirely - simulating DELETE - and
// publishes the "deleted" event the real spaces service publishes for the
// same DELETE. After this, spaces.crud READ for the Space returns no
// documents, exactly like the real service after FindOneAndDelete.
func (s *accessResolveStub) deleteSpace(spaceProviderId string) {
	s.t.Helper()

	s.mu.Lock()
	var spaceId string
	for key, rec := range s.spaces {
		if rec.spaceProviderId == spaceProviderId {
			spaceId = rec.id
			delete(s.spaces, key)
			break
		}
	}
	s.mu.Unlock()

	require.NotEmpty(s.t, spaceId, "unknown space %q", spaceProviderId)

	s.publishSpaceChanged(spaceId, events.SpaceChangedEventDeleted)
}

// failNextCrudReads makes the next n spaces.crud READs answer with an error
// instead of the Space record - the transient spaces-service failure the
// spaces.changed handler must survive by leaving its message unacked for
// JetStream redelivery (see spaceschanged_integration_test.go).
func (s *accessResolveStub) failNextCrudReads(n int) {
	s.t.Helper()

	s.mu.Lock()
	s.crudFailures = n
	s.mu.Unlock()
}

// crudReadCount returns how many spaces.crud READs the stub has seen.
func (s *accessResolveStub) crudReadCount() int32 {
	return s.crudReads.Load()
}

func (s *accessResolveStub) publishSpaceChanged(spaceId, change string) {
	s.t.Helper()

	ev := events.SpaceChangedEvent{
		Event:   events.Event{ID: uuid.NewString(), Version: 1},
		SpaceID: spaceId,
		Change:  change,
	}
	data, err := ev.Marshal()
	require.NoError(s.t, err)

	topic := fmt.Sprintf(events.SpaceChangedTopicPattern, spaceId)
	require.NoError(s.t, s.nc.Publish(topic, data))
	require.NoError(s.t, s.nc.Flush())
}

// ensureSpaceChangedStream creates (or reattaches to) the
// SERAPH_SPACES_CHANGED stream spaces.changed is published on. The music
// provider's own consumer (T037) will own this stream in production; until
// it lands the tests create it themselves, exactly like
// identity_integration_test.go's ensureFileChangedStream does for the
// file-change stream. CreateOrUpdateStream is idempotent, so the tests keep
// working once T037 creates the same stream.
func ensureSpaceChangedStream(t *testing.T, nc *nats.Conn) {
	t.Helper()

	js, err := jetstream.New(nc)
	require.NoError(t, err)

	_, err = js.CreateOrUpdateStream(context.Background(), jetstream.StreamConfig{
		Name:     events.SpaceChangedStream,
		Subjects: []string{events.SpaceChangedTopic},
	})
	require.NoError(t, err)
}

// clearAccessData wipes the shared read model so each access test starts
// from an isolated set regardless of what earlier tests left behind.
func clearAccessData(t *testing.T, db *mongo.Database) {
	t.Helper()
	clearMusicData(t, db)
}

// seedAccessFolder inserts a MusicFolder document directly into Mongo (the
// folder CRUD, T031, is not implemented yet). The persisted physical
// resolution matches the stub's current mount; the visibility rule resolves
// the folder through Spaces fresh per request anyway.
func seedAccessFolder(t *testing.T, db *mongo.Database, userId, spaceProviderId, folderPath, providerId, mountPath string) bson.ObjectID {
	t.Helper()

	id := bson.NewObjectID()
	_, err := db.Collection("musicFolders").InsertOne(context.Background(), bson.M{
		"_id":                id,
		"userId":             userId,
		"spaceProviderId":    spaceProviderId,
		"path":               folderPath,
		"physicalProviderId": providerId,
		"physicalPath":       path.Join(mountPath, folderPath),
		"backfillDone":       true,
		"backfillCursor":     "",
		"rescanRunning":      false,
		"createdAt":          time.Now().UnixMilli(),
	})
	require.NoError(t, err)
	return id
}

// seedAccessTrack inserts a live, tag-clean Track document at
// (providerId, filePath) with the given song id - a track that satisfies the
// visibility rule's "not deleted, no tagError" conditions, positioned by the
// caller under (or outside) the user's Music Folders.
func seedAccessTrack(t *testing.T, db *mongo.Database, id bson.ObjectID, providerId, filePath, title string) {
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
		Artist:      "Access Artist",
		Album:       "Access Album",
		AlbumArtist: "Access Artist",
		AlbumId:     "al-000000000000000000a1",
		ArtistId:    "ar-000000000000000000b1",
		Search:      strings.ToLower(title + " access artist access album access artist"),
		CreatedAt:   time.Now().UnixMilli(),
	}
	_, err := db.Collection("tracks").InsertOne(context.Background(), track)
	require.NoError(t, err)
}

// startAccessProvider brings up the music provider for an access test: it
// wipes the read model, installs the mutable Space resolver and the
// spaces.changed stream, runs the test's seeding, and only then starts the
// provider, so the startup prefix-cache refresh sees the seeded folders -
// the ordering of startIngestProvider.
func startAccessProvider(t *testing.T, seed func(db *mongo.Database)) (*nats.Conn, *mongo.Database, *accessResolveStub) {
	t.Helper()

	provider, nc, db := getMusicProvider(t)

	clearAccessData(t, db)

	stub := newAccessResolveStub(t, nc)
	ensureSpaceChangedStream(t, nc)
	ensureFileChangedStream(t, nc)

	if seed != nil {
		seed(db)
	}

	require.NoError(t, provider.Start())
	t.Cleanup(func() {
		provider.Stop()
		nc.Close()
	})

	return nc, db, stub
}

// accessSearch3 runs search3 with the given query for the user and returns
// its song results. An empty result - whether the response carries no
// searchResult3 at all or an empty one - is a nil slice.
func accessSearch3Tracks(t *testing.T, nc *nats.Conn, userId, query string) []*spec.TrackChild {
	t.Helper()

	res := subsonicCall(t, nc, userId, "search3", map[string][]string{"query": {query}})
	require.Nil(t, res.Error, "search3 must not error, got %+v", res.Error)

	body := spec.Response{}
	require.NoError(t, json.Unmarshal(res.Body, &body), "decoding search3 body: %s", res.Body)

	if body.SearchResultThree == nil {
		return nil
	}
	return body.SearchResultThree.Tracks
}

// accessGetSong runs getSong for the user and song id and returns the raw
// response, so callers can assert on either a successful song or the error.
func accessGetSong(t *testing.T, nc *nats.Conn, userId, songId string) *music.MusicSubsonicResponse {
	t.Helper()
	return subsonicCall(t, nc, userId, "getSong", map[string][]string{"id": {songId}})
}

// accessRequireSong asserts a getSong succeeded and returns the song.
func accessRequireSong(t *testing.T, res *music.MusicSubsonicResponse) *spec.TrackChild {
	t.Helper()

	require.NotNil(t, res, "getSong returned no response")
	// Format the pointer itself, not res.Error.Code/.Message: testify
	// evaluates msgAndArgs eagerly, and a nil *spec.Error must not be
	// dereferenced when the call SUCCEEDS (fmt renders it as <nil>).
	require.Nil(t, res.Error, "getSong must succeed, got %+v", res.Error)

	body := spec.Response{}
	require.NoError(t, json.Unmarshal(res.Body, &body), "decoding getSong body: %s", res.Body)
	require.NotNil(t, body.Track, "getSong must return the song")
	return body.Track
}

// requireAccessNotFound asserts the response is the plain "not found or not
// visible" error of contracts/subsonic-api.md: Subsonic error 70 - never 50,
// which would confirm the id exists - and no data on the response. The
// assertions are on spec.Error.Code and the payload only, never on the
// error text.
func requireAccessNotFound(t *testing.T, res *music.MusicSubsonicResponse) {
	t.Helper()

	require.NotNil(t, res.Error, "expected a Subsonic error, got body: %s", res.Body)
	require.Equal(t, 70, res.Error.Code,
		"expected error 70 (not found / not visible, never 50), got code %d", res.Error.Code)

	body := spec.Response{}
	require.NoError(t, json.Unmarshal(res.Body, &body), "decoding error body: %s", res.Body)
	require.Nil(t, body.Track, "an error response must carry no song")
	require.Nil(t, body.SearchResultThree, "an error response must carry no search result")
	require.Nil(t, body.Directory, "an error response must carry no directory")
}

func accessTrackId(tr *spec.TrackChild) string {
	if tr == nil || tr.ID == nil {
		return ""
	}
	return *tr.ID
}

// TestAccessRevokedHidesTracks is T029 scenario 1 (FR-003, SC-006): once the
// user's Space access is revoked, the tracks it held disappear from the
// user's view - search3 returns empty and getSong for a previously visible
// song id returns error 70. The revocation is effected the way the real
// system experiences it: the Space resolve no longer answers access for the
// user (and spaces.changed announces it).
func TestAccessRevokedHidesTracks(t *testing.T) {
	requireIntegration(t)

	const userId = "access-revoke-user"
	const spaceProviderId = "access-space-revoke"
	const providerId = "phys-access-revoke"
	const mountPath = "/mounted/access-revoke"

	nc, db, stub := startAccessProvider(t, nil)
	stub.addSpace(userId, spaceProviderId, providerId, mountPath)

	seedAccessFolder(t, db, userId, spaceProviderId, "/albums", providerId, mountPath)
	songId := bson.NewObjectID()
	seedAccessTrack(t, db, songId, providerId, mountPath+"/albums/revoked-song.mp3", "Revoked Song")

	// Sanity: while the access holds, the track is visible - search3 lists
	// it and getSong returns it. (Fails red today: the dispatcher reports
	// search3/getSong as unsupported, error 0.)
	tracks := accessSearch3Tracks(t, nc, userId, "")
	require.Len(t, tracks, 1, "the seeded track must be visible while access holds")
	require.Equal(t, songId.Hex(), accessTrackId(tracks[0]))

	song := accessRequireSong(t, accessGetSong(t, nc, userId, songId.Hex()))
	require.Equal(t, "Revoked Song", song.Title)

	// Revoke: the Space no longer resolves for the user, and spaces.changed
	// announces it.
	stub.revokeUser(userId)

	// The query path resolves the folders fresh per request (FR-003), so
	// search3 must go empty; poll in case an implementation caches the
	// resolution briefly.
	require.Eventually(t, func() bool {
		return len(accessSearch3Tracks(t, nc, userId, "")) == 0
	}, 10*time.Second, 100*time.Millisecond,
		"search3 must be empty once the Space access is revoked (SC-006)")

	// And the previously visible song id is now a plain 70: not found,
	// never 50, no data.
	requireAccessNotFound(t, accessGetSong(t, nc, userId, songId.Hex()))
}

// TestAccessForeignUserIdsReportNotFound is T029 scenario 2 (FR-002,
// SC-006): a second user with no Music Folders of their own gets a plain
// error 70 for the first user's ids - on every id-shaped lookup - never 50,
// never data, and no probeable difference from an id that never existed.
func TestAccessForeignUserIdsReportNotFound(t *testing.T) {
	requireIntegration(t)

	const owner = "access-owner-user"
	const stranger = "access-stranger-user"
	const spaceProviderId = "access-space-foreign"
	const providerId = "phys-access-foreign"
	const mountPath = "/mounted/access-foreign"

	nc, db, stub := startAccessProvider(t, nil)
	stub.addSpace(owner, spaceProviderId, providerId, mountPath)

	folderId := seedAccessFolder(t, db, owner, spaceProviderId, "/albums", providerId, mountPath)
	songId := bson.NewObjectID()
	seedAccessTrack(t, db, songId, providerId, mountPath+"/albums/foreign-song.mp3", "Foreign Song")

	// Sanity: the owner sees the track (red today: search3 is unsupported).
	tracks := accessSearch3Tracks(t, nc, owner, "")
	require.Len(t, tracks, 1, "the owner must see their own track")
	require.Equal(t, songId.Hex(), accessTrackId(tracks[0]))

	// The stranger has no Music Folders at all: the owner's song id is a
	// plain 70.
	foreignSong := accessGetSong(t, nc, stranger, songId.Hex())
	requireAccessNotFound(t, foreignSong)

	// No probeable difference from a missing id: an id that never existed
	// reports the very same error, indistinguishable from the foreign one.
	missingSong := accessGetSong(t, nc, stranger, bson.NewObjectID().Hex())
	requireAccessNotFound(t, missingSong)
	require.Equal(t, foreignSong.Error.Code, missingSong.Error.Code,
		"a foreign id and a missing id must not be distinguishable")

	// The other id-shaped lookups behave the same. The owner's Music Folder
	// root is its own directory id (contracts/subsonic-api.md, Id formats:
	// d:<base64url(musicFolderId + "/" + relPath)>, with an empty relPath
	// for the root), computed here with the shared specid encoder. The
	// owner can browse it - sanity, red today like the rest - and the
	// stranger asking for the very same id gets a plain 70: a foreign user
	// cannot probe the owner's folder root.
	folderRootId, err := specid.NewDirectoryID(folderId.Hex(), "")
	require.NoError(t, err)

	ownerDir := subsonicCall(t, nc, owner, "getMusicDirectory", map[string][]string{"id": {folderRootId.String()}})
	require.Nil(t, ownerDir.Error, "the owner must be able to browse their own folder root, got %+v", ownerDir.Error)

	dirRes := subsonicCall(t, nc, stranger, "getMusicDirectory", map[string][]string{"id": {folderRootId.String()}})
	requireAccessNotFound(t, dirRes)

	// And the stranger's library is simply empty - no leakage of the
	// owner's tracks into search3 (FR-002).
	require.Empty(t, accessSearch3Tracks(t, nc, stranger, ""),
		"a user with no Music Folders must see no tracks (FR-002)")
}

// TestAccessRepointFollowsSpace is T029 scenario 3 (FR-003,
// contracts/music-nats.md): a spaces.changed event that re-points a Space at
// a new physical location makes the tracks follow the new prefix. The test
// publishes a real events.SpaceChangedEvent - as
// gallery/gallery/spaceschanged_integration_test.go does - after which the
// resolve stub maps the Space to the new mount: a file created at the NEW
// prefix is ingested and shows up in search3/getSong, while the Space's OLD
// prefix is no longer accepted and the track that lived there is no longer
// visible (the visibility rule resolves the folder through Spaces fresh per
// request).
func TestAccessRepointFollowsSpace(t *testing.T) {
	requireIntegration(t)

	const userId = "access-repoint-user"
	const spaceProviderId = "access-space-repoint"
	const oldProviderId = "phys-access-repoint-old"
	const oldMountPath = "/mounted/access-repoint-old"
	const newProviderId = "phys-access-repoint-new"
	const newMountPath = "/mounted/access-repoint-new"

	nc, db, stub := startAccessProvider(t, nil)
	stub.addSpace(userId, spaceProviderId, oldProviderId, oldMountPath)

	seedAccessFolder(t, db, userId, spaceProviderId, "/albums", oldProviderId, oldMountPath)
	oldSongId := bson.NewObjectID()
	seedAccessTrack(t, db, oldSongId, oldProviderId, oldMountPath+"/albums/old-song.mp3", "Old Repoint Song")

	// Sanity: while the Space points at the old mount, the track is visible
	// (red today: search3 is unsupported).
	tracks := accessSearch3Tracks(t, nc, userId, "")
	require.Len(t, tracks, 1, "the seeded track must be visible before the re-point")
	require.Equal(t, oldSongId.Hex(), accessTrackId(tracks[0]))

	// Re-point: the Space's files move to a new physical provider/path and
	// spaces.changed reports the new location, exactly as the real spaces
	// service does for an administrator's UPDATE.
	stub.rePoint(spaceProviderId, newProviderId, newMountPath)

	// The track that lived at the OLD prefix is no longer under any of the
	// user's freshly resolved Music Folders, so it drops out of the view.
	require.Eventually(t, func() bool {
		return len(accessSearch3Tracks(t, nc, userId, "")) == 0
	}, 10*time.Second, 100*time.Millisecond,
		"tracks at the old prefix must not stay visible after the re-point")
	requireAccessNotFound(t, accessGetSong(t, nc, userId, oldSongId.Hex()))

	// Ingestion follows the re-point: a file created at the NEW prefix is
	// indexed (the spaces.changed consumer, T037, re-resolves the ingest
	// prefix cache) and browsable through the new resolution.
	newPath := newMountPath + "/albums/new-song.mp3"
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		tagsKey(newProviderId, newPath): {
			Title:       "New Repoint Song",
			Artist:      "Access Artist",
			Album:       "Access Album",
			AlbumArtist: "Access Artist",
		},
	})
	publishFileChanged(t, nc, newProviderId, newPath, events.FileChangedEventCreated, 4321, time.Now().Unix(), "audio/mpeg")

	track := waitForTrack(t, db, newProviderId, newPath)

	// search3/getSong reflect the new resolution: the track indexed at the
	// new prefix is visible to the user.
	newSongId := track.Id.Hex()
	require.Eventually(t, func() bool {
		for _, tr := range accessSearch3Tracks(t, nc, userId, "") {
			if accessTrackId(tr) == newSongId {
				return true
			}
		}
		return false
	}, 10*time.Second, 100*time.Millisecond,
		"search3 must list the track indexed at the Space's new location")

	song := accessRequireSong(t, accessGetSong(t, nc, userId, newSongId))
	require.Equal(t, "New Repoint Song", song.Title)

	// And the OLD prefix is rejected by ingestion: a file created there
	// after the re-point must not appear (the prefix cache followed the
	// spaces.changed event). This is a negative assertion, so it cannot be
	// polled for absence: a fixed grace period suffices because a wrongly
	// stale cache would accept the event within milliseconds of the publish
	// (the same pattern as gallery's TestIngestionFollowsRePointedSpace).
	stalePath := oldMountPath + "/albums/late-song.mp3"
	publishFileChanged(t, nc, oldProviderId, stalePath, events.FileChangedEventCreated, 999, time.Now().Unix(), "audio/mpeg")

	time.Sleep(500 * time.Millisecond)
	require.NoError(t, nc.Flush())
	assert.Nil(t, findTrack(t, db, oldProviderId, stalePath),
		"ingest kept accepting events at the OLD physical path after the re-point")
}
