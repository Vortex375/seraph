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
	"errors"
	"fmt"
	"os"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"umbasa.net/seraph/file-provider/fileprovider"
	"umbasa.net/seraph/messaging"
)

// THE POINT OF THIS FILE - why RESCAN is not just "run backfill again".
//
// Backfill reads the File Index, which is fast and cheap but inherits
// whatever staleness the index has: a file copied onto disk (e.g. over SMB)
// that the file-indexer has not yet processed is invisible to backfill no
// matter how many times it re-runs, because it never asks the File Provider
// whether the index is still accurate.
//
// RESCAN closes that gap by driving a REAL walk of the folder's physical
// tree through the File Provider client - the same client live ingestion
// uses - rather than the File Index. Every directory it opens and lists
// causes the File Provider server to publish a FileInfoEvent for each entry
// (see fileprovider.FileProviderServer's handleStat/handleReaddir), which is
// the file-indexer's normal input: it upserts the file-indexer's own record
// and, if the entry is new or its ModTime/Size/Mode changed since the index
// last saw it, publishes a FileChangedEvent - the exact event the music
// ingest consumer already subscribes to and turns into Tracks. An audio
// file present on disk but missing from the index is, by definition, "new"
// from the file-indexer's point of view, so walking it always produces the
// FileChangedEvent that makes it appear in the library.
//
// This is genuinely a superset of what backfill can ever discover: backfill
// can only upsert what the File Index already contains, while a rescan can
// discover what the File Index does NOT yet contain and, as a side effect of
// walking it, gets the File Index itself caught up too.
//
// The one thing the walk does fix directly here is the other direction:
// tombstoneMissing tombstones live Tracks whose files vanished from disk
// without a deletion event ever reaching the ingest consumer.
//
// Ported from gallery/gallery/rescan.go; the music variant deliberately
// drops gallery's healPendingMetadata pass (photo-specific MetadataPending
// healing - tracks with a tagError are left to the ingest/tagError flow) and
// gallery's success-and-piggyback duplicate-RESCAN behaviour (the music
// contract refuses a duplicate RESCAN with Busy while one runs - see
// rescanFolder in folders.go).

// rescanParallel bounds how many Music Folder rescans run concurrently,
// mirroring gallery's rescanParallel: a rescan walks a live File Provider
// tree (Stat/Readdir round trips, one per directory) rather than the cheap
// File Index, so it is expensive per folder and deserves a tight cap. Each
// folder's tree is walked serially (walkDir); this cap is what keeps several
// folders' rescans from compounding that cost.
const rescanParallel = 2

// startRescan launches a genuine File Provider re-scan of one Music Folder
// in the background and returns immediately - the RESCAN request/reply this
// is called from must not block on a walk that can take an arbitrary amount
// of time over a large folder.
//
// started reports whether a new rescan was actually launched. false means a
// rescan for this folder is already running - see markRescanRunning - and
// the caller refuses with Busy (the music contract, unlike gallery's
// piggyback-on-the-in-flight-walk behaviour).
func (m *MusicProvider) startRescan(ctx context.Context, folder MusicFolder) (started bool, err error) {
	ok, err := m.markRescanRunning(ctx, folder.Id)
	if err != nil {
		return false, err
	}
	if !ok {
		// already running - a resumed rescan from startup still in flight, or
		// a RESCAN triggered while another one runs
		return false, nil
	}

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if !m.rescanLimiter.Begin(m.rescanCtx) {
			m.clearRescanRunning(context.Background(), folder.Id)
			return
		}
		defer m.rescanLimiter.End()
		m.runRescan(m.rescanCtx, folder.Id)
	}()

	return true, nil
}

// markRescanRunning atomically flips RescanRunning from false/absent to true
// for one folder, reporting ok=false if it was already true. This single
// conditional update - not a separate read-then-write - is what makes "a
// second RESCAN while one runs refuses with Busy" hold under real
// concurrency: two RESCAN requests racing each other can only ever have one
// of them observe the flip, so two walks over the same folder can never run
// concurrently.
func (m *MusicProvider) markRescanRunning(ctx context.Context, folderId bson.ObjectID) (bool, error) {
	filter := bson.M{"_id": folderId, "rescanRunning": bson.M{"$ne": true}}
	update := bson.M{"$set": bson.M{"rescanRunning": true}}
	result, err := m.db.Collection(musicFoldersCollection).UpdateOne(ctx, filter, update)
	if err != nil {
		return false, err
	}
	return result.MatchedCount > 0, nil
}

// clearRescanRunning flips RescanRunning back to false once a walk has
// finished (successfully or not) - this is what lets the app learn a rescan
// has finished, by polling LIST (scanState goes back to idle/backfilling).
func (m *MusicProvider) clearRescanRunning(ctx context.Context, folderId bson.ObjectID) {
	update := bson.M{"$set": bson.M{"rescanRunning": false}}
	if _, err := m.db.Collection(musicFoldersCollection).UpdateByID(ctx, folderId, update); err != nil {
		m.log.Error("failed to clear rescanRunning after rescan finished", "error", err, "folderId", folderId.Hex())
	}
}

// resumeIncompleteRescans is called once at Start: any Music Folder left
// with RescanRunning=true when the service last stopped had its walk
// interrupted (there is no partial-progress cursor for a rescan - see
// runRescan - so "interrupted" and "never really finished" are the same
// state). Simply clearing the flag would silently drop the user's request;
// re-running the walk from scratch is safe (a walk causes no duplicates -
// see this file's package docs) and honours the request that was still
// pending (FR-005).
func (m *MusicProvider) resumeIncompleteRescans(ctx context.Context) error {
	cur, err := m.db.Collection(musicFoldersCollection).Find(ctx, bson.M{"rescanRunning": true})
	if err != nil {
		return fmt.Errorf("while listing incomplete music folder rescans: %w", err)
	}

	folders := make([]MusicFolder, 0)
	if err := cur.All(ctx, &folders); err != nil {
		return fmt.Errorf("while listing incomplete music folder rescans: %w", err)
	}

	for _, f := range folders {
		m.wg.Add(1)
		go func(folderId bson.ObjectID) {
			defer m.wg.Done()
			if !m.rescanLimiter.Begin(m.rescanCtx) {
				m.clearRescanRunning(context.Background(), folderId)
				return
			}
			defer m.rescanLimiter.End()
			m.runRescan(m.rescanCtx, folderId)
		}(f.Id)
	}

	return nil
}

// rescanRetryInterval is how long a rescan whose Space cannot be resolved
// yet - the resolve REQUEST itself failed, e.g. the spaces service had no
// responder up during the startup race resumeIncompleteRescans runs into -
// waits before trying again. A var, like backfill.go's
// backfillRetryInterval, so the integration tests can shorten it.
var rescanRetryInterval = 30 * time.Second

// scheduleRescanRetry re-runs one Music Folder's rescan after
// rescanRetryInterval, at most one pending retry per folder at a time; a
// retry whose resolution still fails transiently schedules the next one (via
// runRescan), so a spaces service that comes up late is picked up without a
// restart. RescanRunning stays set the whole time, so the folder keeps
// reporting "rescan running" and a crash-restart still resumes it. The retry
// timer runs on rescanCtx: Stop cancels a pending retry like an in-flight
// walk, and a folder REMOVEd while its retry is pending is a no-op when the
// retry fires (runRescan finds no folder). Mirrors backfill.go's
// scheduleBackfillRetry.
func (m *MusicProvider) scheduleRescanRetry(folderId bson.ObjectID) {
	ctx := m.rescanCtx
	if ctx == nil {
		return
	}
	if _, loaded := m.rescanRetryPending.LoadOrStore(folderId, true); loaded {
		// a retry for this folder is already pending
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		select {
		case <-time.After(rescanRetryInterval):
		case <-ctx.Done():
			m.rescanRetryPending.Delete(folderId)
			return
		}
		m.rescanRetryPending.Delete(folderId)
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			if !m.rescanLimiter.Begin(ctx) {
				// shutting down: RescanRunning stays set, the next Start's
				// resumeIncompleteRescans picks the rescan up
				return
			}
			defer m.rescanLimiter.End()
			m.runRescan(ctx, folderId)
		}()
	}()
}

// runRescan drives one folder's genuine File Provider re-scan to completion:
// a recursive walk (walkRescan) that makes file-indexer catch up with
// reality, followed by a pass that tombstones any live Track the walk did
// not see on disk (tombstoneMissing).
//
// It clears RescanRunning on the way out, walk error or not: a rescan that
// failed partway is not retried automatically (there is no cursor to resume
// from), but it must not leave the folder stuck reporting "running" forever -
// the user can simply trigger RESCAN again. The one exception is a Space that
// cannot be resolved YET (a transient transport error, e.g. spaces is still
// starting when resumeIncompleteRescans runs): that schedules a delayed
// retry and keeps RescanRunning set until the retry - or a restart's resume -
// drives the walk, rather than dropping a rescan the user asked for.
func (m *MusicProvider) runRescan(ctx context.Context, folderId bson.ObjectID) {
	folder, err := m.loadMusicFolder(ctx, folderId)
	if err != nil {
		m.log.Error("failed to load music folder for rescan; giving up", "error", err, "folderId", folderId.Hex())
		m.clearRescanRunning(context.Background(), folderId)
		return
	}
	if folder == nil {
		// removed since RESCAN was requested: nothing to do (the document
		// carrying RescanRunning is gone, so there is no flag to clear)
		return
	}

	job := messaging.NewJob(m.nc, "music.rescan."+folderId.Hex(),
		fmt.Sprintf("Music rescan of %s%s", folder.SpaceProviderId, folder.Path))
	defer job.Close()
	job.Progress(0, -1, "Resolving folder")

	p, ok, transient := m.resolveRescanPrefix(ctx, *folder)
	if !ok {
		// resolveRescanPrefix already logged why
		if transient {
			// keep RescanRunning set: the pending retry (or, after a
			// restart, resumeIncompleteRescans) still owns the walk
			m.scheduleRescanRetry(folderId)
			job.Fail(errors.New("folder does not resolve yet; rescan will retry"))
		} else {
			job.Fail(errors.New("folder does not resolve to a Space"))
			m.clearRescanRunning(context.Background(), folderId)
		}
		return
	}
	defer m.clearRescanRunning(context.Background(), folderId)

	var jobErr error
	job.Progress(0, -1, "Walking folder")
	walk, err := m.walkRescan(ctx, p)
	if err != nil {
		jobErr = err
		m.log.Error("rescan: walk failed; the folder may still be stale", "error", err, "providerId", p.providerId, "path", p.path)
	} else {
		m.log.Debug("rescan: walk complete", "providerId", p.providerId, "path", p.path)
		job.Progress(0, -1, "Tombstoning missing tracks")
		if err := m.tombstoneMissing(ctx, p, walk); err != nil {
			m.log.Error("rescan: tombstoning tracks missing from disk failed", "error", err, "providerId", p.providerId, "path", p.path)
			jobErr = err
		}
	}

	if jobErr != nil {
		job.Fail(jobErr)
	} else {
		job.Complete("Rescan finished")
	}
}

// resolveRescanPrefix resolves one Music Folder's Space coordinates to its
// current physical (providerId, path) prefix through Spaces, logging and
// reporting ok=false for a folder that no longer resolves (Space deleted,
// access revoked since the folder was configured). The walk and the
// tombstone pass both run against this freshly resolved prefix, so a rescan
// never walks a stale location.
//
// It distinguishes the two failure shapes: a TRANSPORT error (the resolve
// request itself failed - transient=true - e.g. the spaces service had no
// responder up yet, so a later retry may succeed) and a Space that ANSWERS
// but does not resolve (errored or empty resolution - permanent, retrying is
// pointless). Both are warned about once here.
func (m *MusicProvider) resolveRescanPrefix(ctx context.Context, f MusicFolder) (p resolvedFolder, ok, transient bool) {
	res, err := m.resolveSpace(ctx, spacesResolveRequest(f))
	if err != nil {
		m.log.Warn("failed to resolve music folder for rescan; will retry",
			"error", err, "userId", f.UserId, "spaceProviderId", f.SpaceProviderId, "path", f.Path)
		return resolvedFolder{}, false, true
	}
	if res.Error != "" || res.ProviderId == "" {
		m.log.Warn("music folder does not resolve; skipping its rescan",
			"userId", f.UserId, "spaceProviderId", f.SpaceProviderId, "path", f.Path)
		return resolvedFolder{}, false, false
	}
	return resolvedFolder{
		providerId:      res.ProviderId,
		path:            joinPhysicalPath(res.Path, f.Path),
		spaceProviderId: f.SpaceProviderId,
		spacePath:       f.Path,
	}, true, false
}

// walkRescan recursively lists p's physical directory tree through the File
// Provider client - opening each directory and calling Readdir(-1) on it,
// exactly like a WebDAV directory listing would. Every entry that comes back
// causes the File Provider server to publish a FileInfoEvent for it (see
// fileprovider.FileProviderServer's readdir handling), which is what makes
// this a REAL re-scan rather than a re-read of the File Index: the
// file-indexer receives these events exactly as if a user (or another
// client) had just browsed the folder, and reacts by publishing a
// FileChangedEvent for anything new or changed - which the music ingest
// consumer already handles without this file needing to touch the tracks
// collection directly.
//
// Readdir(-1) - the FULL listing - is load-bearing, not just convenient.
// The File Provider only tags a FileInfoEvent with a `readdir` marker when
// the call listed an entire directory, and that marker is what lets
// file-indexer reconcile DISAPPEARANCES: on a complete readdir it deletes
// every indexed child not present in the listing and publishes a
// FileChangedEvent `deleted` for each, which the music ingest consumer turns
// into a tombstone. So a rescan corrects the index in both directions -
// files that appeared without an event and files that vanished without one.
// Switching this to a paged/partial readdir would silently drop that half.
//
// This walks depth-first via recursion; order does not matter, because every
// entry is independent and idempotent downstream. Concurrency is deliberately
// NOT fanned out across subdirectories here (unlike rescanParallel, which
// bounds concurrency ACROSS folders): one rescan is already a background job
// that must not starve live ingestion and query serving of the same NATS
// connection and File Provider server, so it walks its own tree serially.
func (m *MusicProvider) walkRescan(ctx context.Context, p resolvedFolder) (*rescanWalk, error) {
	client := fileprovider.NewFileProviderClient(p.providerId, m.nc, m.logging)
	defer client.Close()

	walk := &rescanWalk{files: make(map[string]struct{})}
	if err := m.walkDir(ctx, client, p.path, walk); err != nil {
		return nil, err
	}
	return walk, nil
}

// rescanWalk is what a walk saw: every file path it listed, and every
// subdirectory it could not list. tombstoneMissing needs both - a track is
// only known to be gone if the directory it lived in (or an ancestor that
// would have listed it) was listed successfully.
type rescanWalk struct {
	files      map[string]struct{}
	failedDirs []string
}

// tombstoneMissing marks deleted every live Track under p that the walk did
// not see on disk. The walk's file-indexer side effect cannot be relied on
// for this: file-indexer only reconciles a directory on a complete readdir
// with at least one entry, and it forgets a file once it has published its
// deletion - so a deletion it published while the music service dropped it,
// or a folder emptied on disk, would leave the Track in the library forever.
// Comparing against the walk directly covers both.
//
// Tracks under a subdirectory that failed to list are left alone: not seeing
// them proves nothing. The tombstone shape is the one the ingest consumer
// writes for a deleted event (Track.deleted/Track.deletedAt), so the two
// deletion paths stay indistinguishable downstream.
func (m *MusicProvider) tombstoneMissing(ctx context.Context, p resolvedFolder, walk *rescanWalk) error {
	filter := bson.M{
		"providerId": p.providerId,
		// "$ne": true also covers documents predating the field
		"deleted": bson.M{"$ne": true},
	}
	if p.path != "/" {
		// the same path-range trick as countTracksUnderPrefix/visibleTracksFilter:
		// [prefix+"/", prefix+"0") is exactly the set of paths below the prefix
		filter["path"] = bson.M{"$gte": p.path + "/", "$lt": p.path + "0"}
	}

	cur, err := m.db.Collection(tracksCollection).Find(ctx, filter, options.Find().SetProjection(bson.M{"path": 1}))
	if err != nil {
		return fmt.Errorf("finding tracks under %s/%s: %w", p.providerId, p.path, err)
	}
	var docs []struct {
		Path string `bson:"path"`
	}
	if err := cur.All(ctx, &docs); err != nil {
		return fmt.Errorf("finding tracks under %s/%s: %w", p.providerId, p.path, err)
	}

	tombstoned := 0
	for _, d := range docs {
		if _, ok := walk.files[d.Path]; ok || walk.underFailedDir(p.providerId, d.Path) {
			continue
		}
		// markDeleted (ingest.go) is the ingest consumer's own tombstone write:
		// same document shape (Track.deleted/Track.deletedAt), same collection,
		// so both deletion paths stay indistinguishable downstream.
		if err := m.markDeleted(ctx, p.providerId, d.Path); err != nil {
			return err
		}
		tombstoned++
	}

	m.log.Info("rescan: tombstoned tracks missing from disk", "providerId", p.providerId, "path", p.path, "count", tombstoned)
	return nil
}

func (w *rescanWalk) underFailedDir(providerId string, filePath string) bool {
	for _, dir := range w.failedDirs {
		if _, ok := (resolvedFolder{providerId: providerId, path: dir}).contains(providerId, filePath); ok {
			return true
		}
	}
	return false
}

// walkDir lists one directory's immediate children and recurses into every
// child that is itself a directory. See walkRescan's docs for why simply
// opening/listing is enough to make file-indexer catch up - this function's
// only job is to visit every directory under the root exactly once.
func (m *MusicProvider) walkDir(ctx context.Context, client fileprovider.Client, dirPath string, walk *rescanWalk) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	f, err := client.OpenFile(ctx, dirPath, os.O_RDONLY, 0)
	if err != nil {
		return fmt.Errorf("opening %s: %w", dirPath, err)
	}
	defer f.Close()

	entries, err := f.Readdir(-1)
	if err != nil {
		return fmt.Errorf("listing %s: %w", dirPath, err)
	}

	for _, entry := range entries {
		childPath := joinPhysicalPath(dirPath, entry.Name())
		if !entry.IsDir() {
			walk.files[childPath] = struct{}{}
			continue
		}
		if err := m.walkDir(ctx, client, childPath, walk); err != nil {
			// one unreadable/vanished subdirectory must not abort the rest of
			// the walk - log and keep going
			m.log.Error("rescan: failed to walk subdirectory; continuing with the rest of the tree", "error", err, "path", childPath)
			walk.failedDirs = append(walk.failedDirs, childPath)
			continue
		}
	}

	return nil
}

// loadMusicFolderForUser fetches one musicFolders document by id, scoped to
// userId - so a user can no more rescan another user's folder by guessing
// its id than they can remove one.
func (m *MusicProvider) loadMusicFolderForUser(ctx context.Context, id bson.ObjectID, userId string) (*MusicFolder, error) {
	var folder MusicFolder
	err := m.db.Collection(musicFoldersCollection).FindOne(ctx, bson.M{"_id": id, "userId": userId}).Decode(&folder)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &folder, nil
}
