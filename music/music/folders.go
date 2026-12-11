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
	"path"
	"strings"
	"time"
	"umbasa.net/seraph/music/musicapi"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"umbasa.net/seraph/spaces/spaces"
)

// This file implements Music Folder CRUD (LIST, ADD, REMOVE, RESCAN) over
// seraph.music.folder.crud (see contracts/music-nats.md), ported from
// gallery/gallery/gallery.go's handleSourceFolderCrud/addSourceFolder/
// removeSourceFolder/checkAccess/normalizePath. RESCAN (rescanFolder) starts
// the background File Provider walk of rescan.go; the walk itself lives there.

// tracksCollection is the Mongo collection holding Track documents, the
// collection countTracksUnderPrefix counts in.
const tracksCollection = "tracks"

// handleFolderCrud answers MusicFolderCrudRequests. Every operation is
// scoped to req.UserId: one user's Music Folders are never visible or
// modifiable by another (FR-002).
func (m *MusicProvider) handleFolderCrud(ctx context.Context, req *musicapi.MusicFolderCrudRequest) *musicapi.MusicFolderCrudResponse {
	// every operation is scoped to a single user: one user's Music Folders
	// are never visible or modifiable by another
	if req.UserId == "" {
		return &musicapi.MusicFolderCrudResponse{
			Error: "userId is required",
		}
	}

	switch req.Operation {
	case musicapi.MusicFolderOperationList:
		return m.listFolders(ctx, req)
	case musicapi.MusicFolderOperationAdd:
		return m.addFolder(ctx, req)
	case musicapi.MusicFolderOperationRemove:
		return m.removeFolder(ctx, req)
	case musicapi.MusicFolderOperationRescan:
		return m.rescanFolder(ctx, req)
	default:
		return &musicapi.MusicFolderCrudResponse{
			Error: "invalid operation: " + req.Operation,
		}
	}
}

// rescanFolder handles the RESCAN operation: it looks up the folder (scoped
// to the requesting user, like every other CRUD operation), starts the
// background walk (rescan.go) - or refuses with Busy when one is already
// running, per the music contract - and returns immediately: the
// request/reply itself never waits on the walk, which can take an arbitrary
// amount of time over a large folder. LIST afterwards reports the folder as
// scanState "rescanning" while the walk runs (musicScanState maps
// RescanRunning to it) and back to its previous state once the flag clears.
func (m *MusicProvider) rescanFolder(ctx context.Context, req *musicapi.MusicFolderCrudRequest) *musicapi.MusicFolderCrudResponse {
	if req.Folder.Id == "" {
		return &musicapi.MusicFolderCrudResponse{
			Error:      "id is required for RESCAN operation",
			ErrorClass: musicapi.MusicFolderErrorClassInvalid,
		}
	}

	id, err := bson.ObjectIDFromHex(req.Folder.Id)
	if err != nil {
		return &musicapi.MusicFolderCrudResponse{
			Error:      fmt.Errorf("invalid id: %w", err).Error(),
			ErrorClass: musicapi.MusicFolderErrorClassInvalid,
		}
	}

	// the userId scope is what stops a user rescanning another user's folder
	// by guessing its id
	folder, err := m.loadMusicFolderForUser(ctx, id, req.UserId)
	if err != nil {
		return &musicapi.MusicFolderCrudResponse{Error: err.Error()}
	}
	if folder == nil {
		return &musicapi.MusicFolderCrudResponse{
			Error:      "no such music folder: " + req.Folder.Id,
			ErrorClass: musicapi.MusicFolderErrorClassNotFound,
		}
	}

	started, err := m.startRescan(ctx, *folder)
	if err != nil {
		return &musicapi.MusicFolderCrudResponse{Error: err.Error()}
	}
	if !started {
		// markRescanRunning found rescanRunning already true: a rescan of this
		// folder is in flight (this one or an earlier one). The music contract
		// refuses the duplicate with Busy rather than gallery's
		// piggyback-on-the-running-walk behaviour.
		return &musicapi.MusicFolderCrudResponse{
			Error:      "a rescan of this music folder is already running",
			ErrorClass: musicapi.MusicFolderErrorClassBusy,
		}
	}

	// the walk owns the folder from here on; report it as rescanning
	folder.RescanRunning = true

	info, err := m.musicFolderInfo(ctx, *folder)
	if err != nil {
		// the rescan IS running; only its projection failed
		return &musicapi.MusicFolderCrudResponse{Error: err.Error()}
	}

	return &musicapi.MusicFolderCrudResponse{
		Folders: []musicapi.MusicFolderInfo{info},
	}
}

// listFolders returns the requesting user's complete set of Music Folders,
// each with its track count and scan state. Only Mongo is touched: no Space
// resolve, no file index, no audio tags - the count uses each folder's
// CACHED physical prefix, not a fresh resolution.
func (m *MusicProvider) listFolders(ctx context.Context, req *musicapi.MusicFolderCrudRequest) *musicapi.MusicFolderCrudResponse {
	cur, err := m.db.Collection(musicFoldersCollection).Find(ctx, bson.M{"userId": req.UserId})
	if err != nil {
		return &musicapi.MusicFolderCrudResponse{
			Error: fmt.Errorf("while listing music folders for %s: %w", req.UserId, err).Error(),
		}
	}

	folders := make([]MusicFolder, 0)
	if err := cur.All(ctx, &folders); err != nil {
		return &musicapi.MusicFolderCrudResponse{
			Error: fmt.Errorf("while listing music folders for %s: %w", req.UserId, err).Error(),
		}
	}

	infos := make([]musicapi.MusicFolderInfo, 0, len(folders))
	for _, f := range folders {
		info, err := m.musicFolderInfo(ctx, f)
		if err != nil {
			return &musicapi.MusicFolderCrudResponse{Error: err.Error()}
		}
		infos = append(infos, info)
	}

	return &musicapi.MusicFolderCrudResponse{
		Folders: infos,
	}
}

// addFolder adds a Music Folder for the requesting user.
//
// Order of operations: validate the path and the space provider id, check
// Space access with a SINGLE SpaceResolveRequest whose result is reused both
// for the access decision and the persisted physical prefix, then persist.
func (m *MusicProvider) addFolder(ctx context.Context, req *musicapi.MusicFolderCrudRequest) *musicapi.MusicFolderCrudResponse {
	if req.Folder.SpaceProviderId == "" {
		return &musicapi.MusicFolderCrudResponse{
			Error:      "spaceProviderId is required for ADD operation",
			ErrorClass: musicapi.MusicFolderErrorClassInvalid,
		}
	}

	folderPath, err := normalizeFolderPath(req.Folder.Path)
	if err != nil {
		return &musicapi.MusicFolderCrudResponse{
			Error:      err.Error(),
			ErrorClass: musicapi.MusicFolderErrorClassInvalid,
		}
	}

	// Resolve the Space for this user ONCE and reuse that single resolution
	// for both the access check and the cached physical prefix - unlike
	// gallery, whose checkAccess reports only yes/no and resolves a second
	// time for the prefix. A transport error, a resolve error or an empty
	// ProviderId all mean no access, so nothing is written.
	res, err := m.checkAccess(ctx, req.UserId, req.Folder.SpaceProviderId)
	if err != nil {
		m.log.Warn("refusing to add music folder", "error", err,
			"userId", req.UserId, "spaceProviderId", req.Folder.SpaceProviderId, "path", folderPath)
		return &musicapi.MusicFolderCrudResponse{
			Error:      err.Error(),
			ErrorClass: musicapi.MusicFolderErrorClassForbidden,
		}
	}

	// Deliberate divergence from gallery, whose addSourceFolder upserts
	// idempotently so a re-ADD is a no-op success: the music contract defines
	// (userId, spaceProviderId, path) as unique and this WP REJECTS a
	// duplicate instead, so a caller adding the same folder twice learns
	// about it rather than silently getting the existing folder back. The
	// unique index (musicFolders_userId_spaceProviderId_path_idx) is the
	// authority; the duplicate-key error on insert also closes the race
	// between two concurrent ADDs of the same folder.
	folder := MusicFolder{
		Id:                 bson.NewObjectID(),
		UserId:             req.UserId,
		SpaceProviderId:    req.Folder.SpaceProviderId,
		Path:               folderPath,
		PhysicalProviderId: res.ProviderId,
		PhysicalPath:       joinPhysicalPath(res.Path, folderPath),
		BackfillDone:       false,
		BackfillCursor:     "",
		RescanRunning:      false,
		CreatedAt:          time.Now().UnixMilli(),
	}
	if _, err := m.db.Collection(musicFoldersCollection).InsertOne(ctx, folder); err != nil {
		if mongo.IsDuplicateKeyError(err) {
			return &musicapi.MusicFolderCrudResponse{
				Error:      fmt.Sprintf("music folder %s%s is already added", req.Folder.SpaceProviderId, folderPath),
				ErrorClass: musicapi.MusicFolderErrorClassInvalid,
			}
		}
		return &musicapi.MusicFolderCrudResponse{
			Error: fmt.Errorf("while adding music folder for %s: %w", req.UserId, err).Error(),
		}
	}

	// keep the ingestion prefix cache current so events under the newly
	// added folder start matching without a restart. Best-effort: a failure
	// here does not fail the ADD - the retry path (see
	// schedulePrefixCacheRetry) and the next ADD refresh it again.
	if err := m.refreshPrefixCache(ctx); err != nil {
		m.log.Error("failed to refresh music folder prefix cache after ADD", "error", err)
	}

	// Kick off the initial backfill in the background (see backfill.go);
	// ADD must not fail because of it and must not itself page the file
	// index - startBackfill only schedules the walk and returns.
	m.startBackfill(ctx, folder, resolvedFolder{
		providerId:      folder.PhysicalProviderId,
		path:            folder.PhysicalPath,
		spaceProviderId: folder.SpaceProviderId,
		spacePath:       folder.Path,
	})

	info, err := m.musicFolderInfo(ctx, folder)
	if err != nil {
		// The folder IS persisted; only its projection failed. Report the
		// internal failure without claiming the ADD was undone.
		return &musicapi.MusicFolderCrudResponse{Error: err.Error()}
	}

	return &musicapi.MusicFolderCrudResponse{
		Folders: []musicapi.MusicFolderInfo{info},
	}
}

// removeFolder deletes one of the requesting user's Music Folder records.
//
// It deletes the configuration document, refreshes the ingestion prefix cache
// and tombstones the Tracks that no remaining folder covers (no file is
// touched, and the tombstones revive if the folder is added again within the
// retention window). The userId filter in the delete is what stops a user
// removing another user's folder by guessing its id.
func (m *MusicProvider) removeFolder(ctx context.Context, req *musicapi.MusicFolderCrudRequest) *musicapi.MusicFolderCrudResponse {
	if req.Folder.Id == "" {
		return &musicapi.MusicFolderCrudResponse{
			Error:      "id is required for REMOVE operation",
			ErrorClass: musicapi.MusicFolderErrorClassInvalid,
		}
	}

	id, err := bson.ObjectIDFromHex(req.Folder.Id)
	if err != nil {
		return &musicapi.MusicFolderCrudResponse{
			Error:      fmt.Errorf("invalid id: %w", err).Error(),
			ErrorClass: musicapi.MusicFolderErrorClassInvalid,
		}
	}

	// the userId filter is what stops a user removing another user's folder
	// by guessing its id
	result := m.db.Collection(musicFoldersCollection).FindOneAndDelete(ctx, bson.M{
		"_id":    id,
		"userId": req.UserId,
	})
	if errors.Is(result.Err(), mongo.ErrNoDocuments) {
		return &musicapi.MusicFolderCrudResponse{
			Error:      "no such music folder: " + req.Folder.Id,
			ErrorClass: musicapi.MusicFolderErrorClassNotFound,
		}
	}
	if result.Err() != nil {
		return &musicapi.MusicFolderCrudResponse{
			Error: result.Err().Error(),
		}
	}

	folder := MusicFolder{}
	if err := result.Decode(&folder); err != nil {
		return &musicapi.MusicFolderCrudResponse{Error: err.Error()}
	}

	// Keep ingestion in step: the removed folder's prefix leaves the cache
	// (events under it stop matching) and the tracks no remaining folder
	// covers are tombstoned, so a removed library does not live on as
	// browsable tracks for the users of an overlapping folder or as orphans.
	// Best-effort like ADD's refresh: a failure is logged, the reaping does
	// not need Spaces (it uses the persisted physical prefixes).
	if err := m.refreshPrefixCache(ctx); err != nil {
		m.log.Error("failed to refresh music folder prefix cache after REMOVE", "error", err)
	}
	// The reply does not wait for the reaping: a large folder takes a while.
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if err := m.reapOrphanTracks(m.ctx, folder); err != nil {
			m.log.Error("failed to reap tracks of the removed music folder", "error", err, "folderId", folder.Id.Hex())
		}
	}()

	info, err := m.musicFolderInfo(ctx, folder)
	if err != nil {
		return &musicapi.MusicFolderCrudResponse{Error: err.Error()}
	}

	return &musicapi.MusicFolderCrudResponse{
		Folders: []musicapi.MusicFolderInfo{info},
	}
}

// checkAccess verifies that userId may use spaceProviderId by resolving it
// for that user - the same resolution the query-time access control performs.
// It returns the resolved Space response (not just yes/no) so ADD can reuse
// this single resolution for the folder's cached physical prefix instead of
// paying for a second SpaceResolveRequest, unlike gallery's checkAccess.
func (m *MusicProvider) checkAccess(ctx context.Context, userId string, spaceProviderId string) (spaces.SpaceResolveResponse, error) {
	res, err := m.resolveSpace(ctx, spaces.SpaceResolveRequest{
		UserId:          userId,
		SpaceProviderId: spaceProviderId,
	})
	if err != nil {
		return spaces.SpaceResolveResponse{}, fmt.Errorf("unable to resolve space %s for user %s: %w", spaceProviderId, userId, err)
	}
	if res.Error != "" {
		return spaces.SpaceResolveResponse{}, fmt.Errorf("unable to resolve space %s for user %s: %s", spaceProviderId, userId, res.Error)
	}
	if res.ProviderId == "" {
		return spaces.SpaceResolveResponse{}, fmt.Errorf("no access to space: %s", spaceProviderId)
	}
	return res, nil
}

// normalizeFolderPath brings a user-picked Music Folder path into canonical
// form so that the same folder picked twice - with or without a trailing
// slash - is recognised as the same folder (same rule as gallery's
// normalizePath; the distinct name keeps this file's helpers unambiguous
// next to access.go's). An empty path means the Space root.
func normalizeFolderPath(p string) (string, error) {
	if p == "" {
		p = "/"
	}
	if !strings.HasPrefix(p, "/") {
		return "", errors.New("path must start with '/'")
	}
	return path.Clean(p), nil
}

// musicFolderInfo projects a MusicFolder onto its wire shape
// [musicapi.MusicFolderInfo]: the ObjectID as a hex string, the scan state derived
// from the folder's flags, and the track count.
func (m *MusicProvider) musicFolderInfo(ctx context.Context, folder MusicFolder) (musicapi.MusicFolderInfo, error) {
	trackCount, err := m.countTracksUnderPrefix(ctx, folder.PhysicalProviderId, folder.PhysicalPath)
	if err != nil {
		return musicapi.MusicFolderInfo{}, fmt.Errorf("while counting tracks under music folder %s: %w", folder.Id.Hex(), err)
	}

	return musicapi.MusicFolderInfo{
		Id:              folder.Id.Hex(),
		SpaceProviderId: folder.SpaceProviderId,
		Path:            folder.Path,
		TrackCount:      trackCount,
		ScanState:       musicScanState(folder),
	}, nil
}

func musicScanState(folder MusicFolder) string {
	switch {
	case folder.RescanRunning:
		return musicapi.MusicScanStateRescanning
	case !folder.BackfillDone:
		return musicapi.MusicScanStateBackfilling
	default:
		return musicapi.MusicScanStateIdle
	}
}

// countTracksUnderPrefix counts the Track documents under the folder's
// CACHED physical prefix that are not deleted and have no tagError - the
// same visibility predicates as visibleTracksFilter. The path range uses
// the same trick as visibleTracksFilter: with '/' (0x2F) and '0' (0x30) as
// the only printable characters in between, [prefix+"/", prefix+"0") is
// exactly the set of paths below the prefix. A folder without a cached
// prefix reports 0 tracks rather than issuing a Space resolve: LIST must
// stay free of NATS calls.
//
// The count counts matching Track documents; a user who adds both a folder
// and one of its subfolders may see the same track counted for both, which
// the contract ("the number of tracks indexed for the folder") accepts.
func (m *MusicProvider) countTracksUnderPrefix(ctx context.Context, providerId string, physicalPath string) (int64, error) {
	if providerId == "" || physicalPath == "" {
		return 0, nil
	}

	filter := bson.M{
		"providerId": providerId,
		// "$ne": true also covers documents predating the field;
		// $in with nil matches a missing/null tagError.
		"deleted":  bson.M{"$ne": true},
		"tagError": bson.M{"$in": bson.A{"", nil}},
	}
	if physicalPath != "/" {
		filter["path"] = bson.M{"$gte": physicalPath + "/", "$lt": physicalPath + "0"}
	}

	return m.db.Collection(tracksCollection).CountDocuments(ctx, filter)
}

// reapOrphanTracks tombstones the live Tracks under the removed folder's
// persisted physical prefix that lie under no remaining folder's prefix, in
// one batch. It is not a move, so no identity is carried over; the affected
// album and artist views are reconciled once each afterwards.
func (m *MusicProvider) reapOrphanTracks(ctx context.Context, removed MusicFolder) error {
	if removed.PhysicalProviderId == "" {
		// never resolved, so it never ingested anything
		return nil
	}

	cur, err := m.db.Collection(musicFoldersCollection).Find(ctx, bson.M{})
	if err != nil {
		return fmt.Errorf("while listing remaining music folders: %w", err)
	}
	var remaining []MusicFolder
	if err := cur.All(ctx, &remaining); err != nil {
		return fmt.Errorf("while listing remaining music folders: %w", err)
	}
	keep := make([]prefix, 0, len(remaining))
	for _, f := range remaining {
		if f.PhysicalProviderId != "" {
			keep = append(keep, prefix{providerId: f.PhysicalProviderId, path: f.PhysicalPath})
		}
	}

	filter := bson.M{"providerId": removed.PhysicalProviderId, "deleted": false}
	if removed.PhysicalPath != "/" {
		filter["path"] = bson.M{"$gte": removed.PhysicalPath + "/", "$lt": removed.PhysicalPath + "0"}
	}
	found, err := m.db.Collection(tracksCollection).Find(ctx, filter,
		options.Find().SetProjection(bson.M{"path": 1, "albumId": 1, "artistId": 1}))
	if err != nil {
		return fmt.Errorf("while finding tracks of the removed folder: %w", err)
	}
	var docs []Track
	if err := found.All(ctx, &docs); err != nil {
		return fmt.Errorf("while finding tracks of the removed folder: %w", err)
	}

	var ids []bson.ObjectID
	albums, artists := map[string]struct{}{}, map[string]struct{}{}
	for _, d := range docs {
		covered := false
		for _, p := range keep {
			if p.contains(removed.PhysicalProviderId, d.Path) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		ids = append(ids, d.Id)
		albums[d.AlbumId] = struct{}{}
		artists[d.ArtistId] = struct{}{}
	}
	if len(ids) == 0 {
		return nil
	}

	_, err = m.db.Collection(tracksCollection).UpdateMany(ctx,
		bson.M{"_id": bson.M{"$in": ids}, "deleted": false},
		bson.M{"$set": bson.M{"deleted": true, "deletedAt": time.Now().UnixMilli()}})
	if err != nil {
		return fmt.Errorf("while tombstoning tracks of the removed folder: %w", err)
	}
	for id := range albums {
		if err := m.reconcileAlbum(ctx, id); err != nil {
			return err
		}
	}
	for id := range artists {
		if err := m.reconcileArtist(ctx, id); err != nil {
			return err
		}
	}
	return nil
}
