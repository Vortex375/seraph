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
	"path"
	"regexp"
	"sort"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"umbasa.net/seraph/subsonic/params"
	"umbasa.net/seraph/subsonic/spec"
	"umbasa.net/seraph/subsonic/specid"
)

// This file implements the Subsonic browse/search handlers (tasks.md T038):
// getMusicFolders, getIndexes, getMusicDirectory, getSong, search2 and
// search3. Every track query combines the visibility rule of access.go -
// the caller's Music Folders resolved fresh through Spaces for this request -
// with the handler's own ordering/paging filter; MusicFolder.PhysicalProviderId/
// PhysicalPath are never used here (they exist only to scope REMOVE's
// tombstone sweep).
//
// Directory ids follow research.md R6 and contracts/subsonic-api.md ("Id
// formats"): d:<base64url(musicFolderId + "/" + relPath)>, the Music Folder
// root encoding only the folder's ObjectID hex. Every incoming id is
// validated against the caller's freshly resolved folders; anything that is
// malformed, unknown or not visible reports the plain Subsonic error 70, so
// foreign ids cannot be probed and not-found is never distinguished from
// not-visible.

// subsonicNotFound is the plain "not found or not visible" error used for
// every id that is malformed, unknown or outside the caller's visible library
// (contracts/subsonic-api.md, "Error codes used": 70, never 40/50).
func subsonicNotFound() *spec.Error {
	return &spec.Error{Code: 70, Message: "the requested data was not found"}
}

// subsonicMissingParam is the error for a required parameter that is absent.
func subsonicMissingParam(name string) *spec.Error {
	return &spec.Error{Code: 10, Message: "required parameter is missing: " + name}
}

// subsonicInternal is the generic internal error: code 0, with a message
// that reveals nothing about the internals (contracts/subsonic-api.md).
func subsonicInternal() *spec.Error {
	return &spec.Error{Code: 0, Message: "internal error"}
}

// Payloads the handlers return: the dispatcher marshals them straight into
// [MusicSubsonicResponse.Body], and the api-gateway unmarshals the body into
// [spec.Response], so the json tags below are the wire contract.
type (
	musicFoldersPayload struct {
		MusicFolders *spec.MusicFolders `json:"musicFolders"`
	}
	indexesPayload struct {
		Indexes *spec.Indexes `json:"indexes"`
	}
	directoryPayload struct {
		Directory *spec.Directory `json:"directory"`
	}
	songPayload struct {
		Song *spec.TrackChild `json:"song"`
	}
	searchTwoPayload struct {
		SearchResultTwo *spec.SearchResultTwo `json:"searchResult2,omitempty"`
	}
	searchThreePayload struct {
		SearchResultThree *spec.SearchResultThree `json:"searchResult3,omitempty"`
	}
)

// visibleBrowse resolves the caller's Music Folders once for this request -
// exactly the composition [MusicProvider.visibleTrackFilter] applies - and
// returns both the folders (for translating physical matches back to Space
// coordinates and validating directory ids) and the visibility filter to
// combine with the handler's own ordering/paging filter.
func (m *MusicProvider) visibleBrowse(ctx context.Context, userId string) ([]resolvedFolder, bson.M, error) {
	folders, err := m.resolveFoldersForUser(ctx, userId)
	if err != nil {
		return nil, nil, err
	}
	return folders, visibleTracksFilter(folders), nil
}

// andFilter appends further predicates to a visibility filter's $and, so a
// handler's own condition can never drop the visibility rule.
func andFilter(base bson.M, preds ...bson.M) bson.M {
	and, _ := base["$and"].(bson.A)
	for _, pred := range preds {
		and = append(and, pred)
	}
	return bson.M{"$and": and}
}

// Directory id encode/decode helpers (research.md R6).

// parseDirectoryID parses and validates a raw directory id: it must decode
// to a (musicFolderId, relPath) pair with a clean, relative, non-escaping
// relPath. A leading "/" on the decoded relPath is tolerated and stripped -
// the id grammar (musicFolderId + "/" + relPath) admits relPaths written
// with or without one, and the two spellings name the same directory.
// Anything else is reported like a missing id (error 70).
func parseDirectoryID(raw string) (folderId string, relPath string, ok bool) {
	id, err := specid.New(raw)
	if err != nil || !id.IsDirectory() {
		return "", "", false
	}

	folderId, err = id.FolderID()
	if err != nil {
		return "", "", false
	}

	relPath, err = id.RelPath()
	if err != nil {
		return "", "", false
	}

	relPath = strings.TrimPrefix(relPath, "/")

	if !validFolderRelPath(relPath) {
		return "", "", false
	}

	return folderId, relPath, true
}

// validFolderRelPath guards a decoded relPath against the paths an id can
// be forged with: it must be relative and clean - no leading "/", no "..",
// no empty or trailing segments.
func validFolderRelPath(relPath string) bool {
	if relPath == "" {
		return true
	}
	if strings.HasPrefix(relPath, "/") {
		return false
	}
	return path.Clean("/"+relPath) == "/"+relPath
}

// encodeDirectoryID builds the canonical id string for a folder-relative
// path; an empty relPath yields the Music Folder's own root id.
func encodeDirectoryID(folderId string, relPath string) (string, bool) {
	id, err := specid.NewDirectoryID(folderId, relPath)
	if err != nil {
		return "", false
	}
	return id.String(), true
}

// parentRelPath returns the parent of a validated folder-relative path: the
// part before the last segment, or "" - the folder root - for a top-level
// directory.
func parentRelPath(relPath string) string {
	if idx := strings.LastIndex(relPath, "/"); idx >= 0 {
		return relPath[:idx]
	}
	return ""
}

// folderByID finds one of the caller's resolved folders by its ObjectID hex;
// a foreign or revoked folder id simply is not found, reported like any
// other unknown id.
func folderByID(folders []resolvedFolder, folderId string) (resolvedFolder, bool) {
	for _, f := range folders {
		if f.folderId == folderId {
			return f, true
		}
	}
	return resolvedFolder{}, false
}

// relPathOf maps a physical path known to lie under this folder to the
// path relative to the folder's root ("" for the folder root itself).
func (f resolvedFolder) relPathOf(physicalPath string) (string, bool) {
	rest, ok := f.contains(f.providerId, physicalPath)
	if !ok {
		return "", false
	}
	return strings.TrimPrefix(rest, "/"), true
}

// physicalDir maps a validated folder-relative path back to the physical
// directory it names under this folder.
func (f resolvedFolder) physicalDir(relPath string) (string, bool) {
	if relPath == "" {
		return f.path, true
	}
	if !validFolderRelPath(relPath) {
		return "", false
	}
	return path.Join(f.path, relPath), true
}

// folderContaining finds the first of the caller's resolved folders that
// contains a physical path, with the path relative to that folder.
func folderContaining(folders []resolvedFolder, providerId string, physicalPath string) (resolvedFolder, string, bool) {
	for _, f := range folders {
		if rel, ok := f.relPathOf(physicalPath); ok {
			return f, rel, true
		}
	}
	return resolvedFolder{}, "", false
}

// directorySubtreeFilter adds the predicate selecting every Track whose
// physical dir is physDir itself or lies below it, composed onto the
// visibility filter with andFilter so the visibility rule can never be
// dropped. The prefix range [physDir+"/", physDir+"0") selects exactly the
// strings starting with physDir+"/" ('/' is 0x2F and '0' is 0x30, with no
// printable character between them but '/'), combined with $or against the
// equality on physDir itself - an exact selection, so near-miss siblings
// whose names sort just above physDir ("!x", "1rock") cannot leak into the
// listing. A folder resolved to the physical root "/" matches any path of
// its provider.
func directorySubtreeFilter(base bson.M, providerId string, physDir string) bson.M {
	if physDir == "/" {
		return andFilter(base, bson.M{"providerId": providerId})
	}
	return andFilter(base, bson.M{
		"providerId": providerId,
		"$or": bson.A{
			bson.M{"dir": physDir},
			bson.M{"dir": bson.M{"$gte": physDir + "/", "$lt": physDir + "0"}},
		},
	})
}

// trackChildOf builds the Subsonic child for a visible Track. The path is
// the SPACE path "<spaceProviderId>/<path in space>" (contracts/subsonic-api.md,
// "Id formats") - never the physical one - and parent is the directory id
// of the track's parent directory within its Music Folder. ok is false when
// the track lies under none of the caller's folders, which callers report
// exactly like a missing track (error 70).
func trackChildOf(folders []resolvedFolder, tr Track) (*spec.TrackChild, bool) {
	spaceProviderId, spacePath, ok := translate(folders, tr.ProviderId, tr.Path)
	if !ok {
		return nil, false
	}

	folder, relDir, ok := folderContaining(folders, tr.ProviderId, tr.Dir)
	if !ok {
		return nil, false
	}
	parentID, ok := encodeDirectoryID(folder.folderId, relDir)
	if !ok {
		return nil, false
	}

	id := tr.Id.Hex()
	child := &spec.TrackChild{
		ID:            &id,
		Album:         tr.Album,
		Artist:        tr.Artist,
		BitRate:       tr.BitRateKbps,
		ContentType:   tr.Mime,
		Duration:      int(tr.DurationMs / 1000),
		Genre:         tr.Genre,
		ParentID:      &parentID,
		Path:          spaceProviderId + spacePath,
		Size:          int(tr.Size),
		Suffix:        tr.Suffix,
		Title:         tr.Title,
		TrackNumber:   tr.Track,
		DiscNumber:    tr.Disc,
		Type:          spec.TypeMusic,
		MediaType:     spec.MediaTypeSong,
		Year:          tr.Year,
		MusicBrainzID: tr.MbTrackId,
	}
	if tr.AlbumId != "" {
		child.AlbumID = &tr.AlbumId
	}
	if tr.ArtistId != "" {
		child.ArtistID = &tr.ArtistId
	}

	return child, true
}

// subsonicGetMusicFolders answers getMusicFolders with the caller's Music
// Folders, keyed by their ObjectID hex (research.md R6). Folders whose Space
// access no longer resolves are absent, exactly like the tracks under them:
// revoking access removes the folder from the listing immediately.
func (m *MusicProvider) subsonicGetMusicFolders(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	folders, _, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while listing music folders", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	list := make([]*spec.MusicFolder, 0, len(folders))
	for _, f := range folders {
		list = append(list, &spec.MusicFolder{ID: f.folderId, Name: f.spacePath})
	}

	return &musicFoldersPayload{MusicFolders: &spec.MusicFolders{List: list}}, nil
}

// subsonicGetIndexes answers getIndexes with the typed indexes payload for
// the optional musicFolderId parameter. The artist/album grouping the
// payload will carry belongs to T041/T045; for US1 the element exists and
// the musicFolderId, when given, is validated against the caller's folders
// like any other id (unknown or foreign: plain error 70).
func (m *MusicProvider) subsonicGetIndexes(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	folders, _, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while building folder indexes", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	if musicFolderId := p.GetOr("musicFolderId", ""); musicFolderId != "" {
		if _, ok := folderByID(folders, musicFolderId); !ok {
			// Unknown, foreign or revoked - indistinguishable, per contract.
			return nil, subsonicNotFound()
		}
	}

	return &indexesPayload{Indexes: &spec.Indexes{}}, nil
}

// subsonicGetMusicDirectory answers getMusicDirectory for one directory id:
// the id must decode to a (musicFolderId, relPath) pair whose folder is one
// of the caller's freshly resolved folders and whose relPath is clean and
// relative - anything else is a plain error 70. The children are the
// subdirectories and the DIRECT tracks of that directory (never everything
// below), both derived from visible tracks only; a directory without visible
// tracks does not appear among its parent's children, and an empty folder's
// root stays a valid, childless directory (R6).
func (m *MusicProvider) subsonicGetMusicDirectory(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	raw, err := p.Get("id")
	if err != nil {
		return nil, subsonicMissingParam("id")
	}
	folderId, relPath, ok := parseDirectoryID(raw)
	if !ok {
		return nil, subsonicNotFound()
	}

	folders, filter, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while browsing directory", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}
	folder, ok := folderByID(folders, folderId)
	if !ok {
		// Unknown, foreign or revoked: exactly like a directory that never
		// existed - the id must not be probeable.
		return nil, subsonicNotFound()
	}
	physDir, ok := folder.physicalDir(relPath)
	if !ok {
		return nil, subsonicNotFound()
	}

	// The directory reports the id AS RECEIVED: ids are opaque to clients,
	// and both relPath spellings (with and without the leading "/") are
	// accepted, so echoing keeps round-trips exact.
	dirID := raw

	// Everything under this physical directory: the tracks directly in it
	// and the tracks below it (which only contribute subdirectories).
	// directorySubtreeFilter selects that set exactly, index-backed on
	// (providerId, dir); the Go-side partition below double-checks the
	// containment before a track is listed.
	subFilter := directorySubtreeFilter(filter, folder.providerId, physDir)
	cur, err := m.db.Collection(tracksCollection).Find(ctx, subFilter, options.Find().SetSort(bson.M{"_id": 1}))
	if err != nil {
		m.log.Error("while listing directory contents", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}
	var tracks []Track
	if err := cur.All(ctx, &tracks); err != nil {
		m.log.Error("while decoding directory contents", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	subPrefix := physDir + "/"
	if physDir == "/" {
		subPrefix = "/"
	}
	var direct []Track
	names := make(map[string]bool)
	for _, tr := range tracks {
		switch {
		case tr.Dir == physDir:
			direct = append(direct, tr)
		case tr.Dir != physDir && strings.HasPrefix(tr.Dir, subPrefix):
			if seg, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(tr.Dir, physDir), "/"), "/"); seg != "" {
				names[seg] = true
			}
		}
	}

	children := make([]*spec.TrackChild, 0, len(names)+len(direct))
	segNames := make([]string, 0, len(names))
	for seg := range names {
		segNames = append(segNames, seg)
	}
	sort.Strings(segNames)
	for _, seg := range segNames {
		childRel := seg
		if relPath != "" {
			childRel = relPath + "/" + seg
		}
		childID, ok := encodeDirectoryID(folderId, childRel)
		if !ok {
			return nil, subsonicInternal()
		}
		parent := dirID
		children = append(children, &spec.TrackChild{
			ID:       &childID,
			ParentID: &parent,
			Title:    seg,
			IsDir:    true,
		})
	}
	for _, tr := range direct {
		if child, ok := trackChildOf(folders, tr); ok {
			children = append(children, child)
		}
	}

	dir := &spec.Directory{ID: &dirID, Name: path.Base(physDir), Children: children}
	if relPath != "" {
		// The parent's directory id: everything above the last segment, or
		// the folder root for a top-level directory.
		parentID, ok := encodeDirectoryID(folderId, parentRelPath(relPath))
		if !ok {
			return nil, subsonicInternal()
		}
		dir.ParentID = &parentID
	} else {
		dir.Name = path.Base(folder.spacePath)
	}

	return &directoryPayload{Directory: dir}, nil
}

// subsonicGetSong answers getSong for one song id: a 24-hex ObjectID that
// names a track visible to the caller. The response carries the tag fields,
// the Space path (never the physical one) and the directory id of the parent
// directory; anything malformed, unknown or invisible is a plain error 70.
func (m *MusicProvider) subsonicGetSong(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	raw, err := p.Get("id")
	if err != nil {
		return nil, subsonicMissingParam("id")
	}
	id, err := specid.New(raw)
	if err != nil || id.Type != specid.ObjectID {
		return nil, subsonicNotFound()
	}
	oid, err := bson.ObjectIDFromHex(id.Value)
	if err != nil {
		return nil, subsonicNotFound()
	}

	folders, filter, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while getting song", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	// The visibility filter and the _id lookup compose into a single query:
	// a track that exists but is not visible is indistinguishable from one
	// that does not exist.
	filter = andFilter(filter, bson.M{"_id": oid})

	var tr Track
	if err := m.db.Collection(tracksCollection).FindOne(ctx, filter).Decode(&tr); err != nil {
		return nil, subsonicNotFound()
	}

	child, ok := trackChildOf(folders, tr)
	if !ok {
		return nil, subsonicNotFound()
	}

	return &songPayload{Song: child}, nil
}

// subsonicSearch2 answers search2 with song results only in this story
// (artist/album results come in US3): the query matches against the
// normalized Track.search field, songOffset/songCount page the results, and
// an empty query lists all visible tracks paged - the full-sync behavior
// clients expect.
func (m *MusicProvider) subsonicSearch2(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	children, err := m.searchTracks(ctx, userId, p)
	if err != nil {
		return nil, err
	}
	return &searchTwoPayload{SearchResultTwo: &spec.SearchResultTwo{Tracks: children}}, nil
}

// subsonicSearch3 answers search3 like search2, under the searchResult3
// response element.
func (m *MusicProvider) subsonicSearch3(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	children, err := m.searchTracks(ctx, userId, p)
	if err != nil {
		return nil, err
	}
	return &searchThreePayload{SearchResultThree: &spec.SearchResultThree{Tracks: children}}, nil
}

// searchTracks is the shared search2/search3 core: the visibility filter
// plus the query term (a case-insensitive substring match on the normalized
// Track.search field), paged by songOffset/songCount and ordered stably by
// the track id so paging is consistent across pages. An omitted or zero
// songCount pages fully, honoring songOffset (contracts/subsonic-api.md,
// "Search"). Each Track is one document, so overlapping nested Music Folders
// can never list a track twice.
func (m *MusicProvider) searchTracks(ctx context.Context, userId string, p params.Params) ([]*spec.TrackChild, *spec.Error) {
	query := p.GetOr("query", "")
	count := p.GetOrInt("songCount", 0)
	offset := p.GetOrInt("songOffset", 0)
	if count < 0 {
		count = 0
	}
	if offset < 0 {
		offset = 0
	}

	folders, filter, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while searching", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}
	if query != "" {
		// Track.search is stored lower-cased; the term is matched as a
		// literal (QuoteMeta) substring of it.
		filter = andFilter(filter, bson.M{
			"search": bson.M{"$regex": regexp.QuoteMeta(strings.ToLower(query))},
		})
	}

	findOpts := options.Find().SetSort(bson.M{"_id": 1})
	if offset > 0 {
		findOpts.SetSkip(int64(offset))
	}
	if count > 0 {
		findOpts.SetLimit(int64(count))
	}

	cur, err := m.db.Collection(tracksCollection).Find(ctx, filter, findOpts)
	if err != nil {
		m.log.Error("while searching", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}
	var tracks []Track
	if err := cur.All(ctx, &tracks); err != nil {
		m.log.Error("while decoding search results", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	children := make([]*spec.TrackChild, 0, len(tracks))
	for _, tr := range tracks {
		child, ok := trackChildOf(folders, tr)
		if !ok {
			// Unreachable in principle: the visibility filter only admits
			// tracks under the caller's folders. Skip rather than leak.
			continue
		}
		children = append(children, child)
	}

	return children, nil
}
