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

package music

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/messaging"
)

// This file ports gallery/gallery/backfill.go to the music library: a Music
// Folder added after its files already exist is filled from the File Index
// (seraph.fileindex.list) without any live file event, an interrupted
// backfill resumes from MusicFolder.backfillCursor on provider Start, and
// progress is persisted after every page so a restart continues rather than
// starting over.
//
// Unlike gallery's backfill - which deliberately never reads file bytes and
// flags what it writes as metadata-pending - every music backfill entry goes
// through the SAME ingest path live file events use (ingest.go's
// upsertTrack/upsertCoverImage, fed a synthesized FileChangedEvent): tracks
// are tagged via seraph.audio.tags from the moment they are indexed, and
// re-processing an already-ingested file - which a resumed backfill
// deliberately does when its cursor was lost - updates the existing document
// in place instead of producing a second one (the upsert keys on
// providerId+path, keeping _id).

// backfillParallel bounds how many Music Folders are backfilled
// concurrently. Deliberately modest, like gallery's: backfill competes with
// query serving and live ingestion for the same NATS connection, Mongo pool
// and CPU, and a configuration change (ADD) must never turn into a
// heavyweight server job that starves the rest of the service.
const backfillParallel = 2

// backfillAckTimeout/backfillReplyTimeout bound how long backfill waits for
// the File Index to ack and answer one page request, mirroring the
// ack-then-reply pattern gallery's backfill (and api-gateway/search) use
// against the similarly shaped FileIndexListRequest RPC.
const backfillAckTimeout = 5 * time.Second
const backfillReplyTimeout = 30 * time.Second

// backfillRetryInterval is how long a backfill whose Space cannot be
// resolved yet - the resolve REQUEST itself failed, e.g. the spaces service
// had no responder up during the startup race - waits before trying again.
// A folder whose Space answers but does not resolve (deleted or
// inaccessible) is NOT retried: there is nothing to page for it. A var, like
// ingest.go's prefixCacheRetryInterval, so the integration tests can shorten
// it.
var backfillRetryInterval = 30 * time.Second

// startBackfill launches the initial backfill of one newly-added Music
// Folder in the background and returns immediately - the ADD request/reply
// this is called from must not block on it, and must never fail because of
// it. The walk itself (re-)reads the folder and resolves its prefix when it
// starts, so nothing races the ADD transaction here; folderId is the only
// thing that has to survive until then.
func (m *MusicProvider) startBackfill(ctx context.Context, folder MusicFolder, p resolvedFolder) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if !m.backfillLimiter.Begin(m.backfillCtx) {
			return
		}
		defer m.backfillLimiter.End()
		m.runBackfill(m.backfillCtx, folder.Id)
	}()
}

// resumeIncompleteBackfills is called once at Start: any Music Folder whose
// backfill had not finished (backfillDone != true) when the service last
// stopped - whether it never started, or was interrupted mid-page by a
// restart - is resumed from its last recorded cursor, or restarted from the
// beginning if the cursor was lost. Either way this cannot produce duplicate
// Tracks: every page, resumed or not, goes through the same ingest upsert
// keyed on (providerId, path) (see ingest.go), which updates the existing
// document in place instead of inserting a second one.
//
// A folder whose Space answers but does not resolve is dropped with a
// warning, as gallery does: there is nothing to page for a folder that
// points at a deleted or inaccessible Space, and backfillDone stays false so
// a later restart can pick it up again. A folder whose resolve REQUEST fails
// - the spaces service had no responder up yet, the classic startup race -
// is NOT dropped: resumeIncompleteBackfills itself runs at Start, when a
// sibling service is the most likely to be unavailable, so a transient
// failure schedules a retry (see scheduleBackfillRetry) instead of waiting
// for the next restart.
func (m *MusicProvider) resumeIncompleteBackfills(ctx context.Context) error {
	cur, err := m.db.Collection(musicFoldersCollection).Find(ctx, bson.M{"backfillDone": bson.M{"$ne": true}})
	if err != nil {
		return fmt.Errorf("while listing incomplete music folder backfills: %w", err)
	}

	folders := make([]MusicFolder, 0)
	if err := cur.All(ctx, &folders); err != nil {
		return fmt.Errorf("while listing incomplete music folder backfills: %w", err)
	}

	for _, f := range folders {
		if _, _, ok, transient := m.backfillWalkPrefix(ctx, f); !ok {
			// permanent failures are warned and skipped inside; a transient
			// one (spaces not reachable yet) gets a delayed retry
			if transient {
				m.scheduleBackfillRetry(f.Id)
			}
			continue
		}
		m.startBackfill(context.Background(), f, resolvedFolder{})
	}

	return nil
}

// scheduleBackfillRetry re-runs one Music Folder's backfill after
// backfillRetryInterval, at most one pending retry per folder at a time; a
// retry whose resolution still fails transiently schedules the next one (via
// runBackfill), so a spaces service that comes up late is picked up without
// a music restart, and one that never comes up costs one NATS request per
// interval and nothing else. The retry timer runs on backfillCtx: Stop
// cancels a pending retry like an in-flight walk, and a folder REMOVEd while
// its retry is pending is a no-op when the retry fires (runBackfill finds no
// folder). Mirrors ingest.go's schedulePrefixCacheRetry.
func (m *MusicProvider) scheduleBackfillRetry(folderId bson.ObjectID) {
	ctx := m.backfillCtx
	if ctx == nil {
		return
	}
	if _, loaded := m.backfillRetryPending.LoadOrStore(folderId, true); loaded {
		// a retry for this folder is already pending
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		select {
		case <-time.After(backfillRetryInterval):
		case <-ctx.Done():
			m.backfillRetryPending.Delete(folderId)
			return
		}
		m.backfillRetryPending.Delete(folderId)
		m.startBackfill(ctx, MusicFolder{Id: folderId}, resolvedFolder{})
	}()
}

// backfillWalkPrefix resolves one Music Folder's Space (the access.go
// resolve pattern, like gallery's resolveFolderPrefix) and returns the
// (providerId, path) prefix the backfill pages the File Index for. It
// distinguishes the two failure shapes: a TRANSPORT error (the resolve
// request itself failed - transient=true - e.g. the spaces service had no
// responder up yet, so a later retry may succeed) and a Space that ANSWERS
// but does not resolve (errored or empty resolution - permanent, retrying is
// pointless). Both are warned about once here.
//
// The walk pages the Space's physical MOUNT root rather than the folder's
// sub-path within it: Tracks are provider-scoped shared infrastructure kept
// in step by the file index (see removeFolder's rationale), the folder's
// Space path scopes VISIBILITY at query time rather than the index walk,
// and the US1 integration tests (backfill_integration_test.go) seed the
// stub File Index at the mount root with the Music Folder added at a
// sub-path. The folder's cached PhysicalProviderId/PhysicalPath keep their
// documented purposes - scoping the folder's track count and the ingestion
// prefix cache - and are not the index query.
func (m *MusicProvider) backfillWalkPrefix(ctx context.Context, f MusicFolder) (providerId, path string, ok, transient bool) {
	res, err := m.resolveSpace(ctx, spacesResolveRequest(f))
	if err != nil {
		m.log.Warn("failed to resolve music folder for backfill; will retry",
			"error", err, "userId", f.UserId, "spaceProviderId", f.SpaceProviderId, "path", f.Path)
		return "", "", false, true
	}
	if res.Error != "" || res.ProviderId == "" {
		m.log.Warn("music folder does not resolve; skipping its backfill",
			"userId", f.UserId, "spaceProviderId", f.SpaceProviderId, "path", f.Path)
		return "", "", false, false
	}
	return res.ProviderId, res.Path, true, false
}

// runBackfill drives the paged File Index prefix query to completion for one
// Music Folder, feeding every returned entry through the same ingest path
// live file events use (ingest.go), and persisting progress after every page
// so a restart can resume rather than starting over.
//
// It runs entirely off the goroutine that started it, so it never blocks the
// ADD request/reply, NATS message dispatch or query handling. On a File
// Index transport or reply error the walk stops with backfillDone left false
// and the last persisted cursor, so Start resumes it; entries that fail
// individually are logged and skipped for this pass - one unreadable file
// never stalls the rest of the folder. A Space that cannot be resolved yet
// (a transient transport error, e.g. the spaces service is still starting)
// schedules a delayed retry instead of waiting for that resume; a Space that
// answers but does not resolve is skipped until the next restart.
func (m *MusicProvider) runBackfill(ctx context.Context, folderId bson.ObjectID) {
	folder, err := m.loadMusicFolder(ctx, folderId)
	if err != nil {
		m.log.Error("failed to load music folder for backfill; giving up", "error", err, "folderId", folderId.Hex())
		return
	}
	if folder == nil {
		// removed since backfill was scheduled: nothing to do
		return
	}
	if folder.BackfillDone {
		// Already finished by a previous run - e.g. startBackfill was called
		// again for a re-ADD, or resumeIncompleteBackfills raced a
		// concurrently-finishing backfill at startup. Re-running would be
		// harmless (the ingest upsert never duplicates a document) but it
		// would pointlessly re-walk the whole prefix, so skip it.
		return
	}

	providerId, walkPath, ok, transient := m.backfillWalkPrefix(ctx, *folder)
	if !ok {
		if transient {
			// The spaces service may simply not be up yet (the startup race
			// resumeIncompleteBackfills runs into): retry after
			// backfillRetryInterval instead of waiting for the next restart.
			m.scheduleBackfillRetry(folderId)
		}
		return
	}

	// a resumed backfill reports under the same key; done counts entries
	// ingested by this run (the file index list API has no total)
	job := messaging.NewJob(m.nc, "music.backfill."+folderId.Hex(),
		fmt.Sprintf("Music backfill of %s%s", folder.SpaceProviderId, folder.Path))
	defer job.Close()
	var ingested int64
	job.Progress(0, -1, "Reading file index")

	cursor := folder.BackfillCursor

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		reply, err := m.requestFileIndexPage(ctx, providerId, walkPath, cursor)
		if err != nil {
			m.log.Error("backfill: file index list request failed; will retry on next resume",
				"error", err, "providerId", providerId, "path", walkPath)
			job.Fail(err)
			return
		}
		if reply.Error != "" {
			m.log.Error("backfill: file index returned an error; will retry on next resume",
				"error", reply.Error, "providerId", providerId, "path", walkPath)
			job.Fail(errors.New(reply.Error))
			return
		}

		for _, entry := range reply.Entries {
			if entry.IsDir {
				continue
			}
			if isDotfile(entry.Path) {
				continue
			}
			if !m.ingestBackfillEntry(ctx, entry) {
				continue
			}
			ingested++
			job.Progress(ingested, -1, "Reading file index")
		}

		cursor = reply.NextCursor
		done := !reply.HasMore

		if err := m.saveBackfillProgress(ctx, folderId, cursor, done); err != nil {
			m.log.Error("backfill: failed to persist progress", "error", err, "folderId", folderId.Hex())
		}

		if done {
			m.log.Debug("backfill complete", "providerId", providerId, "path", walkPath)
			job.Complete(fmt.Sprintf("%d files added", ingested))
			return
		}
	}
}

// ingestBackfillEntry feeds one File Index entry through the ingest path
// live file events use: a synthesized FileChangedEvent (a listed file exists,
// so "created") into ingest.go's audio/cover-image classification and
// upsertTrack/upsertCoverImage. It reports whether anything was ingested,
// and never fails the walk: an entry that cannot be ingested is logged and
// skipped for this pass (a resumed backfill or a later live event picks it
// up), so one bad file cannot stall the rest of the folder.
func (m *MusicProvider) ingestBackfillEntry(ctx context.Context, entry events.FileIndexListEntry) bool {
	ev := &events.FileChangedEvent{
		ProviderID: entry.ProviderId,
		Path:       entry.Path,
		Size:       entry.Size,
		ModTime:    entry.ModTime,
		Mime:       entry.Mime,
		Change:     events.FileChangedEventCreated,
	}

	var err error
	switch {
	case isAudioFile(ev):
		err = m.upsertTrack(ctx, ev)
	case isCoverImageName(ev.Path):
		err = m.upsertCoverImage(ctx, ev.ProviderID, ev.Path)
	default:
		// neither audio nor a cover-image candidate: nothing to ingest
		return false
	}
	if err != nil {
		m.log.Error("backfill: failed to ingest entry; skipping it for this pass",
			"error", err, "providerId", ev.ProviderID, "path", ev.Path)
		return false
	}
	return true
}

// loadMusicFolder fetches one musicFolders document by id, or nil if it no
// longer exists (e.g. removed while a scheduled backfill was still waiting
// on backfillLimiter).
func (m *MusicProvider) loadMusicFolder(ctx context.Context, id bson.ObjectID) (*MusicFolder, error) {
	var folder MusicFolder
	err := m.db.Collection(musicFoldersCollection).FindOne(ctx, bson.M{"_id": id}).Decode(&folder)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &folder, nil
}

// saveBackfillProgress records the cursor to resume from (and whether
// backfill has finished) against the owning musicFolders document. It runs
// after every page, so an interrupted backfill loses at most the page it was
// walking when it died - and re-walking that page is safe (see ingest.go).
func (m *MusicProvider) saveBackfillProgress(ctx context.Context, folderId bson.ObjectID, cursor string, done bool) error {
	update := bson.M{"$set": bson.M{
		"backfillCursor": cursor,
		"backfillDone":   done,
	}}
	_, err := m.db.Collection(musicFoldersCollection).UpdateByID(ctx, folderId, update)
	return err
}

// requestFileIndexPage issues one FileIndexListRequest and waits for its ack
// and reply, following the ack-then-reply convention
// events.FileIndexListRequest documents (the same pattern gallery's backfill
// and api-gateway/search use).
func (m *MusicProvider) requestFileIndexPage(ctx context.Context, providerId string, path string, cursor string) (*events.FileIndexListReply, error) {
	requestId := uuid.NewString()

	ackChan := make(chan *nats.Msg, 1)
	replyChan := make(chan *nats.Msg, 1)

	ackSub, err := m.nc.ChanSubscribe(fmt.Sprintf(events.FileIndexListAckTopicPattern, requestId), ackChan)
	if err != nil {
		return nil, err
	}
	defer ackSub.Unsubscribe()

	replySub, err := m.nc.ChanSubscribe(fmt.Sprintf(events.FileIndexListReplyTopicPattern, requestId), replyChan)
	if err != nil {
		return nil, err
	}
	defer replySub.Unsubscribe()

	req := events.FileIndexListRequest{
		RequestId:  requestId,
		ProviderId: providerId,
		Path:       path,
		Cursor:     cursor,
	}
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if err := m.nc.Publish(events.FileIndexListRequestTopic, data); err != nil {
		return nil, err
	}

	ackTimer := time.NewTimer(backfillAckTimeout)
	defer ackTimer.Stop()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-ackTimer.C:
		return nil, fmt.Errorf("no ack from file index for request %s within %s", requestId, backfillAckTimeout)
	case ackMsg := <-ackChan:
		ack := events.FileIndexListAck{}
		if err := json.Unmarshal(ackMsg.Data, &ack); err != nil {
			return nil, err
		}
		if !ack.Ack {
			return nil, fmt.Errorf("file index declined request %s", requestId)
		}
	}

	replyTimer := time.NewTimer(backfillReplyTimeout)
	defer replyTimer.Stop()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-replyTimer.C:
		return nil, fmt.Errorf("no reply from file index for request %s within %s", requestId, backfillReplyTimeout)
	case replyMsg := <-replyChan:
		reply := events.FileIndexListReply{}
		if err := json.Unmarshal(replyMsg.Data, &reply); err != nil {
			return nil, err
		}
		return &reply, nil
	}
}
