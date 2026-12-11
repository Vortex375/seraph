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

// Integration tests for US4's job reporting (task T058, FR-009): the music
// service reports background progress through Seraph's existing Job
// reporting on seraph.jobs.<key>, as contracts/music-nats.md (Published)
// requires:
//
//   - a Batch Job "music.backfill.<folderId>" during a backfill, with a
//     monotonically increasing done count ending in "completed" (total may
//     stay -1/unknown, the file-index list API has no total - the same
//     allowance gallery's backfill.go makes);
//   - the Queue Job "music.ingest" while file-change events are processed,
//     running while the backlog is > 0 and idle at 0, per
//     [messaging.Job.Pending] semantics;
//   - the LIST scanState progression "backfilling" -> "idle" over a live
//     backfill, alongside the reported trackCount.
//
// The job watcher is modelled after gallery/gallery/jobs_integration_test.go.
//
// Per the test-first split (T058 before T060) these tests are expected to
// fail (red) until the music service emits job events via messaging.NewJob
// with those exact keys; they must pass unchanged once T060 lands.
//
// Helpers are defined with file-specific names so parallel test WPs cannot
// collide on shared identifiers; the harness (requireIntegration,
// startMusicProvider, the stub file index and the wait helpers) is shared
// from music_integration_test.go / backfill_integration_test.go /
// ingest_integration_test.go.

package music_test

import (
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"umbasa.net/seraph/audio-metadata/audiometadata"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/music/music"
)

// ---------------------------------------------------------------------------
// job watcher (modelled after gallery's jobWatcher)
// ---------------------------------------------------------------------------

// musicJobsWatcher records every JobEvent published on seraph.jobs.> per
// key, so tests can assert on the exact event sequence under one key.
type musicJobsWatcher struct {
	mu     sync.Mutex
	events map[string][]events.JobEvent
}

// watchMusicJobs subscribes to every seraph.jobs subject on nc. It must be
// installed BEFORE the action whose job events are asserted, so no event is
// missed.
func watchMusicJobs(t *testing.T, nc *nats.Conn) *musicJobsWatcher {
	t.Helper()
	w := &musicJobsWatcher{events: map[string][]events.JobEvent{}}
	sub, err := nc.Subscribe("seraph.jobs.>", func(msg *nats.Msg) {
		ev := events.JobEvent{}
		if err := ev.Unmarshal(msg.Data); err != nil {
			return
		}
		w.mu.Lock()
		w.events[ev.Key] = append(w.events[ev.Key], ev)
		w.mu.Unlock()
	})
	require.NoError(t, err)
	require.NoError(t, nc.Flush())
	t.Cleanup(func() { sub.Unsubscribe() })
	return w
}

// all returns the events recorded under key so far, oldest first.
func (w *musicJobsWatcher) all(key string) []events.JobEvent {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]events.JobEvent(nil), w.events[key]...)
}

// hasKey reports whether any event was published under key.
func (w *musicJobsWatcher) hasKey(key string) bool { return len(w.all(key)) > 0 }

// waitState waits until the last event under key has the given state and
// returns it. The deadline is generous (30 s) because a Queue Job's state
// only changes on the reporter's polling cadence, which can be seconds apart.
func (w *musicJobsWatcher) waitState(t *testing.T, key, state string) events.JobEvent {
	t.Helper()
	var last events.JobEvent
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		evs := w.all(key)
		if len(evs) > 0 {
			last = evs[len(evs)-1]
			if last.State == state {
				return last
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("job %s never reached state %q (last seen: %q)", key, state, last.State)
	return last
}

// ---------------------------------------------------------------------------
// LIST helpers
// ---------------------------------------------------------------------------

// findMusicFolderInfo returns the LIST entry for folderId, or ok=false when
// the folder is not listed for userId.
func findMusicFolderInfo(t *testing.T, nc *nats.Conn, userId, folderId string) (music.MusicFolderInfo, bool) {
	t.Helper()
	res := musicFolderCrud(t, nc, &music.MusicFolderCrudRequest{
		Operation: music.MusicFolderOperationList,
		UserId:    userId,
	})
	require.Equal(t, "", res.Error)
	for _, f := range res.Folders {
		if f.Id == folderId {
			return f, true
		}
	}
	return music.MusicFolderInfo{}, false
}

// ---------------------------------------------------------------------------
// Test 1: the backfill Batch Job + the LIST scanState progression
// ---------------------------------------------------------------------------

// TestMusicBackfillReportsBatchJobAndScanState drives one full backfill via
// the stub file index and asserts both halves of US4's job reporting for it:
// the "music.backfill.<folderId>" Batch Job runs and completes with a
// monotonically increasing done count matching the fixture, and LIST reports
// the folder's scanState going from "backfilling" (freshly added, backfill
// unfinished) to "idle" with the fixture's trackCount once it lands.
//
// The backfill walk is paused mid-way through the fixture (the stub's
// beforeReply gate blocks the first continuation page), so the test can
// deterministically observe the folder WHILE its backfill runs, instead of
// racing the backfill to completion.
func TestMusicBackfillReportsBatchJobAndScanState(t *testing.T) {
	requireIntegration(t)

	nc, db := startMusicProvider(t, map[string][]string{
		backfillUserId: {backfillSpaceId},
	})
	clearMusicState(t, db)

	jobs := watchMusicJobs(t, nc)

	// pageSize 1 over four entries forces one page round trip per entry and
	// keeps the walk genuinely mid-flight while the test observes it.
	stub := newMusicStubFileIndex(t, nc, 1)
	paths := []string{
		backfillPhysicalRoot + "/jobs/song-one.mp3",
		backfillPhysicalRoot + "/jobs/song-two.mp3",
		backfillPhysicalRoot + "/jobs/song-three.mp3",
		backfillPhysicalRoot + "/jobs/song-four.mp3",
	}
	stub.set(backfillPhysicalPid, backfillPhysicalRoot, stampMusicTrackProvider(backfillPhysicalPid, []events.FileIndexListEntry{
		musicTrackEntry(paths[0], 100, 1700000000000),
		musicTrackEntry(paths[1], 200, 1700000001000),
		musicTrackEntry(paths[2], 300, 1700000002000),
		musicTrackEntry(paths[3], 400, 1700000003000),
	}))

	fakeAudioTags(t, nc, map[string]audiometadata.TagsResponse{
		backfillPhysicalPid + "/" + paths[0]: {Title: "Song One", Artist: "The Stubs", Album: "Job Reporting"},
		backfillPhysicalPid + "/" + paths[1]: {Title: "Song Two", Artist: "The Stubs", Album: "Job Reporting"},
		backfillPhysicalPid + "/" + paths[2]: {Title: "Song Three", Artist: "The Doubles", Album: "Job Reporting"},
		backfillPhysicalPid + "/" + paths[3]: {Title: "Song Four", Artist: "The Doubles", Album: "Job Reporting"},
	})

	// The gate: the FIRST continuation (non-empty cursor) reply is held
	// until the test releases it, so the walk is paused after its first
	// page - the folder is backfilling while the test looks.
	gateArrived := make(chan struct{})
	release := make(chan struct{})
	var gate sync.Once
	stub.beforeReply = func(req events.FileIndexListRequest) *events.FileIndexListReply {
		if req.Cursor != "" {
			gate.Do(func() { close(gateArrived) })
			<-release
		}
		return nil
	}

	folderId := musicAddFolder(t, nc, backfillUserId, backfillSpaceId, "/jobs")

	// (a) While the backfill runs, LIST reports the folder as "backfilling".
	waitForMusicCondition(t, func() bool {
		info, ok := findMusicFolderInfo(t, nc, backfillUserId, folderId)
		return ok && info.ScanState == music.MusicScanStateBackfilling
	}, "LIST never reported scanState \"backfilling\" for the freshly added folder while its backfill was running")

	// The backfill really is mid-walk (first page done, continuation held):
	// assert this rather than racing the walk to completion.
	select {
	case <-gateArrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the backfill never paged the stub file index - no backfill is walking the fixture (T035)")
	}

	// (b) Let the backfill land.
	close(release)
	waitForMusicTrackCount(t, db, backfillPhysicalPid, 4)

	// (c) Once the backfill has landed, LIST reports "idle" with the
	// fixture's track count.
	waitForMusicCondition(t, func() bool {
		info, ok := findMusicFolderInfo(t, nc, backfillUserId, folderId)
		return ok && info.ScanState == music.MusicScanStateIdle && info.TrackCount == 4
	}, "LIST never reported scanState \"idle\" with trackCount 4 after the backfill completed")

	// (d) The Batch Job under music.backfill.<folderId> ran and completed.
	backfillKey := "music.backfill." + folderId

	// Red until T060: no code under music/music/ publishes JobEvents yet;
	// T060 must add a messaging.NewJob(m.nc, backfillKey, ...) report in the
	// backfill path (see gallery/gallery/backfill.go for the pattern).
	require.True(t, jobs.hasKey(backfillKey),
		"no JobEvent was published on key %q: the music service does not yet emit backfill job progress "+
			"(T060: publish via messaging.NewJob like gallery's backfill.go does)", backfillKey)

	evs := jobs.all(backfillKey)
	assert.Equal(t, "running", evs[0].State,
		"the first JobEvent under %s must report the batch job running", backfillKey)
	assert.Equal(t, int64(0), evs[0].Done,
		"the first JobEvent under %s must report done 0", backfillKey)

	// done increases monotonically and ends at the fixture count. total is
	// deliberately NOT asserted: the file-index list API has no total, so
	// the job may report total -1 (unknown), exactly as gallery's backfill
	// job does.
	var lastDone int64 = -1
	for i, ev := range evs {
		assert.GreaterOrEqual(t, ev.Done, lastDone,
			"done must not decrease between JobEvents under %s (event %d)", backfillKey, i)
		lastDone = ev.Done
	}

	last := jobs.waitState(t, backfillKey, "completed")
	assert.Equal(t, int64(4), last.Done,
		"the completed batch job under %s must report done equal to the fixture's four entries", backfillKey)
}

// ---------------------------------------------------------------------------
// Test 2: the ingest Queue Job
// ---------------------------------------------------------------------------

// TestMusicIngestQueueJobIsPublished drives one live file-change event and
// asserts the "music.ingest" Queue Job is published: running while the
// event is in the backlog, idle at zero once the queue has drained
// ([messaging.Job.Pending] semantics).
//
// The audio-tags responder is gated, so the published event stays in flight
// (unacked) while the test observes the running state instead of racing the
// ingest consumer's drain. Red until T060 (job emission) and T033 (the
// ingest consumer that fetches tags per event) land.
func TestMusicIngestQueueJobIsPublished(t *testing.T) {
	requireIntegration(t)

	nc, db := startIngestProvider(t, accessibleMusic(), albumsFolder)

	jobs := watchMusicJobs(t, nc)

	// Gate the tags responder: ingest blocks fetching the tags of the
	// published file, so its message stays ack-pending and the queue's
	// backlog stays > 0 while the test looks.
	tagsArrived := make(chan struct{}, 1)
	tagsGate := make(chan struct{})
	tagSub, err := nc.Subscribe(audiometadata.TagsRequestTopic, func(msg *nats.Msg) {
		req := audiometadata.TagsRequest{}
		if err := req.Unmarshal(msg.Data); err != nil {
			return
		}
		select {
		case tagsArrived <- struct{}{}:
		default:
		}
		<-tagsGate
		resp := audiometadata.TagsResponse{Title: "Queued", Artist: "Ingest", Album: "Job Reporting"}
		data, err := resp.Marshal()
		if err != nil {
			return
		}
		msg.Respond(data)
	})
	require.NoError(t, err)
	t.Cleanup(func() { tagSub.Unsubscribe() })
	require.NoError(t, nc.Flush())

	const physicalPath = "/mounted/music/albums/queued.mp3"
	publishFileChanged(t, nc, "physical-music", physicalPath,
		events.FileChangedEventCreated, 4711, time.Now().Unix(), "audio/mpeg")

	// The event was picked up: ingest asked for the file's tags and is
	// blocked on the gate, so the message is in flight.
	select {
	case <-tagsArrived:
	case <-time.After(15 * time.Second):
		t.Fatal("ingest never requested tags for the published file-change event " +
			"(T033: the SERAPH_MUSIC_INGEST consumer does not exist yet)")
	}

	// The key appears with the reporter's cadence, not instantly:
	// reportIngestJob (ingest.go) emits once when the ingest consumer
	// starts and then every 10 s, and messaging.Job stays quiet while a
	// report's values are unchanged - so this watcher may well have
	// subscribed AFTER the consumer's first idle report, and the queued
	// event's Pending 0 -> 1 change only reaches the wire on the next tick.
	// Poll across more than two report periods rather than asserting at
	// once; losing that subscription race must not fail the test.
	const ingestKey = "music.ingest"
	require.Eventually(t, func() bool {
		return jobs.hasKey(ingestKey)
	}, 25*time.Second, 500*time.Millisecond,
		"no JobEvent was published on key %q within two report periods: the music service does not "+
			"emit ingest queue job progress", ingestKey)

	running := jobs.waitState(t, ingestKey, "running")
	assert.Greater(t, running.Pending, int64(0),
		"the ingest queue job must report a backlog (Pending > 0) while the published file is still in flight")

	// Drain: release the gate, let the event land, then the queue job must
	// report idle at zero.
	close(tagsGate)
	waitForTrack(t, db, "physical-music", physicalPath)

	drained := jobs.waitState(t, ingestKey, "idle")
	assert.Equal(t, int64(0), drained.Pending,
		"the ingest queue job must report Pending 0 once the queue has drained")
}
