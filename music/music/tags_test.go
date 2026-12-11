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
	"crypto/sha1"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"umbasa.net/seraph/audio-metadata/audiometadata"
)

// TestNorm covers norm(): Unicode NFKC, lower-case, trimmed, inner
// whitespace collapsed to single spaces.
func TestNorm(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"plain lower", "Hello", "hello"},
		{"trim", "  padded  ", "padded"},
		{"collapse spaces", "a   b", "a b"},
		{"collapse tabs and newlines", "a\tb\n\nc", "a b c"},
		{"leading and trailing whitespace", "\t\n spaced \n", "spaced"},
		{"NFKC compatibility: ligature", "ﬁne", "fine"},
		{"NFKC compatibility: fullwidth", "ＡＢＣ", "abc"},
		{"NFKC compatibility: superscript two", "x²", "x2"},
		{"NFKC folds non-breaking space to space", "a\u00a0b", "a b"},
		{"empty", "", ""},
		{"whitespace only", " \t\n ", ""},
		{"unicode case", "ÉCOLE ÉÈ", "école éè"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, norm(tt.in))
		})
	}

	// norm is deterministic: same input, same output, repeatedly.
	assert.Equal(t, norm("Æther Æther"), norm("Æther Æther"))
}

// sha1Hex is the test's independent reference for the hex(sha1(...)) form.
func sha1Hex(parts ...string) string {
	joined := ""
	for i, p := range parts {
		if i > 0 {
			joined += "\x00"
		}
		joined += p
	}
	sum := sha1.Sum([]byte(joined))
	return hex.EncodeToString(sum[:])
}

// TestAlbumId checks the albumId formula from data-model.md:
// "al-" + hex(sha1(norm(albumArtist‖artist) + "\x00" + norm(album)))[:20].
func TestAlbumId(t *testing.T) {
	want := "al-" + sha1Hex(norm("Daft Punk"), norm("Discovery"))[:20]
	assert.Equal(t, want, albumIdFor("Daft Punk", "", "Discovery"))

	// albumArtist‖artist concatenates without a separator, then normalizes.
	assert.Equal(t, want, albumIdFor("Daft", " Punk", "  discovery  "))

	// albumArtist alone when the track artist is empty.
	assert.Equal(t, "al-"+sha1Hex(norm("Sonic Youth"), norm("Daydream Nation"))[:20],
		albumIdFor("Sonic Youth", "", "Daydream Nation"))

	// A compilation album keeps its real albumArtist‖artist identity: the
	// "Various Artists" substitution applies to artistId only.
	assert.Equal(t, "al-"+sha1Hex(norm("Various Artists"), norm("Now 80"))[:20],
		albumIdFor("Various Artists", "", "Now 80"))

	// Different album, different id.
	assert.NotEqual(t, albumIdFor("A", "", "X"), albumIdFor("A", "", "Y"))
	// Deterministic across calls.
	assert.Equal(t, albumIdFor("A", "B", "C"), albumIdFor("A", "B", "C"))
}

// TestArtistId checks the artistId formula from data-model.md:
// "ar-" + hex(sha1(norm(albumArtist‖artist)))[:20], with compilations
// hashed under "Various Artists".
func TestArtistId(t *testing.T) {
	want := "ar-" + sha1Hex(norm("Daft Punk"))[:20]
	assert.Equal(t, want, artistIdFor("Daft Punk", "", false))

	// albumArtist‖artist concatenates without a separator - "Daft"+"Punk"
	// is "daftpunk", not "daft punk" - and is normalized as a whole.
	assert.Equal(t, "ar-"+sha1Hex(norm("DaftPunk"))[:20], artistIdFor("Daft", "Punk", false))

	// Track artist alone when there is no album artist.
	assert.Equal(t, "ar-"+sha1Hex(norm("Aphex Twin"))[:20],
		artistIdFor("", "Aphex Twin", false))

	// A compilation groups under "Various Artists" regardless of tags -
	// but the Track.Artist field itself keeps the tag value.
	comp := "ar-" + sha1Hex(norm("Various Artists"))[:20]
	assert.Equal(t, comp, artistIdFor("", "Some Band", true))
	assert.Equal(t, comp, artistIdFor("Some Album Artist", "Some Band", true))
	assert.NotEqual(t, comp, artistIdFor("", "Some Band", false))

	// Deterministic across calls.
	assert.Equal(t, artistIdFor("A", "B", false), artistIdFor("A", "B", false))
}

// TestFingerprint checks the fingerprint formula
// hex(sha1(size, norm(title), norm(artist), norm(album), disc, track,
// durationMs/1000)) and its stability properties.
func TestFingerprint(t *testing.T) {
	// Same tags and size give the same fingerprint, no matter how the
	// strings are spaced or cased (they are normalized).
	fp1 := fingerprintFor(1234, "Track One", "Artist", "Album", 1, 3, 215400)
	fp2 := fingerprintFor(1234, " track   one ", "artist", " ALBUM ", 1, 3, 215999)
	assert.Equal(t, fp1, fp2, "fingerprint must be stable under case/whitespace and durationMs rounding to seconds")

	// The reference encoding: fields joined with \x00, integers decimal.
	want := sha1Hex("1234", norm("track one"), norm("artist"), norm("album"), "1", "3", "215")
	assert.Equal(t, want, fp1)

	// Different size means a different fingerprint...
	assert.NotEqual(t, fp1, fingerprintFor(1235, "Track One", "Artist", "Album", 1, 3, 215400))
	// ...as do the other inputs.
	assert.NotEqual(t, fp1, fingerprintFor(1234, "Track Two", "Artist", "Album", 1, 3, 215400))
	assert.NotEqual(t, fp1, fingerprintFor(1234, "Track One", "Other Artist", "Album", 1, 3, 215400))
	assert.NotEqual(t, fp1, fingerprintFor(1234, "Track One", "Artist", "Other Album", 1, 3, 215400))
	assert.NotEqual(t, fp1, fingerprintFor(1234, "Track One", "Artist", "Album", 2, 3, 215400))
	assert.NotEqual(t, fp1, fingerprintFor(1234, "Track One", "Artist", "Album", 1, 4, 215400))
	assert.NotEqual(t, fp1, fingerprintFor(1234, "Track One", "Artist", "Album", 1, 3, 216000))

	// Pure and deterministic: no clock, no I/O - repeat it.
	assert.Equal(t, fp1, fingerprintFor(1234, "Track One", "Artist", "Album", 1, 3, 215400))
}

// TestSearch checks that search is the normalized
// "title artist album albumArtist" string.
func TestSearch(t *testing.T) {
	got := searchFor("Track  One", "  Artist ", "Album", "Album   Artist")
	assert.Equal(t, "track one artist album album artist", got)

	// Empty fields collapse to single separating spaces, never drop out of
	// order.
	assert.Equal(t, "title album", searchFor("title", "", "album", ""))
	assert.Equal(t, "", searchFor("", "", "", ""))
}

// applyTagsTestTrack builds a track carrying only the file facts
// applyTags needs.
func applyTagsTestTrack(path string, size int64) *Track {
	return &Track{
		ProviderId: "phys-1",
		Path:       path,
		Size:       size,
		ModTime:    1700000000000,
	}
}

// TestApplyTagsFields checks the full mapping from a successful
// TagsResponse into the track's tag and identity fields.
func TestApplyTagsFields(t *testing.T) {
	track := applyTagsTestTrack("/music/daft punk/discovery/01 one more time.flac", 987654)
	resp := &audiometadata.TagsResponse{
		Title:               "One More Time",
		Artist:              "Daft Punk",
		Album:               "Discovery",
		AlbumArtist:         "Daft Punk",
		Genre:               "Electronic",
		Year:                2001,
		TrackNumber:         1,
		DiscNumber:          1,
		DurationMs:          320000,
		HasPicture:          true,
		BitRateKbps:         1024,
		SampleRateHz:        44100,
		Channels:            2,
		Compilation:         false,
		MusicBrainzTrackID:  "mb-track-1",
		MusicBrainzAlbumID:  "mb-album-1",
		MusicBrainzArtistID: "mb-artist-1",
	}

	require.NoError(t, applyTags(track, resp))

	assert.Equal(t, "One More Time", track.Title)
	assert.Equal(t, "Daft Punk", track.Artist)
	assert.Equal(t, "Discovery", track.Album)
	assert.Equal(t, "Daft Punk", track.AlbumArtist)
	assert.Equal(t, "Electronic", track.Genre)
	assert.Equal(t, 2001, track.Year)
	assert.Equal(t, 1, track.Track)
	assert.Equal(t, 1, track.Disc)
	assert.Equal(t, int64(320000), track.DurationMs)
	assert.True(t, track.HasPicture)
	assert.Equal(t, 1024, track.BitRateKbps)
	assert.Equal(t, 44100, track.SampleRateHz)
	assert.Equal(t, 2, track.Channels)
	assert.False(t, track.Compilation)
	assert.Equal(t, "mb-track-1", track.MbTrackId)
	assert.Equal(t, "mb-album-1", track.MbAlbumId)
	assert.Equal(t, "mb-artist-1", track.MbArtistId)

	// Derived fields match the pure helpers.
	assert.Equal(t, albumIdFor("Daft Punk", "Daft Punk", "Discovery"), track.AlbumId)
	assert.Equal(t, "al-"+sha1Hex(norm("Daft PunkDaft Punk"), norm("Discovery"))[:20], track.AlbumId)
	assert.Equal(t, artistIdFor("Daft Punk", "Daft Punk", false), track.ArtistId)
	assert.Equal(t, fingerprintFor(987654, "One More Time", "Daft Punk", "Discovery", 1, 1, 320000), track.Fingerprint)
	assert.Equal(t, "one more time daft punk discovery daft punk", track.Search)

	// Tag state.
	assert.Equal(t, "", track.TagError)
	assert.Equal(t, currentTagVersion, track.TagVersion)
}

// TestApplyTagsCompilation checks that a compilation gets the
// "Various Artists" artistId while keeping its own tag values.
func TestApplyTagsCompilation(t *testing.T) {
	track := applyTagsTestTrack("/music/comp/01 song.flac", 100)
	resp := &audiometadata.TagsResponse{
		Title:       "Song",
		Artist:      "Some Band",
		Album:       "Now 80",
		Compilation: true,
	}

	require.NoError(t, applyTags(track, resp))

	assert.Equal(t, "Some Band", track.Artist, "the track artist keeps the tag value")
	assert.Equal(t, "ar-"+sha1Hex(norm("Various Artists"))[:20], track.ArtistId)
	assert.Equal(t, "al-"+sha1Hex(norm("Some Band"), norm("Now 80"))[:20], track.AlbumId)
	assert.True(t, track.Compilation)
	assert.Equal(t, "", track.TagError)
}

// TestApplyTagsTitleFallback checks that an empty tag title falls back to
// the base of the file path, and that artist/album fall back to "".
func TestApplyTagsTitleFallback(t *testing.T) {
	track := applyTagsTestTrack("/music/unknown track 07.flac", 100)
	resp := &audiometadata.TagsResponse{} // no tags at all, but readable

	require.NoError(t, applyTags(track, resp))

	assert.Equal(t, "unknown track 07.flac", track.Title)
	assert.Equal(t, "", track.Artist)
	assert.Equal(t, "", track.Album)
	assert.Equal(t, "", track.TagError)
	assert.Equal(t, currentTagVersion, track.TagVersion)

	// A set title is never overridden by the fallback.
	track2 := applyTagsTestTrack("/music/unknown track 07.flac", 100)
	resp2 := &audiometadata.TagsResponse{Title: "Real Title"}
	require.NoError(t, applyTags(track2, resp2))
	assert.Equal(t, "Real Title", track2.Title)
}

// TestApplyTagsTagError checks that Unsupported and Unreadable set
// TagError (hiding the track from listings) without being returned as
// errors, and that other error classes (e.g. NotFound) are returned to the
// caller instead.
func TestApplyTagsTagError(t *testing.T) {
	for _, class := range []string{audiometadata.ErrorClassUnsupported, audiometadata.ErrorClassUnreadable} {
		t.Run(class, func(t *testing.T) {
			track := applyTagsTestTrack("/music/broken.mp3", 100)
			resp := &audiometadata.TagsResponse{
				Error:      "taglib says no",
				ErrorClass: class,
			}

			require.NoError(t, applyTags(track, resp), "Unsupported/Unreadable must not be returned as errors")
			assert.Equal(t, "taglib says no", track.TagError)
			// File facts and fallback still applied, so the track is stored
			// coherently.
			assert.Equal(t, "broken.mp3", track.Title)
			assert.Equal(t, currentTagVersion, track.TagVersion)
		})
	}

	// Without a message the class itself is the tagError reason.
	track := applyTagsTestTrack("/music/broken.mp3", 100)
	resp := &audiometadata.TagsResponse{ErrorClass: audiometadata.ErrorClassUnsupported}
	require.NoError(t, applyTags(track, resp))
	assert.Equal(t, audiometadata.ErrorClassUnsupported, track.TagError)

	// NotFound (and anything else) is returned, not tagged.
	track2 := applyTagsTestTrack("/music/gone.mp3", 100)
	resp2 := &audiometadata.TagsResponse{
		Error:      "not found",
		ErrorClass: audiometadata.ErrorClassNotFound,
	}
	err := applyTags(track2, resp2)
	require.Error(t, err)
	assert.Contains(t, err.Error(), audiometadata.ErrorClassNotFound)
	assert.Equal(t, "", track2.TagError)
}
