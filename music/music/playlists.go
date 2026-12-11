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
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"umbasa.net/seraph/subsonic/params"
	"umbasa.net/seraph/subsonic/spec"
	"umbasa.net/seraph/subsonic/specid"
)

// This file implements the Subsonic playlist handlers:
// getPlaylists, getPlaylist, createPlaylist, updatePlaylist and
// deletePlaylist over the playlists collection of migration 000005.
//
// Playlists belong to their owner alone (data-model.md "Playlist"): there is
// no sharing, responses are never public, and a username parameter naming
// another user reports error 50 before anything else happens (the shared
// checkSubsonicUsername helper of annotations.go). Every incoming song id
// passes the visibility rule of access.go first - malformed, unknown or
// invisible ids report the plain Subsonic error 70 - and an unknown or
// foreign playlist id is likewise a plain error 70, so foreign ids cannot be
// probed.
//
// Entries in Playlist.TrackIds whose track is a tombstone, purged, or not
// visible to the caller are left out of responses but KEPT in the stored
// list, and come back when the track is revived or access returns (FR-016).
// The updatePlaylist songIndexToRemove indices are 0-based positions in the
// list the client saw (the visible entries), mapped to stored positions; the
// songIdOffset insertion position is a 0-based position in the stored list.

// playlistsCollection is the Mongo collection holding the Playlist records
// (data-model.md; the collection and its {userId, changedAt: -1} index come
// from migration 000005).
const playlistsCollection = "playlists"

// Payloads the handlers return: the dispatcher marshals them straight into
// [musicapi.MusicSubsonicResponse.Body], and the api-gateway unmarshals the body into
// [spec.Response], so the json tags below are the wire contract.
type ()

// subsonicGetPlaylists answers getPlaylists with the caller's playlists,
// newest change first (the {userId, changedAt: -1} index of migration
// 000005). Every entry carries songCount, duration and coverArt derived from
// the VISIBLE entries only; entries that are tombstoned, purged or not
// visible stay hidden here but remain stored (FR-016). One batched query
// resolves every referenced track, whatever the number of playlists.
func (m *MusicProvider) subsonicGetPlaylists(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	folders, filter, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while listing playlists", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	cur, err := m.db.Collection(playlistsCollection).Find(ctx,
		bson.M{"userId": userId},
		options.Find().SetSort(bson.M{"changedAt": -1}))
	if err != nil {
		m.log.Error("while listing playlists", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	var playlists []Playlist
	if err := cur.All(ctx, &playlists); err != nil {
		m.log.Error("while listing playlists", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	// One batched visibility lookup across all referenced tracks, however
	// many playlists there are.
	allTrackIds := make([]string, 0)
	for i := range playlists {
		allTrackIds = append(allTrackIds, playlists[i].TrackIds...)
	}
	tracks := m.visibleTracksByIDs(ctx, filter, allTrackIds)

	list := make([]*spec.Playlist, 0, len(playlists))
	for i := range playlists {
		resp, sErr := m.playlistResponse(folders, &playlists[i], tracks)
		if sErr != nil {
			return nil, sErr
		}
		list = append(list, resp)
	}

	return &spec.Response{Playlists: &spec.Playlists{List: list}}, nil
}

// subsonicGetPlaylist answers getPlaylist with one of the caller's
// playlists, including its visible entries in the stored order. An unknown
// or foreign playlist id is a plain error 70.
func (m *MusicProvider) subsonicGetPlaylist(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	plId, sErr := playlistIDParam(p)
	if sErr != nil {
		return nil, sErr
	}

	pl, sErr := m.ownedPlaylist(ctx, userId, plId)
	if sErr != nil {
		return nil, sErr
	}

	return m.playlistPayloadFor(ctx, userId, pl)
}

// subsonicCreatePlaylist answers createPlaylist: "name" is required and must
// be non-empty (error 10 otherwise), the repeated "songId" parameters become
// the ordered initial TrackIds after passing the visibility rule (a missing
// or invisible song is a plain error 70), and "comment" is optional. The new
// Playlist is returned complete, entries included.
func (m *MusicProvider) subsonicCreatePlaylist(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	_, replacing := p["playlistId"]
	name := p.GetOr("name", "")
	if name == "" && !replacing {
		return nil, subsonicMissingParam("name")
	}

	trackIds, sErr := songIDsParam(p.GetOrList("songId", nil))
	if sErr != nil {
		return nil, sErr
	}

	if sErr := m.requireVisibleSongs(ctx, userId, trackIds); sErr != nil {
		return nil, sErr
	}

	if replacing {
		// createPlaylist with a playlistId replaces the songs of that
		// playlist (and renames it when a name is given).
		plId, sErr := playlistIDParam(p)
		if sErr != nil {
			return nil, sErr
		}
		pl, sErr := m.ownedPlaylist(ctx, userId, plId)
		if sErr != nil {
			return nil, sErr
		}
		set := bson.M{"trackIds": trackIds, "changedAt": time.Now().UnixMilli()}
		if name != "" {
			set["name"] = name
		}
		if _, err := m.db.Collection(playlistsCollection).UpdateOne(ctx,
			bson.M{"_id": pl.Id, "userId": userId}, bson.M{"$set": set}); err != nil {
			m.log.Error("while replacing playlist songs", "error", err, "userId", userId, "playlistId", pl.Id.Hex())
			return nil, subsonicInternal()
		}
		pl.TrackIds = trackIds
		pl.ChangedAt = set["changedAt"].(int64)
		if name != "" {
			pl.Name = name
		}
		return m.playlistPayloadFor(ctx, userId, pl)
	}

	now := time.Now().UnixMilli()
	pl := Playlist{
		Id:        bson.NewObjectID(),
		UserId:    userId,
		Name:      name,
		Comment:   p.GetOr("comment", ""),
		TrackIds:  trackIds,
		CreatedAt: now,
		ChangedAt: now,
	}
	if _, err := m.db.Collection(playlistsCollection).InsertOne(ctx, pl); err != nil {
		m.log.Error("while creating playlist", "error", err, "userId", userId, "name", name)
		return nil, subsonicInternal()
	}

	return m.playlistPayloadFor(ctx, userId, &pl)
}

// subsonicUpdatePlaylist answers updatePlaylist on one of the caller's
// playlists ("playlistId", tolerating "id"). Removals ("songIndexToRemove",
// tolerating "index") take 0-based indices into the STORED TrackIds and are
// applied first; then the repeated "songIdToAdd" parameters are inserted at
// "songIdOffset" (appending when the offset is absent or out of range) after
// passing the visibility rule. "name" and "comment" are updated when present
// - a present-but-empty name is error 10. changedAt is stamped on every
// successful update; the updated playlist is returned complete.
func (m *MusicProvider) subsonicUpdatePlaylist(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	plId, sErr := playlistIDParam(p)
	if sErr != nil {
		return nil, sErr
	}

	pl, sErr := m.ownedPlaylist(ctx, userId, plId)
	if sErr != nil {
		return nil, sErr
	}

	name := pl.Name
	if _, present := p["name"]; present {
		name = p.GetOr("name", "")
		if name == "" {
			return nil, &spec.Error{Code: 10, Message: "required parameter is empty: name"}
		}
	}
	comment := pl.Comment
	if _, present := p["comment"]; present {
		comment = p.GetOr("comment", "")
	}

	trackIds := pl.TrackIds

	// Removal indices are positions in the list the client saw: the visible
	// entries. They map to stored positions here, so hidden entries (kept in
	// the stored list, FR-016) never shift what the client meant. Removals
	// apply first; insertion positions then apply to the list after them.
	removeVisible, sErr := indexRemovals(p)
	if sErr != nil {
		return nil, sErr
	}
	if len(removeVisible) > 0 {
		_, filter, err := m.visibleBrowse(ctx, userId)
		if err != nil {
			m.log.Error("while updating playlist", "error", err, "userId", userId)
			return nil, subsonicInternal()
		}
		visible := m.visibleTracksByIDs(ctx, filter, trackIds)
		remove := make(map[int]bool, len(removeVisible))
		seen := 0
		for stored, id := range trackIds {
			if _, ok := visible[id]; !ok {
				continue
			}
			if removeVisible[seen] {
				remove[stored] = true
				delete(removeVisible, seen)
			}
			seen++
		}
		if len(removeVisible) > 0 {
			return nil, &spec.Error{Code: 10, Message: "required parameter is out of range: songIndexToRemove"}
		}
		kept := make([]string, 0, len(trackIds))
		for i, id := range trackIds {
			if !remove[i] {
				kept = append(kept, id)
			}
		}
		trackIds = kept
	}

	addIds, sErr := songIDsParam(p.GetOrList("songIdToAdd", nil))
	if sErr != nil {
		return nil, sErr
	}
	if len(addIds) > 0 {
		if sErr := m.requireVisibleSongs(ctx, userId, addIds); sErr != nil {
			return nil, sErr
		}

		pos := p.GetOrInt("songIdOffset", -1)
		if pos < 0 {
			pos = len(trackIds)
		}
		if pos > len(trackIds) {
			pos = len(trackIds)
		}

		updated := make([]string, 0, len(trackIds)+len(addIds))
		updated = append(updated, trackIds[:pos]...)
		updated = append(updated, addIds...)
		updated = append(updated, trackIds[pos:]...)
		trackIds = updated
	}

	now := time.Now().UnixMilli()
	res, err := m.db.Collection(playlistsCollection).UpdateOne(ctx,
		bson.M{"_id": pl.Id, "userId": userId},
		bson.M{"$set": bson.M{
			"name":      name,
			"comment":   comment,
			"trackIds":  trackIds,
			"changedAt": now,
		}})
	if err != nil {
		m.log.Error("while updating playlist", "error", err, "userId", userId, "playlistId", pl.Id.Hex())
		return nil, subsonicInternal()
	}
	if res.MatchedCount == 0 {
		return nil, subsonicNotFound()
	}

	pl.Name = name
	pl.Comment = comment
	pl.TrackIds = trackIds
	pl.ChangedAt = now

	return m.playlistPayloadFor(ctx, userId, pl)
}

// subsonicDeletePlaylist answers deletePlaylist by removing the caller's
// playlist. An unknown or foreign playlist id is a plain error 70 - both
// before and after the deletion, so a deleted playlist cannot be probed.
func (m *MusicProvider) subsonicDeletePlaylist(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	plId, sErr := playlistIDParam(p)
	if sErr != nil {
		return nil, sErr
	}

	res, err := m.db.Collection(playlistsCollection).DeleteOne(ctx,
		bson.M{"_id": plId, "userId": userId})
	if err != nil {
		m.log.Error("while deleting playlist", "error", err, "userId", userId, "playlistId", plId.Hex())
		return nil, subsonicInternal()
	}
	if res.DeletedCount == 0 {
		return nil, subsonicNotFound()
	}

	// Like ping: clients only check that the call succeeded.
	return &spec.Response{}, nil
}

// ---------------------------------------------------------------------------
// helpers

// playlistIDParam parses the playlist id parameter: "playlistId" (the name
// the annotation tests and the api-gateway conformance suite use for
// updatePlaylist) with "id" tolerated for the single-playlist methods. A
// missing id is error 10; a malformed one is the plain error 70, exactly like
// the track ids of bookmarks.go.
func playlistIDParam(p params.Params) (bson.ObjectID, *spec.Error) {
	raw := p.GetOr("playlistId", "")
	if raw == "" {
		raw = p.GetOr("id", "")
	}
	if raw == "" {
		return bson.ObjectID{}, subsonicMissingParam("playlistId")
	}

	id, err := specid.New(raw)
	if err != nil || id.Type != specid.ObjectID {
		return bson.ObjectID{}, subsonicNotFound()
	}
	oid, err := bson.ObjectIDFromHex(id.Value)
	if err != nil {
		return bson.ObjectID{}, subsonicNotFound()
	}
	return oid, nil
}

// songIDsParam normalizes repeated song id parameters (songId / songIdToAdd)
// to their ObjectID hex form; a malformed id is the plain error 70, never
// distinguishable from an id that never existed. Duplicates are allowed, per
// data-model.md.
func songIDsParam(values []string) ([]string, *spec.Error) {
	ids := make([]string, 0, len(values))
	for _, raw := range values {
		id, err := specid.New(raw)
		if err != nil || id.Type != specid.ObjectID {
			return nil, subsonicNotFound()
		}
		if _, err := bson.ObjectIDFromHex(id.Value); err != nil {
			return nil, subsonicNotFound()
		}
		ids = append(ids, id.Value)
	}
	return ids, nil
}

// ownedPlaylist loads the playlist with the given id that belongs to userId.
// An unknown id and someone else's playlist are indistinguishable: both are
// the plain error 70, so foreign ids cannot be probed (contracts/
// subsonic-api.md, "Error codes used").
func (m *MusicProvider) ownedPlaylist(ctx context.Context, userId string, id bson.ObjectID) (*Playlist, *spec.Error) {
	var pl Playlist
	err := m.db.Collection(playlistsCollection).FindOne(ctx,
		bson.M{"_id": id, "userId": userId}).Decode(&pl)
	if err == mongo.ErrNoDocuments {
		return nil, subsonicNotFound()
	}
	if err != nil {
		m.log.Error("while loading playlist", "error", err, "userId", userId, "playlistId", id.Hex())
		return nil, subsonicInternal()
	}
	return &pl, nil
}

// requireVisibleSongs checks that every given song id names a live track
// visible to the caller right now, in one batched query under the visibility
// rule; the first miss reports the plain error 70. Playlist entries may only
// be created for tracks the caller can actually see.
func (m *MusicProvider) requireVisibleSongs(ctx context.Context, userId string, songIds []string) *spec.Error {
	if len(songIds) == 0 {
		return nil
	}

	_, filter, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while checking song visibility", "error", err, "userId", userId)
		return subsonicInternal()
	}

	tracks := m.visibleTracksByIDs(ctx, filter, songIds)
	for _, songId := range songIds {
		if _, ok := tracks[songId]; !ok {
			return subsonicNotFound()
		}
	}
	return nil
}

// indexRemovals collects the removal indices of updatePlaylist from the
// "songIndexToRemove" and "index" parameters into a set of positions in the
// visible list; a negative index is error 10.
func indexRemovals(p params.Params) (map[int]bool, *spec.Error) {
	remove := make(map[int]bool)
	for _, key := range []string{"songIndexToRemove", "index"} {
		vals, err := p.GetIntList(key)
		if errors.Is(err, params.ErrNoValues) {
			continue
		}
		if err != nil {
			return nil, subsonicMissingParam(key)
		}
		for _, idx := range vals {
			if idx < 0 {
				return nil, &spec.Error{Code: 10, Message: "required parameter is out of range: " + key}
			}
			remove[idx] = true
		}
	}
	return remove, nil
}

// playlistPayloadFor resolves one playlist's entries under the caller's
// freshly resolved visibility rule and wraps the response payload.
func (m *MusicProvider) playlistPayloadFor(ctx context.Context, userId string, pl *Playlist) (*spec.Response, *spec.Error) {
	folders, filter, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while reading playlist", "error", err, "userId", userId, "playlistId", pl.Id.Hex())
		return nil, subsonicInternal()
	}

	tracks := m.visibleTracksByIDs(ctx, filter, pl.TrackIds)
	resp, sErr := m.playlistResponse(folders, pl, tracks)
	if sErr != nil {
		return nil, sErr
	}
	return &spec.Response{Playlist: resp}, nil
}

// playlistResponse builds the Subsonic playlist payload for pl from the
// already-resolved visible tracks (keyed by ObjectID hex, see
// visibleTracksByIDs). Entries whose track is not in the map - tombstoned,
// purged, or not visible to the caller - are omitted from the response but
// left in the stored TrackIds: the map decides visibility, never the stored
// list (FR-016). songCount, duration and coverArt are derived from the
// visible entries only. Playlists are never public.
func (m *MusicProvider) playlistResponse(folders []resolvedFolder, pl *Playlist, tracks map[string]Track) (*spec.Playlist, *spec.Error) {
	resp := &spec.Playlist{
		ID:      pl.Id.Hex(),
		Name:    pl.Name,
		Comment: pl.Comment,
		Owner:   pl.UserId,
		Created: time.UnixMilli(pl.CreatedAt),
		Changed: time.UnixMilli(pl.ChangedAt),
	}

	for _, trackId := range pl.TrackIds {
		tr, ok := tracks[trackId]
		if !ok {
			// Tombstoned, purged or not visible: hidden, never deleted.
			continue
		}
		child, ok := trackChildOf(folders, tr)
		if !ok {
			continue
		}

		resp.List = append(resp.List, child)
		resp.SongCount++
		resp.Duration += int(tr.DurationMs / 1000)
		if resp.CoverID == nil && tr.AlbumId != "" {
			cover := tr.AlbumId
			resp.CoverID = &cover
		}
	}

	return resp, nil
}
