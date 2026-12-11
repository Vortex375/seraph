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
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"path"
	"strconv"
	"strings"

	uninorm "golang.org/x/text/unicode/norm"
	"umbasa.net/seraph/audio-metadata/audiometadata"
	"umbasa.net/seraph/messaging"
)

// currentTagVersion is the version of the tag extraction this service
// performs, mirroring gallery's currentMetadataVersion (gallery/sweep.go):
// every track carries the version that produced its current tags, so a
// future sweep can re-tag tracks below the current value without any user
// action.
//
// Version history:
//
//	1 - the initial extraction: seraph.audio.tags (TagLib) fields plus the
//	    derived ids, fingerprint and search string of data-model.md.
//	2 - the T011/T012 audio-metadata fields: BitRateKbps, SampleRateHz,
//	    Channels, Compilation and the MusicBrainz track/album/artist ids.
//	    Tracks indexed before those fields existed carry version 1 (or no
//	    version at all) and are re-tagged by the sweep (tagsweep.go).
const currentTagVersion = 2

// fetchTags requests the audio tags of the file at (providerId, filePath)
// from the audio-metadata service over seraph.audio.tags, exactly as the
// gateway's audio handler does (api-gateway/audio/audio.go). The ingest and
// backfill consumers are the callers; other transport failures are returned
// as errors so they can retry or fail the event.
func (m *MusicProvider) fetchTags(ctx context.Context, providerId, filePath string) (*audiometadata.TagsResponse, error) {
	req := audiometadata.TagsRequest{ProviderID: providerId, Path: filePath}
	resp := audiometadata.TagsResponse{}
	if err := messaging.Request(ctx, m.nc, audiometadata.TagsRequestTopic, &req, &resp); err != nil {
		return nil, fmt.Errorf("music: while requesting tags for %s/%s: %w", providerId, filePath, err)
	}
	return &resp, nil
}

// applyTags fills the tag and identity fields of track from resp, which must
// carry the physical ProviderId, Path and Size/ModTime of the file. It is
// the single derivation point for those fields (data-model.md Track): the
// ingest and backfill paths must go through it, never re-derive ids or the
// fingerprint on their own.
//
// The file facts of an error response are still applied: the title falls
// back to the file name, artist/album stay "" (unknown), and the derived
// fields are computed from what is known, so every stored track carries a
// deterministic fingerprint.
//
// A response with error class "Unsupported" or "Unreadable" sets
// track.TagError (the track is then hidden from every listing via the
// visible-track filter) and is reported as nil - the file is known, its
// tags just cannot be read. Any other error class (e.g. NotFound) is
// returned as an error, leaving the caller to decide what to do (e.g. skip
// a file that vanished before the tags arrived).
func applyTags(track *Track, resp *audiometadata.TagsResponse) error {
	switch resp.ErrorClass {
	case "":
		// tags read fine; clear any tagError a previous read left behind,
		// so a file that became readable again heals on re-tag (sweep)
		track.TagError = ""
	case audiometadata.ErrorClassUnsupported, audiometadata.ErrorClassUnreadable:
		msg := resp.Error
		if msg == "" {
			msg = resp.ErrorClass
		}
		track.TagError = msg
	default:
		return fmt.Errorf("music: audio-metadata reported %s for %s/%s: %s",
			resp.ErrorClass, track.ProviderId, track.Path, resp.Error)
	}

	// Raw tag fields; Title falls back to the file name, Artist/Album to
	// "" (displayed as Unknown).
	track.Title = resp.Title
	if track.Title == "" {
		track.Title = path.Base(track.Path)
	}
	track.Artist = resp.Artist
	track.Album = resp.Album
	track.AlbumArtist = resp.AlbumArtist
	track.Genre = resp.Genre
	track.Year = resp.Year
	track.Track = resp.TrackNumber
	track.Disc = resp.DiscNumber
	track.DurationMs = resp.DurationMs
	track.BitRateKbps = resp.BitRateKbps
	track.SampleRateHz = resp.SampleRateHz
	track.Channels = resp.Channels
	track.Compilation = resp.Compilation
	track.MbTrackId = resp.MusicBrainzTrackID
	track.MbAlbumId = resp.MusicBrainzAlbumID
	track.MbArtistId = resp.MusicBrainzArtistID
	track.HasPicture = resp.HasPicture

	// Derived identity fields.
	track.AlbumId = albumIdFor(track.AlbumArtist, track.Artist, track.Album)
	track.ArtistId = artistIdFor(track.AlbumArtist, track.Artist, track.Compilation)
	track.Fingerprint = fingerprintFor(track.Size, track.Title, track.Artist, track.Album,
		track.Disc, track.Track, track.DurationMs)
	track.Search = searchFor(track.Title, track.Artist, track.Album, track.AlbumArtist)

	track.TagVersion = currentTagVersion

	return nil
}

// norm is the normalization the ids, fingerprint and search string are
// built from (data-model.md): Unicode NFKC, lower-case, trimmed, inner
// whitespace collapsed to single spaces. It is pure and deterministic -
// ingest (WP-033) and identity (WP-034) must reuse it, never re-implement
// it, so ids stay stable across re-indexing.
func norm(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(uninorm.NFKC.String(s))), " ")
}

// artistKey is the normalized artist identity an album or artist groups
// under: albumArtist‖artist, except that compilations use "Various Artists"
// in place of the per-track artist (data-model.md artistId). Note that
// albumId does not apply the compilation substitution: a compilation album
// keeps the album identity of its albumArtist‖artist tags.
func artistKey(albumArtist, artist string, compilation bool) string {
	if compilation {
		return norm("Various Artists")
	}
	return norm(albumArtist + artist)
}

// albumIdFor computes the album id: "al-" +
// hex(sha1(norm(albumArtist‖artist) + "\x00" + norm(album)))[:20].
func albumIdFor(albumArtist, artist, album string) string {
	sum := sha1.Sum([]byte(artistKey(albumArtist, artist, false) + "\x00" + norm(album)))
	return "al-" + hex.EncodeToString(sum[:])[:20]
}

// artistIdFor computes the artist id: "ar-" +
// hex(sha1(norm(albumArtist‖artist)))[:20], with "Various Artists" hashed
// in place of albumArtist‖artist on compilations.
func artistIdFor(albumArtist, artist string, compilation bool) string {
	sum := sha1.Sum([]byte(artistKey(albumArtist, artist, compilation)))
	return "ar-" + hex.EncodeToString(sum[:])[:20]
}

// fingerprintFor computes the move-stable fingerprint:
// hex(sha1(size, norm(title), norm(artist), norm(album), disc, track,
// durationMs/1000)). The sha1 input encoding is fields joined with \x00,
// integers as decimal strings, duration truncated to whole seconds; keep it
// stable - changing it orphans every tombstone match across the upgrade.
func fingerprintFor(size int64, title, artist, album string, disc, track int, durationMs int64) string {
	sum := sha1.Sum([]byte(strings.Join([]string{
		strconv.FormatInt(size, 10),
		norm(title),
		norm(artist),
		norm(album),
		strconv.Itoa(disc),
		strconv.Itoa(track),
		strconv.FormatInt(durationMs/1000, 10),
	}, "\x00")))
	return hex.EncodeToString(sum[:])
}

// searchFor builds the search string for search3: the normalized
// "title artist album albumArtist" - fields joined with spaces and
// normalized as a whole, so empty fields collapse away without leaving
// double or trailing spaces.
func searchFor(title, artist, album, albumArtist string) string {
	return norm(strings.Join([]string{title, artist, album, albumArtist}, " "))
}
