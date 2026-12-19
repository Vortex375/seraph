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
	"encoding/json"
	"umbasa.net/seraph/music/musicapi"

	"umbasa.net/seraph/subsonic/params"
	"umbasa.net/seraph/subsonic/spec"
)

// subsonicHandler executes one Subsonic API method. The payload is encoded
// into [musicapi.MusicSubsonicResponse.Body] by the dispatcher; on a non-nil
// [spec.Error] the error is reported instead.
type subsonicHandler func(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error)

// subsonicHandlers is the dispatch table of registered Subsonic methods. It
// holds the static, provider-independent system methods; getOpenSubsonicExtensions
// and tokenInfo are answered by the api-gateway (see
// specs/001-subsonic-music-library). The browse handlers of
// library.go are methods on [MusicProvider] and are bound to the
// provider in buildSubsonicHandlers. Every other method - known but
// unregistered or completely unknown - reports as unsupported.
var subsonicHandlers = map[string]subsonicHandler{
	"ping":       subsonicPing,
	"getLicense": subsonicGetLicense,
	"getUser":    subsonicGetUser,
}

// buildSubsonicHandlers returns the full dispatch table for the provider m:
// the static system methods of subsonicHandlers plus the browse handlers of
// the browse and derived-view handlers, all bound to m. MusicProvider.New
// builds it once; a zero-value provider (the unit tests) gets one rebuilt on
// demand in dispatchSubsonic.
func buildSubsonicHandlers(m *MusicProvider) map[string]subsonicHandler {
	table := make(map[string]subsonicHandler, len(subsonicHandlers)+30)
	for method, handler := range subsonicHandlers {
		table[method] = handler
	}

	// Browse handlers: every track query goes through the caller's
	// freshly resolved Music Folders (access.go); malformed, unknown or not
	// visible ids report Subsonic error 70.
	table["getMusicFolders"] = m.subsonicGetMusicFolders
	table["getIndexes"] = m.subsonicGetIndexes
	table["getMusicDirectory"] = m.subsonicGetMusicDirectory
	table["getSong"] = m.subsonicGetSong
	// The Seraph extension method (contracts/subsonic-get-songs-by-path.md):
	// repeated path parameters resolve to visible songs, every other path is
	// omitted.
	table["getSongsByPath"] = m.subsonicGetSongsByPath
	table["search2"] = m.subsonicSearch2
	table["search3"] = m.subsonicSearch3

	// Derived-view handlers: per-request aggregations over the same
	// visibility rule (data-model.md "Derived views", research.md R5); the
	// info methods return only stored MusicBrainz data, and every list is
	// paged.
	table["getArtists"] = m.subsonicGetArtists
	table["getArtist"] = m.subsonicGetArtist
	table["getAlbum"] = m.subsonicGetAlbum
	table["getGenres"] = m.subsonicGetGenres
	table["getAlbumList"] = m.subsonicGetAlbumListV1
	table["getAlbumList2"] = m.subsonicGetAlbumListV2
	table["getRandomSongs"] = m.subsonicGetRandomSongs
	table["getSongsByGenre"] = m.subsonicGetSongsByGenre
	table["getArtistInfo"] = m.subsonicGetArtistInfo
	table["getArtistInfo2"] = m.subsonicGetArtistInfo2
	table["getAlbumInfo"] = m.subsonicGetAlbumInfo
	table["getAlbumInfo2"] = m.subsonicGetAlbumInfo2

	// Bookmark and play-queue handlers: per-user listening
	// state (data-model.md "Bookmark"/"PlayQueue"); ids pass the visibility
	// rule first and responses hide, but never delete, entries whose track
	// is a tombstone (FR-016).
	table["getBookmarks"] = m.subsonicGetBookmarks
	table["createBookmark"] = m.subsonicCreateBookmark
	table["deleteBookmark"] = m.subsonicDeleteBookmark
	table["getPlayQueue"] = m.subsonicGetPlayQueue
	table["savePlayQueue"] = m.subsonicSavePlayQueue

	// Annotation handlers: per-user stars/ratings/play counts
	// (data-model.md "Annotation") plus the process-local NowPlaying store
	// (data-model.md "NowPlaying (in memory)"). Every id passes the
	// visibility rule first - foreign, tombstoned or folder-less ids report
	// the plain error 70 - and a username parameter naming another user is
	// error 50.
	table["star"] = m.subsonicStar
	table["unstar"] = m.subsonicUnstar
	table["setRating"] = m.subsonicSetRating
	table["scrobble"] = m.subsonicScrobble
	table["getStarred"] = m.subsonicGetStarred
	table["getStarred2"] = m.subsonicGetStarred2
	table["getNowPlaying"] = m.subsonicGetNowPlaying

	// Playlist handlers: the caller's own Playlists
	// (data-model.md "Playlist"); playlists are never shared or public, a
	// username parameter naming another user is error 50, unknown or foreign
	// playlist ids are the plain error 70, and responses hide - but never
	// delete - entries whose track is a tombstone or not visible (FR-016).
	table["getPlaylists"] = m.subsonicGetPlaylists
	table["getPlaylist"] = m.subsonicGetPlaylist
	table["createPlaylist"] = m.subsonicCreatePlaylist
	table["updatePlaylist"] = m.subsonicUpdatePlaylist
	table["deletePlaylist"] = m.subsonicDeletePlaylist

	return table
}

// unsupportedSubsonic builds the response for methods Seraph does not
// implement (FR-014): error code 0 with the message
// "<method> is not supported by Seraph".
func unsupportedSubsonic(method string) *musicapi.MusicSubsonicResponse {
	return &musicapi.MusicSubsonicResponse{
		Error: &spec.Error{
			Code:    0,
			Message: method + " is not supported by Seraph",
		},
		Body: json.RawMessage("{}"),
	}
}

// dispatchSubsonic executes the Subsonic method, dispatching to the
// registered handler or reporting the method as unsupported. The dispatch
// table is the provider's, built in New from buildSubsonicHandlers.
func (m *MusicProvider) dispatchSubsonic(ctx context.Context, userId, client, method string, p params.Params) *musicapi.MusicSubsonicResponse {
	handler, ok := m.subsonicHandlers[method]
	if !ok {
		return unsupportedSubsonic(method)
	}

	payload, err := handler(ctx, userId, client, p)
	if err != nil {
		return &musicapi.MusicSubsonicResponse{
			Error: err,
			Body:  json.RawMessage("{}"),
		}
	}

	body, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		return &musicapi.MusicSubsonicResponse{
			Error: &spec.Error{
				Code:    0,
				Message: marshalErr.Error(),
			},
			Body: json.RawMessage("{}"),
		}
	}

	return &musicapi.MusicSubsonicResponse{
		Body: body,
	}
}

// subsonicPing answers the ping method with an empty payload; clients only
// check that the call succeeds.
func subsonicPing(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	return &spec.Response{}, nil
}

// subsonicGetLicense answers the getLicense method. Seraph licenses carry no
// expiry, so the license is always valid (contracts/subsonic-api.md).
func subsonicGetLicense(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	return &spec.Response{Licence: &spec.Licence{Valid: true}}, nil
}

// subsonicGetUser answers the getUser method for the authenticated caller
// only: the username parameter, if any, is ignored and the caller's record is
// returned. The roles are fixed per contracts/subsonic-api.md (R11): stream,
// download, playlist and coverArt are allowed; admin, settings, upload,
// podcast, share and jukebox are not.
func subsonicGetUser(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	return &spec.Response{User: &spec.User{
		Username:          userId,
		StreamRole:        true,
		DownloadRole:      true,
		PlaylistRole:      true,
		CoverArtRole:      true,
		AdminRole:         false,
		SettingsRole:      false,
		UploadRole:        false,
		PodcastRole:       false,
		ShareRole:         false,
		JukeboxRole:       false,
		ScrobblingEnabled: false,
	}}, nil
}

// The payloads of getLicense and getUser: the gateway copies a handler's
// payload into the envelope by field name, so a bare struct would be dropped.
type ()

// toParams converts the raw request parameter map into [params.Params] (a
// url.Values alias) for the Subsonic parameter helpers.
func toParams(raw map[string][]string) params.Params {
	return params.Params(raw)
}
