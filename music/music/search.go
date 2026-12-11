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
	"regexp"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"umbasa.net/seraph/subsonic/params"
	"umbasa.net/seraph/subsonic/spec"
)

// This file implements search2 and search3. A query is split into the same
// normalized words the stored searchTokens are made of, and each word must be
// the prefix of some token (so "daft pu" finds "Daft Punk"). Songs match on
// the tracks, albums and artists on their own views, each group paged
// independently by its own offset/count (default 20, at most 500; an
// explicit 0 turns the group off).

// searchQuery is a parsed query parameter.
type searchQuery struct {
	// all is true for the empty query, which lists everything paged: the
	// full-sync behavior clients expect.
	all bool
	// tokens are the words every result must match by prefix.
	tokens []string
}

// parseSearchQuery normalizes the query like the stored tokens. Some clients
// send two quote characters for "no query", which counts as empty. A query
// with content but no word (only punctuation) matches nothing.
func parseSearchQuery(raw string) searchQuery {
	if strings.Trim(raw, "\"' \t") == "" {
		return searchQuery{all: true}
	}
	return searchQuery{tokens: searchTokens(raw)}
}

// tokenFilter matches documents whose array field holds, for every query
// word, a token starting with it. Anchored patterns on the multikey index
// become index ranges.
func (q searchQuery) tokenFilter(field string) bson.M {
	if q.all {
		return nil
	}
	if len(q.tokens) == 0 {
		return bson.M{"_id": bson.M{"$in": bson.A{}}}
	}
	and := make(bson.A, 0, len(q.tokens))
	for _, t := range q.tokens {
		and = append(and, bson.M{field: bson.M{"$regex": "^" + regexp.QuoteMeta(t)}})
	}
	return bson.M{"$and": and}
}

// searchGroups is one search2/search3 answer: songs, artists and albums,
// each independently ordered and paged.
type searchGroups struct {
	tracks  []*spec.TrackChild
	artists []*spec.Artist
	albums  []*spec.Album
}

// subsonicSearch2 answers search2 with song, artist and album results in the
// legacy shapes of the spec package: artists as directory-like entries,
// albums as child-like entries keyed by their album id.
func (m *MusicProvider) subsonicSearch2(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	groups, err := m.searchResults(ctx, userId, p)
	if err != nil {
		return nil, err
	}

	result := &spec.SearchResultTwo{Tracks: groups.tracks}
	for _, a := range groups.artists {
		result.Artists = append(result.Artists, &spec.Directory{ID: a.ID, Name: a.Name})
	}
	for _, al := range groups.albums {
		result.Albums = append(result.Albums, &spec.TrackChild{
			ID:      al.ID,
			Artist:  al.Artist,
			Album:   al.Name,
			Title:   al.Name,
			CoverID: al.CoverID,
		})
	}
	return &spec.Response{SearchResultTwo: result}, nil
}

// subsonicSearch3 answers search3 like search2, under the searchResult3
// response element with the typed OpenSubsonic artist/album structures.
func (m *MusicProvider) subsonicSearch3(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	groups, err := m.searchResults(ctx, userId, p)
	if err != nil {
		return nil, err
	}
	return &spec.Response{SearchResultThree: &spec.SearchResultThree{
		Artists: groups.artists,
		Albums:  groups.albums,
		Tracks:  groups.tracks,
	}}, nil
}

// searchResults is the shared search2/search3 core.
func (m *MusicProvider) searchResults(ctx context.Context, userId string, p params.Params) (*searchGroups, *spec.Error) {
	query := parseSearchQuery(p.GetOr("query", ""))

	scope, serr := m.scopeOf(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}

	groups := &searchGroups{}

	if count := pageLimit(p, "songCount", defaultSearchCount); count > 0 {
		filter := scope.tracks
		if tf := query.tokenFilter("searchTokens"); tf != nil {
			filter = andFilter(filter, tf)
		}
		opts := options.Find().SetSort(bson.M{"_id": 1}).SetLimit(int64(count))
		if offset := pageOffset(p, "songOffset"); offset > 0 {
			opts.SetSkip(int64(offset))
		}
		cur, err := m.db.Collection(tracksCollection).Find(ctx, filter, opts)
		if err != nil {
			m.log.Error("while searching", "error", err, "userId", userId)
			return nil, subsonicInternal()
		}
		var tracks []Track
		if err := cur.All(ctx, &tracks); err != nil {
			m.log.Error("while decoding search results", "error", err, "userId", userId)
			return nil, subsonicInternal()
		}
		groups.tracks = m.songChildren(ctx, scope, tracks)
	}

	if count := pageLimit(p, "artistCount", defaultSearchCount); count > 0 {
		views, serr := m.findArtistViews(ctx, scope, query.tokenFilter("searchTokens"), pageOffset(p, "artistOffset"), count)
		if serr != nil {
			return nil, serr
		}
		artists, serr := m.artistSpecs(ctx, scope, views)
		if serr != nil {
			return nil, serr
		}
		m.decorateArtists(ctx, userId, artists)
		groups.artists = artists
	}

	if count := pageLimit(p, "albumCount", defaultSearchCount); count > 0 {
		views, serr := m.findAlbumViews(ctx, scope, query.tokenFilter("searchTokens"),
			albumListSort(albumListAlphabeticalByName), pageOffset(p, "albumOffset"), count)
		if serr != nil {
			return nil, serr
		}
		albums, serr := m.albumsByIds(ctx, scope, albumViewIds(views))
		if serr != nil {
			return nil, serr
		}
		m.decorateAlbums(ctx, userId, albums)
		groups.albums = albums
	}

	return groups, nil
}
