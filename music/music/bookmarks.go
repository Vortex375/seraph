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
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"umbasa.net/seraph/subsonic/params"
	"umbasa.net/seraph/subsonic/spec"
	"umbasa.net/seraph/subsonic/specid"
)

// This file implements the Subsonic bookmarks and play queue handlers
// (tasks.md T074, US2): createBookmark, getBookmarks, deleteBookmark,
// savePlayQueue and getPlayQueue.
//
// Positions are milliseconds end-to-end: the Subsonic "position" parameter,
// the stored Bookmark.PositionMs/PlayQueue.PositionMs and the int Position
// fields of the spec response structs. Bookmarks are keyed by the unique
// (userId, trackId) pair (migration 000006) and there is exactly one
// PlayQueue per user (migration 000007), overwritten on every save.
//
// Every incoming track id passes the visibility rule of access.go first -
// malformed, unknown or invisible ids report the plain Subsonic error 70 -
// and the responses filter their entries the same way: a bookmark or queue
// entry whose track is a tombstone or is otherwise not visible to the caller
// is left out of the response but KEPT in the stored state, and comes back
// when the track is revived (FR-016).

// Collection names of the per-user listening state (data-model.md; the
// collections and their unique indexes come from migrations 000006/000007).
const (
	bookmarksCollection  = "bookmarks"
	playQueuesCollection = "playQueues"
)

// Payloads the handlers return: the dispatcher marshals them straight into
// [MusicSubsonicResponse.Body], and the api-gateway unmarshals the body into
// [spec.Response], so the json tags below are the wire contract.
type (
	bookmarksPayload struct {
		Bookmarks *spec.Bookmarks `json:"bookmarks"`
	}
	playQueuePayload struct {
		PlayQueue *spec.PlayQueue `json:"playQueue"`
	}
)

// subsonicCreateBookmark answers createBookmark by upserting the caller's
// Bookmark on the given track: (userId, trackId) is the unique key, "position"
// (milliseconds, default 0) and "comment" are stored, createdAt is stamped on
// insert and changedAt on every save. A malformed, unknown or invisible id is
// a plain error 70, exactly like the browse handlers of library.go.
func (m *MusicProvider) subsonicCreateBookmark(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	oid, sErr := trackIDParam(p)
	if sErr != nil {
		return nil, sErr
	}

	if _, sErr := m.visibleTrack(ctx, userId, oid); sErr != nil {
		return nil, sErr
	}

	now := time.Now().UnixMilli()
	trackId := oid.Hex()
	_, err := m.db.Collection(bookmarksCollection).UpdateOne(ctx,
		bson.M{"userId": userId, "trackId": trackId},
		bson.M{
			"$set": bson.M{
				"userId":     userId,
				"trackId":    trackId,
				"positionMs": p.GetOrInt("position", 0),
				"comment":    p.GetOr("comment", ""),
				"changedAt":  now,
			},
			"$setOnInsert": bson.M{"createdAt": now},
		},
		options.UpdateOne().SetUpsert(true))
	if err != nil {
		m.log.Error("while creating bookmark", "error", err, "userId", userId, "trackId", trackId)
		return nil, subsonicInternal()
	}

	// Like ping: clients only check that the call succeeded.
	return struct{}{}, nil
}

// subsonicGetBookmarks answers getBookmarks with the caller's bookmarks in
// creation order. Every entry carries the bookmarked track as its Entry;
// entries whose track is a tombstone or otherwise not visible are filtered
// from the response but kept stored (FR-016).
func (m *MusicProvider) subsonicGetBookmarks(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	folders, filter, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while listing bookmarks", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	cur, err := m.db.Collection(bookmarksCollection).Find(ctx,
		bson.M{"userId": userId},
		options.Find().SetSort(bson.M{"createdAt": 1}))
	if err != nil {
		m.log.Error("while listing bookmarks", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	var bookmarks []Bookmark
	if err := cur.All(ctx, &bookmarks); err != nil {
		m.log.Error("while listing bookmarks", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	// One batched query resolves every bookmarked track under the caller's
	// visibility rule; entries that do not come back are hidden from the
	// response (kept stored, FR-016).
	trackIds := make([]string, 0, len(bookmarks))
	for _, bm := range bookmarks {
		trackIds = append(trackIds, bm.TrackId)
	}
	tracks := m.visibleTracksByIDs(ctx, filter, trackIds)

	list := make([]*spec.Bookmark, 0, len(bookmarks))
	for _, bm := range bookmarks {
		tr, ok := tracks[bm.TrackId]
		if !ok {
			continue
		}
		child, ok := trackChildOf(folders, tr)
		if !ok {
			continue
		}
		list = append(list, &spec.Bookmark{
			Entry:    child,
			Username: userId,
			Position: int(bm.PositionMs),
			Comment:  bm.Comment,
			Created:  time.UnixMilli(bm.CreatedAt),
			Changed:  time.UnixMilli(bm.ChangedAt),
		})
	}

	return &bookmarksPayload{Bookmarks: &spec.Bookmarks{List: list}}, nil
}

// subsonicDeleteBookmark answers deleteBookmark by removing the caller's
// Bookmark on the given track. The id passes the same visibility check as
// createBookmark (malformed, unknown or invisible is a plain error 70);
// deleting a valid but unbookmarked track succeeds silently.
func (m *MusicProvider) subsonicDeleteBookmark(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	oid, sErr := trackIDParam(p)
	if sErr != nil {
		return nil, sErr
	}

	if _, sErr := m.visibleTrack(ctx, userId, oid); sErr != nil {
		return nil, sErr
	}

	trackId := oid.Hex()
	_, err := m.db.Collection(bookmarksCollection).DeleteOne(ctx,
		bson.M{"userId": userId, "trackId": trackId})
	if err != nil {
		m.log.Error("while deleting bookmark", "error", err, "userId", userId, "trackId", trackId)
		return nil, subsonicInternal()
	}

	return struct{}{}, nil
}

// subsonicSavePlayQueue answers savePlayQueue by overwriting the caller's
// single PlayQueue: the repeated "id" parameters become the ordered TrackIds,
// "current" the current track, "position" the playback position in
// milliseconds, and ChangedBy the client name carried in the request.
// Malformed ids are a plain error 70; visibility is NOT checked here - the
// stored queue keeps every id and getPlayQueue filters it (FR-016).
func (m *MusicProvider) subsonicSavePlayQueue(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	rawIDs := p.GetOrList("id", nil)
	trackIds := make([]string, 0, len(rawIDs))
	for _, raw := range rawIDs {
		id, err := specid.New(raw)
		if err != nil || id.Type != specid.ObjectID {
			return nil, subsonicNotFound()
		}
		if _, err := bson.ObjectIDFromHex(id.Value); err != nil {
			return nil, subsonicNotFound()
		}
		trackIds = append(trackIds, id.Value)
	}

	currentId := p.GetOr("current", "")
	if currentId != "" {
		id, err := specid.New(currentId)
		if err != nil || id.Type != specid.ObjectID {
			return nil, subsonicNotFound()
		}
		if _, err := bson.ObjectIDFromHex(id.Value); err != nil {
			return nil, subsonicNotFound()
		}
		currentId = id.Value
	}

	_, err := m.db.Collection(playQueuesCollection).UpdateOne(ctx,
		bson.M{"userId": userId},
		bson.M{"$set": bson.M{
			"userId":     userId,
			"trackIds":   trackIds,
			"currentId":  currentId,
			"positionMs": p.GetOrInt("position", 0),
			"changedAt":  time.Now().UnixMilli(),
			"changedBy":  client,
		}},
		options.UpdateOne().SetUpsert(true))
	if err != nil {
		m.log.Error("while saving play queue", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	return struct{}{}, nil
}

// subsonicGetPlayQueue answers getPlayQueue with the caller's play queue in
// the stored entry order. Entries whose track is a tombstone or otherwise not
// visible are filtered from the response but kept stored (FR-016), and the
// current attribute is omitted when the current track is not visible or the
// queue carries none. A user without a stored queue gets an empty queue, not
// an error.
func (m *MusicProvider) subsonicGetPlayQueue(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	var queue PlayQueue
	err := m.db.Collection(playQueuesCollection).FindOne(ctx, bson.M{"userId": userId}).Decode(&queue)
	if err == mongo.ErrNoDocuments {
		return &playQueuePayload{PlayQueue: &spec.PlayQueue{Username: userId}}, nil
	}
	if err != nil {
		m.log.Error("while getting play queue", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	folders, filter, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while getting play queue", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	tracks := m.visibleTracksByIDs(ctx, filter, queue.TrackIds)

	list := make([]*spec.TrackChild, 0, len(queue.TrackIds))
	for _, trackId := range queue.TrackIds {
		tr, ok := tracks[trackId]
		if !ok {
			continue
		}
		child, ok := trackChildOf(folders, tr)
		if !ok {
			continue
		}
		list = append(list, child)
	}

	res := &spec.PlayQueue{
		Position:  int(queue.PositionMs),
		Username:  userId,
		Changed:   time.UnixMilli(queue.ChangedAt),
		ChangedBy: queue.ChangedBy,
		List:      list,
	}
	if queue.CurrentId != "" {
		if _, ok := tracks[queue.CurrentId]; ok {
			res.Current = &queue.CurrentId
		}
	}

	return &playQueuePayload{PlayQueue: res}, nil
}

// trackIDParam parses a single "id" parameter as a track ObjectID hex, the
// id form every track id of this module accepts (see subsonicGetSong);
// anything malformed is a plain error 70.
func trackIDParam(p params.Params) (bson.ObjectID, *spec.Error) {
	raw, err := p.Get("id")
	if err != nil {
		return bson.ObjectID{}, subsonicMissingParam("id")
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

// visibleTrack fetches one track under the caller's freshly resolved
// visibility rule; a malformed, unknown or invisible track is a plain error
// 70, exactly like the browse handlers of library.go.
func (m *MusicProvider) visibleTrack(ctx context.Context, userId string, oid bson.ObjectID) (Track, *spec.Error) {
	folders, filter, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while checking track visibility", "error", err, "userId", userId)
		return Track{}, subsonicInternal()
	}

	var tr Track
	if err := m.db.Collection(tracksCollection).FindOne(ctx, andFilter(filter, bson.M{"_id": oid})).Decode(&tr); err != nil {
		return Track{}, subsonicNotFound()
	}
	if _, ok := trackChildOf(folders, tr); !ok {
		return Track{}, subsonicNotFound()
	}

	return tr, nil
}

// visibleTracksByIDs resolves the given track ids under the visibility
// filter in one batched query and returns the visible ones keyed by their
// ObjectID hex; ids that are missing, tombstoned or not visible are simply
// absent from the map (the callers filter them from the response, keeping
// the stored state untouched - FR-016).
func (m *MusicProvider) visibleTracksByIDs(ctx context.Context, filter bson.M, ids []string) map[string]Track {
	oids := make([]bson.ObjectID, 0, len(ids))
	seen := make(map[bson.ObjectID]struct{}, len(ids))
	for _, id := range ids {
		oid, err := bson.ObjectIDFromHex(id)
		if err != nil {
			continue
		}
		if _, dup := seen[oid]; dup {
			continue
		}
		seen[oid] = struct{}{}
		oids = append(oids, oid)
	}

	tracks := make(map[string]Track, len(oids))
	if len(oids) == 0 {
		return tracks
	}

	cur, err := m.db.Collection(tracksCollection).Find(ctx,
		andFilter(filter, bson.M{"_id": bson.M{"$in": oids}}))
	if err != nil {
		return tracks
	}

	var result []Track
	if err := cur.All(ctx, &result); err != nil {
		return tracks
	}
	for _, tr := range result {
		tracks[tr.Id.Hex()] = tr
	}
	return tracks
}
