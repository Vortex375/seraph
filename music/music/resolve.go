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
	"path"
	"strings"
	"umbasa.net/seraph/music/musicapi"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"umbasa.net/seraph/subsonic/spec"
	"umbasa.net/seraph/subsonic/specid"
)

// This file implements the seraph.music.resolve resolver (contract in
// specs/001-subsonic-music-library/contracts/music-nats.md): purpose
// "audio" resolves a visible track (24-hex song id = Track._id) to its
// physical file; purpose "cover" resolves a song, album ("al-...") or artist
// ("ar-...") id to one file per the CoverImage rule in data-model.md: the
// first track with Track.hasPicture, else the CoverImage of the first
// track's directory; else kind "none".
//
// Access control is exactly [MusicProvider.visibleTrackFilter]: every id is
// checked against the visibility rule (not deleted, no tagError,
// (providerId, path) under a freshly Spaces-resolved Music Folder) before
// use, and ANY miss - unknown, foreign, malformed or tombstoned id, wrong
// id kind for the purpose, or an access failure - reports Subsonic error
// 70, never 50, so foreign ids can't be probed and foreign vs missing ids
// are indistinguishable (data-model "Visibility rule"). UserId comes from
// the authenticated session (the request field), never from client input.
// The response carries PHYSICAL coordinates (Track.ProviderId/Track.Path),
// never Space paths.

// albumIdPrefix and artistIdPrefix are the id prefixes album and artist ids
// carry ("al-"/"ar-" + 20 hex, per contracts/subsonic-api.md and the
// Track.AlbumId/ArtistId derivations in tags.go).
const (
	albumIdPrefix  = "al-"
	artistIdPrefix = "ar-"
)

// resolveNotFound builds the response for any miss: Subsonic error 70 with
// no file reported. Probing resistance lives in the code (70, never 50) and
// in foreign and missing ids being indistinguishable, not in the message.
func resolveNotFound(reason string) *musicapi.MusicResolveResponse {
	return &musicapi.MusicResolveResponse{
		Error: &spec.Error{
			Code:    70,
			Message: reason,
		},
		Kind: musicapi.MusicResolveKindNone,
	}
}

// resolveMusic executes one seraph.music.resolve request: parse the
// purpose and id, build the caller's visibility filter fresh, then resolve
// per purpose. Any miss is a plain error 70 (see resolveNotFound).
func (m *MusicProvider) resolveMusic(ctx context.Context, req *musicapi.MusicResolveRequest) *musicapi.MusicResolveResponse {
	if req.Purpose != musicapi.MusicResolvePurposeAudio && req.Purpose != musicapi.MusicResolvePurposeCover {
		return resolveNotFound("unsupported resolve purpose: " + req.Purpose)
	}

	id, err := specid.New(req.Id)
	if err != nil {
		return resolveNotFound("malformed id")
	}

	// The visibility filter resolves the caller's Music Folders through
	// Spaces fresh for this request; an access failure is reported exactly
	// like a miss (error 70), never as an internal error that would
	// distinguish "access broke" from "id is foreign".
	visible, err := m.visibleTrackFilter(ctx, req.UserId)
	if err != nil {
		m.log.Warn("resolve: visibility check failed; reporting not found", "error", err, "userId", req.UserId)
		return resolveNotFound("not found")
	}

	if req.Purpose == musicapi.MusicResolvePurposeAudio {
		return m.resolveAudio(ctx, visible, id)
	}
	return m.resolveCover(ctx, visible, id)
}

// resolveAudio resolves purpose "audio": only a song id (24-hex ObjectID)
// names an audio file; an album, artist or directory id is a plain 70, as
// is a song that does not exist or is not visible to the caller.
func (m *MusicProvider) resolveAudio(ctx context.Context, visible bson.M, id specid.ID) *musicapi.MusicResolveResponse {
	if id.Type != specid.ObjectID {
		return resolveNotFound("not a song id")
	}

	trackId, err := bson.ObjectIDFromHex(id.Value)
	if err != nil {
		return resolveNotFound("malformed id")
	}

	track, found := m.findVisibleTrack(ctx, andFilter(visible, bson.M{"_id": trackId}))
	if !found {
		return resolveNotFound("not found")
	}

	return &musicapi.MusicResolveResponse{
		ProviderId: track.ProviderId,
		Path:       track.Path,
		Kind:       musicapi.MusicResolveKindFile,
		Mime:       track.Mime,
		Size:       track.Size,
		ModTime:    track.ModTime,
	}
}

// resolveCover resolves purpose "cover" per the CoverImage rule in
// data-model.md: the first track with Track.hasPicture (disc then track
// number order), else the CoverImage of the first track's directory; else
// kind "none". The scope of "the first track" is the item the id names: a
// song is its own single-track scope, an album is its visible tracks, and
// an artist is the tracks of its first album (lowest year, ties broken by
// albumId - the "first album's cover" of the Derived views).
func (m *MusicProvider) resolveCover(ctx context.Context, visible bson.M, id specid.ID) *musicapi.MusicResolveResponse {
	var tracks []Track
	var found bool

	switch id.Type {
	case specid.ObjectID:
		trackId, err := bson.ObjectIDFromHex(id.Value)
		if err != nil {
			return resolveNotFound("malformed id")
		}
		var track *Track
		track, found = m.findVisibleTrack(ctx, andFilter(visible, bson.M{"_id": trackId}))
		if found {
			tracks = []Track{*track}
		}

	case specid.Album:
		tracks, found = m.visibleTracks(ctx, andFilter(visible, bson.M{"albumId": albumIdPrefix + id.Value}))

	case specid.Artist:
		tracks, found = m.artistFirstAlbumTracks(ctx, visible, artistIdPrefix+id.Value)

	default:
		// Directory ids (and any other kind) are not resolvable to cover
		// art: plain 70.
		return resolveNotFound("not an album, artist or song id")
	}

	if !found {
		return resolveNotFound("not found")
	}
	return m.coverFileForTracks(ctx, tracks)
}

// findVisibleTrack returns the single visible Track matching the filter, or
// found=false when no visible track matches (unknown, foreign, tombstoned
// or access-revoked - all indistinguishable to the caller).
func (m *MusicProvider) findVisibleTrack(ctx context.Context, filter bson.M) (*Track, bool) {
	var track Track
	err := m.db.Collection(tracksCollection).FindOne(ctx, filter).Decode(&track)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, false
		}
		m.log.Warn("resolve: track lookup failed; reporting not found", "error", err)
		return nil, false
	}
	return &track, true
}

// visibleTracks returns every visible Track matching the filter in disc
// then track number order; found=false when none is visible.
func (m *MusicProvider) visibleTracks(ctx context.Context, filter bson.M) ([]Track, bool) {
	// Sort keys must be an ordered bson.D: the driver rejects a multi-key
	// map for an ordered parameter (gallery's sweep does the same).
	findOpts := options.Find().SetSort(bson.D{{Key: "disc", Value: 1}, {Key: "track", Value: 1}})

	cur, err := m.db.Collection(tracksCollection).Find(ctx, filter, findOpts)
	if err != nil {
		m.log.Warn("resolve: track listing failed; reporting not found", "error", err)
		return nil, false
	}

	tracks := make([]Track, 0)
	if err := cur.All(ctx, &tracks); err != nil {
		m.log.Warn("resolve: decoding track listing failed; reporting not found", "error", err)
		return nil, false
	}
	if len(tracks) == 0 {
		return nil, false
	}
	return tracks, true
}

// artistAlbumRow is the projection of one visible track for the album
// choice: only the album id and year.
type artistAlbumRow struct {
	AlbumId string `bson:"albumId"`
	Year    int    `bson:"year"`
}

// artistFirstAlbumTracks returns the tracks of the artist's FIRST album -
// the album with the lowest year among the artist's visible tracks, ties
// broken by albumId - in disc then track order. "The first album's cover"
// is the artist's cover per the Derived views note in data-model.md, and
// picking the album deterministically keeps the answer stable across
// queries. found=false when no visible track carries the artist id.
func (m *MusicProvider) artistFirstAlbumTracks(ctx context.Context, visible bson.M, artistId string) ([]Track, bool) {
	findOpts := options.Find().SetProjection(bson.M{"albumId": 1, "year": 1})

	cur, err := m.db.Collection(tracksCollection).Find(ctx, andFilter(visible, bson.M{"artistId": artistId}), findOpts)
	if err != nil {
		m.log.Warn("resolve: artist album listing failed; reporting not found", "error", err)
		return nil, false
	}

	rows := make([]artistAlbumRow, 0)
	if err := cur.All(ctx, &rows); err != nil {
		m.log.Warn("resolve: decoding artist album listing failed; reporting not found", "error", err)
		return nil, false
	}

	firstAlbumId, ok := firstAlbumIdByYear(rows)
	if !ok {
		return nil, false
	}

	return m.visibleTracks(ctx, andFilter(visible, bson.M{"albumId": firstAlbumId}))
}

// firstAlbumIdByYear picks the album with the lowest year among the
// artist's visible tracks, ties broken by albumId; ok=false when there are
// none.
func firstAlbumIdByYear(rows []artistAlbumRow) (string, bool) {
	best := ""
	bestYear := 0
	for i, row := range rows {
		if i == 0 || row.Year < bestYear || (row.Year == bestYear && row.AlbumId < best) {
			best = row.AlbumId
			bestYear = row.Year
		}
	}
	if best == "" {
		return "", false
	}
	return best, true
}

// coverFileForTracks applies the CoverImage rule to an item's tracks, which
// MUST be non-empty and in disc then track order: the first track with
// HasPicture wins (its own file, mime the track's mime - the embedded art
// lives in the file); else the CoverImage of the FIRST track's directory
// (CoverImage stores no size or modTime, so those report 0 and the mime is
// inferred from the image file's extension - the gateway only needs the
// path to fetch the file); else kind "none".
func (m *MusicProvider) coverFileForTracks(ctx context.Context, tracks []Track) *musicapi.MusicResolveResponse {
	for _, track := range tracks {
		if track.HasPicture {
			return &musicapi.MusicResolveResponse{
				ProviderId: track.ProviderId,
				Path:       track.Path,
				Kind:       musicapi.MusicResolveKindFile,
				Mime:       track.Mime,
				Size:       track.Size,
				ModTime:    track.ModTime,
			}
		}
	}

	first := tracks[0]
	var cover CoverImage
	err := m.db.Collection(coverImagesCollection).FindOne(ctx, bson.M{
		"providerId": first.ProviderId,
		"dir":        first.Dir,
	}).Decode(&cover)
	if err == nil {
		return &musicapi.MusicResolveResponse{
			ProviderId: cover.ProviderId,
			Path:       cover.Path,
			Kind:       musicapi.MusicResolveKindFile,
			Mime:       mimeForImage(cover.Path),
		}
	}
	if !errors.Is(err, mongo.ErrNoDocuments) {
		m.log.Warn("resolve: cover image lookup failed; reporting no cover", "error", err)
	}

	return &musicapi.MusicResolveResponse{
		Kind: musicapi.MusicResolveKindNone,
	}
}

// mimeForImage infers the mime type of a folder image from its file
// extension (CoverImage stores no mime; the thumbnailer/gateway only need
// the path to fetch the file). Unknown extensions report an empty mime.
func mimeForImage(imagePath string) string {
	switch strings.ToLower(path.Ext(imagePath)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	default:
		return ""
	}
}
