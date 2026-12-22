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
	"cmp"
	"context"
	"errors"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"umbasa.net/seraph/subsonic/params"
	"umbasa.net/seraph/subsonic/spec"
	"umbasa.net/seraph/subsonic/specid"
)

// This file implements the folder-browsing Subsonic handlers
// (getMusicFolders, getIndexes, getMusicDirectory, getSong) and the shared
// request plumbing of the library handlers; albums, artists and lists are in
// albums.go, search in search.go. Every track query combines the visibility
// rule of access.go - the caller's Music Folders resolved fresh through
// Spaces for this request - with the handler's own ordering/paging filter;
// MusicFolder.PhysicalProviderId/PhysicalPath are never used here (they
// exist only to scope REMOVE's tombstone sweep).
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
// [musicapi.MusicSubsonicResponse.Body], and the api-gateway unmarshals the body into
// [spec.Response], so the json tags below are the wire contract.
type (

// getAlbumInfo2 answers under the same element as getAlbumInfo.
)

// annotationsCollection is the Mongo collection holding per-user Annotation
// records (data-model.md); the album-list types highest/frequent/recent/
// starred read it for their ordering and filtering.
const annotationsCollection = "annotations"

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

// Paging limits shared by the list and search endpoints: the protocol's
// defaults, and a hard cap so no request asks for the whole library.
const (
	defaultAlbumListSize = 10
	defaultSearchCount   = 20
	maxPageSize          = 500
)

// pageLimit reads a count parameter: absent or negative means def, and the
// result never exceeds maxPageSize. An explicit 0 stays 0 (the client does
// not want that group).
func pageLimit(p params.Params, key string, def int) int {
	n := p.GetOrInt(key, def)
	if n < 0 {
		n = def
	}
	return min(n, maxPageSize)
}

// pageOffset reads an offset parameter, never negative.
func pageOffset(p params.Params, key string) int {
	return max(p.GetOrInt(key, 0), 0)
}

// browseScope is what one library request may see: the caller's resolved
// folders (all of them, or only the one musicFolderId names) and the two
// forms of the visibility rule - over tracks, and over the album and artist
// views.
type browseScope struct {
	userId  string
	folders []resolvedFolder
	tracks  bson.M
	views   bson.M
}

func newBrowseScope(userId string, folders []resolvedFolder) *browseScope {
	return &browseScope{
		userId:  userId,
		folders: folders,
		tracks:  visibleTracksFilter(folders),
		views:   visibleViewsFilter(folders),
	}
}

// scopeOf resolves the caller's folders once for this request and applies
// the optional musicFolderId parameter shared by the list endpoints
// (contracts/subsonic-api.md, "Lists"): the id must be one of the caller's
// freshly resolved folders - unknown, foreign or revoked is a plain error 70,
// exactly like a folder that never existed.
func (m *MusicProvider) scopeOf(ctx context.Context, userId string, p params.Params) (*browseScope, *spec.Error) {
	folders, err := m.resolveFoldersForUser(ctx, userId)
	if err != nil {
		m.log.Error("while resolving the library scope", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}
	if musicFolderId := p.GetOr("musicFolderId", ""); musicFolderId != "" {
		folder, ok := folderByID(folders, musicFolderId)
		if !ok {
			return nil, subsonicNotFound()
		}
		folders = []resolvedFolder{folder}
	}
	return newBrowseScope(userId, folders), nil
}

// runAggregation runs one aggregation over the tracks collection, decoding
// every result document into out; the failure paths log server-side and
// report only the opaque internal error.
func (m *MusicProvider) runAggregation(ctx context.Context, what, userId string, pipeline bson.A, out any) *spec.Error {
	return m.runAggregationOn(ctx, tracksCollection, what, userId, pipeline, out)
}

func (m *MusicProvider) runAggregationOn(ctx context.Context, collection, what, userId string, pipeline bson.A, out any) *spec.Error {
	cur, err := m.db.Collection(collection).Aggregate(ctx, pipeline)
	if err != nil {
		m.log.Error(what, "error", err, "userId", userId)
		return subsonicInternal()
	}
	if err := cur.All(ctx, out); err != nil {
		m.log.Error(what+" (decode)", "error", err, "userId", userId)
		return subsonicInternal()
	}
	return nil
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
	if tr.CreatedAt > 0 {
		child.CreatedAt = time.UnixMilli(tr.CreatedAt)
	}
	if tr.AlbumId != "" {
		child.AlbumID = &tr.AlbumId
	}
	if tr.ArtistId != "" {
		child.ArtistID = &tr.ArtistId
	}
	// A track with embedded art shows its own; the others share the cover of
	// their album.
	switch {
	case tr.HasPicture:
		child.CoverID = &id
	case tr.AlbumId != "":
		child.CoverID = &tr.AlbumId
	}

	return child, true
}

// subsonicGetMusicFolders answers getMusicFolders with the caller's Music
// Folders, keyed by their ObjectID hex (research.md R6). Folders whose Space
// access no longer resolves are absent, exactly like the tracks under them:
// revoking access removes the folder from the listing immediately.
func (m *MusicProvider) subsonicGetMusicFolders(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	folders, _, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while listing music folders", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	list := make([]*spec.MusicFolder, 0, len(folders))
	for _, f := range folders {
		list = append(list, &spec.MusicFolder{ID: f.folderId, Name: f.spacePath})
	}

	return &spec.Response{MusicFolders: &spec.MusicFolders{List: list}}, nil
}

// ignoredArticles are the leading words getIndexes tells clients to skip
// when filing names.
const ignoredArticles = "The El La Los Las Le Les"

// childDirectoryNames lists the names of the immediate subdirectories of
// physDir that hold visible tracks somewhere below. It skip-scans the
// {providerId, dir, ...} index: one indexed lookup per child, jumping past
// each child's whole subtree, so the cost follows the number of children and
// never the size of the subtree. physDir is already known to lie under one of
// the caller's folders.
func (m *MusicProvider) childDirectoryNames(ctx context.Context, providerId, physDir string) ([]string, error) {
	from, to := physDir+"/", physDir+"0"
	if physDir == "/" {
		from, to = "/", "0"
	}
	opts := options.FindOne().SetSort(bson.M{"dir": 1}).SetProjection(bson.M{"dir": 1})

	var names []string
	cursor := from
	for {
		filter := bson.M{
			"providerId": providerId,
			"dir":        bson.M{"$gte": cursor, "$lt": to},
			"deleted":    bson.M{"$ne": true},
			"tagError":   bson.M{"$in": bson.A{"", nil}},
		}
		var found struct {
			Dir string `bson:"dir"`
		}
		err := m.db.Collection(tracksCollection).FindOne(ctx, filter, opts).Decode(&found)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return names, nil
		}
		if err != nil {
			return nil, err
		}

		seg, rest, _ := strings.Cut(strings.TrimPrefix(found.Dir, from), "/")
		if seg != "" && (len(names) == 0 || names[len(names)-1] != seg) {
			names = append(names, seg)
		}
		if rest == "" && !strings.Contains(strings.TrimPrefix(found.Dir, from), "/") {
			// found the child directory itself: look for what sorts after it
			cursor = found.Dir + "\x00"
		} else {
			// found something below the child: skip the rest of its subtree
			cursor = from + seg + "0"
		}
	}
}

// compareFold orders strings ignoring case, falling back to byte order so the
// result is stable for names differing only in case.
func compareFold(a, b string) int {
	return cmp.Or(strings.Compare(strings.ToLower(a), strings.ToLower(b)), strings.Compare(a, b))
}

// subsonicGetIndexes answers getIndexes: the top-level directories of the
// caller's Music Folders (all of them, or the one musicFolderId names),
// filed under letter indexes. Folder-mode clients browse from here down with
// getMusicDirectory.
func (m *MusicProvider) subsonicGetIndexes(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	scope, serr := m.scopeOf(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}

	var entries []*spec.Artist
	for _, f := range scope.folders {
		names, err := m.childDirectoryNames(ctx, f.providerId, f.path)
		if err != nil {
			m.log.Error("while building folder indexes", "error", err, "userId", userId)
			return nil, subsonicInternal()
		}
		for _, name := range names {
			id, ok := encodeDirectoryID(f.folderId, name)
			if !ok {
				continue
			}
			entries = append(entries, &spec.Artist{ID: &id, Name: name})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	// The newest track marks the library's last change; clients use it to
	// skip re-reading an unchanged index.
	var newest struct {
		CreatedAt int64 `bson:"createdAt"`
	}
	err := m.db.Collection(tracksCollection).FindOne(ctx, scope.tracks,
		options.FindOne().SetSort(bson.M{"createdAt": -1}).SetProjection(bson.M{"createdAt": 1})).Decode(&newest)
	if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
		m.log.Error("while reading the library change time", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	return &spec.Response{Indexes: &spec.Indexes{
		LastModified:    newest.CreatedAt,
		IgnoredArticles: ignoredArticles,
		Index:           artistIndexes(entries),
	}}, nil
}

// subsonicGetMusicDirectory answers getMusicDirectory for one directory id:
// the id must decode to a (musicFolderId, relPath) pair whose folder is one
// of the caller's freshly resolved folders and whose relPath is clean and
// relative - anything else is a plain error 70. The children are the
// subdirectories and the DIRECT tracks of that directory (never everything
// below), both derived from visible tracks only; a directory without visible
// tracks does not appear among its parent's children, and an empty folder's
// root stays a valid, childless directory (R6).
func (m *MusicProvider) subsonicGetMusicDirectory(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	raw, err := p.Get("id")
	if err != nil {
		return nil, subsonicMissingParam("id")
	}
	folderId, relPath, ok := parseDirectoryID(raw)
	if !ok {
		// A getMusicFolders id opens that folder's root, as clients that
		// browse folder-first expect.
		if _, err := bson.ObjectIDFromHex(raw); err != nil {
			return nil, subsonicNotFound()
		}
		folderId, relPath = raw, ""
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

	names, err := m.childDirectoryNames(ctx, folder.providerId, physDir)
	if err != nil {
		m.log.Error("while listing subdirectories", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	cur, err := m.db.Collection(tracksCollection).Find(ctx,
		andFilter(filter, bson.M{"providerId": folder.providerId, "dir": physDir}),
		options.Find())
	if err != nil {
		m.log.Error("while listing directory contents", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}
	var direct []Track
	if err := cur.All(ctx, &direct); err != nil {
		m.log.Error("while decoding directory contents", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	// Listed by file name, ignoring case. All direct tracks share one dir, so
	// ordering by path orders by file name.
	slices.SortFunc(names, compareFold)
	slices.SortFunc(direct, func(a, b Track) int { return compareFold(a.Path, b.Path) })

	children := make([]*spec.TrackChild, 0, len(names)+len(direct))
	for _, name := range names {
		childRel := name
		if relPath != "" {
			childRel = relPath + "/" + name
		}
		childID, ok := encodeDirectoryID(folderId, childRel)
		if !ok {
			return nil, subsonicInternal()
		}
		parent := dirID
		children = append(children, &spec.TrackChild{
			ID:       &childID,
			ParentID: &parent,
			Title:    name,
			IsDir:    true,
		})
	}
	songs := make([]*spec.TrackChild, 0, len(direct))
	for _, tr := range direct {
		if child, ok := trackChildOf(folders, tr); ok {
			songs = append(songs, child)
		}
	}
	m.decorateSongs(ctx, userId, songs)
	children = append(children, songs...)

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

	return &spec.Response{Directory: dir}, nil
}

// subsonicGetSong answers getSong for one song id: a 24-hex ObjectID that
// names a track visible to the caller. The response carries the tag fields,
// the Space path (never the physical one) and the directory id of the parent
// directory; anything malformed, unknown or invisible is a plain error 70.
func (m *MusicProvider) subsonicGetSong(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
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
	m.decorateSongs(ctx, userId, []*spec.TrackChild{child})

	return &spec.Response{Track: child}, nil
}

// maxSongsByPaths is the number of path values one getSongsByPath request
// may carry (contracts/subsonic-get-songs-by-path.md).
const maxSongsByPaths = 5000

// subsonicGetSongsByPath answers the Seraph extension method
// getSongsByPath (contracts/subsonic-get-songs-by-path.md): the requested
// space paths - the same "<spaceProviderId>/<path in space>" strings
// TrackChild.path returns - resolve to the songs of the caller's library.
// One entry comes back per distinct requested path that is a visible song
// under one of the caller's freshly resolved Music Folders; a path that is
// malformed, unknown, foreign, tombstoned or outside the caller's folders is
// simply omitted, and the omission never distinguishes those cases. Order is
// unspecified; no path at all is error 10, more than 5000 paths is error 0
// "too many paths", and a request without matches is an empty list, not an
// error.
func (m *MusicProvider) subsonicGetSongsByPath(ctx context.Context, userId, client string, p params.Params) (*spec.Response, *spec.Error) {
	paths := p.GetOrList("path", nil)
	if len(paths) == 0 {
		return nil, subsonicMissingParam("path")
	}
	if len(paths) > maxSongsByPaths {
		return nil, &spec.Error{Code: 0, Message: "too many paths"}
	}

	folders, _, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while matching songs by path", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}

	// Each requested path splits at its first "/" into the space provider id
	// and the "/"-prefixed Space path; toPhysical maps that to the physical
	// coordinates of the first folder that contains it, dropping every miss -
	// a malformed, unknown or foreign path drops exactly like an invisible
	// track.
	pairs := make(bson.A, 0, len(paths))
	for _, raw := range paths {
		spaceProviderId, spacePath, ok := strings.Cut(raw, "/")
		if !ok || spaceProviderId == "" || spacePath == "" {
			continue
		}
		providerId, filePath, ok := toPhysical(folders, spaceProviderId, "/"+spacePath)
		if !ok {
			continue
		}
		pairs = append(pairs, bson.M{"providerId": providerId, "path": filePath})
	}

	scope := newBrowseScope(userId, folders)
	list := make([]*spec.TrackChild, 0, len(pairs))
	if len(pairs) > 0 {
		// One query: the requested (providerId, path) pairs composed with the
		// visibility rule, so a track that exists but is not visible matches
		// nothing and is indistinguishable from one that does not.
		var tracks []Track
		cur, err := m.db.Collection(tracksCollection).Find(ctx, andFilter(scope.tracks, bson.M{"$or": pairs}))
		if err != nil {
			m.log.Error("while matching songs by path", "error", err, "userId", userId)
			return nil, subsonicInternal()
		}
		if err := cur.All(ctx, &tracks); err != nil {
			m.log.Error("while decoding songs by path", "error", err, "userId", userId)
			return nil, subsonicInternal()
		}

		// Clients match entries by path, and duplicate requested paths yield
		// one entry: dedupe by the rendered Space path.
		seen := make(map[string]bool, len(tracks))
		for _, child := range m.songChildren(ctx, scope, tracks) {
			if !seen[child.Path] {
				seen[child.Path] = true
				list = append(list, child)
			}
		}
	}

	return &spec.Response{SongsByPath: &spec.SongsByPath{List: list}}, nil
}
