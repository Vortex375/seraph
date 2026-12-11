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
	"go.mongodb.org/mongo-driver/v2/bson"
	"umbasa.net/seraph/entities"
)

// Prototype object for creating [MusicFolder]
type MusicFolderPrototype struct {
	entities.Prototype

	Id                 entities.Definable[bson.ObjectID] `bson:"_id"`
	UserId             entities.Definable[string]        `bson:"userId" json:"userId"`
	SpaceProviderId    entities.Definable[string]        `bson:"spaceProviderId" json:"spaceProviderId"`
	Path               entities.Definable[string]        `bson:"path" json:"path"`
	PhysicalProviderId entities.Definable[string]        `bson:"physicalProviderId"`
	PhysicalPath       entities.Definable[string]        `bson:"physicalPath"`
	BackfillDone       entities.Definable[bool]          `bson:"backfillDone"`
	BackfillCursor     entities.Definable[string]        `bson:"backfillCursor"`
	RescanRunning      entities.Definable[bool]          `bson:"rescanRunning"`
	CreatedAt          entities.Definable[int64]         `bson:"createdAt" json:"createdAt"`
}

// Entity representing a Music Folder: a user's chosen folder whose audio
// files appear in the Subsonic music library.
//
// Like GallerySourceFolder, Music Folders are stored in Space terms -
// (SpaceProviderId, Path) - exactly as the user picked them, and belong to a
// user, not to a device: one user's folders are never visible to another.
// (userId, spaceProviderId, path) is unique; a folder nested inside another
// of the same user's folders is allowed, and listings de-duplicate by track
// id, since both resolve to the same physical tracks.
type MusicFolder struct {
	// internal Id of the MusicFolder entity; also the Subsonic music folder id
	Id bson.ObjectID `bson:"_id" json:"id"`

	// user id of the owner of this Music Folder
	UserId string `bson:"userId" json:"userId"`

	// the space provider id, as picked by the user
	SpaceProviderId string `bson:"spaceProviderId" json:"spaceProviderId"`

	// the path within the space, normalized, as picked by the user
	Path string `bson:"path" json:"path"`

	// PhysicalProviderId/PhysicalPath hold the last resolved physical prefix
	// of this folder - the (providerId, path) Spaces resolution returned for
	// it - kept in step as resolutions happen. Used only to scope REMOVE's
	// tombstone sweep, never for access control: access is always re-resolved
	// fresh through Spaces per request.
	PhysicalProviderId string `bson:"physicalProviderId" json:"-"`
	PhysicalPath       string `bson:"physicalPath" json:"-"`

	// BackfillDone is true once the file index backfill for this folder has
	// run to completion - i.e. every existing file has been ingested.
	BackfillDone bool `bson:"backfillDone" json:"-"`

	// BackfillCursor is the resume point of an interrupted backfill, so a
	// restart continues from roughly where it left off rather than rescanning
	// the whole folder from the beginning.
	BackfillCursor string `bson:"backfillCursor" json:"-"`

	// RescanRunning is true while a provider re-scan is in progress; it is
	// what SUBSONIC folder listing reports as "rescan running" feedback.
	RescanRunning bool `bson:"rescanRunning" json:"rescanRunning"`

	// CreatedAt is the creation time in milliseconds since the Unix epoch.
	CreatedAt int64 `bson:"createdAt" json:"createdAt"`
}

// Prototype object for creating [Track]
type TrackPrototype struct {
	entities.Prototype

	Id           entities.Definable[bson.ObjectID] `bson:"_id"`
	ProviderId   entities.Definable[string]        `bson:"providerId" json:"providerId"`
	Path         entities.Definable[string]        `bson:"path" json:"path"`
	Dir          entities.Definable[string]        `bson:"dir" json:"dir"`
	Size         entities.Definable[int64]         `bson:"size" json:"size"`
	ModTime      entities.Definable[int64]         `bson:"modTime" json:"modTime"`
	Mime         entities.Definable[string]        `bson:"mime" json:"mime"`
	Suffix       entities.Definable[string]        `bson:"suffix" json:"suffix"`
	Title        entities.Definable[string]        `bson:"title" json:"title"`
	Artist       entities.Definable[string]        `bson:"artist" json:"artist"`
	Album        entities.Definable[string]        `bson:"album" json:"album"`
	AlbumArtist  entities.Definable[string]        `bson:"albumArtist" json:"albumArtist"`
	Genre        entities.Definable[string]        `bson:"genre" json:"genre"`
	Year         entities.Definable[int]           `bson:"year" json:"year"`
	Track        entities.Definable[int]           `bson:"track" json:"track"`
	Disc         entities.Definable[int]           `bson:"disc" json:"disc"`
	DurationMs   entities.Definable[int64]         `bson:"durationMs" json:"durationMs"`
	BitRateKbps  entities.Definable[int]           `bson:"bitRateKbps" json:"bitRateKbps"`
	SampleRateHz entities.Definable[int]           `bson:"sampleRateHz" json:"sampleRateHz"`
	Channels     entities.Definable[int]           `bson:"channels" json:"channels"`
	Compilation  entities.Definable[bool]          `bson:"compilation" json:"compilation"`
	MbTrackId    entities.Definable[string]        `bson:"mbTrackId" json:"mbTrackId"`
	MbAlbumId    entities.Definable[string]        `bson:"mbAlbumId" json:"mbAlbumId"`
	MbArtistId   entities.Definable[string]        `bson:"mbArtistId" json:"mbArtistId"`
	HasPicture   entities.Definable[bool]          `bson:"hasPicture" json:"hasPicture"`
	AlbumId      entities.Definable[string]        `bson:"albumId" json:"albumId"`
	ArtistId     entities.Definable[string]        `bson:"artistId" json:"artistId"`
	Fingerprint  entities.Definable[string]        `bson:"fingerprint" json:"-"`
	SearchTokens entities.Definable[[]string]      `bson:"searchTokens" json:"-"`
	CreatedAt    entities.Definable[int64]         `bson:"createdAt" json:"createdAt"`
	TagVersion   entities.Definable[int]           `bson:"tagVersion" json:"-"`
	TagError     entities.Definable[string]        `bson:"tagError" json:"-"`
	Deleted      entities.Definable[bool]          `bson:"deleted" json:"-"`
	DeletedAt    entities.Definable[int64]         `bson:"deletedAt" json:"-"`
}

// Entity representing a single audio Track: one audio file, stored once per
// physical file whatever the number of users.
//
// The Id is the stable Subsonic song id and survives moves of the physical
// file: a file that reappears with the same Fingerprint revives the existing
// Track at its new path rather than creating a new one. (ProviderId, Path)
// is unique while the track is not deleted.
type Track struct {
	// internal Id of the Track entity; the stable Subsonic song id
	Id bson.ObjectID `bson:"_id" json:"id"`

	// ProviderId/Path are the physical location of the audio file
	ProviderId string `bson:"providerId" json:"providerId"`
	Path       string `bson:"path" json:"path"`

	// Dir is the parent directory of Path, for folder browsing
	Dir string `bson:"dir" json:"dir"`

	// Size in bytes, ModTime in milliseconds since the Unix epoch
	Size    int64 `bson:"size" json:"size"`
	ModTime int64 `bson:"modTime" json:"modTime"`

	// Mime type and file name suffix (without the dot)
	Mime   string `bson:"mime" json:"mime"`
	Suffix string `bson:"suffix" json:"suffix"`

	// Tag fields; Title falls back to the file name, Artist/Album to ""
	// (displayed as Unknown).
	Title        string `bson:"title" json:"title"`
	Artist       string `bson:"artist" json:"artist"`
	Album        string `bson:"album" json:"album"`
	AlbumArtist  string `bson:"albumArtist" json:"albumArtist"`
	Genre        string `bson:"genre" json:"genre"`
	Year         int    `bson:"year" json:"year"`
	Track        int    `bson:"track" json:"track"`
	Disc         int    `bson:"disc" json:"disc"`
	DurationMs   int64  `bson:"durationMs" json:"durationMs"`
	BitRateKbps  int    `bson:"bitRateKbps" json:"bitRateKbps"`
	SampleRateHz int    `bson:"sampleRateHz" json:"sampleRateHz"`
	Channels     int    `bson:"channels" json:"channels"`
	Compilation  bool   `bson:"compilation" json:"compilation"`

	// Optional MusicBrainz ids
	MbTrackId  string `bson:"mbTrackId" json:"mbTrackId"`
	MbAlbumId  string `bson:"mbAlbumId" json:"mbAlbumId"`
	MbArtistId string `bson:"mbArtistId" json:"mbArtistId"`

	// HasPicture is true when the file carries embedded cover art
	HasPicture bool `bson:"hasPicture" json:"hasPicture"`

	// AlbumId is "al-" + hex(sha1(key + "\x00" + norm(album)))[:20];
	// ArtistId is "ar-" + hex(sha1(key))[:20], where key is the normalized
	// album artist, falling back to the artist, and "Various Artists" for
	// compilations (see artistKey). The ids are derived from tags, so
	// re-indexing recomputes them.
	AlbumId  string `bson:"albumId" json:"albumId"`
	ArtistId string `bson:"artistId" json:"artistId"`

	// Fingerprint is hex(sha1(size, norm(title), norm(artist), norm(album),
	// disc, track, durationMs/1000)); it matches a file across moves so the
	// tombstone/revive logic can link old and new locations.
	Fingerprint string `bson:"fingerprint" json:"-"`

	// SearchTokens are the normalized words of title, artist, album and
	// album artist that search matches by prefix (multikey-indexed).
	SearchTokens []string `bson:"searchTokens" json:"-"`

	// CreatedAt is the time the track was first indexed, in milliseconds
	// since the Unix epoch (getAlbumList?type=newest).
	CreatedAt int64 `bson:"createdAt" json:"createdAt"`

	// TagVersion is the extraction version that produced the current tags; a
	// sweep re-tags tracks below the current version.
	TagVersion int `bson:"tagVersion" json:"-"`

	// TagError is set when audio-metadata could not read the file; such
	// tracks are hidden from every listing.
	TagError string `bson:"tagError" json:"-"`

	// Deleted marks the track as a tombstone; DeletedAt is the time of the
	// deletion in milliseconds since the Unix epoch. Tombstones are purged
	// after 7 days and hidden from every listing in the meantime.
	Deleted   bool  `bson:"deleted" json:"-"`
	DeletedAt int64 `bson:"deletedAt" json:"-"`
}

// Prototype object for creating [CoverImage]
type CoverImagePrototype struct {
	entities.Prototype

	Id         entities.Definable[bson.ObjectID] `bson:"_id"`
	ProviderId entities.Definable[string]        `bson:"providerId" json:"providerId"`
	Dir        entities.Definable[string]        `bson:"dir" json:"dir"`
	Path       entities.Definable[string]        `bson:"path" json:"path"`
}

// Entity representing a Cover Image: a folder image
// (cover|folder|front.(jpg|jpeg|png|webp), case-insensitive) found next to
// tracks. (ProviderId, Dir) is unique: one image per directory, the first in
// name order. An album's cover is the first embedded picture among its
// tracks, else the cover image of the directory holding its first track.
type CoverImage struct {
	// internal Id of the CoverImage entity
	Id bson.ObjectID `bson:"_id" json:"id"`

	// ProviderId/Dir are the physical directory the image lives in
	ProviderId string `bson:"providerId" json:"providerId"`
	Dir        string `bson:"dir" json:"dir"`

	// Path is the image file
	Path string `bson:"path" json:"path"`
}

// Prototype object for creating [Annotation]
type AnnotationPrototype struct {
	entities.Prototype

	Id           entities.Definable[bson.ObjectID] `bson:"_id"`
	UserId       entities.Definable[string]        `bson:"userId" json:"userId"`
	ItemId       entities.Definable[string]        `bson:"itemId" json:"itemId"`
	StarredAt    entities.Definable[int64]         `bson:"starredAt" json:"starredAt"`
	Rating       entities.Definable[int]           `bson:"rating" json:"rating"`
	PlayCount    entities.Definable[int]           `bson:"playCount" json:"playCount"`
	LastPlayedAt entities.Definable[int64]         `bson:"lastPlayedAt" json:"lastPlayedAt"`
}

// Entity representing a per-user Annotation on a music item: stars, ratings
// and play counts. (UserId, ItemId) is unique. Album and artist ids are
// derived from tags, so annotations survive re-indexing as long as the tags
// do.
type Annotation struct {
	// internal Id of the Annotation entity
	Id bson.ObjectID `bson:"_id" json:"id"`

	// user id of the owner of this annotation
	UserId string `bson:"userId" json:"userId"`

	// ItemId is the annotated item: a track ObjectID hex, an "al-..." album
	// id or an "ar-..." artist id
	ItemId string `bson:"itemId" json:"itemId"`

	// StarredAt is the time the track was starred, in milliseconds since the
	// Unix epoch; nil means not starred.
	StarredAt *int64 `bson:"starredAt,omitempty" json:"starredAt"`

	// Rating is 0-5; 0 means unrated
	Rating int `bson:"rating" json:"rating"`

	// PlayCount is incremented by scrobble with submission=true
	PlayCount int `bson:"playCount" json:"playCount"`

	// LastPlayedAt is the time of the last play, in milliseconds since the
	// Unix epoch
	LastPlayedAt int64 `bson:"lastPlayedAt" json:"lastPlayedAt"`
}

// Prototype object for creating [Playlist]
type PlaylistPrototype struct {
	entities.Prototype

	Id        entities.Definable[bson.ObjectID] `bson:"_id"`
	UserId    entities.Definable[string]        `bson:"userId" json:"userId"`
	Name      entities.Definable[string]        `bson:"name" json:"name"`
	Comment   entities.Definable[string]        `bson:"comment" json:"comment"`
	TrackIds  entities.Definable[[]string]      `bson:"trackIds" json:"trackIds"`
	CreatedAt entities.Definable[int64]         `bson:"createdAt" json:"createdAt"`
	ChangedAt entities.Definable[int64]         `bson:"changedAt" json:"changedAt"`
}

// Entity representing a user's Playlist. Playlists are never public (sharing
// is out of scope).
//
// Entries whose track is a tombstone, purged, or not visible to the user are
// left out of responses but kept in TrackIds; they come back if the track is
// revived or access returns. updatePlaylist indexes refer to the stored
// list.
type Playlist struct {
	// internal Id of the Playlist entity; the Subsonic playlist id
	Id bson.ObjectID `bson:"_id" json:"id"`

	// user id of the owner of this playlist
	UserId string `bson:"userId" json:"userId"`

	// Name is required and non-empty
	Name    string `bson:"name" json:"name"`
	Comment string `bson:"comment" json:"comment"`

	// TrackIds is the ordered list of track ObjectID hexes; duplicates are
	// allowed
	TrackIds []string `bson:"trackIds" json:"trackIds"`

	// CreatedAt/ChangedAt in milliseconds since the Unix epoch
	CreatedAt int64 `bson:"createdAt" json:"createdAt"`
	ChangedAt int64 `bson:"changedAt" json:"changedAt"`
}

// Prototype object for creating [Bookmark]
type BookmarkPrototype struct {
	entities.Prototype

	Id         entities.Definable[bson.ObjectID] `bson:"_id"`
	UserId     entities.Definable[string]        `bson:"userId" json:"userId"`
	TrackId    entities.Definable[string]        `bson:"trackId" json:"trackId"`
	PositionMs entities.Definable[int64]         `bson:"positionMs" json:"positionMs"`
	Comment    entities.Definable[string]        `bson:"comment" json:"comment"`
	CreatedAt  entities.Definable[int64]         `bson:"createdAt" json:"createdAt"`
	ChangedAt  entities.Definable[int64]         `bson:"changedAt" json:"changedAt"`
}

// Entity representing a per-user Bookmark: a position inside a track.
// (UserId, TrackId) is unique.
type Bookmark struct {
	// internal Id of the Bookmark entity
	Id bson.ObjectID `bson:"_id" json:"id"`

	// user id of the owner of this bookmark
	UserId string `bson:"userId" json:"userId"`

	// TrackId is the track ObjectID hex this bookmark points into
	TrackId string `bson:"trackId" json:"trackId"`

	// PositionMs is the bookmarked position within the track in milliseconds
	PositionMs int64 `bson:"positionMs" json:"positionMs"`

	// Comment is an optional user note
	Comment string `bson:"comment" json:"comment"`

	// CreatedAt/ChangedAt in milliseconds since the Unix epoch
	CreatedAt int64 `bson:"createdAt" json:"createdAt"`
	ChangedAt int64 `bson:"changedAt" json:"changedAt"`
}

// Prototype object for creating [PlayQueue]
type PlayQueuePrototype struct {
	entities.Prototype

	Id         entities.Definable[bson.ObjectID] `bson:"_id"`
	UserId     entities.Definable[string]        `bson:"userId" json:"userId"`
	TrackIds   entities.Definable[[]string]      `bson:"trackIds" json:"trackIds"`
	CurrentId  entities.Definable[string]        `bson:"currentId" json:"currentId"`
	PositionMs entities.Definable[int64]         `bson:"positionMs" json:"positionMs"`
	ChangedAt  entities.Definable[int64]         `bson:"changedAt" json:"changedAt"`
	ChangedBy  entities.Definable[string]        `bson:"changedBy" json:"changedBy"`
}

// Entity representing a user's Play Queue: the queue saved across sessions.
// UserId is unique: one queue per user.
type PlayQueue struct {
	// internal Id of the PlayQueue entity
	Id bson.ObjectID `bson:"_id" json:"id"`

	// user id of the owner of this play queue; unique
	UserId string `bson:"userId" json:"userId"`

	// TrackIds is the ordered list of track ObjectID hexes in the queue
	TrackIds []string `bson:"trackIds" json:"trackIds"`

	// CurrentId is the track ObjectID hex of the currently playing track
	CurrentId string `bson:"currentId" json:"currentId"`

	// PositionMs is the playback position within CurrentId in milliseconds
	PositionMs int64 `bson:"positionMs" json:"positionMs"`

	// ChangedAt in milliseconds since the Unix epoch
	ChangedAt int64 `bson:"changedAt" json:"changedAt"`

	// ChangedBy is the client name that last changed the queue
	ChangedBy string `bson:"changedBy" json:"changedBy"`
}
