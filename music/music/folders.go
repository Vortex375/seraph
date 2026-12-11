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

package music

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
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
func (m *MusicProvider) handleFolderCrud(ctx context.Context, req *MusicFolderCrudRequest) *MusicFolderCrudResponse {
	// every operation is scoped to a single user: one user's Music Folders
	// are never visible or modifiable by another
	if req.UserId == "" {
		return &MusicFolderCrudResponse{
			Error: "userId is required",
		}
	}

	switch req.Operation {
	case MusicFolderOperationList:
		return m.listFolders(ctx, req)
	case MusicFolderOperationAdd:
		return m.addFolder(ctx, req)
	case MusicFolderOperationRemove:
		return m.removeFolder(ctx, req)
	case MusicFolderOperationRescan:
		return m.rescanFolder(ctx, req)
	default:
		return &MusicFolderCrudResponse{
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
func (m *MusicProvider) rescanFolder(ctx context.Context, req *MusicFolderCrudRequest) *MusicFolderCrudResponse {
	if req.Folder.Id == "" {
		return &MusicFolderCrudResponse{
			Error:      "id is required for RESCAN operation",
			ErrorClass: MusicFolderErrorClassInvalid,
		}
	}

	id, err := bson.ObjectIDFromHex(req.Folder.Id)
	if err != nil {
		return &MusicFolderCrudResponse{
			Error:      fmt.Errorf("invalid id: %w", err).Error(),
			ErrorClass: MusicFolderErrorClassInvalid,
		}
	}

	// the userId scope is what stops a user rescanning another user's folder
	// by guessing its id
	folder, err := m.loadMusicFolderForUser(ctx, id, req.UserId)
	if err != nil {
		return &MusicFolderCrudResponse{Error: err.Error()}
	}
	if folder == nil {
		return &MusicFolderCrudResponse{
			Error:      "no such music folder: " + req.Folder.Id,
			ErrorClass: MusicFolderErrorClassNotFound,
		}
	}

	started, err := m.startRescan(ctx, *folder)
	if err != nil {
		return &MusicFolderCrudResponse{Error: err.Error()}
	}
	if !started {
		// markRescanRunning found rescanRunning already true: a rescan of this
		// folder is in flight (this one or an earlier one). The music contract
		// refuses the duplicate with Busy rather than gallery's
		// piggyback-on-the-running-walk behaviour.
		return &MusicFolderCrudResponse{
			Error:      "a rescan of this music folder is already running",
			ErrorClass: MusicFolderErrorClassBusy,
		}
	}

	// the walk owns the folder from here on; report it as rescanning
	folder.RescanRunning = true

	info, err := m.musicFolderInfo(ctx, *folder)
	if err != nil {
		// the rescan IS running; only its projection failed
		return &MusicFolderCrudResponse{Error: err.Error()}
	}

	return &MusicFolderCrudResponse{
		Folders: []MusicFolderInfo{info},
	}
}

// listFolders returns the requesting user's complete set of Music Folders,
// each with its track count and scan state. Only Mongo is touched: no Space
// resolve, no file index, no audio tags - the count uses each folder's
// CACHED physical prefix, not a fresh resolution.
func (m *MusicProvider) listFolders(ctx context.Context, req *MusicFolderCrudRequest) *MusicFolderCrudResponse {
	cur, err := m.db.Collection(musicFoldersCollection).Find(ctx, bson.M{"userId": req.UserId})
	if err != nil {
		return &MusicFolderCrudResponse{
			Error: fmt.Errorf("while listing music folders for %s: %w", req.UserId, err).Error(),
		}
	}

	folders := make([]MusicFolder, 0)
	if err := cur.All(ctx, &folders); err != nil {
		return &MusicFolderCrudResponse{
			Error: fmt.Errorf("while listing music folders for %s: %w", req.UserId, err).Error(),
		}
	}

	infos := make([]MusicFolderInfo, 0, len(folders))
	for _, f := range folders {
		info, err := m.musicFolderInfo(ctx, f)
		if err != nil {
			return &MusicFolderCrudResponse{Error: err.Error()}
		}
		infos = append(infos, info)
	}

	return &MusicFolderCrudResponse{
		Folders: infos,
	}
}

// addFolder adds a Music Folder for the requesting user.
//
// Order of operations: validate the path and the space provider id, check
// Space access with a SINGLE SpaceResolveRequest whose result is reused both
// for the access decision and the persisted physical prefix, then persist.
func (m *MusicProvider) addFolder(ctx context.Context, req *MusicFolderCrudRequest) *MusicFolderCrudResponse {
	if req.Folder.SpaceProviderId == "" {
		return &MusicFolderCrudResponse{
			Error:      "spaceProviderId is required for ADD operation",
			ErrorClass: MusicFolderErrorClassInvalid,
		}
	}

	folderPath, err := normalizeFolderPath(req.Folder.Path)
	if err != nil {
		return &MusicFolderCrudResponse{
			Error:      err.Error(),
			ErrorClass: MusicFolderErrorClassInvalid,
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
		return &MusicFolderCrudResponse{
			Error:      err.Error(),
			ErrorClass: MusicFolderErrorClassForbidden,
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
			return &MusicFolderCrudResponse{
				Error:      fmt.Sprintf("music folder %s%s is already added", req.Folder.SpaceProviderId, folderPath),
				ErrorClass: MusicFolderErrorClassInvalid,
			}
		}
		return &MusicFolderCrudResponse{
			Error: fmt.Errorf("while adding music folder for %s: %w", req.UserId, err).Error(),
		}
	}

	// keep the ingestion prefix cache current so events under the newly
	// added folder start matching without a restart. Best-effort: a failure
	// here does not fail the ADD - the retry path (see
	// schedulePrefixCacheRetry) and the next ADD refresh it again.
	//
	// Deliberately ADD-only: REMOVE must contact no other service (see
	// removeFolder and its tested contract), so it does NOT refresh the
	// cache; the removed folder's cached prefix simply drops with its
	// document, and any other folder's events keep matching on their own
	// prefixes.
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
		return &MusicFolderCrudResponse{Error: err.Error()}
	}

	return &MusicFolderCrudResponse{
		Folders: []MusicFolderInfo{info},
	}
}

// removeFolder deletes one of the requesting user's Music Folder records.
//
// It deletes a configuration document and nothing else (FR-006): no Space
// resolve, no file index paging, no audio tags request, no prefix-cache
// refresh and no sweep or deletion of Tracks or files. The userId filter in
// the delete is what stops a user removing another user's folder by guessing
// its id.
func (m *MusicProvider) removeFolder(ctx context.Context, req *MusicFolderCrudRequest) *MusicFolderCrudResponse {
	if req.Folder.Id == "" {
		return &MusicFolderCrudResponse{
			Error:      "id is required for REMOVE operation",
			ErrorClass: MusicFolderErrorClassInvalid,
		}
	}

	id, err := bson.ObjectIDFromHex(req.Folder.Id)
	if err != nil {
		return &MusicFolderCrudResponse{
			Error:      fmt.Errorf("invalid id: %w", err).Error(),
			ErrorClass: MusicFolderErrorClassInvalid,
		}
	}

	// the userId filter is what stops a user removing another user's folder
	// by guessing its id
	result := m.db.Collection(musicFoldersCollection).FindOneAndDelete(ctx, bson.M{
		"_id":    id,
		"userId": req.UserId,
	})
	if errors.Is(result.Err(), mongo.ErrNoDocuments) {
		return &MusicFolderCrudResponse{
			Error:      "no such music folder: " + req.Folder.Id,
			ErrorClass: MusicFolderErrorClassNotFound,
		}
	}
	if result.Err() != nil {
		return &MusicFolderCrudResponse{
			Error: result.Err().Error(),
		}
	}

	folder := MusicFolder{}
	if err := result.Decode(&folder); err != nil {
		return &MusicFolderCrudResponse{Error: err.Error()}
	}

	// Deliberately does NOT refresh any prefix cache and does NOT sweep
	// tombstones or delete Tracks (unlike gallery's removeSourceFolder):
	// the tested contract is that REMOVE contacts no other service and
	// changes no file, so the cached prefix of the just-removed folder is
	// simply dropped with its document. The music Tracks are shared
	// infrastructure kept in step by the file index events, not owned by
	// this folder, so removing the folder must leave every Track untouched.

	info, err := m.musicFolderInfo(ctx, folder)
	if err != nil {
		return &MusicFolderCrudResponse{Error: err.Error()}
	}

	return &MusicFolderCrudResponse{
		Folders: []MusicFolderInfo{info},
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
// [MusicFolderInfo]: the ObjectID as a hex string, the scan state derived
// from the folder's flags, and the track count.
func (m *MusicProvider) musicFolderInfo(ctx context.Context, folder MusicFolder) (MusicFolderInfo, error) {
	trackCount, err := m.countTracksUnderPrefix(ctx, folder.PhysicalProviderId, folder.PhysicalPath)
	if err != nil {
		return MusicFolderInfo{}, fmt.Errorf("while counting tracks under music folder %s: %w", folder.Id.Hex(), err)
	}

	return MusicFolderInfo{
		Id:              folder.Id.Hex(),
		SpaceProviderId: folder.SpaceProviderId,
		Path:            folder.Path,
		TrackCount:      trackCount,
		ScanState:       musicScanState(folder),
	}, nil
}

// musicScanState derives the reported scan state of a folder: a running
// rescan wins, otherwise an unfinished backfill reports "backfilling" (a
// freshly added folder stays in this state until its backfill lands),
// otherwise "idle".
func musicScanState(folder MusicFolder) string {
	switch {
	case folder.RescanRunning:
		return MusicScanStateRescanning
	case !folder.BackfillDone:
		return MusicScanStateBackfilling
	default:
		return MusicScanStateIdle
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
