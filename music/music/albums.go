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
	"regexp"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"umbasa.net/seraph/subsonic/params"
	"umbasa.net/seraph/subsonic/spec"
)

// This file implements the album, artist and genre handlers of the Subsonic
// API over the album and artist views (views.go). A list request picks one
// page of ids from a view - an indexed range under the caller's folder
// filter - and only then aggregates songCount, duration and genre from the
// tracks of those ids, so the work of a request follows the page size, not
// the library size. Ids that are malformed, unknown or not visible report the
// plain Subsonic error 70.

// Id grammar of the derived views (contracts/subsonic-api.md, "Id formats"):
// an album id is "al-" + 20 hex chars, an artist id "ar-" + 20 hex chars.
var (
	albumIDRegexp  = regexp.MustCompile(`^al-[0-9a-f]{20}$`)
	artistIDRegexp = regexp.MustCompile(`^ar-[0-9a-f]{20}$`)
)

// validAlbumID reports whether raw has the exact shape of a derived album
// id; anything else is answered like an unknown id (error 70).
func validAlbumID(raw string) bool {
	return albumIDRegexp.MatchString(raw)
}

// validArtistID reports whether raw has the exact shape of a derived artist
// id; anything else is answered like an unknown id (error 70).
func validArtistID(raw string) bool {
	return artistIDRegexp.MatchString(raw)
}

// albumDisplayNameExpr is the displayed album name of a Track: an empty album
// shows as "Unknown Album" (spec.md Edge Cases).
var albumDisplayNameExpr = bson.M{"$cond": bson.A{
	bson.M{"$ne": bson.A{"$album", ""}}, "$album", "Unknown Album",
}}

// yearMinExpr skips unrated years (0) so the album's min year is the
// earliest REAL year of the album; if no track carries one it aggregates to
// null, which decodes as 0.
var yearMinExpr = bson.M{"$cond": bson.A{
	bson.M{"$gt": bson.A{"$year", 0}}, "$year", nil,
}}

// genreBucket is one (genre, track count) entry of an album's per-genre
// histogram, used to pick the album's most frequent genre.
type genreBucket struct {
	G string `bson:"g"`
	N int    `bson:"n"`
}

// albumSummary is one album as aggregated from its visible tracks: the
// display fields come from the album's first track, the counters from all of
// its visible tracks.
type albumSummary struct {
	ID          string        `bson:"_id"`
	Album       string        `bson:"album"`
	AlbumArtist string        `bson:"albumArtist"`
	Artist      string        `bson:"artist"`
	Compilation bool          `bson:"compilation"`
	ArtistId    string        `bson:"artistId"`
	SongCount   int           `bson:"n"`
	DurationMs  int64         `bson:"durationMs"`
	CreatedAt   int64         `bson:"createdAt"`
	Year        int           `bson:"year"`
	MbAlbumId   string        `bson:"mbAlbumId"`
	Genres      []genreBucket `bson:"genres"`
}

// albumSummaries aggregates the visible tracks of the given albums, which
// are expected to be one page (or one album). The first stage buckets by
// (album, genre) so the second stage's $push stays proportional to an
// album's distinct genres rather than its track count.
func (m *MusicProvider) albumSummaries(ctx context.Context, userId string, visible bson.M, ids []string) (map[string]albumSummary, *spec.Error) {
	out := make(map[string]albumSummary, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	pipeline := bson.A{
		bson.M{"$match": andFilter(visible, bson.M{"albumId": bson.M{"$in": ids}})},
		bson.M{"$sort": bson.M{"_id": 1}},
		bson.M{"$group": bson.M{
			"_id":         bson.M{"albumId": "$albumId", "genre": "$genre"},
			"first":       bson.M{"$min": "$_id"},
			"album":       bson.M{"$first": "$album"},
			"albumArtist": bson.M{"$first": "$albumArtist"},
			"artist":      bson.M{"$first": "$artist"},
			"compilation": bson.M{"$first": "$compilation"},
			"artistId":    bson.M{"$first": "$artistId"},
			"n":           bson.M{"$sum": 1},
			"durationMs":  bson.M{"$sum": "$durationMs"},
			"createdAt":   bson.M{"$min": "$createdAt"},
			"year":        bson.M{"$min": yearMinExpr},
			"mbAlbumId":   bson.M{"$max": "$mbAlbumId"},
		}},
		bson.M{"$sort": bson.M{"first": 1}},
		bson.M{"$group": bson.M{
			"_id":         "$_id.albumId",
			"album":       bson.M{"$first": "$album"},
			"albumArtist": bson.M{"$first": "$albumArtist"},
			"artist":      bson.M{"$first": "$artist"},
			"compilation": bson.M{"$first": "$compilation"},
			"artistId":    bson.M{"$first": "$artistId"},
			"genres":      bson.M{"$push": bson.M{"g": "$_id.genre", "n": "$n"}},
			"n":           bson.M{"$sum": "$n"},
			"durationMs":  bson.M{"$sum": "$durationMs"},
			"createdAt":   bson.M{"$min": "$createdAt"},
			"year":        bson.M{"$min": "$year"},
			"mbAlbumId":   bson.M{"$max": "$mbAlbumId"},
		}},
	}
	var docs []albumSummary
	if err := m.runAggregation(ctx, "while summarizing albums", userId, pipeline, &docs); err != nil {
		return nil, err
	}
	for _, d := range docs {
		out[d.ID] = d
	}
	return out, nil
}

// pickMostFrequentGenre picks the album's display genre from its
// (genre, count) histogram: the highest count wins; ties prefer a non-empty
// genre, then the lexicographically smallest name, so the choice is stable.
func pickMostFrequentGenre(buckets []genreBucket) string {
	best := ""
	bestN := -1
	for _, b := range buckets {
		switch {
		case b.N > bestN:
			best, bestN = b.G, b.N
		case b.N == bestN:
			if best == "" || (b.G != "" && b.G < best) {
				best = b.G
			}
		}
	}
	return best
}

// albumSpecOf maps one album summary onto the Subsonic album element
// (data-model.md "Derived views"): name, artist, artistId, year (min),
// genre (most frequent), songCount, duration, created (min createdAt) and
// coverArt = albumId.
func albumSpecOf(d albumSummary) *spec.Album {
	id := d.ID
	name := d.Album
	if name == "" {
		name = "Unknown Album"
	}
	album := &spec.Album{
		ID:            &id,
		Name:          name,
		Title:         name,
		Artist:        artistDisplayName(d.AlbumArtist, d.Artist, d.Compilation),
		CoverID:       &id,
		TrackCount:    d.SongCount,
		Duration:      int(d.DurationMs / 1000),
		Year:          d.Year,
		Genre:         pickMostFrequentGenre(d.Genres),
		IsCompilation: d.Compilation,
		MusicBrainzID: d.MbAlbumId,
	}
	if d.ArtistId != "" {
		artistId := d.ArtistId
		album.ArtistID = &artistId
	}
	if d.CreatedAt > 0 {
		album.Created = time.UnixMilli(d.CreatedAt)
	}
	return album
}

// asDirectoryAlbum turns an album into the legacy folder-style entry
// getAlbumList (v1) lists: a directory whose parent is the artist.
func asDirectoryAlbum(a *spec.Album) {
	a.IsDir = true
	a.Album = a.Name
	a.ParentID = a.ArtistID
}

// albumsByIds builds the album elements for ids in the given order. An id
// without visible tracks - a view that has not caught up yet - is skipped.
func (m *MusicProvider) albumsByIds(ctx context.Context, scope *browseScope, ids []string) ([]*spec.Album, *spec.Error) {
	sums, serr := m.albumSummaries(ctx, scope.userId, scope.tracks, ids)
	if serr != nil {
		return nil, serr
	}
	albums := make([]*spec.Album, 0, len(ids))
	for _, id := range ids {
		if sum, ok := sums[id]; ok {
			albums = append(albums, albumSpecOf(sum))
		}
	}
	return albums, nil
}

// findAlbumViews selects one page of album views under the caller's folder
// filter. limit < 0 means no limit.
func (m *MusicProvider) findAlbumViews(ctx context.Context, scope *browseScope, extra bson.M, sort bson.D, offset, limit int) ([]albumView, *spec.Error) {
	if limit == 0 {
		return nil, nil
	}
	filter := scope.views
	if extra != nil {
		filter = bson.M{"$and": bson.A{scope.views, extra}}
	}
	opts := options.Find().SetSort(sort)
	if offset > 0 {
		opts.SetSkip(int64(offset))
	}
	if limit >= 0 {
		opts.SetLimit(int64(limit))
	}
	cur, err := m.db.Collection(albumsCollection).Find(ctx, filter, opts)
	if err != nil {
		m.log.Error("while selecting albums", "error", err, "userId", scope.userId)
		return nil, subsonicInternal()
	}
	var views []albumView
	if err := cur.All(ctx, &views); err != nil {
		m.log.Error("while selecting albums (decode)", "error", err, "userId", scope.userId)
		return nil, subsonicInternal()
	}
	return views, nil
}

func albumViewIds(views []albumView) []string {
	ids := make([]string, 0, len(views))
	for _, v := range views {
		ids = append(ids, v.Id)
	}
	return ids
}

// invalidAlbumListType is the error 10 for a type parameter outside the ten
// values contracts/subsonic-api.md lists.
func invalidAlbumListType() *spec.Error {
	return &spec.Error{Code: 10, Message: "invalid or unsupported album list type"}
}

// getAlbumList/getAlbumList2: the ten types of contracts/subsonic-api.md
// with offset/size paging (default size 10, at most 500). The v1 method is
// the same list in the legacy folder-style shape.
func (m *MusicProvider) subsonicGetAlbumList(ctx context.Context, userId string, p params.Params, v2 bool) (*spec.Response, *spec.Error) {
	scope, serr := m.scopeOf(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}

	listType, ok := parseAlbumListType(p.GetOr("type", ""))
	if !ok {
		return nil, invalidAlbumListType()
	}
	offset := pageOffset(p, "offset")
	size := pageLimit(p, "size", defaultAlbumListSize)

	var ids []string
	switch listType {
	case albumListHighest, albumListFrequent, albumListRecent, albumListStarred:
		ids, serr = m.annotatedAlbumIds(ctx, scope, listType, offset, size)
	case albumListRandom:
		ids, serr = m.randomAlbumIds(ctx, scope, size)
	default:
		ids, serr = m.viewAlbumIds(ctx, scope, listType, p, offset, size)
	}
	if serr != nil {
		return nil, serr
	}

	if listType == albumListByGenre && offset == 0 && len(ids) == 0 {
		// A genre with no visible tracks is indistinguishable from one that
		// does not exist for this caller (data-model.md Visibility rule).
		return nil, subsonicNotFound()
	}

	list, serr := m.albumsByIds(ctx, scope, ids)
	if serr != nil {
		return nil, serr
	}
	m.decorateAlbums(ctx, userId, list)

	if v2 {
		return &spec.Response{AlbumsTwo: &spec.Albums{List: list}}, nil
	}
	for _, a := range list {
		asDirectoryAlbum(a)
	}
	return &spec.Response{Albums: &spec.Albums{List: list}}, nil
}

// viewAlbumIds pages the list types that order and filter by what the album
// view stores.
func (m *MusicProvider) viewAlbumIds(ctx context.Context, scope *browseScope, kind albumListKind, p params.Params, offset, size int) ([]string, *spec.Error) {
	var extra bson.M
	sort := albumListSort(kind)
	switch kind {
	case albumListByGenre:
		genre := p.GetOr("genre", "")
		if genre == "" {
			return nil, subsonicMissingParam("genre")
		}
		extra = bson.M{"genres": genre}
	case albumListByYear:
		// fromYear/toYear are inclusive bounds in either order; from > to
		// lists newest first, otherwise oldest first. 0 is a real bound.
		from, errFrom := p.GetInt("fromYear")
		to, errTo := p.GetInt("toYear")
		yearRange := bson.M{}
		if errFrom == nil && errTo == nil {
			yearRange["$gte"], yearRange["$lte"] = min(from, to), max(from, to)
			if from < to {
				// _id reversed too, so albums_provider_year_idx (year -1, _id 1)
				// serves the ascending sort backwards.
				sort = bson.D{{Key: "year", Value: 1}, {Key: "_id", Value: -1}}
			}
		} else if errFrom == nil {
			yearRange["$gte"] = from
		} else if errTo == nil {
			yearRange["$lte"] = to
		}
		if len(yearRange) > 0 {
			extra = bson.M{"year": yearRange}
		}
	}
	views, serr := m.findAlbumViews(ctx, scope, extra, sort, offset, size)
	if serr != nil {
		return nil, serr
	}
	return albumViewIds(views), nil
}

// randomAlbumIds draws size random visible albums. The sample runs over the
// albums the caller can see, so the cost follows the album count rather than
// the track count.
func (m *MusicProvider) randomAlbumIds(ctx context.Context, scope *browseScope, size int) ([]string, *spec.Error) {
	if size == 0 {
		return nil, nil
	}
	pipeline := bson.A{
		bson.M{"$match": scope.views},
		bson.M{"$sample": bson.M{"size": int64(size)}},
		bson.M{"$project": bson.M{"_id": 1}},
	}
	var docs []albumView
	if serr := m.runAggregationOn(ctx, albumsCollection, "while sampling albums", scope.userId, pipeline, &docs); serr != nil {
		return nil, serr
	}
	return albumViewIds(docs), nil
}

// annotatedAlbumIds pages the list types driven by the caller's own listening
// state: starred and highest-rated albums come from the album annotations,
// frequent and recent from the play counts of the songs on them. The
// candidates are bounded by what this user has annotated; invisible albums
// are dropped before the page is cut, so a page is never short.
func (m *MusicProvider) annotatedAlbumIds(ctx context.Context, scope *browseScope, kind albumListKind, offset, size int) ([]string, *spec.Error) {
	candidates, serr := m.annotatedAlbumOrder(ctx, scope.userId, kind)
	if serr != nil {
		return nil, serr
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	visible, serr := m.visibleViewIds(ctx, scope, albumsCollection, candidates)
	if serr != nil {
		return nil, serr
	}
	ids := make([]string, 0, size)
	skipped := 0
	for _, id := range candidates {
		if !visible[id] {
			continue
		}
		if skipped < offset {
			skipped++
			continue
		}
		if len(ids) == size {
			break
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// visibleViewIds returns which of the given album or artist ids have a view
// the caller can see.
func (m *MusicProvider) visibleViewIds(ctx context.Context, scope *browseScope, collection string, ids []string) (map[string]bool, *spec.Error) {
	visible := make(map[string]bool, len(ids))
	if len(ids) == 0 {
		return visible, nil
	}
	cur, err := m.db.Collection(collection).Find(ctx,
		bson.M{"$and": bson.A{scope.views, bson.M{"_id": bson.M{"$in": ids}}}},
		options.Find().SetProjection(bson.M{"_id": 1}))
	if err != nil {
		m.log.Error("while checking visibility", "error", err, "userId", scope.userId)
		return nil, subsonicInternal()
	}
	var views []albumView
	if err := cur.All(ctx, &views); err != nil {
		m.log.Error("while checking visibility (decode)", "error", err, "userId", scope.userId)
		return nil, subsonicInternal()
	}
	for _, v := range views {
		visible[v.Id] = true
	}
	return visible, nil
}

// annotatedAlbumOrder lists the album ids the caller's annotations rank for
// the list type, best first.
func (m *MusicProvider) annotatedAlbumOrder(ctx context.Context, userId string, kind albumListKind) ([]string, *spec.Error) {
	coll := m.db.Collection(annotationsCollection)
	switch kind {
	case albumListStarred, albumListHighest:
		filter := bson.M{"userId": userId, "itemId": bson.M{"$regex": "^" + albumIdPrefix}}
		sort := bson.D{{Key: "itemId", Value: 1}}
		if kind == albumListStarred {
			filter["starredAt"] = bson.M{"$ne": nil}
			sort = bson.D{{Key: "starredAt", Value: -1}, {Key: "itemId", Value: 1}}
		} else {
			filter["rating"] = bson.M{"$gt": 0}
			sort = bson.D{{Key: "rating", Value: -1}, {Key: "itemId", Value: 1}}
		}
		cur, err := coll.Find(ctx, filter, options.Find().SetSort(sort).SetProjection(bson.M{"itemId": 1}))
		if err != nil {
			m.log.Error("while listing annotated albums", "error", err, "userId", userId)
			return nil, subsonicInternal()
		}
		var rows []Annotation
		if err := cur.All(ctx, &rows); err != nil {
			m.log.Error("while listing annotated albums (decode)", "error", err, "userId", userId)
			return nil, subsonicInternal()
		}
		ids := make([]string, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.ItemId)
		}
		return ids, nil

	default:
		// Plays are recorded on songs (scrobble); an album's play count and
		// last play are those of its songs. Only played songs take part.
		rank := "plays"
		if kind == albumListRecent {
			rank = "last"
		}
		pipeline := bson.A{
			bson.M{"$match": bson.M{
				"userId":    userId,
				"playCount": bson.M{"$gt": 0},
				"itemId":    bson.M{"$regex": "^[0-9a-f]{24}$"},
			}},
			bson.M{"$addFields": bson.M{"oid": bson.M{"$toObjectId": "$itemId"}}},
			bson.M{"$lookup": bson.M{
				"from":         tracksCollection,
				"localField":   "oid",
				"foreignField": "_id",
				"pipeline":     bson.A{bson.M{"$project": bson.M{"albumId": 1}}},
				"as":           "track",
			}},
			bson.M{"$unwind": "$track"},
			bson.M{"$group": bson.M{
				"_id":   "$track.albumId",
				"plays": bson.M{"$sum": "$playCount"},
				"last":  bson.M{"$max": "$lastPlayedAt"},
			}},
			bson.M{"$sort": bson.D{{Key: rank, Value: -1}, {Key: "_id", Value: 1}}},
		}
		var rows []struct {
			ID string `bson:"_id"`
		}
		if serr := m.runAggregationOn(ctx, annotationsCollection, "while ranking played albums", userId, pipeline, &rows); serr != nil {
			return nil, serr
		}
		ids := make([]string, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		return ids, nil
	}
}

// subsonicGetAlbumListV1 answers getAlbumList (v1), the folder-style form of
// getAlbumList2.
func (m *MusicProvider) subsonicGetAlbumListV1(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	return m.subsonicGetAlbumList(ctx, userId, p, false)
}

// subsonicGetAlbumListV2 answers getAlbumList2.
func (m *MusicProvider) subsonicGetAlbumListV2(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	return m.subsonicGetAlbumList(ctx, userId, p, true)
}

// albumListKind selects one getAlbumList2 type's filtering and ordering.
type albumListKind int

const (
	albumListAlphabeticalByName albumListKind = iota // also the default when "type" is absent
	albumListAlphabeticalByArtist
	albumListNewest
	albumListHighest
	albumListFrequent
	albumListRecent
	albumListStarred
	albumListByYear
	albumListByGenre
	albumListRandom
)

// parseAlbumListType maps the type parameter (case-insensitively) onto its
// kind; an absent type defaults to alphabeticalByName, an unrecognized one
// reports ok=false and the handler answers error 10.
func parseAlbumListType(raw string) (albumListKind, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "alphabeticalbyname":
		return albumListAlphabeticalByName, true
	case "alphabeticalbyartist":
		return albumListAlphabeticalByArtist, true
	case "newest":
		return albumListNewest, true
	case "highest":
		return albumListHighest, true
	case "frequent":
		return albumListFrequent, true
	case "recent":
		return albumListRecent, true
	case "starred":
		return albumListStarred, true
	case "byyear":
		return albumListByYear, true
	case "bygenre":
		return albumListByGenre, true
	case "random":
		return albumListRandom, true
	default:
		return albumListAlphabeticalByName, false
	}
}

// albumListSort is the sort of one view-backed list type; every ordering
// ends with the album id so pages are stable.
func albumListSort(kind albumListKind) bson.D {
	tiebreak := bson.E{Key: "_id", Value: 1}
	switch kind {
	case albumListNewest:
		return bson.D{{Key: "createdAt", Value: -1}, tiebreak}
	case albumListAlphabeticalByArtist:
		return bson.D{{Key: "sortArtist", Value: 1}, {Key: "sortName", Value: 1}, tiebreak}
	case albumListByYear:
		return bson.D{{Key: "year", Value: -1}, tiebreak}
	default:
		return bson.D{{Key: "sortName", Value: 1}, tiebreak}
	}
}

// artistSpecOf maps one artist view onto the Subsonic artist element
// (data-model.md "Derived views"): name, albumCount and coverArt = the
// artist id itself, which the cover-art resolve maps onto the first album's
// cover.
func artistSpecOf(v artistView, albumCount int) *spec.Artist {
	id := v.Id
	return &spec.Artist{
		ID:            &id,
		Name:          v.Name,
		CoverID:       &id,
		AlbumCount:    albumCount,
		MusicBrainzID: v.MbArtistId,
	}
}

// indexLetter is the getIndexes-style index letter an artist name files
// under: its first ASCII letter upper-cased, or "#" when it starts with
// none.
func indexLetter(name string) string {
	for _, r := range strings.ToUpper(strings.TrimSpace(name)) {
		if r >= 'A' && r <= 'Z' {
			return string(r)
		}
	}
	return "#"
}

// artistIndexes folds an alphabetically sorted artist list into the
// letter-indexed structure of spec.Artists; artists without an ASCII letter
// file under "#".
func artistIndexes(artists []*spec.Artist) []*spec.Index {
	indexes := make([]*spec.Index, 0, len(artists))
	byLetter := make(map[string]*spec.Index)
	for _, a := range artists {
		letter := indexLetter(a.Name)
		index, ok := byLetter[letter]
		if !ok {
			index = &spec.Index{Name: letter}
			byLetter[letter] = index
			indexes = append(indexes, index)
		}
		index.Artists = append(index.Artists, a)
	}
	return indexes
}

// pagingParams reads the offset/size of a list without a protocol default:
// size 0 or absent means "all", and an explicit size is capped.
func pagingParams(p params.Params) (offset int, size int) {
	offset = pageOffset(p, "offset")
	size = -1
	if n := p.GetOrInt("size", 0); n > 0 {
		size = min(n, maxPageSize)
	}
	return offset, size
}

// findArtistViews selects one page of artist views under the caller's folder
// filter. limit < 0 means no limit.
func (m *MusicProvider) findArtistViews(ctx context.Context, scope *browseScope, extra bson.M, offset, limit int) ([]artistView, *spec.Error) {
	if limit == 0 {
		return nil, nil
	}
	filter := scope.views
	if extra != nil {
		filter = bson.M{"$and": bson.A{scope.views, extra}}
	}
	opts := options.Find().SetSort(bson.D{{Key: "sortName", Value: 1}, {Key: "_id", Value: 1}})
	if offset > 0 {
		opts.SetSkip(int64(offset))
	}
	if limit >= 0 {
		opts.SetLimit(int64(limit))
	}
	cur, err := m.db.Collection(artistsCollection).Find(ctx, filter, opts)
	if err != nil {
		m.log.Error("while selecting artists", "error", err, "userId", scope.userId)
		return nil, subsonicInternal()
	}
	var views []artistView
	if err := cur.All(ctx, &views); err != nil {
		m.log.Error("while selecting artists (decode)", "error", err, "userId", scope.userId)
		return nil, subsonicInternal()
	}
	return views, nil
}

// artistAlbumCounts counts the visible albums of each given artist, from the
// album views of just those artists.
func (m *MusicProvider) artistAlbumCounts(ctx context.Context, scope *browseScope, ids []string) (map[string]int, *spec.Error) {
	counts := make(map[string]int, len(ids))
	if len(ids) == 0 {
		return counts, nil
	}
	pipeline := bson.A{
		bson.M{"$match": bson.M{"$and": bson.A{scope.views, bson.M{"artistId": bson.M{"$in": ids}}}}},
		bson.M{"$group": bson.M{"_id": "$artistId", "n": bson.M{"$sum": 1}}},
	}
	var rows []struct {
		ID string `bson:"_id"`
		N  int    `bson:"n"`
	}
	if serr := m.runAggregationOn(ctx, albumsCollection, "while counting artist albums", scope.userId, pipeline, &rows); serr != nil {
		return nil, serr
	}
	for _, r := range rows {
		counts[r.ID] = r.N
	}
	return counts, nil
}

// artistSpecs builds the artist elements for the views, in their order.
func (m *MusicProvider) artistSpecs(ctx context.Context, scope *browseScope, views []artistView) ([]*spec.Artist, *spec.Error) {
	ids := make([]string, 0, len(views))
	for _, v := range views {
		ids = append(ids, v.Id)
	}
	counts, serr := m.artistAlbumCounts(ctx, scope, ids)
	if serr != nil {
		return nil, serr
	}
	artists := make([]*spec.Artist, 0, len(views))
	for _, v := range views {
		artists = append(artists, artistSpecOf(v, counts[v.Id]))
	}
	return artists, nil
}

// subsonicGetArtists answers getArtists: one entry per artist whatever the
// number of her albums, filed under letter indexes. Without a size the whole
// list is returned, which is what clients syncing the library expect.
func (m *MusicProvider) subsonicGetArtists(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	scope, serr := m.scopeOf(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}

	offset, size := pagingParams(p)
	views, serr := m.findArtistViews(ctx, scope, nil, offset, size)
	if serr != nil {
		return nil, serr
	}
	artists, serr := m.artistSpecs(ctx, scope, views)
	if serr != nil {
		return nil, serr
	}
	m.decorateArtists(ctx, userId, artists)

	return &spec.Response{Artists: &spec.Artists{
		IgnoredArticles: ignoredArticles,
		List:            artistIndexes(artists),
	}}, nil
}

// subsonicGetArtist answers getArtist for one artist id: the derived artist
// element with her albums. A malformed, unknown or invisible id is a plain
// error 70 - an artist that lost every visible track disappears with them.
func (m *MusicProvider) subsonicGetArtist(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	raw, err := p.Get("id")
	if err != nil {
		return nil, subsonicMissingParam("id")
	}
	if !validArtistID(raw) {
		return nil, subsonicNotFound()
	}
	scope, serr := m.scopeOf(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}

	views, serr := m.findArtistViews(ctx, scope, bson.M{"_id": raw}, 0, 1)
	if serr != nil {
		return nil, serr
	}
	if len(views) == 0 {
		return nil, subsonicNotFound()
	}
	artists, serr := m.artistSpecs(ctx, scope, views)
	if serr != nil {
		return nil, serr
	}
	artist := artists[0]

	// Her albums, alphabetically by name, optionally paged by size/offset.
	offset, size := pagingParams(p)
	albumViews, serr := m.findAlbumViews(ctx, scope, bson.M{"artistId": raw}, albumListSort(albumListAlphabeticalByName), offset, size)
	if serr != nil {
		return nil, serr
	}
	albums, serr := m.albumsByIds(ctx, scope, albumViewIds(albumViews))
	if serr != nil {
		return nil, serr
	}
	artist.Albums = albums

	m.decorateArtists(ctx, userId, []*spec.Artist{artist})
	m.decorateAlbums(ctx, userId, albums)

	return &spec.Response{Artist: artist}, nil
}

// subsonicGetAlbum answers getAlbum for one album id: the derived album
// element plus the album's tracks in disc/track order. Malformed, unknown or
// invisible ids report the plain error 70.
func (m *MusicProvider) subsonicGetAlbum(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	raw, err := p.Get("id")
	if err != nil {
		return nil, subsonicMissingParam("id")
	}
	if !validAlbumID(raw) {
		return nil, subsonicNotFound()
	}

	scope, serr := m.scopeOf(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}

	// The album's tracks (index-backed on {albumId:1} composed with the
	// visibility rule): they decide existence AND carry the children.
	findOpts := options.Find().SetSort(bson.D{{Key: "disc", Value: 1}, {Key: "track", Value: 1}, {Key: "_id", Value: 1}})
	cur, err := m.db.Collection(tracksCollection).Find(ctx, andFilter(scope.tracks, bson.M{"albumId": raw}), findOpts)
	if err != nil {
		m.log.Error("while getting album", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}
	var tracks []Track
	if err := cur.All(ctx, &tracks); err != nil {
		m.log.Error("while decoding album tracks", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}
	if len(tracks) == 0 {
		return nil, subsonicNotFound()
	}

	children := make([]*spec.TrackChild, 0, len(tracks))
	for _, tr := range tracks {
		if child, ok := trackChildOf(scope.folders, tr); ok {
			children = append(children, child)
		}
	}

	albums, serr := m.albumsByIds(ctx, scope, []string{raw})
	if serr != nil {
		return nil, serr
	}
	if len(albums) == 0 {
		return nil, subsonicNotFound()
	}
	album := albums[0]
	album.Tracks = children

	m.decorateAlbums(ctx, userId, albums)
	m.decorateSongs(ctx, userId, children)

	return &spec.Response{Album: album}, nil
}

// subsonicGetGenres answers getGenres: visible tracks grouped by genre with
// song and album counts (data-model.md "Derived views"). Tracks without a
// genre do not appear. The API has no paging parameters; the group count is
// bounded by the library's distinct genres.
func (m *MusicProvider) subsonicGetGenres(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	scope, serr := m.scopeOf(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}

	// ponytail: aggregates every visible track once per call; genres have no
	// view because a genre page would need per-user counts. Add one if this
	// shows up in a profile.
	pipeline := bson.A{
		bson.M{"$match": andFilter(scope.tracks, bson.M{"genre": bson.M{"$ne": ""}})},
		bson.M{"$group": bson.M{
			"_id":    "$genre",
			"songs":  bson.M{"$sum": 1},
			"albums": bson.M{"$addToSet": "$albumId"},
		}},
		bson.M{"$addFields": bson.M{
			"songCount":  "$songs",
			"albumCount": bson.M{"$size": "$albums"},
			"sortName":   bson.M{"$toLower": "$_id"},
		}},
		bson.M{"$sort": bson.D{{Key: "sortName", Value: 1}, {Key: "_id", Value: 1}}},
	}

	var rows []struct {
		ID         string `bson:"_id"`
		SongCount  int    `bson:"songCount"`
		AlbumCount int    `bson:"albumCount"`
	}
	if err := m.runAggregation(ctx, "while listing genres", userId, pipeline, &rows); err != nil {
		return nil, err
	}

	list := make([]*spec.Genre, 0, len(rows))
	for _, row := range rows {
		list = append(list, &spec.Genre{Name: row.ID, SongCount: row.SongCount, AlbumCount: row.AlbumCount})
	}

	return &spec.Response{Genres: &spec.Genres{List: list}}, nil
}

// songChildren renders tracks as children, skipping any the caller's folders
// do not contain (none, given the visibility filter), and decorates them
// with the caller's stars and ratings.
func (m *MusicProvider) songChildren(ctx context.Context, scope *browseScope, tracks []Track) []*spec.TrackChild {
	children := make([]*spec.TrackChild, 0, len(tracks))
	for _, tr := range tracks {
		if child, ok := trackChildOf(scope.folders, tr); ok {
			children = append(children, child)
		}
	}
	m.decorateSongs(ctx, scope.userId, children)
	return children
}

// subsonicGetRandomSongs answers getRandomSongs: size random VISIBLE tracks
// ($sample over the visibility-scoped match, so nothing invisible can be
// drawn), narrowed by the optional genre and from/to year parameters.
func (m *MusicProvider) subsonicGetRandomSongs(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	scope, serr := m.scopeOf(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}

	size := pageLimit(p, "size", 10)
	if size <= 0 {
		size = 10
	}
	matchFilter, derr := m.trackExtrasFilter(scope.tracks, p)
	if derr != nil {
		return nil, derr
	}

	// ponytail: $sample after a $match ranks every matching track, so the cost
	// follows the library size; sample album ids from the albums view first
	// if this needs to scale past a large library.
	pipeline := bson.A{
		bson.M{"$match": matchFilter},
		bson.M{"$sample": bson.M{"size": int64(size)}},
	}
	var tracks []Track
	if err := m.runAggregation(ctx, "while drawing random songs", userId, pipeline, &tracks); err != nil {
		return nil, err
	}

	return &spec.Response{RandomTracks: &spec.RandomTracks{List: m.songChildren(ctx, scope, tracks)}}, nil
}

// subsonicGetSongsByGenre answers getSongsByGenre: the visible tracks of
// one genre, alphabetically by title, paged by count/offset (default 10, at
// most 500). A missing genre parameter is error 10; a genre with no visible
// tracks is error 70 - indistinguishable from one that does not exist for
// this caller - while a page past the end of a real genre is just empty.
func (m *MusicProvider) subsonicGetSongsByGenre(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	genre := p.GetOr("genre", "")
	if genre == "" {
		return nil, subsonicMissingParam("genre")
	}

	scope, serr := m.scopeOf(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}
	filter := andFilter(scope.tracks, bson.M{"genre": genre})

	count := pageLimit(p, "count", 10)
	if count <= 0 {
		count = 10
	}
	offset := pageOffset(p, "offset")

	// ponytail: the title sort ranks every track of the genre; a title sort
	// key on the track with an index would bound it.
	pipeline := bson.A{
		bson.M{"$match": filter},
		bson.M{"$addFields": bson.M{"sortTitle": bson.M{"$toLower": "$title"}}},
		bson.M{"$sort": bson.D{{Key: "sortTitle", Value: 1}, {Key: "_id", Value: 1}}},
	}
	if offset > 0 {
		pipeline = append(pipeline, bson.M{"$skip": int64(offset)})
	}
	pipeline = append(pipeline, bson.M{"$limit": int64(count)})

	var tracks []Track
	if err := m.runAggregation(ctx, "while listing songs by genre", userId, pipeline, &tracks); err != nil {
		return nil, err
	}
	if len(tracks) == 0 && offset == 0 {
		return nil, subsonicNotFound()
	}

	return &spec.Response{TracksByGenre: &spec.TracksByGenre{List: m.songChildren(ctx, scope, tracks)}}, nil
}

// trackExtrasFilter narrows a track-level filter by the optional genre and
// from/to year parameters of getRandomSongs; a bad parameter shape is
// reported as error 10.
func (m *MusicProvider) trackExtrasFilter(filter bson.M, p params.Params) (bson.M, *spec.Error) {
	extras := bson.A{}
	if genre := p.GetOr("genre", ""); genre != "" {
		extras = append(extras, bson.M{"genre": genre})
	}
	if from := p.GetOrInt("from", 0); from > 0 {
		extras = append(extras, bson.M{"year": bson.M{"$gte": from}})
	}
	if to := p.GetOrInt("to", 0); to > 0 {
		if from := p.GetOrInt("from", 0); from > 0 && to < from {
			return nil, &spec.Error{Code: 10, Message: "invalid year range: to is before from"}
		}
		extras = append(extras, bson.M{"year": bson.M{"$lte": to}})
	}
	if len(extras) == 0 {
		return filter, nil
	}
	return andFilter(filter, bson.M{"$and": extras}), nil
}

// artistInfo answers getArtistInfo/getArtistInfo2 for one artist id: Seraph
// stores no biography, images or similar artists, so the response carries
// ONLY the stored MusicBrainz id (contracts/subsonic-api.md, "Browsing");
// a malformed, unknown or invisible id is a plain error 70.
func (m *MusicProvider) artistInfo(ctx context.Context, userId string, p params.Params) (*spec.ArtistInfo, *spec.Error) {
	raw, err := p.Get("id")
	if err != nil {
		return nil, subsonicMissingParam("id")
	}
	if !validArtistID(raw) {
		return nil, subsonicNotFound()
	}

	scope, serr := m.scopeOf(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}
	filter := andFilter(scope.tracks, bson.M{"artistId": raw})
	if findErr := m.db.Collection(tracksCollection).FindOne(ctx, filter).Err(); findErr != nil {
		if errors.Is(findErr, mongo.ErrNoDocuments) {
			return nil, subsonicNotFound()
		}
		m.log.Error("while checking artist visibility", "error", findErr, "userId", userId)
		return nil, subsonicInternal()
	}

	info := &spec.ArtistInfo{}
	var tagged Track
	decErr := m.db.Collection(tracksCollection).FindOne(ctx,
		andFilter(filter, bson.M{"mbArtistId": bson.M{"$ne": ""}}),
		options.FindOne().SetProjection(bson.M{"mbArtistId": 1})).Decode(&tagged)
	switch {
	case decErr == nil:
		info.MusicBrainzID = tagged.MbArtistId
	case errors.Is(decErr, mongo.ErrNoDocuments):
		// no MusicBrainz id stored: an empty answer
	default:
		m.log.Error("while reading artist info", "error", decErr, "userId", userId)
		return nil, subsonicInternal()
	}
	return info, nil
}

// albumInfo answers getAlbumInfo/getAlbumInfo2 for one album id, with only
// the stored MusicBrainz id populated (see artistInfo).
func (m *MusicProvider) albumInfo(ctx context.Context, userId string, p params.Params) (*spec.AlbumInfo, *spec.Error) {
	raw, err := p.Get("id")
	if err != nil {
		return nil, subsonicMissingParam("id")
	}
	if !validAlbumID(raw) {
		return nil, subsonicNotFound()
	}

	scope, serr := m.scopeOf(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}
	filter := andFilter(scope.tracks, bson.M{"albumId": raw})

	if findErr := m.db.Collection(tracksCollection).FindOne(ctx, filter).Err(); findErr != nil {
		if errors.Is(findErr, mongo.ErrNoDocuments) {
			return nil, subsonicNotFound()
		}
		m.log.Error("while checking album visibility", "error", findErr, "userId", userId)
		return nil, subsonicInternal()
	}

	info := &spec.AlbumInfo{}
	var tagged Track
	decErr := m.db.Collection(tracksCollection).FindOne(ctx,
		andFilter(filter, bson.M{"mbAlbumId": bson.M{"$ne": ""}}),
		options.FindOne().SetProjection(bson.M{"mbAlbumId": 1})).Decode(&tagged)
	switch {
	case decErr == nil:
		info.MusicBrainzID = tagged.MbAlbumId
	case errors.Is(decErr, mongo.ErrNoDocuments):
		// No track of this album carries a MusicBrainz id - that is a
		// valid answer, just an empty one.
	default:
		m.log.Error("while reading album info", "error", decErr, "userId", userId)
		return nil, subsonicInternal()
	}

	return info, nil
}

// subsonicGetArtistInfo answers getArtistInfo.
func (m *MusicProvider) subsonicGetArtistInfo(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	info, err := m.artistInfo(ctx, userId, p)
	if err != nil {
		return nil, err
	}
	return &spec.Response{ArtistInfo: info}, nil
}

// subsonicGetArtistInfo2 answers getArtistInfo2 under its own response key.
func (m *MusicProvider) subsonicGetArtistInfo2(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	info, err := m.artistInfo(ctx, userId, p)
	if err != nil {
		return nil, err
	}
	return &spec.Response{ArtistInfoTwo: info}, nil
}

// subsonicGetAlbumInfo answers getAlbumInfo.
func (m *MusicProvider) subsonicGetAlbumInfo(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	info, err := m.albumInfo(ctx, userId, p)
	if err != nil {
		return nil, err
	}
	return &spec.Response{AlbumInfo: info}, nil
}

// subsonicGetAlbumInfo2 answers getAlbumInfo2, which carries the same
// albumInfo element.
func (m *MusicProvider) subsonicGetAlbumInfo2(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	info, err := m.albumInfo(ctx, userId, p)
	if err != nil {
		return nil, err
	}
	return &spec.Response{AlbumInfo: info}, nil
}
