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
	"sort"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"umbasa.net/seraph/entities"
	"umbasa.net/seraph/subsonic/params"
	"umbasa.net/seraph/subsonic/spec"
	"umbasa.net/seraph/subsonic/specid"
)

// This file implements the Subsonic annotation methods (tasks.md T046, US3):
// star, unstar, setRating, scrobble, getStarred, getStarred2 and
// getNowPlaying. Stars, ratings and play counts persist per user in the
// annotations collection (data-model.md "Annotation", unique
// userId+itemId); NowPlaying is a process-local store (data-model.md "NowPlaying
// (in memory)") that is never persisted.
//
// Every id (song, album, artist) passes the visibility rule before it is
// read or written: a malformed, foreign, tombstoned or otherwise invisible id
// reports the plain Subsonic error 70 (library.go subsonicNotFound), never 50,
// and creates no annotation. Album and artist ids are derived ids ("al-...",
// "ar-..."), so their visibility is derived too: the caller must have at
// least one visible live Track whose Track.albumId / Track.artistId matches
// the derived id.
//
// The handlers are registered per provider in buildSubsonicHandlers (see
// subsonic.go); the payload structs below marshal straight into
// MusicSubsonicResponse.Body, and the api-gateway unmarshals the body into
// spec.Response, so their json tags are the wire contract.

type (
	starredPayload struct {
		Starred *spec.Starred `json:"starred,omitempty"`
	}
	starredTwoPayload struct {
		StarredTwo *spec.StarredTwo `json:"starred2,omitempty"`
	}
	nowPlayingPayload struct {
		NowPlaying *spec.NowPlaying `json:"nowPlaying,omitempty"`
	}
)

// nowPlayingGrace is how long a now-playing entry outlives its track: the
// track duration plus one minute (data-model.md "NowPlaying (in memory)").
const nowPlayingGrace = time.Minute

// checkSubsonicUsername enforces the "username parameter other than self ->
// error 50" rule (contracts/subsonic-api.md, "Error codes used"): the
// annotation methods always act on the caller's own data, so a username
// parameter naming another user is rejected BEFORE any parameter parsing side
// effects or writes. The playlist handlers of WP-047 reuse this helper.
func checkSubsonicUsername(p params.Params, userId string) *spec.Error {
	if username := p.GetOr("username", ""); username != "" && username != userId {
		return &spec.Error{Code: 50, Message: "user is not authorized for the given operation"}
	}
	return nil
}

// annotationIDsParam parses the repeated "id" parameters of star/unstar/
// scrobble into Subsonic ids. A missing id is error 10; a malformed id is
// the plain error 70 (never distinguishable from an id that never existed).
func annotationIDsParam(p params.Params) ([]specid.ID, *spec.Error) {
	ids, err := p.GetIDList("id")
	if errors.Is(err, params.ErrNoValues) {
		return nil, subsonicMissingParam("id")
	}
	if err != nil || len(ids) == 0 {
		return nil, subsonicNotFound()
	}
	return ids, nil
}

// ---------------------------------------------------------------------------
// annotation persistence
// ---------------------------------------------------------------------------

// upsertAnnotation applies update to the caller's annotation on itemId,
// creating the row when it does not exist yet. (userId, itemId) is unique
// (migration 000004). The on-insert document is built with the
// entities.Definable/Prototype pattern - only the fields Set() on the
// AnnotationPrototype are written, encoded by the registry's PrototypeEncoder
// the way the spaces service writes partial Space documents - while the
// partial update operators themselves ($set/$inc) stay Mongo operators: the
// Prototype encoding is a whole-document shape and cannot express them.
//
// The prototype carries only userId/itemId: MongoDB rejects a $setOnInsert
// path that conflicts with any other update operator ($set rating, $inc
// playCount, ...), and every other field reads as its zero value (rating 0,
// playCount 0, lastPlayedAt 0, starredAt null) when the document leaves it
// out, which is exactly the fresh-row state.
func (m *MusicProvider) upsertAnnotation(ctx context.Context, userId, itemId string, update bson.M) *spec.Error {
	onInsert := entities.MakePrototype(&AnnotationPrototype{})
	onInsert.UserId.Set(userId)
	onInsert.ItemId.Set(itemId)
	update["$setOnInsert"] = onInsert

	filter := bson.M{"userId": userId, "itemId": itemId}
	_, err := m.db.Collection(annotationsCollection).UpdateOne(ctx, filter, update,
		options.UpdateOne().SetUpsert(true))
	if err != nil {
		m.log.Error("while updating the annotation", "error", err, "userId", userId, "itemId", itemId)
		return subsonicInternal()
	}
	return nil
}

// starredAnnotations returns the caller's starred annotation rows, newest
// first (the {userId, starredAt} index serves the query). Rows whose
// starredAt is null - unstarred, or never starred - are not starred.
func (m *MusicProvider) starredAnnotations(ctx context.Context, userId string) ([]Annotation, *spec.Error) {
	opts := options.Find().SetSort(bson.M{"starredAt": -1})
	cur, err := m.db.Collection(annotationsCollection).Find(ctx,
		bson.M{"userId": userId, "starredAt": bson.M{"$ne": nil}}, opts)
	if err != nil {
		m.log.Error("while listing starred annotations", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	annotations := make([]Annotation, 0)
	if err := cur.All(ctx, &annotations); err != nil {
		m.log.Error("while listing starred annotations", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}
	return annotations, nil
}

// ---------------------------------------------------------------------------
// visibility checks
// ---------------------------------------------------------------------------

// checkAnnotationIDVisible verifies that id is usable for the caller right
// now: song ids must resolve to a visible live Track (the same rule as the
// browse handlers); album and artist ids must have at least one visible live
// Track carrying the derived id; directory ids are not annotation items.
func (m *MusicProvider) checkAnnotationIDVisible(ctx context.Context, userId string, id specid.ID) *spec.Error {
	switch id.Type {
	case specid.ObjectID:
		oid, err := bson.ObjectIDFromHex(id.Value)
		if err != nil {
			return subsonicNotFound()
		}
		if _, sErr := m.visibleTrack(ctx, userId, oid); sErr != nil {
			return sErr
		}
		return nil

	case specid.Album:
		if !validAlbumID(id.String()) {
			return subsonicNotFound()
		}
		return m.checkDerivedVisible(ctx, userId, "albumId", id.String())

	case specid.Artist:
		if !validArtistID(id.String()) {
			return subsonicNotFound()
		}
		return m.checkDerivedVisible(ctx, userId, "artistId", id.String())

	default:
		return subsonicNotFound()
	}
}

// checkDerivedVisible verifies the user has at least one visible live Track
// carrying the given derived album/artist id - the derived form of a track
// visibility check for ids computed from tags that have no document of their
// own.
func (m *MusicProvider) checkDerivedVisible(ctx context.Context, userId, field, id string) *spec.Error {
	_, filter, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while checking derived id visibility", "error", err, "userId", userId)
		return subsonicInternal()
	}

	count, err := m.db.Collection(tracksCollection).CountDocuments(ctx,
		andFilter(filter, bson.M{field: id}))
	if err != nil {
		m.log.Error("while checking derived id visibility", "error", err, "userId", userId)
		return subsonicInternal()
	}
	if count == 0 {
		return subsonicNotFound()
	}
	return nil
}

// firstVisibleTrackFor returns the first visible live track carrying the
// given derived album/artist id under filter, for rendering a starred album
// or artist entry. ok is false when there is none - the starred item is then
// left out of the response but kept in the collection.
func (m *MusicProvider) firstVisibleTrackFor(ctx context.Context, userId string, folders []resolvedFolder, filter bson.M, field, id string) (Track, bool) {
	var tr Track
	err := m.db.Collection(tracksCollection).FindOne(ctx,
		andFilter(filter, bson.M{field: id}),
		options.FindOne().SetSort(bson.M{"_id": 1})).Decode(&tr)
	if err != nil {
		if !errors.Is(err, mongo.ErrNoDocuments) {
			m.log.Error("while rendering a starred derived item", "error", err, "userId", userId)
		}
		return Track{}, false
	}
	if _, ok := trackChildOf(folders, tr); !ok {
		return Track{}, false
	}
	return tr, true
}

// ---------------------------------------------------------------------------
// star / unstar / setRating / scrobble
// ---------------------------------------------------------------------------

// subsonicStar stars the given id(s): the annotation row for (caller, itemId)
// gets starredAt = now. Every id passes the visibility check first; an
// invisible id aborts the whole call with error 70 before anything is
// written.
func (m *MusicProvider) subsonicStar(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	ids, sErr := annotationIDsParam(p)
	if sErr != nil {
		return nil, sErr
	}
	for _, id := range ids {
		if sErr := m.checkAnnotationIDVisible(ctx, userId, id); sErr != nil {
			return nil, sErr
		}
	}

	now := time.Now().UnixMilli()
	for _, id := range ids {
		if sErr := m.upsertAnnotation(ctx, userId, id.String(),
			bson.M{"$set": bson.M{"starredAt": now}}); sErr != nil {
			return nil, sErr
		}
	}

	// Like ping: clients only check that the call succeeded.
	return struct{}{}, nil
}

// subsonicUnstar un-stars the given id(s): starredAt is set back to null and
// the row is kept, preserving the rating and play count.
func (m *MusicProvider) subsonicUnstar(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	ids, sErr := annotationIDsParam(p)
	if sErr != nil {
		return nil, sErr
	}
	for _, id := range ids {
		if sErr := m.checkAnnotationIDVisible(ctx, userId, id); sErr != nil {
			return nil, sErr
		}
	}

	for _, id := range ids {
		if sErr := m.upsertAnnotation(ctx, userId, id.String(),
			bson.M{"$set": bson.M{"starredAt": nil}}); sErr != nil {
			return nil, sErr
		}
	}

	return struct{}{}, nil
}

// subsonicSetRating sets the caller's rating on the given id(s). The rating
// must be an integer in 0-5 (0 = unrated); a missing value is error 10 and so
// is any value outside the range, which leaves the stored rating untouched
// (tasks.md T042: rating 6 is rejected with error 10).
func (m *MusicProvider) subsonicSetRating(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	ids, sErr := annotationIDsParam(p)
	if sErr != nil {
		return nil, sErr
	}

	rating, err := p.GetInt("rating")
	if err != nil {
		return nil, subsonicMissingParam("rating")
	}
	if rating < 0 || rating > 5 {
		return nil, &spec.Error{Code: 10, Message: "rating must be between 0 and 5"}
	}

	for _, id := range ids {
		if sErr := m.checkAnnotationIDVisible(ctx, userId, id); sErr != nil {
			return nil, sErr
		}
	}

	for _, id := range ids {
		if sErr := m.upsertAnnotation(ctx, userId, id.String(),
			bson.M{"$set": bson.M{"rating": rating}}); sErr != nil {
			return nil, sErr
		}
	}

	return struct{}{}, nil
}

// subsonicScrobble records playback of the given id(s). With submission=true
// the annotation's playCount is incremented and lastPlayedAt set to now. With
// submission=false (the default) the track goes into the in-memory NowPlaying
// store, expiring after the track duration plus a minute. Every id must be a
// visible live song; the "time" parameter is informational.
func (m *MusicProvider) subsonicScrobble(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	ids, sErr := annotationIDsParam(p)
	if sErr != nil {
		return nil, sErr
	}
	submission := p.GetOrBool("submission", false)

	// The visibility check doubles as the song lookup: submission=false needs
	// the track's duration for the expiry, and no scrobble may touch an id
	// the caller cannot see.
	tracks := make([]Track, 0, len(ids))
	for _, id := range ids {
		if id.Type != specid.ObjectID {
			return nil, subsonicNotFound()
		}
		oid, err := bson.ObjectIDFromHex(id.Value)
		if err != nil {
			return nil, subsonicNotFound()
		}
		tr, sErr := m.visibleTrack(ctx, userId, oid)
		if sErr != nil {
			return nil, sErr
		}
		tracks = append(tracks, tr)
	}

	// The injectable clock (SetNowFunc) drives both the scrobble time and
	// the NowPlaying expiry, so a test can move "now" as one coherent unit.
	now := m.nowTime()

	if submission {
		lastPlayedAt := now.UnixMilli()
		for _, id := range ids {
			update := bson.M{
				"$inc": bson.M{"playCount": 1},
				"$set": bson.M{"lastPlayedAt": lastPlayedAt},
			}
			if sErr := m.upsertAnnotation(ctx, userId, id.String(), update); sErr != nil {
				return nil, sErr
			}
		}
		return struct{}{}, nil
	}

	for i := range ids {
		m.nowPlaying.set(userId, tracks[i], now, client)
	}

	return struct{}{}, nil
}

// ---------------------------------------------------------------------------
// getStarred / getStarred2 / getNowPlaying
// ---------------------------------------------------------------------------

// subsonicGetStarred answers getStarred with the caller's starred songs at
// the legacy child level. The standard offset/count parameters page the
// starred rows (newest first) and the musicFolderId parameter scopes the
// listing to that folder (contracts/subsonic-api.md, "Lists"); starred items
// that are no longer visible are left out of the response but kept in the
// collection.
func (m *MusicProvider) subsonicGetStarred(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	annotations, sErr := m.starredAnnotations(ctx, userId)
	if sErr != nil {
		return nil, sErr
	}
	annotations = pageAnnotations(p, annotations)

	folders, filter, sErr := m.scopedBrowse(ctx, userId, p)
	if sErr != nil {
		return nil, sErr
	}

	songIds := make([]string, 0, len(annotations))
	for _, ann := range annotations {
		if isSongItemId(ann.ItemId) {
			songIds = append(songIds, ann.ItemId)
		}
	}
	tracks := m.visibleTracksByIDs(ctx, filter, songIds)

	starred := &spec.Starred{}
	for _, ann := range annotations {
		if !isSongItemId(ann.ItemId) {
			continue
		}
		tr, ok := tracks[ann.ItemId]
		if !ok {
			continue
		}
		child, ok := trackChildOf(folders, tr)
		if !ok {
			continue
		}
		decorateAnnotation(child, ann)
		starred.Tracks = append(starred.Tracks, child)
	}

	return &starredPayload{Starred: starred}, nil
}

// subsonicGetStarred2 answers getStarred2 with the caller's starred items:
// songs as child entries carrying their star/rating/play data, albums and
// artists as their own entry types. The standard offset/count parameters page
// the starred rows (newest first) and the musicFolderId parameter scopes the
// listing to that folder (contracts/subsonic-api.md, "Lists"); starred items
// that are no longer visible are left out of the response but kept in the
// collection.
func (m *MusicProvider) subsonicGetStarred2(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	annotations, sErr := m.starredAnnotations(ctx, userId)
	if sErr != nil {
		return nil, sErr
	}
	annotations = pageAnnotations(p, annotations)

	folders, filter, sErr := m.scopedBrowse(ctx, userId, p)
	if sErr != nil {
		return nil, sErr
	}

	songIds := make([]string, 0, len(annotations))
	for _, ann := range annotations {
		if isSongItemId(ann.ItemId) {
			songIds = append(songIds, ann.ItemId)
		}
	}
	tracks := m.visibleTracksByIDs(ctx, filter, songIds)

	starred := &spec.StarredTwo{}
	for _, ann := range annotations {
		id, err := specid.New(ann.ItemId)
		if err != nil {
			continue
		}

		switch id.Type {
		case specid.ObjectID:
			tr, ok := tracks[ann.ItemId]
			if !ok {
				continue
			}
			child, ok := trackChildOf(folders, tr)
			if !ok {
				continue
			}
			decorateAnnotation(child, ann)
			starred.Tracks = append(starred.Tracks, child)

		case specid.Album:
			tr, ok := m.firstVisibleTrackFor(ctx, userId, folders, filter, "albumId", id.String())
			if !ok {
				continue
			}
			albumID := id.String()
			album := &spec.Album{
				ID:            &albumID,
				Name:          tr.Album,
				Artist:        tr.Artist,
				DisplayArtist: tr.AlbumArtist,
				Year:          tr.Year,
				Genre:         tr.Genre,
			}
			decorateAlbum(album, ann)
			starred.Albums = append(starred.Albums, album)

		case specid.Artist:
			tr, ok := m.firstVisibleTrackFor(ctx, userId, folders, filter, "artistId", id.String())
			if !ok {
				continue
			}
			artistID := id.String()
			artist := &spec.Artist{
				ID:   &artistID,
				Name: tr.Artist,
			}
			decorateArtist(artist, ann)
			starred.Artists = append(starred.Artists, artist)
		}
	}

	return &starredTwoPayload{StarredTwo: starred}, nil
}

// subsonicGetNowPlaying answers getNowPlaying with the caller's non-expired
// now-playing entries. The store is process-local and never persisted;
// entries whose track is no longer visible are left out (the expiry keeps
// them bounded anyway), and the musicFolderId parameter scopes the listing
// to that folder like the other list endpoints.
func (m *MusicProvider) subsonicGetNowPlaying(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	entries := m.nowPlaying.entriesFor(userId, m.nowFunc)

	nowPlaying := &spec.NowPlaying{}
	if len(entries) > 0 {
		folders, filter, sErr := m.scopedBrowse(ctx, userId, p)
		if sErr != nil {
			return nil, sErr
		}

		trackIds := make([]string, 0, len(entries))
		for _, entry := range entries {
			trackIds = append(trackIds, entry.trackId)
		}
		tracks := m.visibleTracksByIDs(ctx, filter, trackIds)

		now := m.nowTime()
		for _, entry := range entries {
			tr, ok := tracks[entry.trackId]
			if !ok {
				continue
			}
			child, ok := trackChildOf(folders, tr)
			if !ok {
				continue
			}

			minutesAgo := int(now.Sub(entry.since) / time.Minute)
			if minutesAgo < 0 {
				minutesAgo = 0
			}

			nowPlaying.List = append(nowPlaying.List, &spec.NowPlayingEntry{
				TrackChild: *child,
				Username:   userId,
				MinutesAgo: minutesAgo,
			})
		}
	}

	return &nowPlayingPayload{NowPlaying: nowPlaying}, nil
}

// ---------------------------------------------------------------------------
// rendering and paging helpers
// ---------------------------------------------------------------------------

// isSongItemId reports whether itemId is a track ObjectID hex - the song
// form of an annotation item.
func isSongItemId(itemId string) bool {
	_, err := bson.ObjectIDFromHex(itemId)
	return err == nil && len(itemId) == 24
}

// pageAnnotations applies the standard offset/count parameters to the
// starred rows, which starredAnnotations returns newest first.
func pageAnnotations(p params.Params, annotations []Annotation) []Annotation {
	offset := p.GetOrInt("offset", 0)
	if offset > 0 {
		if offset >= len(annotations) {
			return nil
		}
		annotations = annotations[offset:]
	}

	count := p.GetOrInt("count", 0)
	if count > 0 && count < len(annotations) {
		annotations = annotations[:count]
	}

	return annotations
}

// decorateAnnotation stamps the caller's annotation onto a child entry: the
// starred timestamp, the rating, the play count and the last played time.
func decorateAnnotation(child *spec.TrackChild, ann Annotation) {
	if ann.StarredAt != nil {
		starred := time.UnixMilli(*ann.StarredAt)
		child.Starred = &starred
	}
	child.UserRating = ann.Rating
	child.PlayCount = ann.PlayCount
	if ann.LastPlayedAt != 0 {
		child.Played = spec.Time{Time: time.UnixMilli(ann.LastPlayedAt)}
	}
}

// decorateAlbum stamps the caller's annotation onto a starred album entry.
func decorateAlbum(album *spec.Album, ann Annotation) {
	if ann.StarredAt != nil {
		starred := time.UnixMilli(*ann.StarredAt)
		album.Starred = &starred
	}
	album.UserRating = ann.Rating
}

// decorateArtist stamps the caller's annotation onto a starred artist entry.
func decorateArtist(artist *spec.Artist, ann Annotation) {
	if ann.StarredAt != nil {
		starred := time.UnixMilli(*ann.StarredAt)
		artist.Starred = &starred
	}
	artist.UserRating = ann.Rating
}

// SetNowFunc overrides the clock the NowPlaying expiry is computed against.
// Production always uses the real clock; the seam exists so the integration
// tests can verify that a now-playing entry expires after the track duration
// plus a minute without sleeping a real minute.
func (m *MusicProvider) SetNowFunc(now func() time.Time) {
	m.nowFunc = now
}

// nowTime returns the provider's current time (the real clock unless
// SetNowFunc replaced it).
func (m *MusicProvider) nowTime() time.Time {
	if m.nowFunc != nil {
		return m.nowFunc()
	}
	return time.Now()
}

// ---------------------------------------------------------------------------
// NowPlaying (in memory, never persisted)
// ---------------------------------------------------------------------------

// nowPlayingKey identifies a now-playing entry: the caller and the track.
type nowPlayingKey struct {
	userId  string
	trackId string
}

// nowPlayingEntry is one caller's in-progress playback: set by scrobble with
// submission=false, expiring after the track duration plus a minute
// (data-model.md "NowPlaying (in memory)").
type nowPlayingEntry struct {
	trackId    string
	client     string
	since      time.Time
	durationMs int64
}

// expired reports whether the entry stopped being reported at now.
func (e nowPlayingEntry) expired(now time.Time) bool {
	return now.After(e.since.Add(time.Duration(e.durationMs)*time.Millisecond + nowPlayingGrace))
}

// nowPlayingStore is the process-local NowPlaying store: keyed by
// (userId, trackId), so a client re-scrobbling the same track refreshes the
// entry instead of stacking duplicates. Never persisted - losing it on
// restart matches what every other Subsonic server does.
type nowPlayingStore struct {
	mu      sync.Mutex
	entries map[nowPlayingKey]nowPlayingEntry
}

// set records (or refreshes) the entry for (userId, track).
func (s *nowPlayingStore) set(userId string, track Track, since time.Time, client string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.entries == nil {
		s.entries = make(map[nowPlayingKey]nowPlayingEntry)
	}
	s.entries[nowPlayingKey{userId: userId, trackId: track.Id.Hex()}] = nowPlayingEntry{
		trackId:    track.Id.Hex(),
		client:     client,
		since:      since,
		durationMs: track.DurationMs,
	}
}

// entriesFor returns the caller's non-expired entries, oldest first; expired
// entries are dropped here rather than on a timer.
func (s *nowPlayingStore) entriesFor(userId string, now func() time.Time) []nowPlayingEntry {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.entries) == 0 {
		return nil
	}
	if now == nil {
		now = time.Now
	}

	current := now()
	mine := make([]nowPlayingEntry, 0, len(s.entries))
	for key, entry := range s.entries {
		if entry.expired(current) {
			delete(s.entries, key)
			continue
		}
		if key.userId == userId {
			mine = append(mine, entry)
		}
	}

	sort.SliceStable(mine, func(i, j int) bool {
		return mine[i].since.Before(mine[j].since)
	})
	return mine
}
