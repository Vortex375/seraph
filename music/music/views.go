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
	"hash/fnv"
	"log/slog"
	"sync"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// The album and artist views are the paging index of the library: one small
// document per album and per artist, carrying the sort keys and the physical
// directories ("locations") of the tracks. A list endpoint selects and pages
// ids from them with the per-user folder filter, then aggregates counts and
// durations from the tracks of just that page. The tracks stay the source of
// truth; the views are derived and can always be rebuilt with RebuildViews.
//
// Tracks arrive and leave one event at a time, so the views are kept in step
// per affected id: an album is recomputed from its live tracks (an album is
// small), an artist is updated incrementally because an artist can own
// thousands of tracks and recomputing it per event would make backfill
// quadratic.

const (
	albumsCollection  = "albums"
	artistsCollection = "artists"
)

// viewLocation is one physical directory holding live tracks of an album or
// artist; folder visibility of a view document is decided on these.
type viewLocation struct {
	ProviderId string `bson:"providerId"`
	Dir        string `bson:"dir"`
}

// albumView is one document of the albums collection.
type albumView struct {
	Id           string         `bson:"_id"`
	Name         string         `bson:"name"`
	SortName     string         `bson:"sortName"`
	Artist       string         `bson:"artist"`
	SortArtist   string         `bson:"sortArtist"`
	ArtistId     string         `bson:"artistId"`
	Year         int            `bson:"year"`
	Genres       []string       `bson:"genres"`
	CreatedAt    int64          `bson:"createdAt"`
	Locations    []viewLocation `bson:"locations"`
	SearchTokens []string       `bson:"searchTokens"`
}

// artistView is one document of the artists collection.
type artistView struct {
	Id           string         `bson:"_id"`
	Name         string         `bson:"name"`
	SortName     string         `bson:"sortName"`
	MbArtistId   string         `bson:"mbArtistId"`
	Locations    []viewLocation `bson:"locations"`
	SearchTokens []string       `bson:"searchTokens"`
}

// liveTrackFilter selects the tracks that count towards the views: not
// deleted and readable, exactly the visibility rule minus the folder part.
func liveTrackFilter(extra bson.M) bson.M {
	filter := bson.M{
		"deleted":  bson.M{"$ne": true},
		"tagError": bson.M{"$in": bson.A{"", nil}},
	}
	for k, v := range extra {
		filter[k] = v
	}
	return filter
}

// viewLocks serializes the recomputation of one album or artist within this
// process, so two workers touching the same album cannot write each other's
// stale read. Striped by a hash of the id.
type viewLocks [64]sync.Mutex

func (l *viewLocks) lock(id string) func() {
	h := fnv.New32a()
	h.Write([]byte(id))
	mu := &l[h.Sum32()%uint32(len(l))]
	mu.Lock()
	return mu.Unlock
}

// reconcileAlbum recomputes one album's view from its live tracks and deletes
// the view when none is left.
func (m *MusicProvider) reconcileAlbum(ctx context.Context, albumId string) error {
	defer m.viewLocks.lock(albumId)()

	pipeline := bson.A{
		bson.M{"$match": liveTrackFilter(bson.M{"albumId": albumId})},
		bson.M{"$sort": bson.M{"_id": 1}},
		bson.M{"$group": bson.M{
			"_id":         "$albumId",
			"album":       bson.M{"$first": "$album"},
			"albumArtist": bson.M{"$first": "$albumArtist"},
			"artist":      bson.M{"$first": "$artist"},
			"compilation": bson.M{"$first": "$compilation"},
			"artistId":    bson.M{"$first": "$artistId"},
			"year":        bson.M{"$min": yearMinExpr},
			"genres":      bson.M{"$addToSet": "$genre"},
			"createdAt":   bson.M{"$min": "$createdAt"},
			"locations":   bson.M{"$addToSet": bson.M{"providerId": "$providerId", "dir": "$dir"}},
		}},
	}
	cur, err := m.db.Collection(tracksCollection).Aggregate(ctx, pipeline)
	if err != nil {
		return fmt.Errorf("while recomputing album %s: %w", albumId, err)
	}
	var rows []struct {
		Album       string         `bson:"album"`
		AlbumArtist string         `bson:"albumArtist"`
		Artist      string         `bson:"artist"`
		Compilation bool           `bson:"compilation"`
		ArtistId    string         `bson:"artistId"`
		Year        int            `bson:"year"`
		Genres      []string       `bson:"genres"`
		CreatedAt   int64          `bson:"createdAt"`
		Locations   []viewLocation `bson:"locations"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return fmt.Errorf("while recomputing album %s: %w", albumId, err)
	}

	coll := m.db.Collection(albumsCollection)
	if len(rows) == 0 {
		if _, err := coll.DeleteOne(ctx, bson.M{"_id": albumId}); err != nil {
			return fmt.Errorf("while removing album %s: %w", albumId, err)
		}
		return nil
	}

	r := rows[0]
	name := r.Album
	if name == "" {
		name = "Unknown Album"
	}
	artist := artistDisplayName(r.AlbumArtist, r.Artist, r.Compilation)
	genres := make([]string, 0, len(r.Genres))
	for _, g := range r.Genres {
		if g != "" {
			genres = append(genres, g)
		}
	}
	doc := albumView{
		Id:           albumId,
		Name:         name,
		SortName:     norm(name),
		Artist:       artist,
		SortArtist:   norm(artist),
		ArtistId:     r.ArtistId,
		Year:         r.Year,
		Genres:       genres,
		CreatedAt:    r.CreatedAt,
		Locations:    r.Locations,
		SearchTokens: searchTokens(name + " " + artist),
	}
	if _, err := coll.ReplaceOne(ctx, bson.M{"_id": albumId}, doc, options.Replace().SetUpsert(true)); err != nil {
		return fmt.Errorf("while writing album %s: %w", albumId, err)
	}
	return nil
}

// reconcileArtist recomputes one artist's view from all of its live tracks.
// Used for rebuilds; event handling goes through addToArtist/pruneArtist.
func (m *MusicProvider) reconcileArtist(ctx context.Context, artistId string) error {
	defer m.viewLocks.lock(artistId)()

	pipeline := bson.A{
		bson.M{"$match": liveTrackFilter(bson.M{"artistId": artistId})},
		bson.M{"$sort": bson.M{"_id": 1}},
		bson.M{"$group": bson.M{
			"_id":         "$artistId",
			"albumArtist": bson.M{"$first": "$albumArtist"},
			"artist":      bson.M{"$first": "$artist"},
			"compilation": bson.M{"$first": "$compilation"},
			"mbArtistId":  bson.M{"$max": "$mbArtistId"},
			"locations":   bson.M{"$addToSet": bson.M{"providerId": "$providerId", "dir": "$dir"}},
		}},
	}
	cur, err := m.db.Collection(tracksCollection).Aggregate(ctx, pipeline, options.Aggregate().SetAllowDiskUse(true))
	if err != nil {
		return fmt.Errorf("while recomputing artist %s: %w", artistId, err)
	}
	var rows []struct {
		AlbumArtist string         `bson:"albumArtist"`
		Artist      string         `bson:"artist"`
		Compilation bool           `bson:"compilation"`
		MbArtistId  string         `bson:"mbArtistId"`
		Locations   []viewLocation `bson:"locations"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return fmt.Errorf("while recomputing artist %s: %w", artistId, err)
	}

	coll := m.db.Collection(artistsCollection)
	if len(rows) == 0 {
		if _, err := coll.DeleteOne(ctx, bson.M{"_id": artistId}); err != nil {
			return fmt.Errorf("while removing artist %s: %w", artistId, err)
		}
		return nil
	}

	r := rows[0]
	name := artistDisplayName(r.AlbumArtist, r.Artist, r.Compilation)
	doc := artistView{
		Id:           artistId,
		Name:         name,
		SortName:     norm(name),
		MbArtistId:   r.MbArtistId,
		Locations:    r.Locations,
		SearchTokens: searchTokens(name),
	}
	if _, err := coll.ReplaceOne(ctx, bson.M{"_id": artistId}, doc, options.Replace().SetUpsert(true)); err != nil {
		return fmt.Errorf("while writing artist %s: %w", artistId, err)
	}
	return nil
}

// addToArtist records a live track in its artist's view: creates the view on
// first sight and adds the track's directory.
func (m *MusicProvider) addToArtist(ctx context.Context, tr *Track) error {
	name := artistDisplayName(tr.AlbumArtist, tr.Artist, tr.Compilation)
	update := bson.M{
		"$setOnInsert": bson.M{"name": name, "sortName": norm(name), "searchTokens": searchTokens(name)},
		"$addToSet":    bson.M{"locations": viewLocation{ProviderId: tr.ProviderId, Dir: tr.Dir}},
	}
	if tr.MbArtistId != "" {
		update["$max"] = bson.M{"mbArtistId": tr.MbArtistId}
	}
	_, err := m.db.Collection(artistsCollection).UpdateOne(ctx, bson.M{"_id": tr.ArtistId}, update,
		options.UpdateOne().SetUpsert(true))
	if err != nil {
		return fmt.Errorf("while adding track to artist %s: %w", tr.ArtistId, err)
	}
	return nil
}

// pruneArtist drops what a track that left its artist's view no longer
// justifies: the whole view when the artist has no live track left, else the
// track's directory when no other track of the artist is in it. Both checks
// are single index probes, so a mass removal stays linear.
func (m *MusicProvider) pruneArtist(ctx context.Context, tr *Track) error {
	tracks := m.db.Collection(tracksCollection)
	coll := m.db.Collection(artistsCollection)

	exists := func(extra bson.M) (bool, error) {
		filter := liveTrackFilter(bson.M{"artistId": tr.ArtistId})
		for k, v := range extra {
			filter[k] = v
		}
		err := tracks.FindOne(ctx, filter, options.FindOne().SetProjection(bson.M{"_id": 1})).Err()
		if errors.Is(err, mongo.ErrNoDocuments) {
			return false, nil
		}
		return err == nil, err
	}

	anyLeft, err := exists(nil)
	if err != nil {
		return fmt.Errorf("while pruning artist %s: %w", tr.ArtistId, err)
	}
	if !anyLeft {
		if _, err := coll.DeleteOne(ctx, bson.M{"_id": tr.ArtistId}); err != nil {
			return fmt.Errorf("while removing artist %s: %w", tr.ArtistId, err)
		}
		return nil
	}

	inDir := bson.M{"providerId": tr.ProviderId, "dir": tr.Dir}
	if there, err := exists(inDir); err != nil || there {
		return err
	}
	loc := viewLocation{ProviderId: tr.ProviderId, Dir: tr.Dir}
	if _, err := coll.UpdateOne(ctx, bson.M{"_id": tr.ArtistId}, bson.M{"$pull": bson.M{"locations": loc}}); err != nil {
		return fmt.Errorf("while pruning artist %s: %w", tr.ArtistId, err)
	}
	// A track may have arrived in that directory between the probe and the
	// pull; put the location back if so.
	if there, err := exists(inDir); err != nil {
		return err
	} else if there {
		return m.addToArtist(ctx, tr)
	}
	return nil
}

// isLive reports whether a track counts towards the views.
func isLive(tr *Track) bool {
	return tr != nil && !tr.Deleted && tr.TagError == ""
}

// refreshViews brings the album and artist views in step after a track went
// from the state before (nil: it did not exist) to after (nil: it is gone).
// The database already holds the new state. Failures are returned so the
// caller can leave the event unacked: the views are repaired on redelivery.
func (m *MusicProvider) refreshViews(ctx context.Context, before, after *Track) error {
	albums := map[string]struct{}{}
	for _, tr := range []*Track{before, after} {
		if isLive(tr) && tr.AlbumId != "" {
			albums[tr.AlbumId] = struct{}{}
		}
	}
	for id := range albums {
		if err := m.reconcileAlbum(ctx, id); err != nil {
			return err
		}
	}

	if isLive(after) && after.ArtistId != "" {
		if err := m.addToArtist(ctx, after); err != nil {
			return err
		}
	}
	if isLive(before) && before.ArtistId != "" {
		unchanged := isLive(after) && after.ArtistId == before.ArtistId &&
			after.ProviderId == before.ProviderId && after.Dir == before.Dir
		if !unchanged {
			return m.pruneArtist(ctx, before)
		}
	}
	return nil
}

// RebuildViews recomputes the album and artist views of the whole library
// from the tracks collection and removes views whose id no live track
// carries. It is the recovery path for views that drifted (a crash between a
// track write and its view update) and the way to fill them after tracks were
// imported without going through ingestion.
func RebuildViews(ctx context.Context, db *mongo.Database) error {
	m := &MusicProvider{db: db, log: slog.Default()}
	return m.rebuildViews(ctx)
}

func (m *MusicProvider) rebuildViews(ctx context.Context) error {
	tracks := m.db.Collection(tracksCollection)
	live := liveTrackFilter(nil)

	for _, v := range []struct {
		field, collection string
		reconcile         func(context.Context, string) error
	}{
		{"albumId", albumsCollection, m.reconcileAlbum},
		{"artistId", artistsCollection, m.reconcileArtist},
	} {
		var ids []string
		if err := tracks.Distinct(ctx, v.field, live).Decode(&ids); err != nil {
			return fmt.Errorf("while listing %s values: %w", v.field, err)
		}
		keep := make(bson.A, 0, len(ids))
		for _, id := range ids {
			if id == "" {
				continue
			}
			keep = append(keep, id)
			if err := v.reconcile(ctx, id); err != nil {
				return err
			}
		}
		if _, err := m.db.Collection(v.collection).DeleteMany(ctx, bson.M{"_id": bson.M{"$nin": keep}}); err != nil {
			return fmt.Errorf("while removing stale %s views: %w", v.field, err)
		}
	}
	return nil
}

// rebuildViewsIfEmpty fills the views of a library that predates them: when
// tracks exist but no album view does, everything is rebuilt once in the
// background. Later tag sweeps and events keep the result current.
func (m *MusicProvider) rebuildViewsIfEmpty(ctx context.Context) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		albums, err := m.db.Collection(albumsCollection).CountDocuments(ctx, bson.M{}, options.Count().SetLimit(1))
		if err != nil || albums > 0 {
			return
		}
		err = m.db.Collection(tracksCollection).FindOne(ctx, liveTrackFilter(nil),
			options.FindOne().SetProjection(bson.M{"_id": 1})).Err()
		if err != nil {
			return
		}
		if err := m.rebuildViews(ctx); err != nil && ctx.Err() == nil {
			m.log.Error("failed to build the album and artist views", "error", err)
		}
	}()
}

// visibleViewsFilter is the folder half of the visibility rule applied to a
// view document: one of its locations lies under one of the caller's
// folders. A view only lists directories of live, readable tracks, so a
// matching location means at least one visible track.
//
// ponytail: the sort indexes lead with locations.providerId, so a folder
// that is a small subtree of a big provider scans that provider's albums in
// sort order until the page fills (measured 15 ms vs 4 ms for a 1.5k-track
// folder in a 100k provider); index locations.providerId+dir and query per
// folder if such folders get much smaller relative to their provider.
func visibleViewsFilter(folders []resolvedFolder) bson.M {
	branches := make(bson.A, 0, len(folders))
	for _, f := range folders {
		if f.path == "/" {
			branches = append(branches, bson.M{"locations.providerId": f.providerId})
			continue
		}
		branches = append(branches, bson.M{"locations": bson.M{"$elemMatch": bson.M{
			"providerId": f.providerId,
			"$or": bson.A{
				bson.M{"dir": f.path},
				bson.M{"dir": bson.M{"$gte": f.path + "/", "$lt": f.path + "0"}},
			},
		}}})
	}
	if len(branches) == 0 {
		return bson.M{"_id": bson.M{"$in": bson.A{}}}
	}
	return bson.M{"$or": branches}
}
