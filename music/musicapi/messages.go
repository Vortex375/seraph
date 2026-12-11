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

package musicapi

import (
	"encoding/json"

	"umbasa.net/seraph/subsonic/spec"
)

// MusicFolderCrudTopic is the NATS request/reply subject for
// [MusicFolderCrudRequest] / [MusicFolderCrudResponse], as defined by
// specs/001-subsonic-music-library/contracts/music-nats.md. JSON over core
// NATS via messaging.Request (trace context propagated), consumed with a
// queue group named after the topic, as gallery does for
// seraph.gallery.sourcefolder.crud.
const MusicFolderCrudTopic = "seraph.music.folder.crud"

// Operations understood by [MusicFolderCrudRequest].
const (
	// MusicFolderOperationList returns the user's complete set of music
	// folders.
	MusicFolderOperationList = "LIST"
	// MusicFolderOperationAdd checks Space access (spaces resolve) and
	// starts a backfill; nothing changes when access is denied (Forbidden).
	MusicFolderOperationAdd = "ADD"
	// MusicFolderOperationRemove deletes the folder record only; it
	// contacts no other service and changes no file.
	MusicFolderOperationRemove = "REMOVE"
	// MusicFolderOperationRescan triggers a rescan of an already-configured
	// folder; it refuses with [MusicFolderErrorClassBusy] while a rescan of
	// that folder runs.
	MusicFolderOperationRescan = "RESCAN"
)

// Error classes reported by [MusicFolderCrudResponse.ErrorClass]. An empty
// string means no error.
const (
	MusicFolderErrorClassNotFound  = "NotFound"
	MusicFolderErrorClassForbidden = "Forbidden"
	MusicFolderErrorClassInvalid   = "Invalid"
	MusicFolderErrorClassBusy      = "Busy"
)

// Scan states reported by [MusicFolderInfo.ScanState].
const (
	// MusicScanStateIdle is a folder with backfill/rescan not running.
	MusicScanStateIdle = "idle"
	// MusicScanStateBackfilling means the folder's initial backfill is
	// running.
	MusicScanStateBackfilling = "backfilling"
	// MusicScanStateRescanning means a rescan of the folder is running.
	MusicScanStateRescanning = "rescanning"
)

// MusicFolderInfo is a music folder as reported in a
// [MusicFolderCrudResponse]: a Space location the user has added as a music
// folder, plus its scan metadata.
type MusicFolderInfo struct {
	Id              string `json:"id"`
	SpaceProviderId string `json:"spaceProviderId"`
	Path            string `json:"path"`

	// TrackCount is the number of tracks indexed for the folder.
	TrackCount int64 `json:"trackCount"`

	// ScanState is one of the MusicScanState* constants.
	ScanState string `json:"scanState"`
}

// MusicFolderRef is the folder reference carried by a
// [MusicFolderCrudRequest]: the Space location identifying the folder. Id is
// used by REMOVE and RESCAN only; SpaceProviderId and Path by ADD only.
type MusicFolderRef struct {
	Id              string `json:"id"`
	SpaceProviderId string `json:"spaceProviderId"`
	Path            string `json:"path"`
}

// MusicFolderCrudRequest lists, adds, removes or rescans the requesting
// user's music folders.
//
// UserId is always required and always applied: the service never serves or
// modifies another user's folders. The gateway takes it from the
// authenticated session and never from client input, exactly like gallery's
// GallerySourceFolderCrudRequest.
type MusicFolderCrudRequest struct {
	UserId    string         `json:"userId"`
	Operation string         `json:"operation"`
	Folder    MusicFolderRef `json:"folder"`
}

// MusicFolderCrudResponse carries the outcome of a
// [MusicFolderCrudRequest]. Error is a human-readable message (empty on
// success) and ErrorClass one of the MusicFolderErrorClass* constants (empty
// on success). LIST returns the user's complete set, ADD returns the added
// (or already present) folder and REMOVE returns the removed folder.
type MusicFolderCrudResponse struct {
	Error      string            `json:"error"`
	ErrorClass string            `json:"errorClass"`
	Folders    []MusicFolderInfo `json:"folders"`
}

// MusicSubsonicTopic is the NATS request/reply subject for
// [MusicSubsonicRequest] / [MusicSubsonicResponse], as defined by
// specs/001-subsonic-music-library/contracts/music-nats.md. One request per
// Subsonic call, except the byte endpoints.
const MusicSubsonicTopic = "seraph.music.subsonic"

// MusicSubsonicRequest is one Subsonic API call (minus the byte endpoints),
// forwarded by the gateway to the music service.
//
// UserId is always required: the gateway takes it from the authenticated
// session and never from client input. Client is the Subsonic client
// identifier (e.g. "DSub"), used for the client's protocol version and
// feature set.
type MusicSubsonicRequest struct {
	UserId string `json:"userId"`
	Client string `json:"client"`
	Method string `json:"method"`

	// Params is the raw multi-valued query/form map (the JSON-equivalent of
	// url.Values), minus the auth parameters, which the gateway strips.
	Params map[string][]string `json:"params"`
}

// MusicSubsonicResponse is the outcome of a [MusicSubsonicRequest].
//
// Error is a subsonic/spec.Error ({code, message}) or null. Body is the
// method's payload: the subsonic-response fields other than the envelope,
// e.g. {"album": {…}}, marshalled with the shared subsonic/spec structs so
// both sides agree on the shape. The gateway wraps Body in the envelope and
// encodes it as XML or JSON. It is kept as raw JSON because its type depends
// on Method; messages.go does not hard-code any single method's payload.
type MusicSubsonicResponse struct {
	Error *spec.Error     `json:"error"`
	Body  json.RawMessage `json:"body"`
}

// MusicResolveTopic is the NATS request/reply subject for
// [MusicResolveRequest] / [MusicResolveResponse], as defined by
// specs/001-subsonic-music-library/contracts/music-nats.md. Used by stream,
// download and getCoverArt before serving bytes.
const MusicResolveTopic = "seraph.music.resolve"

// Purposes understood by [MusicResolveRequest].
const (
	// MusicResolvePurposeAudio resolves the audio file backing a song.
	MusicResolvePurposeAudio = "audio"
	// MusicResolvePurposeCover resolves the cover art for an item.
	MusicResolvePurposeCover = "cover"
)

// Kinds reported by [MusicResolveResponse.Kind].
const (
	// MusicResolveKindFile is a real file at (ProviderId, Path): for
	// purpose "audio" the audio file, for "cover" either the audio file with
	// embedded art or the folder image.
	MusicResolveKindFile = "file"
	// MusicResolveKindNone means the item has no cover art.
	MusicResolveKindNone = "none"
)

// MusicResolveRequest asks the music service to resolve an item to the
// physical file the gateway should serve.
//
// UserId is always required and is the access-control input: the access
// check is the visibility rule in data-model.md. The gateway takes it from
// the authenticated session and never from client input.
type MusicResolveRequest struct {
	UserId string `json:"userId"`

	// Id is the song, album or artist id.
	Id string `json:"id"`

	// Purpose is one of the MusicResolvePurpose* constants.
	Purpose string `json:"purpose"`
}

// MusicResolveResponse is the outcome of a [MusicResolveRequest]. Error is a
// subsonic/spec.Error ({code, message}) or null.
type MusicResolveResponse struct {
	Error *spec.Error `json:"error"`

	// ProviderId and Path are the physical location to read.
	ProviderId string `json:"providerId"`
	Path       string `json:"path"`

	// Kind is one of the MusicResolveKind* constants.
	Kind string `json:"kind"`

	Mime string `json:"mime"`
	Size int64  `json:"size"`

	// ModTime is the file's modification time in Unix milliseconds, as the
	// Subsonic API expects for modTime. Zero for kind "none".
	ModTime int64 `json:"modTime"`
}
