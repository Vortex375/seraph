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

// Spaces.changed consumer integration tests (T037), ported from
// gallery/gallery/spaceschanged_integration_test.go's stubSpaces pattern:
// the tests drive the music service's REAL durable JetStream consumer
// (SERAPH_MUSIC_SPACES_CHANGED, see spaceschanged.go) end to end - the
// accessResolveStub answers spaces.resolve/spaces.crud and publishes real
// events.SpaceChangedEvent messages on events.SpaceChangedStream, and the
// provider's own consumer reacts - rather than calling any handler function
// directly (Constitution Principle IV).
//
// With the ingestion pipeline live (ingest.go), the four gallery scenarios
// are observable at their real boundary - FileChanged events becoming (or
// ceasing to become) Tracks through the prefix cache:
//
//  1. TestIngestionFollowsRePointedSpace: a re-pointed Space makes the
//     prefix cache follow it - events at the NEW physical location are
//     ingested, ones at the OLD location are no longer accepted;
//  2. TestIngestionStopsAfterAccessRevoked: a Space losing its user makes
//     the cache drop the folder - further events under its (now stale)
//     physical location are not ingested;
//  3. TestDeletedSpaceLeavesFolderHarmlesslyUnresolvable: deleting a Space
//     always forces a full refresh (its spaceProviderId(s) are unknowable
//     once the document is gone); the deleted Space's folder becomes
//     harmlessly unresolvable while a surviving folder keeps working;
//  4. TestSpaceChangedForUnreferencedSpaceIsIgnoredCheaply: a Space no
//     Music Folder references costs one crud READ and ZERO per-folder
//     resolves.
//
// Plus the consumer's ack taxonomy:
//
//  5. TestMalformedSpaceChangedEventIsAckedAndConsumerKeepsProcessing: a
//     payload that never parses is acked immediately (never redeliverable)
//     and the consumer keeps processing subsequent events;
//  6. TestTransientCrudFailureLeavesMessageUnackedAndRedelivers: a transient
//     spaces.crud failure leaves the message unacked so JetStream redelivers
//     it, and the redelivered message completes the refresh.

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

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
)

// findMusicFolder reads back the single Music Folder of userId, or nil when
// the user has none.
func findMusicFolder(t *testing.T, db *mongo.Database, userId string) *music.MusicFolder {
	t.Helper()

	var folder music.MusicFolder
	err := db.Collection("musicFolders").FindOne(context.Background(), bson.M{"userId": userId}).Decode(&folder)
	if err == mongo.ErrNoDocuments {
		return nil
	}
	require.NoError(t, err)
	return &folder
}

// requireFolderPrefix polls until the user's Music Folder's persisted
// physical prefix is (providerId, physicalPath) - the observable signature
// that a refreshPrefixCache pass has run and followed the Space's current
// resolution (the refresh persists every successfully resolved prefix).
func requireFolderPrefix(t *testing.T, db *mongo.Database, userId, providerId, physicalPath string) {
	t.Helper()

	require.Eventually(t, func() bool {
		folder := findMusicFolder(t, db, userId)
		return folder != nil &&
			folder.PhysicalProviderId == providerId &&
			folder.PhysicalPath == physicalPath
	}, 10*time.Second, 100*time.Millisecond,
		"the prefix cache did not follow the Space to (%s, %s)", providerId, physicalPath)
}

// spacesChangedConsumerInfo fetches the live info of the service's durable
// spaces.changed consumer, so tests can observe its ack/redelivery state
// directly instead of guessing from side effects.
func spacesChangedConsumerInfo(t *testing.T, nc *nats.Conn) *jetstream.ConsumerInfo {
	t.Helper()

	js, err := jetstream.New(nc)
	require.NoError(t, err)

	stream, err := js.CreateOrUpdateStream(context.Background(), jetstream.StreamConfig{
		Name:     events.SpaceChangedStream,
		Subjects: []string{events.SpaceChangedTopic},
	})
	require.NoError(t, err)

	cons, err := stream.Consumer(context.Background(), "SERAPH_MUSIC_SPACES_CHANGED")
	require.NoError(t, err)

	info, err := cons.Info(context.Background())
	require.NoError(t, err)
	return info
}

// countSpaceResolves installs a passive subscriber that counts every
// SpaceResolveRequest the music service issues from this point on - the
// observable signature of a prefix-cache refresh (the refresh re-resolves
// every configured folder). It does not respond, so it cannot interfere
// with the stub resolver's answers.
func countSpaceResolves(t *testing.T, nc *nats.Conn) *atomic.Int32 {
	t.Helper()

	var count atomic.Int32
	sub, err := nc.Subscribe(spaces.SpaceResolveTopic, func(msg *nats.Msg) {
		count.Add(1)
	})
	require.NoError(t, err)
	t.Cleanup(func() { sub.Unsubscribe() })
	require.NoError(t, nc.Flush())

	return &count
}

// TestIngestionFollowsRePointedSpace covers the ticket's mandated case
// (FR-003): after a Space is re-pointed at a different File Provider (same
// spaceProviderId, new physical providerId/path) and its real spaces.changed
// event is published, the ingestion prefix cache follows it - a file-change
// event at the NEW physical path is ingested into a Track, and one at the
// OLD physical path is no longer accepted.
func TestIngestionFollowsRePointedSpace(t *testing.T) {
	requireIntegration(t)

	const userId = "sc-repoint-user"
	const spaceProviderId = "sc-repoint-space"
	const oldProviderId = "phys-sc-repoint-old"
	const oldMountPath = "/mounted/sc-repoint-old"
	const newProviderId = "phys-sc-repoint-new"
	const newMountPath = "/mounted/sc-repoint-new"

	nc, db, stub := startAccessProvider(t, func(db *mongo.Database) {
		seedAccessFolder(t, db, userId, spaceProviderId, "/albums", oldProviderId, oldMountPath)
	})
	resolveCount := countSpaceResolves(t, nc)
	spaceId := stub.addSpace(userId, spaceProviderId, oldProviderId, oldMountPath)

	// Warm the prefix cache: a real ADD resolves the folder through Spaces
	// when it is inserted, but here the Space record only comes into
	// existence after the provider started (the startup refresh saw no
	// Space and excluded the folder), so announce the Space once - the very
	// reaction any spaces.changed for a referenced Space triggers - and
	// wait for that refresh pass to land.
	stub.publishSpaceChanged(spaceId, events.SpaceChangedEventUpdated)
	require.Eventually(t, func() bool {
		return resolveCount.Load() > 0
	}, 10*time.Second, 100*time.Millisecond, "the warming spaces.changed did not trigger a prefix refresh")

	// sanity: before the re-point, ingestion accepts events at the OLD
	// physical location
	oldPath := oldMountPath + "/albums/before.mp3"
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		tagsKey(oldProviderId, oldPath): {Title: "Before Repoint"},
	})
	publishFileChanged(t, nc, oldProviderId, oldPath, events.FileChangedEventCreated, 1234, time.Now().Unix(), "audio/mpeg")
	waitForTrack(t, db, oldProviderId, oldPath)

	// re-point the Space at a different physical provider/path, same
	// spaceProviderId - this is what an administrator does when moving a
	// Space to a new File Provider
	stub.rePoint(spaceProviderId, newProviderId, newMountPath)

	// the cache invalidation is asynchronous (a durable JetStream consumer
	// reacting to the published event), so the refreshed persisted prefix -
	// which the refresh writes as it re-resolves - is polled for
	requireFolderPrefix(t, db, userId, newProviderId, newMountPath+"/albums")

	// the persisted prefix is written just before the cache set swaps; give
	// that swap the moment to land before the negative assertion below
	time.Sleep(300 * time.Millisecond)

	// ingestion follows the re-point: a file created at the NEW physical
	// path is accepted
	newPath := newMountPath + "/albums/after.mp3"
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		tagsKey(newProviderId, newPath): {Title: "After Repoint"},
	})
	publishFileChanged(t, nc, newProviderId, newPath, events.FileChangedEventCreated, 1234, time.Now().Unix(), "audio/mpeg")
	waitForTrack(t, db, newProviderId, newPath)

	// and the OLD path must now be REJECTED: a fresh file published there
	// after the re-point must not appear
	oldPathAfter := oldMountPath + "/albums/after-repoint.mp3"
	publishFileChanged(t, nc, oldProviderId, oldPathAfter, events.FileChangedEventCreated, 1234, time.Now().Unix(), "audio/mpeg")

	// give ingestion a moment to (wrongly) accept it if the cache were still
	// stale, then assert it did not
	time.Sleep(500 * time.Millisecond)
	require.NoError(t, nc.Flush())
	assert.Nil(t, findTrack(t, db, oldProviderId, oldPathAfter),
		"ingest kept accepting events at the OLD physical path after the Space was re-pointed")
}

// TestIngestionStopsAfterAccessRevoked covers: a Space losing its last user
// (access revoked) makes the ingestion prefix cache drop the referencing
// Music Folder - further file-change events under its (now stale) physical
// location are no longer ingested. (The query path already re-resolves
// fresh per request, so this is the ingestion-side effect the cache
// invalidation exists for.)
func TestIngestionStopsAfterAccessRevoked(t *testing.T) {
	requireIntegration(t)

	const userId = "sc-revoke-user"
	const spaceProviderId = "sc-revoke-space"
	const providerId = "phys-sc-revoke"
	const mountPath = "/mounted/sc-revoke"

	nc, db, stub := startAccessProvider(t, func(db *mongo.Database) {
		seedAccessFolder(t, db, userId, spaceProviderId, "/albums", providerId, mountPath)
	})
	resolveCount := countSpaceResolves(t, nc)
	spaceId := stub.addSpace(userId, spaceProviderId, providerId, mountPath)

	// Warm the prefix cache (see TestIngestionFollowsRePointedSpace): the
	// Space record only exists after the provider started, so announce it
	// once and wait for that refresh pass to land.
	stub.publishSpaceChanged(spaceId, events.SpaceChangedEventUpdated)
	require.Eventually(t, func() bool {
		return resolveCount.Load() > 0
	}, 10*time.Second, 100*time.Millisecond, "the warming spaces.changed did not trigger a prefix refresh")

	// sanity: while the access holds, ingestion accepts events under the
	// Space's mount
	seededPath := mountPath + "/albums/while-access-holds.mp3"
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		tagsKey(providerId, seededPath): {Title: "While Access Holds"},
	})
	publishFileChanged(t, nc, providerId, seededPath, events.FileChangedEventCreated, 1234, time.Now().Unix(), "audio/mpeg")
	waitForTrack(t, db, providerId, seededPath)

	// The revocation's refresh is what updates the cache: one configured
	// folder means one SpaceResolveRequest per refresh pass.
	baseline := resolveCount.Load()

	// Revoke: the Space no longer resolves for the user, and spaces.changed
	// announces it (exactly as the real spaces service does).
	stub.revokeUser(userId)

	// wait for the post-revocation refresh pass to have run (it
	// re-resolves every configured folder and drops the ones that no
	// longer resolve)
	require.Eventually(t, func() bool {
		return resolveCount.Load() > baseline
	}, 10*time.Second, 100*time.Millisecond,
		"the revocation did not trigger a prefix refresh")

	// the counter sees the resolve REQUEST; give the refresh the moment to
	// finish swapping the cache set before the negative assertion below -
	// the same fixed-grace pattern gallery uses for its negative checks
	time.Sleep(300 * time.Millisecond)

	// a fresh file under the now-stale physical location must NOT be
	// ingested anymore
	latePath := mountPath + "/albums/after-revoke.mp3"
	publishFileChanged(t, nc, providerId, latePath, events.FileChangedEventCreated, 1234, time.Now().Unix(), "audio/mpeg")

	time.Sleep(500 * time.Millisecond)
	require.NoError(t, nc.Flush())
	assert.Nil(t, findTrack(t, db, providerId, latePath),
		"ingest kept accepting events for a Space whose access was revoked")
}

// TestDeletedSpaceLeavesFolderHarmlesslyUnresolvable covers: deleting a
// Space forces a full refresh unconditionally (the cheap reference check
// cannot resolve a deleted Space - its spaceProviderId(s) are gone with the
// document), after which the deleted Space's folder becomes harmlessly
// unresolvable while a second, unrelated, still-valid folder keeps working:
// one bad Space does not break the whole library.
func TestDeletedSpaceLeavesFolderHarmlesslyUnresolvable(t *testing.T) {
	requireIntegration(t)

	const userId = "sc-deleted-user"
	const doomedSpaceProviderId = "sc-deleted-doomed"
	const safeSpaceProviderId = "sc-deleted-safe"
	const doomedProviderId = "phys-sc-deleted-doomed"
	const doomedMountPath = "/mounted/sc-deleted-doomed"
	const safeProviderId = "phys-sc-deleted-safe"
	const safeMountPath = "/mounted/sc-deleted-safe"

	nc, db, stub := startAccessProvider(t, func(db *mongo.Database) {
		seedAccessFolder(t, db, userId, doomedSpaceProviderId, "/albums", doomedProviderId, doomedMountPath)
		seedAccessFolder(t, db, userId, safeSpaceProviderId, "/albums", safeProviderId, safeMountPath)
	})
	resolveCount := countSpaceResolves(t, nc)
	doomedId := stub.addSpace(userId, doomedSpaceProviderId, doomedProviderId, doomedMountPath)
	stub.addSpace(userId, safeSpaceProviderId, safeProviderId, safeMountPath)

	// Warm the prefix cache (see TestIngestionFollowsRePointedSpace): one
	// announcement refreshes EVERY configured folder, so both Spaces' mounts
	// land in the cache in that single pass - one resolve per folder.
	stub.publishSpaceChanged(doomedId, events.SpaceChangedEventUpdated)
	require.Eventually(t, func() bool {
		return resolveCount.Load() >= 2
	}, 10*time.Second, 100*time.Millisecond, "the warming spaces.changed did not refresh both configured folders")

	// sanity: both folders ingest while both Spaces exist
	doomedPath := doomedMountPath + "/albums/before-delete.mp3"
	safePath := safeMountPath + "/albums/before-delete.mp3"
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		tagsKey(doomedProviderId, doomedPath): {Title: "Doomed Before Delete"},
		tagsKey(safeProviderId, safePath):     {Title: "Safe Before Delete"},
	})
	publishFileChanged(t, nc, doomedProviderId, doomedPath, events.FileChangedEventCreated, 1234, time.Now().Unix(), "audio/mpeg")
	publishFileChanged(t, nc, safeProviderId, safePath, events.FileChangedEventCreated, 1234, time.Now().Unix(), "audio/mpeg")
	waitForTrack(t, db, doomedProviderId, doomedPath)
	waitForTrack(t, db, safeProviderId, safePath)

	// Delete the doomed Space: the record is gone and the real "deleted"
	// event is published, exactly as the spaces service does for a DELETE.
	baseline := resolveCount.Load()
	stub.deleteSpace(doomedSpaceProviderId)

	// the deleted Space ALWAYS forces a full refresh (the reference check
	// cannot look up a gone document): another pass re-resolving both
	// configured folders follows it
	require.Eventually(t, func() bool {
		return resolveCount.Load() >= baseline+2
	}, 10*time.Second, 100*time.Millisecond,
		"a deleted Space must always trigger a full prefix refresh covering every configured folder")

	// ingestion for the deleted Space's physical location must have stopped
	lateDoomed := doomedMountPath + "/albums/after-delete.mp3"
	publishFileChanged(t, nc, doomedProviderId, lateDoomed, events.FileChangedEventCreated, 1234, time.Now().Unix(), "audio/mpeg")

	// while the SURVIVING folder keeps working: a file under its mount is
	// still ingested after the refresh pass
	lateSafe := safeMountPath + "/albums/after-delete.mp3"
	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		tagsKey(safeProviderId, lateSafe): {Title: "Safe After Delete"},
	})
	publishFileChanged(t, nc, safeProviderId, lateSafe, events.FileChangedEventCreated, 1234, time.Now().Unix(), "audio/mpeg")
	waitForTrack(t, db, safeProviderId, lateSafe)

	time.Sleep(500 * time.Millisecond)
	require.NoError(t, nc.Flush())
	assert.Nil(t, findTrack(t, db, doomedProviderId, lateDoomed),
		"ingest kept accepting events for a deleted Space's physical location")
}

// TestSpaceChangedForUnreferencedSpaceIsIgnoredCheaply covers: a
// spaces.changed event for a Space no Music Folder references must not cause
// a re-resolve of every configured folder. The resolve counter observes
// every SpaceResolveRequest the service issues from the point it is
// installed; the irrelevant event must produce zero of them, while a
// subsequent change to the REFERENCED Space (the harness sanity check) must
// produce at least one - proving the harness would have caught a naive
// "refresh on every event" implementation.
func TestSpaceChangedForUnreferencedSpaceIsIgnoredCheaply(t *testing.T) {
	requireIntegration(t)

	const userId = "sc-cheap-user"
	const referencedSpaceProviderId = "sc-cheap-referenced"
	const referencedProviderId = "phys-sc-cheap-referenced"
	const referencedMountPath = "/mounted/sc-cheap-referenced"

	nc, _, stub := startAccessProvider(t, func(db *mongo.Database) {
		seedAccessFolder(t, db, userId, referencedSpaceProviderId, "/albums", referencedProviderId, referencedMountPath)
	})

	// the user configures one folder against the referenced Space
	stub.addSpace(userId, referencedSpaceProviderId, referencedProviderId, referencedMountPath)

	// count resolve requests from this point on
	resolveCount := countSpaceResolves(t, nc)

	// a completely unrelated Space, referenced by no folder at all, changes
	unreferencedId := stub.addSpace("sc-cheap-other-user", "sc-cheap-unreferenced", "phys-sc-cheap-unreferenced", "/mounted/sc-cheap-unreferenced")
	stub.publishSpaceChanged(unreferencedId, events.SpaceChangedEventUpdated)

	// give the durable consumer time to process the event if it were going
	// to react at all
	time.Sleep(500 * time.Millisecond)
	require.NoError(t, nc.Flush())

	assert.Equal(t, int32(0), resolveCount.Load(),
		"spaces.changed for a Space no folder references must not trigger any SpaceResolveRequest")

	// harness sanity check: changing the REFERENCED Space does trigger at
	// least one resolve, so the zero count above is meaningful and not an
	// artifact of the consumer never running at all
	stub.rePoint(referencedSpaceProviderId, referencedProviderId+"2", referencedMountPath+"2")

	require.Eventually(t, func() bool {
		return resolveCount.Load() > 0
	}, 10*time.Second, 100*time.Millisecond,
		"changing a REFERENCED Space did not trigger any SpaceResolveRequest - the harness cannot distinguish 'ignored cheaply' from 'consumer never ran'")
}

// TestMalformedSpaceChangedEventIsAckedAndConsumerKeepsProcessing covers
// the consumer's ack taxonomy: an event payload that never parses is acked
// immediately (redelivering it could never succeed), and the consumer keeps
// processing subsequent events. Observed as: within the ack wait no message
// is pending (an unacked message would sit there until redelivery), and a
// well-formed event published afterwards is still reacted to.
func TestMalformedSpaceChangedEventIsAckedAndConsumerKeepsProcessing(t *testing.T) {
	requireIntegration(t)

	const userId = "sc-malformed-user"
	const spaceProviderId = "sc-malformed-space"
	const providerId = "phys-sc-malformed"
	const mountPath = "/mounted/sc-malformed"
	const newProviderId = "phys-sc-malformed-new"
	const newMountPath = "/mounted/sc-malformed-new"

	nc, db, stub := startAccessProvider(t, func(db *mongo.Database) {
		seedAccessFolder(t, db, userId, spaceProviderId, "/albums", providerId, mountPath)
	})
	spaceId := stub.addSpace(userId, spaceProviderId, providerId, mountPath)

	// Publish garbage on the spaces.changed subject: it will never
	// deserialize into a SpaceChangedEvent.
	topic := fmt.Sprintf(events.SpaceChangedTopicPattern, spaceId)
	require.NoError(t, nc.Publish(topic, []byte("this is definitely not an avro SpaceChangedEvent")))
	require.NoError(t, nc.Flush())

	// Within the ack wait (3s, see spacesChangedAckWait) an UNACKED message
	// would still be pending; a correctly acked one leaves nothing pending.
	// A short wait is deliberate: it is inside the redelivery window, so a
	// missed ack is observable rather than having already been redelivered.
	time.Sleep(1 * time.Second)

	info := spacesChangedConsumerInfo(t, nc)
	assert.Equal(t, 0, info.NumAckPending,
		"a malformed spaces.changed event must be acked, not left pending for redelivery")

	// And the consumer keeps processing subsequent events: a well-formed
	// re-point after the malformed one still triggers the refresh.
	stub.rePoint(spaceProviderId, newProviderId, newMountPath)

	requireFolderPrefix(t, db, userId, newProviderId, newMountPath+"/albums")
}

// TestTransientCrudFailureLeavesMessageUnackedAndRedelivers covers the
// other half of the ack taxonomy: a transient failure of the spaces.crud
// reference check leaves the message unacked so JetStream redelivers it,
// and the redelivered message then completes the refresh. Observed as: the
// stub sees at least two crud READs (first delivery fails, redelivery
// succeeds), the refresh's persisted prefix follows the re-point, and the
// consumer ends with nothing pending.
func TestTransientCrudFailureLeavesMessageUnackedAndRedelivers(t *testing.T) {
	requireIntegration(t)

	const userId = "sc-transient-user"
	const spaceProviderId = "sc-transient-space"
	const providerId = "phys-sc-transient"
	const mountPath = "/mounted/sc-transient"
	const newProviderId = "phys-sc-transient-new"
	const newMountPath = "/mounted/sc-transient-new"

	nc, db, stub := startAccessProvider(t, func(db *mongo.Database) {
		seedAccessFolder(t, db, userId, spaceProviderId, "/albums", providerId, mountPath)
	})
	stub.addSpace(userId, spaceProviderId, providerId, mountPath)

	// The first spaces.crud READ fails - the transient spaces-service
	// failure the handler must survive by leaving the message unacked.
	stub.failNextCrudReads(1)

	stub.rePoint(spaceProviderId, newProviderId, newMountPath)

	// Redelivery waits out the ack wait (3s), so allow generous time: the
	// first delivery's crud READ fails, the redelivered one succeeds and
	// completes the refresh.
	require.Eventually(t, func() bool {
		return stub.crudReadCount() >= 2
	}, 20*time.Second, 200*time.Millisecond,
		"the spaces.changed message was not redelivered after a transient spaces.crud failure")

	// the redelivered message completes the refresh ...
	requireFolderPrefix(t, db, userId, newProviderId, newMountPath+"/albums")

	// ... and is eventually acked: nothing is pending.
	require.Eventually(t, func() bool {
		return spacesChangedConsumerInfo(t, nc).NumAckPending == 0
	}, 10*time.Second, 200*time.Millisecond,
		"the spaces.changed message stayed unacked after the retry succeeded")
}
