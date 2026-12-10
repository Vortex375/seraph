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
	"encoding/json"

	"umbasa.net/seraph/subsonic/params"
	"umbasa.net/seraph/subsonic/spec"
)

// subsonicHandler executes one Subsonic API method. The payload is encoded
// into [MusicSubsonicResponse.Body] by the dispatcher; on a non-nil
// [spec.Error] the error is reported instead.
type subsonicHandler func(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error)

// subsonicHandlers is the dispatch table of registered Subsonic methods. Only
// the system-level methods supported by Seraph are registered here;
// getOpenSubsonicExtensions and tokenInfo are answered by the api-gateway
// (see specs/001-subsonic-music-library, tasks T021/T023). Every other method
// - known but unregistered or completely unknown - reports as unsupported.
var subsonicHandlers = map[string]subsonicHandler{
	"ping":       subsonicPing,
	"getLicense": subsonicGetLicense,
	"getUser":    subsonicGetUser,
}

// unsupportedSubsonic builds the response for methods Seraph does not
// implement (FR-014): error code 0 with the message
// "<method> is not supported by Seraph".
func unsupportedSubsonic(method string) *MusicSubsonicResponse {
	return &MusicSubsonicResponse{
		Error: &spec.Error{
			Code:    0,
			Message: method + " is not supported by Seraph",
		},
		Body: json.RawMessage("{}"),
	}
}

// dispatchSubsonic executes the Subsonic method, dispatching to the
// registered handler or reporting the method as unsupported.
func dispatchSubsonic(ctx context.Context, userId, client, method string, p params.Params) *MusicSubsonicResponse {
	handler, ok := subsonicHandlers[method]
	if !ok {
		return unsupportedSubsonic(method)
	}

	payload, err := handler(ctx, userId, client, p)
	if err != nil {
		return &MusicSubsonicResponse{
			Error: err,
			Body:  json.RawMessage("{}"),
		}
	}

	body, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		return &MusicSubsonicResponse{
			Error: &spec.Error{
				Code:    0,
				Message: marshalErr.Error(),
			},
			Body: json.RawMessage("{}"),
		}
	}

	return &MusicSubsonicResponse{
		Body: body,
	}
}

// subsonicPing answers the ping method with an empty payload; clients only
// check that the call succeeds.
func subsonicPing(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	return struct{}{}, nil
}

// subsonicGetLicense answers the getLicense method. Seraph licenses carry no
// expiry, so the license is always valid (contracts/subsonic-api.md).
func subsonicGetLicense(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	return spec.Licence{Valid: true}, nil
}

// subsonicGetUser answers the getUser method for the authenticated caller
// only: the username parameter, if any, is ignored and the caller's record is
// returned. The roles are fixed per contracts/subsonic-api.md (R11): stream,
// download, playlist and coverArt are allowed; admin, settings, upload,
// podcast, share and jukebox are not.
func subsonicGetUser(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	return spec.User{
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
	}, nil
}

// toParams converts the raw request parameter map into [params.Params] (a
// url.Values alias) for the Subsonic parameter helpers.
func toParams(raw map[string][]string) params.Params {
	return params.Params(raw)
}
