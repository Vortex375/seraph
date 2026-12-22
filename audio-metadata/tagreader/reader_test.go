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

package tagreader

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"golang.org/x/net/webdav"
	"umbasa.net/seraph/audio-metadata/audiometadata"
)

// testdata: tagged.mp3 (no picture), picture.mp3 (cover.jpg embedded as
// front cover), compilation.mp3 (compilation flag and MusicBrainz ids; see
// TestCompilationTags) and not-audio.txt.
func localReader() *Reader {
	return NewReader(func(ctx context.Context, _ string, path string) (webdav.File, error) {
		return webdav.Dir("testdata").OpenFile(ctx, path, os.O_RDONLY, 0)
	})
}

func TestTags(t *testing.T) {
	tags := localReader().Tags(context.Background(), "p", "tagged.mp3")

	assert.Empty(t, tags.Error)
	assert.Equal(t, "The Title", tags.Title)
	assert.Equal(t, "The Artist", tags.Artist)
	assert.Equal(t, "The Album", tags.Album)
	assert.Equal(t, "Booty Bass", tags.Genre)
	assert.Equal(t, 42, tags.TrackNumber)
	assert.Greater(t, tags.DurationMs, int64(0))
	assert.False(t, tags.HasPicture)
	// tagged.mp3 carries none of the newer fields: the defaults
	assert.Greater(t, tags.BitRateKbps, 0)
	assert.Greater(t, tags.SampleRateHz, 0)
	assert.Greater(t, tags.Channels, 0)
	assert.False(t, tags.Compilation)
	assert.Empty(t, tags.MusicBrainzTrackID)
	assert.Empty(t, tags.MusicBrainzAlbumID)
	assert.Empty(t, tags.MusicBrainzArtistID)

	withPicture := localReader().Tags(context.Background(), "p", "picture.mp3")
	assert.Equal(t, "Jóga", withPicture.Title)
	assert.True(t, withPicture.HasPicture)
}

// TestCompilationTags asserts the audio properties, the compilation flag and
// the MusicBrainz ids of compilation.mp3. The fixture is one second of
// silence, created with (run in testdata/):
//
//	ffmpeg -f lavfi -i aevalsrc=0:d=1 -codec:a libmp3lame -b:a 32k \
//	  -ar 44100 -ac 1 -id3v2_version 3 compilation.mp3
//	uv run --with mutagen python3 - <<'EOF'
//	from mutagen.id3 import ID3, TIT2, TPE1, TCMP, TXXX, UFID
//	a = ID3("compilation.mp3")
//	a.add(TIT2(encoding=3, text="Compilation Track"))
//	a.add(TPE1(encoding=3, text="Various Artists"))
//	a.add(TCMP(text="1"))  // TagLib surfaces the TCMP text as COMPILATION
//	// TagLib reads the track id from a UFID frame owned by musicbrainz.org;
//	// the album and artist ids come from TXXX frames with the descriptions
//	// TagLib maps to MUSICBRAINZ_ALBUMID / MUSICBRAINZ_ARTISTID.
//	a.add(UFID(owner="http://musicbrainz.org",
//	          data=b"61b3a6aa-9b0d-4b45-8df6-45a0973d6ebc"))
//	a.add(TXXX(encoding=3, desc="MusicBrainz Album Id",
//	          text="4acdbe8e-3ace-4fed-b745-85f5a2b0fdbc"))
//	a.add(TXXX(encoding=3, desc="MusicBrainz Artist Id",
//	          text="10ed802e-1cdb-422a-9d60-df6cd9f0af79"))
//	a.save("compilation.mp3", v2_version=3)
//	EOF
//
// The asserted bit rate (33, not the encoded 32) is what TagLib reports for
// this one-second file: it divides the Xing header's total stream size by
// the frame-count-derived length, which does not round to exactly 32 for
// such a short file (longer files report their encoded bit rate exactly).
func TestCompilationTags(t *testing.T) {
	tags := localReader().Tags(context.Background(), "p", "compilation.mp3")

	assert.Empty(t, tags.Error)
	assert.Equal(t, "Compilation Track", tags.Title)
	assert.Equal(t, "Various Artists", tags.Artist)
	assert.Equal(t, 33, tags.BitRateKbps)
	assert.Equal(t, 44100, tags.SampleRateHz)
	assert.Equal(t, 1, tags.Channels)
	assert.True(t, tags.Compilation)
	assert.Equal(t, "61b3a6aa-9b0d-4b45-8df6-45a0973d6ebc", tags.MusicBrainzTrackID)
	assert.Equal(t, "4acdbe8e-3ace-4fed-b745-85f5a2b0fdbc", tags.MusicBrainzAlbumID)
	assert.Equal(t, "10ed802e-1cdb-422a-9d60-df6cd9f0af79", tags.MusicBrainzArtistID)
}

func TestTagsErrors(t *testing.T) {
	r := localReader()
	assert.Equal(t, audiometadata.ErrorClassUnsupported, r.Tags(context.Background(), "p", "not-audio.txt").ErrorClass)
	assert.Equal(t, audiometadata.ErrorClassNotFound, r.Tags(context.Background(), "p", "missing.mp3").ErrorClass)
}

// TestTagsCorruptWearingAudioExtension covers the quickstart's corrupt-file
// case: junk bytes with an .mp3 extension. TagLib trusts the extension, so
// FileRef is NOT null and no error surfaces - but the file has no audio
// properties and no tags at all, which is how the reader recognizes it as
// unsupported instead of silently indexing an empty track.
func TestTagsCorruptWearingAudioExtension(t *testing.T) {
	tags := localReader().Tags(context.Background(), "p", "corrupt.mp3")

	assert.Equal(t, audiometadata.ErrorClassUnsupported, tags.ErrorClass)
	assert.NotEmpty(t, tags.Error)
	assert.Empty(t, tags.Title)
}

func TestPicture(t *testing.T) {
	cover, err := os.ReadFile("testdata/cover.jpg")
	if err != nil {
		t.Fatal(err)
	}
	r := localReader()

	whole := r.Picture(context.Background(), "p", "picture.mp3", 0, audiometadata.MaxPictureChunk)
	assert.Empty(t, whole.Error)
	assert.Equal(t, "image/jpeg", whole.MimeType)
	assert.Equal(t, int64(len(cover)), whole.TotalSize)
	assert.Equal(t, cover, whole.Data)

	part := r.Picture(context.Background(), "p", "picture.mp3", 10, 20)
	assert.Equal(t, cover[10:30], part.Data)

	past := r.Picture(context.Background(), "p", "picture.mp3", int64(len(cover)), 20)
	assert.Empty(t, past.Data)

	none := r.Picture(context.Background(), "p", "tagged.mp3", 0, 100)
	assert.Equal(t, audiometadata.ErrorClassNoPicture, none.ErrorClass)
}

func TestChunkIsCapped(t *testing.T) {
	data := make([]byte, audiometadata.MaxPictureChunk*2)
	assert.Len(t, chunk(data, 0, len(data)), audiometadata.MaxPictureChunk)
	assert.Empty(t, chunk(data, -1, 10))
}

// The replaygain.* fixtures are 0.2s of silence written by ffmpeg with
// -metadata "REPLAYGAIN_TRACK_GAIN=-7.20 dB" (opus: R128_TRACK_GAIN=-3123);
// the m4a tag is an iTunes freeform atom, as taggers write it (via mutagen).
func TestReplayGainTags(t *testing.T) {
	for file, want := range map[string]float64{
		"replaygain.mp3":  -7.2,
		"replaygain.flac": -7.2,
		"replaygain.m4a":  -7.2,
		"replaygain.opus": -3123.0/256 + 5,
	} {
		tags := localReader().Tags(context.Background(), "p", file)

		assert.Empty(t, tags.Error, file)
		if assert.NotNil(t, tags.ReplayGainDb, file) {
			assert.InDelta(t, want, *tags.ReplayGainDb, 0.001, file)
		}
	}

	assert.Nil(t, localReader().Tags(context.Background(), "p", "tagged.mp3").ReplayGainDb)
}
