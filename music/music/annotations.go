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
	"sort"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"umbasa.net/seraph/entities"
	"umbasa.net/seraph/subsonic/params"
	"umbasa.net/seraph/subsonic/spec"
	"umbasa.net/seraph/subsonic/specid"
)

// This file implements the Subsonic annotation methods:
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
// musicapi.MusicSubsonicResponse.Body, and the api-gateway unmarshals the body into
// spec.Response, so their json tags are the wire contract.

type ()

// nowPlayingGrace is how long a now-playing entry outlives its track: the
// track duration plus one minute (data-model.md "NowPlaying (in memory)").
const nowPlayingGrace = time.Minute

// checkSubsonicUsername enforces the "username parameter other than self ->
// error 50" rule (contracts/subsonic-api.md, "Error codes used"): the
// annotation methods always act on the caller's own data, so a username
// parameter naming another user is rejected BEFORE any parameter parsing side
// effects or writes. The playlist handlers reuse this helper.
func checkSubsonicUsername(p params.Params, userId string) *spec.Error {
	if username := p.GetOr("username", ""); username != "" && username != userId {
		return &spec.Error{Code: 50, Message: "user is not authorized for the given operation"}
	}
	return nil
}

// annotationIDsParam parses the ids star/unstar/setRating act on: the
// repeated "id" parameters plus "albumId" and "artistId", which ID3 clients
// use for albums and artists. No id at all is error 10; a malformed id is the
// plain error 70 (never distinguishable from an id that never existed).
func annotationIDsParam(p params.Params) ([]specid.ID, *spec.Error) {
	var ids []specid.ID
	for _, key := range []string{"id", "albumId", "artistId"} {
		list, err := p.GetIDList(key)
		if errors.Is(err, params.ErrNoValues) {
			continue
		}
		if err != nil {
			return nil, subsonicNotFound()
		}
		ids = append(ids, list...)
	}
	if len(ids) == 0 {
		return nil, subsonicMissingParam("id")
	}
	return ids, nil
}

// ---------------------------------------------------------------------------
// annotation persistence
// ---------------------------------------------------------------------------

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

// requireVisibleItems verifies that every id is usable for the caller right
// now, resolving the caller's folders once and checking each kind of id with
// one query: song ids must be visible live Tracks (the same rule as the
// browse handlers), album and artist ids must have a visible view; directory
// ids are not annotation items. Any miss is the plain error 70 and nothing
// is written. The visible songs are returned keyed by id.
func (m *MusicProvider) requireVisibleItems(ctx context.Context, userId string, ids []specid.ID) (map[string]Track, *spec.Error) {
	var songIds, albumIds, artistIds []string
	for _, id := range ids {
		switch id.Type {
		case specid.ObjectID:
			if _, err := bson.ObjectIDFromHex(id.Value); err != nil {
				return nil, subsonicNotFound()
			}
			songIds = append(songIds, id.Value)
		case specid.Album:
			if !validAlbumID(id.String()) {
				return nil, subsonicNotFound()
			}
			albumIds = append(albumIds, id.String())
		case specid.Artist:
			if !validArtistID(id.String()) {
				return nil, subsonicNotFound()
			}
			artistIds = append(artistIds, id.String())
		default:
			return nil, subsonicNotFound()
		}
	}

	scope, serr := m.scopeOf(ctx, userId, nil)
	if serr != nil {
		return nil, serr
	}

	songs := m.visibleTracksByIDs(ctx, scope.tracks, songIds)
	for _, id := range songIds {
		if _, ok := songs[id]; !ok {
			return nil, subsonicNotFound()
		}
	}
	// Album and artist ids are visible when a visible track carries them
	// (the tracks are the truth, the views may lag behind a write).
	for _, check := range []struct {
		field string
		ids   []string
	}{{"albumId", albumIds}, {"artistId", artistIds}} {
		if len(check.ids) == 0 {
			continue
		}
		var found []string
		err := m.db.Collection(tracksCollection).Distinct(ctx, check.field,
			andFilter(scope.tracks, bson.M{check.field: bson.M{"$in": check.ids}})).Decode(&found)
		if err != nil {
			m.log.Error("while checking item visibility", "error", err, "userId", userId)
			return nil, subsonicInternal()
		}
		have := make(map[string]bool, len(found))
		for _, id := range found {
			have[id] = true
		}
		for _, id := range check.ids {
			if !have[id] {
				return nil, subsonicNotFound()
			}
		}
	}
	return songs, nil
}

// ---------------------------------------------------------------------------
// star / unstar / setRating / scrobble
// ---------------------------------------------------------------------------

// subsonicStar stars the given id(s): the annotation row for (caller, itemId)
// gets starredAt = now. Every id passes the visibility check first; an
// invisible id aborts the whole call with error 70 before anything is
// written.
func (m *MusicProvider) subsonicStar(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	ids, sErr := annotationIDsParam(p)
	if sErr != nil {
		return nil, sErr
	}
	if _, sErr := m.requireVisibleItems(ctx, userId, ids); sErr != nil {
		return nil, sErr
	}

	now := time.Now().UnixMilli()
	for _, id := range ids {
		if sErr := m.upsertAnnotation(ctx, userId, id.String(),
			bson.M{"$set": bson.M{"starredAt": now}}); sErr != nil {
			return nil, sErr
		}
	}

	// Like ping: clients only check that the call succeeded.
	return &spec.Response{}, nil
}

// subsonicUnstar un-stars the given id(s): starredAt is set back to null and
// the row is kept, preserving the rating and play count.
func (m *MusicProvider) subsonicUnstar(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	ids, sErr := annotationIDsParam(p)
	if sErr != nil {
		return nil, sErr
	}
	if _, sErr := m.requireVisibleItems(ctx, userId, ids); sErr != nil {
		return nil, sErr
	}

	for _, id := range ids {
		if sErr := m.upsertAnnotation(ctx, userId, id.String(),
			bson.M{"$set": bson.M{"starredAt": nil}}); sErr != nil {
			return nil, sErr
		}
	}

	return &spec.Response{}, nil
}

// subsonicSetRating sets the caller's rating on the given id(s). The rating
// must be an integer in 0-5 (0 = unrated); a missing value is error 10 and so
// is any value outside the range, which leaves the stored rating untouched
// (: rating 6 is rejected with error 10).
func (m *MusicProvider) subsonicSetRating(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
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

	if _, sErr := m.requireVisibleItems(ctx, userId, ids); sErr != nil {
		return nil, sErr
	}

	for _, id := range ids {
		if sErr := m.upsertAnnotation(ctx, userId, id.String(),
			bson.M{"$set": bson.M{"rating": rating}}); sErr != nil {
			return nil, sErr
		}
	}

	return &spec.Response{}, nil
}

// subsonicScrobble records playback of the given id(s). With submission=true
// (the protocol default, so a client that omits it still records the play)
// the annotation's playCount is incremented and lastPlayedAt set to now. With
// submission=false the track goes into the in-memory NowPlaying store,
// expiring after the track duration plus a minute. Every id must be a
// visible live song; the "time" parameter is informational.
func (m *MusicProvider) subsonicScrobble(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	ids, sErr := annotationIDsParam(p)
	if sErr != nil {
		return nil, sErr
	}
	submission := p.GetOrBool("submission", true)

	for _, id := range ids {
		if id.Type != specid.ObjectID {
			return nil, subsonicNotFound()
		}
	}
	// The visibility check doubles as the song lookup: submission=false needs
	// the track's duration for the expiry, and no scrobble may touch an id
	// the caller cannot see.
	songs, sErr := m.requireVisibleItems(ctx, userId, ids)
	if sErr != nil {
		return nil, sErr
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
		return &spec.Response{}, nil
	}

	for _, id := range ids {
		m.nowPlaying.set(userId, songs[id.Value], now, client)
	}

	return &spec.Response{}, nil
}

// ---------------------------------------------------------------------------
// getStarred / getStarred2 / getNowPlaying
// ---------------------------------------------------------------------------

// starredItems is the visible part of the caller's starred rows, newest
// first, after the page has been cut.
type starredItems struct {
	songs   []Annotation
	albums  []Annotation
	artists []Annotation
}

// pageStarred filters the caller's starred rows by visibility FIRST and pages
// the survivors, so an invisible star never leaves a short page. Starred
// rows are bounded by what one user starred, and visibility is checked with
// one query per kind.
func (m *MusicProvider) pageStarred(ctx context.Context, scope *browseScope, p params.Params, withCollections bool) (starredItems, map[string]Track, *spec.Error) {
	rows, serr := m.starredAnnotations(ctx, scope.userId)
	if serr != nil {
		return starredItems{}, nil, serr
	}

	var songIds, albumIds, artistIds []string
	for _, ann := range rows {
		switch {
		case isSongItemId(ann.ItemId):
			songIds = append(songIds, ann.ItemId)
		case withCollections && albumIDRegexp.MatchString(ann.ItemId):
			albumIds = append(albumIds, ann.ItemId)
		case withCollections && artistIDRegexp.MatchString(ann.ItemId):
			artistIds = append(artistIds, ann.ItemId)
		}
	}
	tracks := m.visibleTracksByIDs(ctx, scope.tracks, songIds)
	visibleAlbums, serr := m.visibleViewIds(ctx, scope, albumsCollection, albumIds)
	if serr != nil {
		return starredItems{}, nil, serr
	}
	visibleArtists, serr := m.visibleViewIds(ctx, scope, artistsCollection, artistIds)
	if serr != nil {
		return starredItems{}, nil, serr
	}

	visible := make([]Annotation, 0, len(rows))
	for _, ann := range rows {
		_, song := tracks[ann.ItemId]
		if song || visibleAlbums[ann.ItemId] || visibleArtists[ann.ItemId] {
			visible = append(visible, ann)
		}
	}

	offset := pageOffset(p, "offset")
	if offset >= len(visible) {
		return starredItems{}, tracks, nil
	}
	visible = visible[offset:]
	if count := pageLimit(p, "count", maxPageSize); count < len(visible) {
		visible = visible[:count]
	}

	var items starredItems
	for _, ann := range visible {
		switch {
		case isSongItemId(ann.ItemId):
			items.songs = append(items.songs, ann)
		case albumIDRegexp.MatchString(ann.ItemId):
			items.albums = append(items.albums, ann)
		default:
			items.artists = append(items.artists, ann)
		}
	}
	return items, tracks, nil
}

// starredSongs renders starred song rows as children carrying their
// annotation.
func starredSongs(scope *browseScope, rows []Annotation, tracks map[string]Track) []*spec.TrackChild {
	var out []*spec.TrackChild
	for _, ann := range rows {
		child, ok := trackChildOf(scope.folders, tracks[ann.ItemId])
		if !ok {
			continue
		}
		decorateAnnotation(child, ann)
		out = append(out, child)
	}
	return out
}

// subsonicGetStarred answers getStarred with the caller's starred items in
// the legacy shapes: albums as directory entries (as getAlbumList v1 lists
// them), artists and songs. Paging and scoping follow getStarred2.
func (m *MusicProvider) subsonicGetStarred(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	starred, sErr := m.starredOf(ctx, userId, p)
	if sErr != nil {
		return nil, sErr
	}
	for _, a := range starred.Albums {
		asDirectoryAlbum(a)
	}
	return &spec.Response{Starred: &spec.Starred{Artists: starred.Artists, Albums: starred.Albums, Tracks: starred.Tracks}}, nil
}

// subsonicGetStarred2 answers getStarred2 with the caller's starred items:
// songs as child entries, albums and artists as the same full entries the
// list endpoints return, each carrying the star/rating/play data. The
// standard offset/count parameters page the visible starred rows (newest
// first) and musicFolderId scopes the listing to that folder
// (contracts/subsonic-api.md, "Lists"); starred items that are no longer
// visible are left out of the response but kept in the collection.
func (m *MusicProvider) subsonicGetStarred2(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	starred, sErr := m.starredOf(ctx, userId, p)
	if sErr != nil {
		return nil, sErr
	}
	return &spec.Response{StarredTwo: starred}, nil
}

// starredOf builds the starred2-shaped listing both getStarred versions share.
func (m *MusicProvider) starredOf(ctx context.Context, userId string, p params.Params) (*spec.StarredTwo, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}
	scope, sErr := m.scopeOf(ctx, userId, p)
	if sErr != nil {
		return nil, sErr
	}
	items, tracks, sErr := m.pageStarred(ctx, scope, p, true)
	if sErr != nil {
		return nil, sErr
	}

	starred := &spec.StarredTwo{Tracks: starredSongs(scope, items.songs, tracks)}

	albumIds := make([]string, 0, len(items.albums))
	for _, ann := range items.albums {
		albumIds = append(albumIds, ann.ItemId)
	}
	albums, sErr := m.albumsByIds(ctx, scope, albumIds)
	if sErr != nil {
		return nil, sErr
	}
	starred.Albums = albums

	if len(items.artists) > 0 {
		artistIds := make([]string, 0, len(items.artists))
		for _, ann := range items.artists {
			artistIds = append(artistIds, ann.ItemId)
		}
		views, sErr := m.findArtistViews(ctx, scope, bson.M{"_id": bson.M{"$in": artistIds}}, 0, -1)
		if sErr != nil {
			return nil, sErr
		}
		byId := make(map[string]artistView, len(views))
		for _, v := range views {
			byId[v.Id] = v
		}
		ordered := make([]artistView, 0, len(views))
		for _, id := range artistIds {
			if v, ok := byId[id]; ok {
				ordered = append(ordered, v)
			}
		}
		starred.Artists, sErr = m.artistSpecs(ctx, scope, ordered)
		if sErr != nil {
			return nil, sErr
		}
	}

	// The rows already carry the annotations; decorating through the batched
	// lookup keeps one code path for albums and artists.
	m.decorateAlbums(ctx, userId, starred.Albums)
	m.decorateArtists(ctx, userId, starred.Artists)

	return starred, nil
}

// subsonicGetNowPlaying answers getNowPlaying with the caller's non-expired
// now-playing entries. The store is process-local and never persisted;
// entries whose track is no longer visible are left out (the expiry keeps
// them bounded anyway), and the musicFolderId parameter scopes the listing
// to that folder like the other list endpoints.
func (m *MusicProvider) subsonicGetNowPlaying(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	if sErr := checkSubsonicUsername(p, userId); sErr != nil {
		return nil, sErr
	}

	entries := m.nowPlaying.entriesFor(userId, m.nowFunc)

	nowPlaying := &spec.NowPlaying{}
	if len(entries) > 0 {
		scope, sErr := m.scopeOf(ctx, userId, p)
		if sErr != nil {
			return nil, sErr
		}
		folders, filter := scope.folders, scope.tracks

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

	return &spec.Response{NowPlaying: nowPlaying}, nil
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

// annotationsFor reads the caller's annotation rows for the given items with
// one $in query, keyed by item id.
func (m *MusicProvider) annotationsFor(ctx context.Context, userId string, ids []string) map[string]Annotation {
	out := make(map[string]Annotation, len(ids))
	if len(ids) == 0 {
		return out
	}
	cur, err := m.db.Collection(annotationsCollection).Find(ctx,
		bson.M{"userId": userId, "itemId": bson.M{"$in": ids}})
	if err != nil {
		// Decoration is best effort: a failed lookup shows unannotated items
		// rather than failing the listing.
		m.log.Error("while reading annotations", "error", err, "userId", userId)
		return out
	}
	var rows []Annotation
	if err := cur.All(ctx, &rows); err != nil {
		m.log.Error("while reading annotations (decode)", "error", err, "userId", userId)
		return out
	}
	for _, r := range rows {
		out[r.ItemId] = r
	}
	return out
}

// decorateSongs stamps the caller's stars, ratings and play counts onto the
// songs of one response with a single batched lookup.
func (m *MusicProvider) decorateSongs(ctx context.Context, userId string, songs []*spec.TrackChild) {
	ids := make([]string, 0, len(songs))
	for _, s := range songs {
		if s.ID != nil {
			ids = append(ids, *s.ID)
		}
	}
	anns := m.annotationsFor(ctx, userId, ids)
	for _, s := range songs {
		if s.ID != nil {
			if ann, ok := anns[*s.ID]; ok {
				decorateAnnotation(s, ann)
			}
		}
	}
}

// decorateAlbums is decorateSongs for albums.
func (m *MusicProvider) decorateAlbums(ctx context.Context, userId string, albums []*spec.Album) {
	ids := make([]string, 0, len(albums))
	for _, a := range albums {
		if a.ID != nil {
			ids = append(ids, *a.ID)
		}
	}
	anns := m.annotationsFor(ctx, userId, ids)
	for _, a := range albums {
		if a.ID != nil {
			if ann, ok := anns[*a.ID]; ok {
				decorateAlbum(a, ann)
			}
		}
	}
}

// decorateArtists is decorateSongs for artists.
func (m *MusicProvider) decorateArtists(ctx context.Context, userId string, artists []*spec.Artist) {
	ids := make([]string, 0, len(artists))
	for _, a := range artists {
		if a.ID != nil {
			ids = append(ids, *a.ID)
		}
	}
	anns := m.annotationsFor(ctx, userId, ids)
	for _, a := range artists {
		if a.ID != nil {
			if ann, ok := anns[*a.ID]; ok {
				decorateArtist(a, ann)
			}
		}
	}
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
		child.Played = &spec.Time{Time: time.UnixMilli(ann.LastPlayedAt)}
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
