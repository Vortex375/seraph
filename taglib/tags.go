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

package taglib

import (
	"math"
	"strconv"
	"strings"
)

// Tags are an audio file's basic tags, audio properties and length. Empty
// strings and zeros mean "not set".
type Tags struct {
	Title        string
	Artist       string
	Album        string
	AlbumArtist  string
	Genre        string
	Year         int
	TrackNumber  int
	DiscNumber   int
	DurationMs   int64
	BitRateKbps  int
	SampleRateHz int
	Channels     int
	Compilation  bool
	// ReplayGainDB is the track's ReplayGain (the album's when it has no track
	// gain); nil when the file carries neither.
	ReplayGainDB        *float64
	MusicBrainzTrackID  string
	MusicBrainzAlbumID  string
	MusicBrainzArtistID string
}

// ReadTags reads ref's tags. ref must not be null (see FileRef.IsNull).
// Every by-value wrapper result is freed here, so the caller only owns ref.
func ReadTags(ref FileRef) Tags {
	tag := ref.Tag() // owned by the file
	tags := Tags{
		Title:  utf8(tag.Title()),
		Artist: utf8(tag.Artist()),
		Album:  utf8(tag.Album()),
		Genre:  utf8(tag.Genre()),
		Year:   int(tag.Year()),

		TrackNumber: int(tag.Track()),
	}

	props := ref.Properties()
	defer DeletePropertyMap(props)
	tags.AlbumArtist = property(props, "ALBUMARTIST")
	tags.DiscNumber = leadingNumber(property(props, "DISCNUMBER"))
	tags.Compilation = isCompilation(firstProperty(props, "TCMP", "COMPILATION", "CPIL", "cpil"))
	tags.MusicBrainzTrackID = firstProperty(props, "MUSICBRAINZ_TRACKID", "MUSICBRAINZ_RELEASETRACKID")
	tags.MusicBrainzAlbumID = firstProperty(props, "MUSICBRAINZ_ALBUMID", "MUSICBRAINZ_RELEASEID")
	tags.MusicBrainzArtistID = firstProperty(props, "MUSICBRAINZ_ARTISTID", "MUSICBRAINZ_RELEASEARTISTID")

	tags.ReplayGainDB = replayGain(func(key string) string { return property(props, key) })

	// owned by the file; null for a file type without audio properties
	if audio := ref.AudioProperties(); audio.Swigcptr() != 0 {
		tags.DurationMs = int64(audio.LengthInMilliseconds())
		// TagLib 2.x AudioProperties::bitrate() reports kb/s (verified against
		// TagLib 2.3.2; the brief's bits/s figure describes TagLib 1.x).
		tags.BitRateKbps = audio.Bitrate()
		tags.SampleRateHz = audio.SampleRate()
		tags.Channels = audio.Channels()
	}
	return tags
}

// utf8 converts and frees s.
func utf8(s String) string {
	defer DeleteString(s)
	return s.ToCString(true)
}

// property returns the first value of key, "" when unset.
func property(props PropertyMap, key string) string {
	k := NewString(key)
	defer DeleteString(k)
	values := props.Value(k)
	defer DeleteStringList(values)
	// List<String> is not wrapped; join and take the first value
	sep := NewString("\n")
	defer DeleteString(sep)
	first, _, _ := strings.Cut(utf8(values.ToString(sep)), "\n")
	return first
}

// firstProperty returns the first non-empty value among keys; "" when all
// are unset.
func firstProperty(props PropertyMap, keys ...string) string {
	for _, key := range keys {
		if v := property(props, key); v != "" {
			return v
		}
	}
	return ""
}

// isCompilation parses the TCMP / COMPILATION / cpil values: "1" or "true"
// (case-insensitive) is true, everything else false.
func isCompilation(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true":
		return true
	default:
		return false
	}
}

// replayGain reads the gain in dB from the ReplayGain tags ("-7.20 dB"), or
// from Opus's R128 tags: Q7.8 integers against -23 LUFS, which is 5 dB below
// ReplayGain's reference level.
func replayGain(property func(key string) string) *float64 {
	for _, key := range []string{"REPLAYGAIN_TRACK_GAIN", "REPLAYGAIN_ALBUM_GAIN"} {
		v := strings.TrimSpace(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(property(key))), "db"))
		if db, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(db) && !math.IsInf(db, 0) {
			return &db
		}
	}
	for _, key := range []string{"R128_TRACK_GAIN", "R128_ALBUM_GAIN"} {
		if q, err := strconv.Atoi(strings.TrimSpace(property(key))); err == nil {
			db := float64(q)/256 + 5
			return &db
		}
	}
	return nil
}

// leadingNumber parses "2" and "2/3" (disc 2 of 3) alike; 0 when not numeric.
func leadingNumber(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(strings.SplitN(s, "/", 2)[0]))
	return n
}
