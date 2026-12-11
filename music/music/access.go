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
	"fmt"
	"path"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/spaces/spaces"
)

// This file ports gallery/gallery/query.go's access-control core to the
// music library: resolving the requesting user's Music Folders through
// Spaces fresh per request, translating between Space and physical paths,
// and building the Mongo filter for the visibility rule from
// specs/001-subsonic-music-library/data-model.md ("Derived views →
// Visibility rule"): a track is visible to a user if and only if it isn't
// deleted, has no tagError, and its (providerId, path) lies under one of
// the user's Music Folders, as freshly resolved through Spaces for this
// request.

// resolvedFolder is one of the requesting user's Music Folders, resolved
// to a physical prefix FOR THAT USER at query time.
//
// This is the only access-control mechanism the listing queries have: a
// folder that fails to resolve (Space deleted, access revoked since the
// folder was configured) simply is not in this slice and therefore
// contributes no tracks - there is no separate permission check, and no
// reverse physical-to-space index to keep in sync with one. Note that
// MusicFolder.PhysicalProviderId/PhysicalPath (the persisted resolution)
// must NOT be used here: they exist only to scope REMOVE's tombstone sweep.
type resolvedFolder struct {
	// folderId is the Music Folder's ObjectID hex - the id its Subsonic
	// directory ids (research.md R6) and getMusicFolders entries carry
	folderId string

	// physical location every matching Track is found under
	providerId string
	path       string // cleaned, no trailing slash except root "/"

	// SPACE coordinates to translate a physical match back to, so the API
	// can return a path the app can feed straight into stream/download
	spaceProviderId string
	spacePath       string // MusicFolder.Path, cleaned
}

// contains reports whether the physical (providerId, filePath) falls under
// this resolved folder, and if so, the remainder of filePath below the
// folder's physical root (the part to append to spacePath to translate it).
func (f resolvedFolder) contains(providerId string, filePath string) (rest string, ok bool) {
	if f.providerId != providerId {
		return "", false
	}
	if f.path == "/" {
		return filePath, true
	}
	if filePath == f.path {
		return "", true
	}
	if strings.HasPrefix(filePath, f.path+"/") {
		return strings.TrimPrefix(filePath, f.path), true
	}
	return "", false
}

// toSpacePath translates a physical path known to be under this folder (see
// contains) into the SPACE path the API returns.
func (f resolvedFolder) toSpacePath(rest string) string {
	return joinSpacePath(f.spacePath, rest)
}

// joinSpacePath joins a folder's Space-relative path with the remainder of
// a physical path below it, normalizing an empty result to "/".
func joinSpacePath(spacePath string, rest string) string {
	p := path.Join(spacePath, rest)
	if p == "" || p == "." {
		p = "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

// joinPhysicalPath joins a resolved Space's physical root (SpaceResolve-
// Response.Path) with a Music Folder's Space-relative Path into the
// physical path to query/match against, normalizing an empty join to "/"
// (same as gallery's helper of the same name).
func joinPhysicalPath(spaceRootPath string, folderPath string) string {
	p := path.Join(spaceRootPath, folderPath)
	if p == "" {
		p = "/"
	}
	return p
}

// resolveFoldersForUser resolves every Music Folder configured by userId,
// for userId, right now: unlike the ingestion prefix cache (which is shared
// across users and refreshed periodically for cheap event matching), this
// always issues a fresh SpaceResolveRequest per folder - it is the query's
// access-control check, so it must reflect the requesting user's CURRENT
// access, not a cached view that might still include a folder whose access
// was revoked moments ago. Folders that fail to resolve are dropped from
// the result, which IS the access-control decision: revoking a Space
// removes the folder from every listing immediately.
func (m *MusicProvider) resolveFoldersForUser(ctx context.Context, userId string) ([]resolvedFolder, error) {
	cur, err := m.db.Collection(musicFoldersCollection).Find(ctx, bson.M{"userId": userId})
	if err != nil {
		return nil, fmt.Errorf("while listing music folders for %s: %w", userId, err)
	}

	folders := make([]MusicFolder, 0)
	if err := cur.All(ctx, &folders); err != nil {
		return nil, fmt.Errorf("while listing music folders for %s: %w", userId, err)
	}

	return m.resolveMusicFolders(ctx, folders, m.resolveSpace), nil
}

// musicFoldersCollection is the Mongo collection holding the MusicFolder
// records resolveFoldersForUser queries.
const musicFoldersCollection = "musicFolders"

// resolveMusicFolders resolves the given folders and drops every one whose
// resolution fails or comes back empty - the drop IS the access-control
// decision, applied fresh for this user on this query: revoked access
// surfaces as an errored or empty SpaceResolveResponse, exactly like the
// ingestion side (refreshPrefixCache) and the ADD access check (checkAccess).
//
// The resolve function is a parameter so unit tests can drive the drop
// behavior at this seam without a NATS connection; production always passes
// (*MusicProvider).resolveSpace.
func (m *MusicProvider) resolveMusicFolders(ctx context.Context, folders []MusicFolder, resolve func(context.Context, spaces.SpaceResolveRequest) (spaces.SpaceResolveResponse, error)) []resolvedFolder {
	resolved := make([]resolvedFolder, 0, len(folders))
	for _, f := range folders {
		res, err := resolve(ctx, spacesResolveRequest(f))
		if err != nil {
			m.log.Warn("failed to resolve music folder for listing; excluding it from this query",
				"error", err, "userId", f.UserId, "spaceProviderId", f.SpaceProviderId, "path", f.Path)
			continue
		}
		// Revoked access surfaces here as an empty/errored resolve response:
		// resolution failing IS the access-control decision, applied fresh
		// for this user on this query.
		if res.Error != "" || res.ProviderId == "" {
			m.log.Debug("music folder does not resolve for listing; excluding it",
				"error", res.Error, "userId", f.UserId, "spaceProviderId", f.SpaceProviderId, "path", f.Path)
			continue
		}

		resolved = append(resolved, resolvedFolder{
			folderId:        f.Id.Hex(),
			providerId:      res.ProviderId,
			path:            joinPhysicalPath(res.Path, f.Path),
			spaceProviderId: f.SpaceProviderId,
			spacePath:       f.Path,
		})
	}

	return resolved
}

// resolveSpace issues a spaces.SpaceResolveRequest over NATS and decodes
// the reply; the single place this module talks to the spaces service, so
// every resolution call site differs only in what it does with the result.
func (m *MusicProvider) resolveSpace(ctx context.Context, req spaces.SpaceResolveRequest) (spaces.SpaceResolveResponse, error) {
	res := spaces.SpaceResolveResponse{}
	err := messaging.Request(ctx, m.nc, spaces.SpaceResolveTopic, messaging.Json(&req), messaging.Json(&res))
	return res, err
}

// spacesResolveRequest builds the SpaceResolveRequest for one Music Folder -
// the same (UserId, SpaceProviderId) pair every resolution call site sends,
// extracted so the request shape lives in one place (mirrors gallery's
// helper of the same name).
func spacesResolveRequest(f MusicFolder) spaces.SpaceResolveRequest {
	return spaces.SpaceResolveRequest{
		UserId:          f.UserId,
		SpaceProviderId: f.SpaceProviderId,
	}
}

// translate maps a physical (providerId, path) to the SPACE coordinates of
// the first resolved folder that contains it. Multiple configured folders
// could in principle overlap (e.g. a folder and a sub-folder both added);
// the first match in the user's own folder list wins, which is deterministic
// given a stable folder order and does not affect which tracks are returned,
// only which of several equally-valid space paths is shown for them.
func translate(folders []resolvedFolder, providerId string, filePath string) (spaceProviderId string, spacePath string, ok bool) {
	for _, f := range folders {
		if rest, matched := f.contains(providerId, filePath); matched {
			return f.spaceProviderId, f.toSpacePath(rest), true
		}
	}
	return "", "", false
}

// toPhysical is the inverse of translate: it maps SPACE coordinates to the
// physical (providerId, path) of the first resolved folder whose Space
// folder contains them. ok is false when no folder of the user does, which
// callers report exactly like a track that does not exist (Subsonic error
// 70), never like a permissions error, so foreign ids can't be probed.
func toPhysical(folders []resolvedFolder, spaceProviderId string, spacePath string) (providerId string, filePath string, ok bool) {
	if !strings.HasPrefix(spacePath, "/") {
		return "", "", false
	}
	spacePath = path.Clean(spacePath) // also resolves any ".." before the containment check
	for _, f := range folders {
		if f.spaceProviderId != spaceProviderId {
			continue
		}
		rest := ""
		switch {
		case f.spacePath == "/":
			rest = spacePath
		case spacePath == f.spacePath:
		case strings.HasPrefix(spacePath, f.spacePath+"/"):
			rest = strings.TrimPrefix(spacePath, f.spacePath)
		default:
			continue
		}
		return f.providerId, path.Join(f.path, rest), true
	}
	return "", "", false
}

// visibleTrackFilter builds the Mongo filter implementing the visibility
// rule for Tracks on behalf of userId: not deleted, no tagError, and
// (providerId, path) under one of the user's Music Folders as freshly
// resolved through Spaces for THIS request (see resolveFoldersForUser).
// Every browse/search handler combines this with its own ordering/paging
// filter; ids arriving in requests (song, album, artist, directory,
// playlist entry, cover art) are checked against the same rule before use.
//
// The user's resolved folders are folded into the filter itself, so a
// caller cannot forget the folder half of the rule. The pure composition
// lives in visibleTracksFilter; this method is the request-time entry point
// that resolves the caller's folders fresh.
func (m *MusicProvider) visibleTrackFilter(ctx context.Context, userId string) (bson.M, error) {
	folders, err := m.resolveFoldersForUser(ctx, userId)
	if err != nil {
		return nil, err
	}
	return visibleTracksFilter(folders), nil
}

// visibleTracksFilter composes the visibility rule into the Mongo filter
// over tracks for the given freshly-resolved folders. A user with no
// accessible folders gets a filter that matches nothing (an empty $in on
// providerId), making "nothing configured" and "all access just revoked"
// indistinguishable, as required.
func visibleTracksFilter(folders []resolvedFolder) bson.M {
	// One predicate per resolved folder: exact physical provider plus a
	// path range selecting everything strictly below the folder's physical
	// root. '/' is byte 0x2F and '0' is 0x30, with no printable string
	// character between them other than '/', so [root+"/", root+"0") is
	// exactly the set of strings starting with root+"/" - and the folder
	// root itself is excluded, since a folder is not one of its own files.
	// A folder resolved to the physical root "/" matches any path.
	predicates := make(bson.A, 0, len(folders))
	for _, f := range folders {
		if f.path == "/" {
			predicates = append(predicates, bson.M{"providerId": f.providerId})
			continue
		}
		predicates = append(predicates, bson.M{
			"providerId": f.providerId,
			"path":       bson.M{"$gte": f.path + "/", "$lt": f.path + "0"},
		})
	}
	if len(predicates) == 0 {
		// No accessible folders -> nothing is visible. An empty $in never
		// matches, which keeps this indistinguishable from any other
		// non-match downstream.
		predicates = append(predicates, bson.M{"providerId": bson.M{"$in": bson.A{}}})
	}

	return bson.M{
		"$and": bson.A{
			// Tombstoned tracks are never visible; "$ne": true also covers
			// documents predating the field (missing reads as null/false).
			bson.M{"deleted": bson.M{"$ne": true}},
			// Tracks that failed tag extraction stay invisible until they
			// are re-tagged; $in with nil also matches a missing/null field.
			bson.M{"tagError": bson.M{"$in": bson.A{"", nil}}},
			bson.M{"$or": predicates},
		},
	}
}
