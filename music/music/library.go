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
	"errors"
	"path"
	"regexp"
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

	// T045 payload elements; the json tags are the wire contract the
	// api-gateway decodes out of MusicSubsonicResponse.Body into
	// [spec.Response].
	artistsPayload struct {
		Artists *spec.Artists `json:"artists,omitempty"`
	}
	artistPayload struct {
		Artist *spec.Artist `json:"artist,omitempty"`
	}
	albumPayload struct {
		Album *spec.Album `json:"album,omitempty"`
	}
	albumListPayload struct {
		Albums *spec.Albums `json:"albumList,omitempty"`
	}
	albumListTwoPayload struct {
		AlbumsTwo *spec.Albums `json:"albumList2,omitempty"`
	}
	genresPayload struct {
		Genres *spec.Genres `json:"genres,omitempty"`
	}
	randomSongsPayload struct {
		RandomTracks *spec.RandomTracks `json:"randomSongs,omitempty"`
	}
	songsByGenrePayload struct {
		TracksByGenre *spec.TracksByGenre `json:"songsByGenre,omitempty"`
	}
	artistInfoPayload struct {
		ArtistInfo *spec.ArtistInfo `json:"artistInfo,omitempty"`
	}
	artistInfoTwoPayload struct {
		ArtistInfo *spec.ArtistInfo `json:"artistInfo2,omitempty"`
	}
	albumInfoPayload struct {
		AlbumInfo *spec.AlbumInfo `json:"albumInfo,omitempty"`
	}
	albumInfoTwoPayload struct {
		AlbumInfo *spec.AlbumInfo `json:"albumInfo2,omitempty"`
	}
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

// subsonicSearch2 answers search2 with song, artist and album results:
// the query matches against the normalized Track.search field, the three
// groups page independently (songOffset/songCount, artistOffset/artistCount,
// albumOffset/albumCount), and an empty query lists everything paged - the
// full-sync behavior clients expect. The SearchResultTwo elements carry the
// legacy shapes of the spec package: artists as directory-like entries,
// albums as child-like entries keyed by their album id.
func (m *MusicProvider) subsonicSearch2(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	groups, err := m.searchResults(ctx, userId, p)
	if err != nil {
		return nil, err
	}

	result := &spec.SearchResultTwo{Tracks: groups.tracks}
	for _, a := range groups.artists {
		result.Artists = append(result.Artists, &spec.Directory{ID: a.ID, Name: a.Name})
	}
	for _, al := range groups.albums {
		result.Albums = append(result.Albums, &spec.TrackChild{
			ID:     al.ID,
			Artist: al.Artist,
			Album:  libraryAlbumDisplayName(al),
			Title:  libraryAlbumDisplayName(al),
		})
	}
	return &searchTwoPayload{SearchResultTwo: result}, nil
}

// subsonicSearch3 answers search3 like search2, under the searchResult3
// response element with the typed OpenSubsonic artist/album structures.
func (m *MusicProvider) subsonicSearch3(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	groups, err := m.searchResults(ctx, userId, p)
	if err != nil {
		return nil, err
	}
	return &searchThreePayload{SearchResultThree: &spec.SearchResultThree{
		Artists: groups.artists,
		Albums:  groups.albums,
		Tracks:  groups.tracks,
	}}, nil
}

// searchGroups is one search2/search3 answer: songs, artists and albums,
// each independently ordered and paged.
type searchGroups struct {
	tracks  []*spec.TrackChild
	artists []*spec.Artist
	albums  []*spec.Album
}

// searchResults is the shared search2/search3 core over the three result
// groups. The song group keeps the T038 semantics unchanged: the visibility
// filter plus the query term (a case-insensitive substring match on the
// normalized Track.search field), paged by songOffset/songCount and ordered
// stably by the track id. The artist and album groups aggregate the SAME
// matching tracks per request (research.md R5), each with its own
// artistOffset/artistCount and albumOffset/albumCount paging; an omitted or
// zero count pages fully, honoring the respective offset
// (contracts/subsonic-api.md, "Search"). Each Track is one document, so
// overlapping nested Music Folders can never list a track twice.
func (m *MusicProvider) searchResults(ctx context.Context, userId string, p params.Params) (*searchGroups, *spec.Error) {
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

	groups := &searchGroups{}
	for _, tr := range tracks {
		child, ok := trackChildOf(folders, tr)
		if !ok {
			// Unreachable in principle: the visibility filter only admits
			// tracks under the caller's folders. Skip rather than leak.
			continue
		}
		groups.tracks = append(groups.tracks, child)
	}

	// ponytail: per-request aggregation; materialize a per-user projection if the scaling benchmark shows page cost growing with library size (SC-005).
	artists, aerr := m.searchArtistGroups(ctx, userId, filter, p.GetOrInt("artistCount", 0), p.GetOrInt("artistOffset", 0))
	if aerr != nil {
		return nil, aerr
	}
	groups.artists = artists

	// ponytail: per-request aggregation; materialize a per-user projection if the scaling benchmark shows page cost growing with library size (SC-005).
	albums, lerr := m.searchAlbumGroups(ctx, userId, filter, p.GetOrInt("albumCount", 0), p.GetOrInt("albumOffset", 0))
	if lerr != nil {
		return nil, lerr
	}
	groups.albums = albums

	return groups, nil
}

// ---------------------------------------------------------------------------
// Derived views (tasks.md T045)
// ---------------------------------------------------------------------------

// This section implements the US3 Subsonic methods on top of the derived
// Album/Artist/Genre views of data-model.md ("Derived views"): per-request
// aggregations over the caller's visible live tracks - no album, artist or
// genre collection exists (research.md R5). Every query goes through the
// caller's freshly resolved Music Folders (scopedBrowse below); ids that are
// malformed, unknown or not visible report the plain Subsonic error 70.

// Id grammar of the derived views (contracts/subsonic-api.md, "Id formats"):
// an album id is "al-" + 20 hex chars, an artist id "ar-" + 20 hex chars.
var (
	albumIDRegexp  = regexp.MustCompile(`^al-[0-9a-f]{20}$`)
	artistIDRegexp = regexp.MustCompile(`^ar-[0-9a-f]{20}$`)
)

// validAlbumID reports whether raw has the exact shape of a derived album
// id; anything else is answered like an unknown id (error 70).
func validAlbumID(raw string) bool {
	return albumIDRegexp.MatchString(raw)
}

// validArtistID reports whether raw has the exact shape of a derived artist
// id; anything else is answered like an unknown id (error 70).
func validArtistID(raw string) bool {
	return artistIDRegexp.MatchString(raw)
}

// Tag display expressions for the aggregations, mirroring the fallback rules
// of data-model.md Track: an empty album displays as "Unknown Album", an
// empty album artist falls back to the track artist, and a group whose tags
// are all empty displays as Unknown Artist/Album (spec.md Edge Cases).
var (
	// albumDisplayNameExpr is the displayed album name of a Track.
	albumDisplayNameExpr = bson.M{"$cond": bson.A{
		bson.M{"$ne": bson.A{"$album", ""}}, "$album", "Unknown Album",
	}}

	// albumArtistDisplayExpr is the displayed album artist of a Track:
	// albumArtist falling back to artist.
	albumArtistDisplayExpr = withUnknownFallback(bson.M{"$cond": bson.A{
		bson.M{"$ne": bson.A{"$albumArtist", ""}}, "$albumArtist", "$artist",
	}}, "Unknown Artist")

	// artistDisplayExpr is the displayed name of the artistId group a Track
	// belongs to: compilations show their album artist ("Various Artists"),
	// everything else shows the track artist, each falling back to the other
	// tag and finally to "Unknown Artist".
	artistDisplayExpr = withUnknownFallback(bson.M{"$cond": bson.A{
		"$compilation",
		bson.M{"$cond": bson.A{bson.M{"$ne": bson.A{"$albumArtist", ""}}, "$albumArtist", "$artist"}},
		bson.M{"$cond": bson.A{bson.M{"$ne": bson.A{"$artist", ""}}, "$artist", "$albumArtist"}},
	}}, "Unknown Artist")

	// yearMinExpr skips unrated years (0) so the album's min year is the
	// earliest REAL year of the album; if no track carries one it aggregates
	// to null, which decodes as 0.
	yearMinExpr = bson.M{"$cond": bson.A{
		bson.M{"$gt": bson.A{"$year", 0}}, "$year", nil,
	}}
)

// withUnknownFallback wraps expr so an empty result displays as fallback.
func withUnknownFallback(expr bson.M, fallback string) bson.M {
	return bson.M{"$cond": bson.A{bson.M{"$eq": bson.A{expr, ""}}, fallback, expr}}
}

// scopedBrowse composes visibleBrowse with the optional musicFolderId
// parameter shared by the list endpoints (contracts/subsonic-api.md,
// "Lists"): when given, the id must be one of the caller's freshly resolved
// folders - unknown, foreign or revoked is a plain error 70 - and every
// query is restricted to that folder's physical prefix.
func (m *MusicProvider) scopedBrowse(ctx context.Context, userId string, p params.Params) ([]resolvedFolder, bson.M, *spec.Error) {
	folders, filter, err := m.visibleBrowse(ctx, userId)
	if err != nil {
		m.log.Error("while browsing library scope", "error", err, "userId", userId)
		return nil, nil, subsonicInternal()
	}

	if musicFolderId := p.GetOr("musicFolderId", ""); musicFolderId != "" {
		folder, ok := folderByID(folders, musicFolderId)
		if !ok {
			// Unknown, foreign or revoked: exactly like a folder that never
			// existed - the id must not be probeable.
			return nil, nil, subsonicNotFound()
		}
		filter = visibleTracksFilter([]resolvedFolder{folder})
	}

	return folders, filter, nil
}

// runAggregation runs one aggregation over the tracks collection, decoding
// every result document into out; the failure paths log server-side and
// report only the opaque internal error.
func (m *MusicProvider) runAggregation(ctx context.Context, what, userId string, pipeline bson.A, out any) *spec.Error {
	cur, err := m.db.Collection(tracksCollection).Aggregate(ctx, pipeline)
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

// genreBucket is one (genre, track count) entry of an album's per-genre
// histogram, used to pick the album's most frequent genre.
type genreBucket struct {
	G string `bson:"g"`
	N int    `bson:"n"`
}

// albumGroupDoc is one album produced by the summary aggregation stages:
// the _id carries the derived identity plus the display fields (constant per
// album, so grouping by them cannot split an album), and the counters were
// accumulated over the album's visible tracks.
type albumGroupDoc struct {
	ID struct {
		AlbumId  string `bson:"albumId"`
		Name     string `bson:"name"`
		Artist   string `bson:"artist"`
		ArtistId string `bson:"artistId"`
	} `bson:"_id"`
	SongCount     int           `bson:"n"`
	DurationMs    int64         `bson:"durationMs"`
	CreatedAt     int64         `bson:"createdAt"`
	Year          int           `bson:"year"`
	IsCompilation bool          `bson:"isCompilation"`
	MbAlbumId     string        `bson:"mbAlbumId"`
	Genres        []genreBucket `bson:"genres"`
	AnnRating     int           `bson:"annRating"`
	AnnPlayCount  int           `bson:"annPlayCount"`
	AnnLastPlayed int64         `bson:"annLastPlayed"`
	AnnStarred    int64         `bson:"annStarred"`
}

// albumSummaryStages returns the two $group stages turning matched tracks
// into one document per album (data-model.md "Derived views"), plus the
// lower-cased sort keys the list types order by. The first stage buckets by
// (album, genre) so the second stage's $push stays proportional to an
// album's distinct genres rather than its track count; every accumulator is
// index-friendly and constant-memory.
func albumSummaryStages() bson.A {
	return bson.A{
		bson.M{"$group": bson.M{
			"_id": bson.M{
				"albumId":  "$albumId",
				"name":     albumDisplayNameExpr,
				"artist":   albumArtistDisplayExpr,
				"artistId": "$artistId",
				"genre":    "$genre",
			},
			"n":             bson.M{"$sum": 1},
			"durationMs":    bson.M{"$sum": "$durationMs"},
			"createdAt":     bson.M{"$min": "$createdAt"},
			"year":          bson.M{"$min": yearMinExpr},
			"isCompilation": bson.M{"$max": "$compilation"},
			"mbAlbumId":     bson.M{"$max": "$mbAlbumId"},
		}},
		bson.M{"$group": bson.M{
			"_id": bson.M{
				"albumId":  "$_id.albumId",
				"name":     "$_id.name",
				"artist":   "$_id.artist",
				"artistId": "$_id.artistId",
			},
			"genres":        bson.M{"$push": bson.M{"g": "$_id.genre", "n": "$n"}},
			"n":             bson.M{"$sum": "$n"},
			"durationMs":    bson.M{"$sum": "$durationMs"},
			"createdAt":     bson.M{"$min": "$createdAt"},
			"year":          bson.M{"$min": "$year"},
			"isCompilation": bson.M{"$max": "$isCompilation"},
			"mbAlbumId":     bson.M{"$max": "$mbAlbumId"},
		}},
		bson.M{"$addFields": bson.M{
			"sortName":   bson.M{"$toLower": "$_id.name"},
			"sortArtist": bson.M{"$toLower": "$_id.artist"},
		}},
	}
}

// annotationStages returns the stages joining the caller's Annotations onto
// the per-album summaries (data-model.md Annotation, keyed by the album id)
// and lifting the four fields the annotation-driven list types order and
// filter by onto the documents.
func annotationStages(userId string) bson.A {
	return bson.A{
		bson.M{"$lookup": bson.M{
			"from": annotationsCollection,
			"let":  bson.M{"itemId": "$_id.albumId"},
			"pipeline": bson.A{
				bson.M{"$match": bson.M{"userId": userId}},
				bson.M{"$match": bson.M{"$expr": bson.M{"$eq": bson.A{"$itemId", "$$itemId"}}}},
				bson.M{"$project": bson.M{"rating": 1, "playCount": 1, "lastPlayedAt": 1, "starredAt": 1}},
			},
			"as": "annos",
		}},
		bson.M{"$addFields": bson.M{
			"annRating":     bson.M{"$ifNull": bson.A{bson.M{"$arrayElemAt": bson.A{"$annos.rating", 0}}, 0}},
			"annPlayCount":  bson.M{"$ifNull": bson.A{bson.M{"$arrayElemAt": bson.A{"$annos.playCount", 0}}, 0}},
			"annLastPlayed": bson.M{"$ifNull": bson.A{bson.M{"$arrayElemAt": bson.A{"$annos.lastPlayedAt", 0}}, 0}},
			"annStarred":    bson.M{"$ifNull": bson.A{bson.M{"$arrayElemAt": bson.A{"$annos.starredAt", 0}}, 0}},
		}},
	}
}

// pickMostFrequentGenre picks the album's display genre from its
// (genre, count) histogram: the highest count wins; ties prefer a non-empty
// genre, then the lexicographically smallest name, so the choice is stable.
func pickMostFrequentGenre(buckets []genreBucket) string {
	best := ""
	bestN := -1
	for _, b := range buckets {
		switch {
		case b.N > bestN:
			best, bestN = b.G, b.N
		case b.N == bestN:
			// Prefer a real genre over the empty one, then the smaller name.
			if best == "" || (b.G != "" && b.G < best) {
				best = b.G
			}
		}
	}
	return best
}

// albumSpecOf maps one album summary document onto the Subsonic album
// element (data-model.md "Derived views"): name, artist, artistId, year
// (min), genre (most frequent), songCount, duration, created (min
// createdAt) and coverArt = albumId. Same-named albums by different album
// artists stay apart because their albumIds differ; compilations stay one
// album under their album artist because Track.artistId already encodes it.
func albumSpecOf(d albumGroupDoc) *spec.Album {
	id := d.ID.AlbumId
	album := &spec.Album{
		ID:            &id,
		Name:          d.ID.Name,
		Title:         d.ID.Name,
		Artist:        d.ID.Artist,
		CoverID:       &id,
		TrackCount:    d.SongCount,
		Duration:      int(d.DurationMs / 1000),
		Year:          d.Year,
		Genre:         pickMostFrequentGenre(d.Genres),
		IsCompilation: d.IsCompilation,
		MusicBrainzID: d.MbAlbumId,
	}
	if d.ID.ArtistId != "" {
		artistId := d.ID.ArtistId
		album.ArtistID = &artistId
	}
	if d.CreatedAt > 0 {
		album.Created = time.UnixMilli(d.CreatedAt)
	}
	return album
}

// libraryAlbumDisplayName is the album's display name for the legacy
// search2 child shape.
func libraryAlbumDisplayName(a *spec.Album) string {
	if a.Name != "" {
		return a.Name
	}
	return a.Title
}

// pagingParams clamps a list endpoint's offset/size parameters to the
// non-negative integers Mongo accepts; size 0 means "no limit".
func pagingParams(p params.Params) (offset int, size int) {
	offset = p.GetOrInt("offset", 0)
	size = p.GetOrInt("size", 0)
	if offset < 0 {
		offset = 0
	}
	if size < 0 {
		size = 0
	}
	return offset, size
}

// appendPaging appends the $skip/$limit stages for offset/size to a
// pipeline; size 0 leaves the page unlimited.
func appendPaging(pipeline bson.A, offset, size int) bson.A {
	if offset > 0 {
		pipeline = append(pipeline, bson.M{"$skip": int64(offset)})
	}
	if size > 0 {
		pipeline = append(pipeline, bson.M{"$limit": int64(size)})
	}
	return pipeline
}

// invalidAlbumListType is the error 10 for a type parameter outside the ten
// values contracts/subsonic-api.md lists.
func invalidAlbumListType() *spec.Error {
	return &spec.Error{Code: 10, Message: "invalid or unsupported album list type"}
}

// getAlbumList/getAlbumList2: the ten types of contracts/subsonic-api.md,
// every one a per-request derivation over the caller's visible tracks with
// offset/size paging. The v1 method is an alias of v2; both share this core.
func (m *MusicProvider) subsonicGetAlbumList(ctx context.Context, userId string, p params.Params, v2 bool) (any, *spec.Error) {
	_, filter, serr := m.scopedBrowse(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}

	listType, ok := parseAlbumListType(p.GetOr("type", ""))
	if !ok {
		return nil, invalidAlbumListType()
	}
	offset, size := pagingParams(p)
	fromYear := p.GetOrInt("fromYear", 0)
	toYear := p.GetOrInt("toYear", 0)
	genre := p.GetOr("genre", "")

	matchFilter := filter
	switch listType {
	case albumListByGenre:
		if genre == "" {
			return nil, subsonicMissingParam("genre")
		}
		matchFilter = andFilter(filter, bson.M{"genre": genre})
	case albumListRandom:
		if size <= 0 {
			size = 10
		}
	}

	pipeline := bson.A{bson.M{"$match": matchFilter}}

	if listType == albumListRandom {
		// random samples ALBUM ids first ($sample, so a page never scans
		// past what it returns) and re-reads only those albums' tracks.
		// ponytail: per-request aggregation; materialize a per-user projection if the scaling benchmark shows page cost growing with library size (SC-005).
		pipeline = append(pipeline,
			bson.M{"$group": bson.M{"_id": "$albumId"}},
			bson.M{"$sample": bson.M{"size": int64(size)}},
			bson.M{"$lookup": bson.M{
				"from": tracksCollection,
				"let":  bson.M{"sampled": "$_id"},
				"pipeline": bson.A{
					bson.M{"$match": matchFilter},
					bson.M{"$match": bson.M{"$expr": bson.M{"$eq": bson.A{"$albumId", "$$sampled"}}}},
				},
				"as": "tracks",
			}},
			bson.M{"$unwind": "$tracks"},
			bson.M{"$replaceRoot": bson.M{"newRoot": "$tracks"}},
		)
	}

	// ponytail: per-request aggregation; materialize a per-user projection if the scaling benchmark shows page cost growing with library size (SC-005).
	pipeline = append(pipeline, albumSummaryStages()...)

	switch listType {
	case albumListHighest, albumListFrequent, albumListRecent, albumListStarred:
		pipeline = append(pipeline, annotationStages(userId)...)
	}

	switch listType {
	case albumListStarred:
		// Unstarred albums drop out entirely; ordering rides along.
		pipeline = append(pipeline, bson.M{"$match": bson.M{"annStarred": bson.M{"$ne": 0}}})
	case albumListByYear:
		yearMatch := bson.M{}
		if fromYear > 0 {
			yearMatch["$gte"] = fromYear
		}
		if toYear > 0 {
			yearMatch["$lte"] = toYear
		}
		if len(yearMatch) > 0 {
			pipeline = append(pipeline, bson.M{"$match": bson.M{"year": yearMatch}})
		}
	}

	if sortSpec, ordered := albumListSort(listType); ordered {
		pipeline = append(pipeline, bson.M{"$sort": sortSpec})
	}
	if listType != albumListRandom {
		pipeline = appendPaging(pipeline, offset, size)
	}

	var docs []albumGroupDoc
	if err := m.runAggregation(ctx, "while listing albums", userId, pipeline, &docs); err != nil {
		return nil, err
	}

	if listType == albumListByGenre && offset == 0 && len(docs) == 0 {
		// A genre with no visible tracks is indistinguishable from one that
		// does not exist for this caller (data-model.md Visibility rule).
		return nil, subsonicNotFound()
	}

	list := make([]*spec.Album, 0, len(docs))
	for _, d := range docs {
		list = append(list, albumSpecOf(d))
	}

	if v2 {
		return &albumListTwoPayload{AlbumsTwo: &spec.Albums{List: list}}, nil
	}
	return &albumListPayload{Albums: &spec.Albums{List: list}}, nil
}

// subsonicGetAlbumList answers getAlbumList (v1), alias of getAlbumList2.
func (m *MusicProvider) subsonicGetAlbumListV1(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	return m.subsonicGetAlbumList(ctx, userId, p, false)
}

// subsonicGetAlbumListV2 answers getAlbumList2.
func (m *MusicProvider) subsonicGetAlbumListV2(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	return m.subsonicGetAlbumList(ctx, userId, p, true)
}

// albumListKind selects one getAlbumList2 type's filtering and ordering.
type albumListKind int

const (
	albumListAlphabeticalByName albumListKind = iota // also the default when "type" is absent
	albumListAlphabeticalByArtist
	albumListNewest
	albumListHighest
	albumListFrequent
	albumListRecent
	albumListStarred
	albumListByYear
	albumListByGenre
	albumListRandom
)

// parseAlbumListType maps the type parameter (case-insensitively) onto its
// kind; an absent type defaults to alphabeticalByName, an unrecognized one
// reports ok=false and the handler answers error 10.
func parseAlbumListType(raw string) (albumListKind, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return albumListAlphabeticalByName, true
	case "alphabeticalbyname":
		return albumListAlphabeticalByName, true
	case "alphabeticalbyartist":
		return albumListAlphabeticalByArtist, true
	case "newest":
		return albumListNewest, true
	case "highest":
		return albumListHighest, true
	case "frequent":
		return albumListFrequent, true
	case "recent":
		return albumListRecent, true
	case "starred":
		return albumListStarred, true
	case "byyear":
		return albumListByYear, true
	case "bygenre":
		return albumListByGenre, true
	case "random":
		return albumListRandom, true
	default:
		return albumListAlphabeticalByName, false
	}
}

// albumListSort is the $sort specification of one list type; every ordering
// ends with the album id so pages are stable. The specs are ordered documents
// (bson.D): a multi-key map loses its field order on the wire. random has no
// ordering - it samples.
func albumListSort(kind albumListKind) (bson.D, bool) {
	tiebreak := bson.D{{Key: "_id.albumId", Value: 1}}
	withTiebreak := func(key string, dir int) bson.D {
		return append(bson.D{{Key: key, Value: dir}}, tiebreak...)
	}
	switch kind {
	case albumListNewest:
		return withTiebreak("createdAt", -1), true
	case albumListHighest:
		return withTiebreak("annRating", -1), true
	case albumListFrequent:
		return withTiebreak("annPlayCount", -1), true
	case albumListRecent:
		return withTiebreak("annLastPlayed", -1), true
	case albumListStarred:
		return withTiebreak("annStarred", -1), true
	case albumListAlphabeticalByArtist:
		return withTiebreak("sortArtist", 1), true
	case albumListByYear:
		return withTiebreak("year", -1), true
	case albumListAlphabeticalByName, albumListByGenre:
		return withTiebreak("sortName", 1), true
	default:
		return nil, false
	}
}

// artistGroupDoc is one artistId group of the getArtists/getArtist
// aggregation.
type artistGroupDoc struct {
	ID         string   `bson:"_id"`
	Name       string   `bson:"name"`
	MbArtistId string   `bson:"mbArtistId"`
	AlbumCount int      `bson:"albumCount"`
	Albums     []string `bson:"albums"`
}

// artistGroupPipeline groups matched tracks by artistId (index-backed on
// {artistId:1}); the album set feeds albumCount and, for getArtist, the
// album listings.
func artistGroupPipeline(matchFilter bson.M, tail bson.A) bson.A {
	pipeline := bson.A{bson.M{"$match": matchFilter}}
	// ponytail: per-request aggregation; materialize a per-user projection if the scaling benchmark shows page cost growing with library size (SC-005).
	pipeline = append(pipeline,
		bson.M{"$group": bson.M{
			"_id":        "$artistId",
			"name":       bson.M{"$first": artistDisplayExpr},
			"mbArtistId": bson.M{"$max": "$mbArtistId"},
			"albums":     bson.M{"$addToSet": "$albumId"},
		}},
		bson.M{"$addFields": bson.M{
			"albumCount": bson.M{"$size": "$albums"},
			"sortName":   bson.M{"$toLower": "$name"},
		}},
		bson.M{"$sort": bson.D{{Key: "sortName", Value: 1}, {Key: "_id", Value: 1}}},
	)
	return append(pipeline, tail...)
}

// runArtistGroups executes the artist-grouping aggregation, decoding every
// group.
func (m *MusicProvider) runArtistGroups(ctx context.Context, userId string, matchFilter bson.M, tail bson.A) ([]artistGroupDoc, *spec.Error) {
	var rows []artistGroupDoc
	if err := m.runAggregation(ctx, "while grouping artists", userId, artistGroupPipeline(matchFilter, tail), &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// artistSpecOf maps one artist group onto the Subsonic artist element
// (data-model.md "Derived views"): name, albumCount and coverArt = the
// artist id itself, which the cover-art resolve maps onto the first album's
// cover (T048).
func artistSpecOf(d artistGroupDoc) *spec.Artist {
	id := d.ID
	artist := &spec.Artist{
		ID:            &id,
		Name:          d.Name,
		CoverID:       &id,
		AlbumCount:    d.AlbumCount,
		MusicBrainzID: d.MbArtistId,
	}
	return artist
}

// indexLetter is the getIndexes-style index letter an artist name files
// under: its first ASCII letter upper-cased, or "#" when it starts with
// none.
func indexLetter(name string) string {
	for _, r := range strings.ToUpper(strings.TrimSpace(name)) {
		if r >= 'A' && r <= 'Z' {
			return string(r)
		}
	}
	return "#"
}

// artistIndexes folds an alphabetically sorted artist list into the
// letter-indexed structure of spec.Artists; artists without an ASCII letter
// file under "#".
func artistIndexes(artists []*spec.Artist) []*spec.Index {
	indexes := make([]*spec.Index, 0, len(artists))
	byLetter := make(map[string]*spec.Index)
	for _, a := range artists {
		letter := indexLetter(a.Name)
		index, ok := byLetter[letter]
		if !ok {
			index = &spec.Index{Name: letter}
			byLetter[letter] = index
			indexes = append(indexes, index)
		}
		index.Artists = append(index.Artists, a)
	}
	return indexes
}

// subsonicGetArtists answers getArtists: visible tracks grouped by artistId
// (one entry per artist, whatever the number of her albums), paged by
// offset/size, filed under letter indexes.
func (m *MusicProvider) subsonicGetArtists(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	_, filter, serr := m.scopedBrowse(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}

	offset, size := pagingParams(p)
	rows, err := m.runArtistGroups(ctx, userId, filter, appendPaging(nil, offset, size))
	if err != nil {
		return nil, err
	}

	artists := make([]*spec.Artist, 0, len(rows))
	for _, row := range rows {
		artists = append(artists, artistSpecOf(row))
	}

	return &artistsPayload{Artists: &spec.Artists{List: artistIndexes(artists)}}, nil
}

// subsonicGetArtist answers getArtist for one artist id: the derived artist
// element with her albums. A malformed, unknown or invisible id is a plain
// error 70 - a track's visibility is decided per request, so an artist that
// lost every track to invisibility disappears with it.
func (m *MusicProvider) subsonicGetArtist(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	raw, err := p.Get("id")
	if err != nil {
		return nil, subsonicMissingParam("id")
	}
	if !validArtistID(raw) {
		return nil, subsonicNotFound()
	}

	_, filter, serr := m.scopedBrowse(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}
	filter = andFilter(filter, bson.M{"artistId": raw})

	rows, aerr := m.runArtistGroups(ctx, userId, filter, nil)
	if aerr != nil {
		return nil, aerr
	}
	if len(rows) == 0 {
		return nil, subsonicNotFound()
	}

	artist := artistSpecOf(rows[0])

	// Her albums, alphabetically by name, optionally paged by size/offset.
	offset, size := pagingParams(p)
	sortSpec := bson.D{{Key: "sortName", Value: 1}, {Key: "_id.albumId", Value: 1}}
	// ponytail: per-request aggregation; materialize a per-user projection if the scaling benchmark shows page cost growing with library size (SC-005).
	pipeline := bson.A{bson.M{"$match": filter}}
	pipeline = append(pipeline, albumSummaryStages()...)
	pipeline = append(pipeline,
		bson.M{"$sort": sortSpec},
	)
	pipeline = appendPaging(pipeline, offset, size)

	var docs []albumGroupDoc
	if err := m.runAggregation(ctx, "while listing artist albums", userId, pipeline, &docs); err != nil {
		return nil, err
	}
	for _, d := range docs {
		artist.Albums = append(artist.Albums, albumSpecOf(d))
	}

	return &artistPayload{Artist: artist}, nil
}

// subsonicGetAlbum answers getAlbum for one album id: the derived album
// element plus the album's tracks in disc/track order. Malformed, unknown or
// invisible ids report the plain error 70.
func (m *MusicProvider) subsonicGetAlbum(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	raw, err := p.Get("id")
	if err != nil {
		return nil, subsonicMissingParam("id")
	}
	if !validAlbumID(raw) {
		return nil, subsonicNotFound()
	}

	folders, filter, serr := m.scopedBrowse(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}
	filter = andFilter(filter, bson.M{"albumId": raw})

	// The album's tracks (index-backed on {albumId:1} composed with the
	// visibility rule): they decide existence AND carry the children.
	findOpts := options.Find().SetSort(bson.D{{Key: "disc", Value: 1}, {Key: "track", Value: 1}, {Key: "_id", Value: 1}})
	cur, err := m.db.Collection(tracksCollection).Find(ctx, filter, findOpts)
	if err != nil {
		m.log.Error("while getting album", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}
	var tracks []Track
	if err := cur.All(ctx, &tracks); err != nil {
		m.log.Error("while decoding album tracks", "error", err, "userId", userId)
		return nil, subsonicInternal()
	}
	if len(tracks) == 0 {
		return nil, subsonicNotFound()
	}

	children := make([]*spec.TrackChild, 0, len(tracks))
	for _, tr := range tracks {
		child, ok := trackChildOf(folders, tr)
		if !ok {
			continue
		}
		children = append(children, child)
	}

	// ponytail: per-request aggregation; materialize a per-user projection if the scaling benchmark shows page cost growing with library size (SC-005).
	pipeline := bson.A{bson.M{"$match": filter}}
	pipeline = append(pipeline, albumSummaryStages()...)
	var docs []albumGroupDoc
	if err := m.runAggregation(ctx, "while getting album", userId, pipeline, &docs); err != nil {
		return nil, err
	}
	if len(docs) == 0 {
		return nil, subsonicNotFound()
	}

	album := albumSpecOf(docs[0])
	album.Tracks = children

	return &albumPayload{Album: album}, nil
}

// subsonicGetGenres answers getGenres: visible tracks grouped by genre with
// song and album counts (data-model.md "Derived views"). Tracks without a
// genre do not appear. The API has no paging parameters; the group count is
// bounded by the library's distinct genres.
func (m *MusicProvider) subsonicGetGenres(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	_, filter, serr := m.scopedBrowse(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}
	filter = andFilter(filter, bson.M{"genre": bson.M{"$ne": ""}})

	// ponytail: per-request aggregation; materialize a per-user projection if the scaling benchmark shows page cost growing with library size (SC-005).
	pipeline := bson.A{
		bson.M{"$match": filter},
		bson.M{"$group": bson.M{
			"_id":    "$genre",
			"songs":  bson.M{"$sum": 1},
			"albums": bson.M{"$addToSet": "$albumId"},
		}},
		bson.M{"$addFields": bson.M{
			"songCount":  "$songs",
			"albumCount": bson.M{"$size": "$albums"},
			"sortName":   bson.M{"$toLower": "$_id"},
		}},
		bson.M{"$sort": bson.D{{Key: "sortName", Value: 1}, {Key: "_id", Value: 1}}},
	}

	var rows []struct {
		ID         string `bson:"_id"`
		SongCount  int    `bson:"songCount"`
		AlbumCount int    `bson:"albumCount"`
	}
	if err := m.runAggregation(ctx, "while listing genres", userId, pipeline, &rows); err != nil {
		return nil, err
	}

	list := make([]*spec.Genre, 0, len(rows))
	for _, row := range rows {
		list = append(list, &spec.Genre{Name: row.ID, SongCount: row.SongCount, AlbumCount: row.AlbumCount})
	}

	return &genresPayload{Genres: &spec.Genres{List: list}}, nil
}

// subsonicGetRandomSongs answers getRandomSongs: size random VISIBLE tracks
// ($sample over the visibility-scoped match, so nothing invisible can be
// drawn), narrowed by the optional genre and from/to year parameters.
func (m *MusicProvider) subsonicGetRandomSongs(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	folders, filter, serr := m.scopedBrowse(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}

	size := p.GetOrInt("size", 10)
	if size <= 0 {
		size = 10
	}
	matchFilter, derr := m.trackExtrasFilter(filter, p)
	if derr != nil {
		return nil, derr
	}

	// ponytail: per-request aggregation; materialize a per-user projection if the scaling benchmark shows page cost growing with library size (SC-005).
	pipeline := bson.A{
		bson.M{"$match": matchFilter},
		bson.M{"$sample": bson.M{"size": int64(size)}},
	}
	var tracks []Track
	if err := m.runAggregation(ctx, "while drawing random songs", userId, pipeline, &tracks); err != nil {
		return nil, err
	}

	children := make([]*spec.TrackChild, 0, len(tracks))
	for _, tr := range tracks {
		child, ok := trackChildOf(folders, tr)
		if !ok {
			continue
		}
		children = append(children, child)
	}

	return &randomSongsPayload{RandomTracks: &spec.RandomTracks{List: children}}, nil
}

// subsonicGetSongsByGenre answers getSongsByGenre: the visible tracks of
// one genre (index-backed on {genre:1}), alphabetically by title, paged by
// count/offset. A missing genre parameter is error 10; a genre with no
// visible tracks is error 70 - indistinguishable from one that does not
// exist for this caller.
func (m *MusicProvider) subsonicGetSongsByGenre(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	genre := p.GetOr("genre", "")
	if genre == "" {
		return nil, subsonicMissingParam("genre")
	}

	folders, filter, serr := m.scopedBrowse(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}
	filter = andFilter(filter, bson.M{"genre": genre})

	count := p.GetOrInt("count", 10)
	offset := p.GetOrInt("offset", 0)
	if count < 0 {
		count = 0
	}
	if offset < 0 {
		offset = 0
	}

	// ponytail: per-request aggregation; materialize a per-user projection if the scaling benchmark shows page cost growing with library size (SC-005).
	pipeline := bson.A{
		bson.M{"$match": filter},
		bson.M{"$addFields": bson.M{"sortTitle": bson.M{"$toLower": "$title"}}},
		bson.M{"$sort": bson.D{{Key: "sortTitle", Value: 1}, {Key: "_id", Value: 1}}},
	}
	if offset > 0 {
		pipeline = append(pipeline, bson.M{"$skip": int64(offset)})
	}
	if count > 0 {
		pipeline = append(pipeline, bson.M{"$limit": int64(count)})
	}

	var tracks []Track
	if err := m.runAggregation(ctx, "while listing songs by genre", userId, pipeline, &tracks); err != nil {
		return nil, err
	}
	if len(tracks) == 0 {
		return nil, subsonicNotFound()
	}

	children := make([]*spec.TrackChild, 0, len(tracks))
	for _, tr := range tracks {
		child, ok := trackChildOf(folders, tr)
		if !ok {
			continue
		}
		children = append(children, child)
	}

	return &songsByGenrePayload{TracksByGenre: &spec.TracksByGenre{List: children}}, nil
}

// trackExtrasFilter narrows a track-level filter by the optional genre and
// from/to year parameters of getRandomSongs; a bad parameter shape is
// reported as error 10.
func (m *MusicProvider) trackExtrasFilter(filter bson.M, p params.Params) (bson.M, *spec.Error) {
	extras := bson.A{}
	if genre := p.GetOr("genre", ""); genre != "" {
		extras = append(extras, bson.M{"genre": genre})
	}
	if from := p.GetOrInt("from", 0); from > 0 {
		extras = append(extras, bson.M{"year": bson.M{"$gte": from}})
	}
	if to := p.GetOrInt("to", 0); to > 0 {
		if from := p.GetOrInt("from", 0); from > 0 && to < from {
			return nil, &spec.Error{Code: 10, Message: "invalid year range: to is before from"}
		}
		extras = append(extras, bson.M{"year": bson.M{"$lte": to}})
	}
	if len(extras) == 0 {
		return filter, nil
	}
	return andFilter(filter, bson.M{"$and": extras}), nil
}

// artistInfo answers getArtistInfo/getArtistInfo2 for one artist id: Seraph
// stores no biography, images or similar artists, so the response carries
// ONLY the stored MusicBrainz id (contracts/subsonic-api.md, "Browsing");
// a malformed, unknown or invisible id is a plain error 70.
func (m *MusicProvider) artistInfo(ctx context.Context, userId string, p params.Params) (*spec.ArtistInfo, *spec.Error) {
	raw, err := p.Get("id")
	if err != nil {
		return nil, subsonicMissingParam("id")
	}
	if !validArtistID(raw) {
		return nil, subsonicNotFound()
	}

	_, filter, serr := m.scopedBrowse(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}
	filter = andFilter(filter, bson.M{"artistId": raw})

	// Existence first: the artist must have at least one visible track.
	if findErr := m.db.Collection(tracksCollection).FindOne(ctx, filter).Err(); findErr != nil {
		if errors.Is(findErr, mongo.ErrNoDocuments) {
			return nil, subsonicNotFound()
		}
		m.log.Error("while checking artist visibility", "error", findErr, "userId", userId)
		return nil, subsonicInternal()
	}

	// Then the stored MusicBrainz id, from any track of the artist that
	// carries one.
	info := &spec.ArtistInfo{}
	var tagged Track
	decErr := m.db.Collection(tracksCollection).FindOne(ctx,
		andFilter(filter, bson.M{"mbArtistId": bson.M{"$ne": ""}}),
		options.FindOne().SetProjection(bson.M{"mbArtistId": 1})).Decode(&tagged)
	switch {
	case decErr == nil:
		info.MusicBrainzID = tagged.MbArtistId
	case errors.Is(decErr, mongo.ErrNoDocuments):
		// No track of this artist carries a MusicBrainz id - that is a
		// valid answer, just an empty one.
	default:
		m.log.Error("while reading artist info", "error", decErr, "userId", userId)
		return nil, subsonicInternal()
	}

	return info, nil
}

// albumInfo answers getAlbumInfo/getAlbumInfo2 for one album id, with only
// the stored MusicBrainz id populated (see artistInfo).
func (m *MusicProvider) albumInfo(ctx context.Context, userId string, p params.Params) (*spec.AlbumInfo, *spec.Error) {
	raw, err := p.Get("id")
	if err != nil {
		return nil, subsonicMissingParam("id")
	}
	if !validAlbumID(raw) {
		return nil, subsonicNotFound()
	}

	_, filter, serr := m.scopedBrowse(ctx, userId, p)
	if serr != nil {
		return nil, serr
	}
	filter = andFilter(filter, bson.M{"albumId": raw})

	if findErr := m.db.Collection(tracksCollection).FindOne(ctx, filter).Err(); findErr != nil {
		if errors.Is(findErr, mongo.ErrNoDocuments) {
			return nil, subsonicNotFound()
		}
		m.log.Error("while checking album visibility", "error", findErr, "userId", userId)
		return nil, subsonicInternal()
	}

	info := &spec.AlbumInfo{}
	var tagged Track
	decErr := m.db.Collection(tracksCollection).FindOne(ctx,
		andFilter(filter, bson.M{"mbAlbumId": bson.M{"$ne": ""}}),
		options.FindOne().SetProjection(bson.M{"mbAlbumId": 1})).Decode(&tagged)
	switch {
	case decErr == nil:
		info.MusicBrainzID = tagged.MbAlbumId
	case errors.Is(decErr, mongo.ErrNoDocuments):
		// No track of this album carries a MusicBrainz id - that is a
		// valid answer, just an empty one.
	default:
		m.log.Error("while reading album info", "error", decErr, "userId", userId)
		return nil, subsonicInternal()
	}

	return info, nil
}

// subsonicGetArtistInfo answers getArtistInfo.
func (m *MusicProvider) subsonicGetArtistInfo(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	info, err := m.artistInfo(ctx, userId, p)
	if err != nil {
		return nil, err
	}
	return &artistInfoPayload{ArtistInfo: info}, nil
}

// subsonicGetArtistInfo2 answers getArtistInfo2 under its own response key.
func (m *MusicProvider) subsonicGetArtistInfo2(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	info, err := m.artistInfo(ctx, userId, p)
	if err != nil {
		return nil, err
	}
	return &artistInfoTwoPayload{ArtistInfo: info}, nil
}

// subsonicGetAlbumInfo answers getAlbumInfo.
func (m *MusicProvider) subsonicGetAlbumInfo(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	info, err := m.albumInfo(ctx, userId, p)
	if err != nil {
		return nil, err
	}
	return &albumInfoPayload{AlbumInfo: info}, nil
}

// subsonicGetAlbumInfo2 answers getAlbumInfo2 under its own response key.
func (m *MusicProvider) subsonicGetAlbumInfo2(ctx context.Context, userId, client string, p params.Params) (any, *spec.Error) {
	info, err := m.albumInfo(ctx, userId, p)
	if err != nil {
		return nil, err
	}
	return &albumInfoTwoPayload{AlbumInfo: info}, nil
}

// searchArtistGroups is the artist half of search2/search3: the matching
// tracks grouped by artistId, alphabetically and paged by count/offset.
func (m *MusicProvider) searchArtistGroups(ctx context.Context, userId string, filter bson.M, count, offset int) ([]*spec.Artist, *spec.Error) {
	if count < 0 {
		count = 0
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := m.runArtistGroups(ctx, userId, filter, appendPaging(nil, offset, count))
	if err != nil {
		return nil, err
	}
	artists := make([]*spec.Artist, 0, len(rows))
	for _, row := range rows {
		artists = append(artists, artistSpecOf(row))
	}
	return artists, nil
}

// searchAlbumGroups is the album half of search2/search3: the matching
// tracks summarized per albumId, alphabetically and paged by count/offset.
func (m *MusicProvider) searchAlbumGroups(ctx context.Context, userId string, filter bson.M, count, offset int) ([]*spec.Album, *spec.Error) {
	if count < 0 {
		count = 0
	}
	if offset < 0 {
		offset = 0
	}

	// ponytail: per-request aggregation; materialize a per-user projection if the scaling benchmark shows page cost growing with library size (SC-005).
	pipeline := bson.A{bson.M{"$match": filter}}
	pipeline = append(pipeline, albumSummaryStages()...)
	pipeline = append(pipeline, bson.M{"$sort": bson.D{{Key: "sortName", Value: 1}, {Key: "_id.albumId", Value: 1}}})
	pipeline = appendPaging(pipeline, offset, count)

	var docs []albumGroupDoc
	if err := m.runAggregation(ctx, "while searching albums", userId, pipeline, &docs); err != nil {
		return nil, err
	}
	albums := make([]*spec.Album, 0, len(docs))
	for _, d := range docs {
		albums = append(albums, albumSpecOf(d))
	}
	return albums, nil
}
