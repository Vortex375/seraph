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

package music_test

// Subsonic browse integration tests (tasks.md T030, spec 001 US1):
// getMusicFolders returns the caller's folders, getIndexes/getMusicDirectory
// derive the directory tree from live tracks' dir values with R6 ids and
// absent empty folders, getSong returns the tag fields with the Space path on
// children, search3 with query="" pages through all visible tracks, and a
// nested-folder overlap never lists a track twice.
//
// These tests are written first and must fail red against the current code:
// the dispatcher reports getMusicFolders/getIndexes/getMusicDirectory/
// getSong/search3 as unsupported (error 0, "<method> is not supported by
// Seraph"), so every call fails its assertions cleanly - no panics - and they
// must pass unchanged once the browse handlers in library.go land.
//
// MusicFolder and Track documents are seeded straight into Mongo (the
// assumption of T029/T041, reused here): the browse tests exercise the read
// side only, so driving them through the ingest/backfill pipelines would
// couple them to unrelated pieces of work. Seeded Tracks match the live-track
// shape of data-model.md (deleted=false, no tagError) and carry the derived
// albumId/artistId computed exactly as data-model.md defines them. Access
// revocation / error 70 stays in T029; artist/album grouping stays in T041.

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"umbasa.net/seraph/music/music"
	"umbasa.net/seraph/subsonic/spec"
	"umbasa.net/seraph/subsonic/specid"
)

// ---------------------------------------------------------------------------
// constants and small helpers (file-local, prefixed browse…, so they stay
// collision-free with the many symbols the other music_test files define)
// ---------------------------------------------------------------------------

// browseHex24 matches the ObjectID format contracts/subsonic-api.md ("Id
// formats") pins for song ids and, per research.md R6, for the
// musicFolderId that getMusicFolders keys folders by.
var browseHex24 = regexp.MustCompile(`^[0-9a-f]{24}$`)

// browseFolder is one Music Folder fixture: userId's Space location
// spaceProviderId+path, resolved by the stub resolver (subscribeSpaceResolve's
// convention) to "physical-"+spaceProviderId mounted at
// "/mounted/"+spaceProviderId. id is the seeded document's _id.
type browseFolder struct {
	userId          string
	spaceProviderId string
	path            string
	id              bson.ObjectID
}

func (b browseFolder) physicalProviderId() string { return "physical-" + b.spaceProviderId }

// physical joins the stub mount root with a path inside the folder. relPath
// starts with "/" or is "".
func (b browseFolder) physical(relPath string) string {
	return path.Join("/mounted/"+b.spaceProviderId+b.path, relPath)
}

// dirID builds the expected directory id per research.md R6 and
// contracts/subsonic-api.md ("Id formats"): `d:`+base64url(musicFolderId [+
// "/" + relPath]), a Music Folder root being its own id. Ids are otherwise
// treated as opaque strings; parsing uses specid, which pins exactly this
// contract shape.
func (b browseFolder) dirID(t *testing.T, relPath string) string {
	t.Helper()

	id, err := specid.NewDirectoryID(b.id.Hex(), relPath)
	require.NoError(t, err)
	return id.String()
}

// browseParams builds the raw multi-valued parameter map subsonicCall takes.
func browseParams(kv ...string) map[string][]string {
	p := map[string][]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		p[kv[i]] = []string{kv[i+1]}
	}
	return p
}

// browseCall runs one Subsonic method and decodes its payload into the shared
// spec response. While the handler is unimplemented (the red state of this
// work package) the dispatcher answers "<method> is not supported by
// Seraph"; the FailNow below makes that failure carry the method name and
// error code instead of panicking on the nil body.
func browseCall(t *testing.T, nc *nats.Conn, userId, method string, params map[string][]string) spec.Response {
	t.Helper()

	res := subsonicCall(t, nc, userId, method, params)
	require.NotNil(t, res, "%s returned no response", method)

	if res.Error != nil {
		require.FailNowf(t, "unexpected Subsonic error",
			"%s must be implemented by the music service (until the browse handlers land), got error %d: %s",
			method, res.Error.Code, res.Error.Message)
	}

	body := spec.Response{}
	require.NoErrorf(t, json.Unmarshal(res.Body, &body),
		"decoding %s body into the shared spec response: %s", method, res.Body)
	return body
}

// browseDerefString dereferences an optional id attribute.
func browseDerefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ---------------------------------------------------------------------------
// Seeding helpers
// ---------------------------------------------------------------------------

// browseNorm mirrors data-model.md's norm(): lower-case, trimmed, inner
// whitespace collapsed. (NFKC is a no-op for the ASCII tag values the tests
// seed, so the helper keeps the id computation dependency-free.) It backs
// browseGroupIDs below and mirrors library_integration_test.go's helper.
func browseNorm(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}

// browseGroupIDs computes the albumId/artistId pair data-model.md defines:
// albumId is "al-" + hex(sha1(norm(albumArtist‖artist) + "\x00" +
// norm(album)))[:20], artistId is "ar-" + hex(sha1(norm(albumArtist‖
// artist)))[:20]; compilations use "Various Artists". Same formula the real
// pipeline stores, so seeded tracks group correctly once the handlers land.
func browseGroupIDs(albumArtist, artist, album string) (albumId, artistId string) {
	if albumArtist == "" {
		albumArtist = artist
	}
	artistInput := browseNorm(albumArtist) + "\x00" + browseNorm(artist)
	artistHash := sha1.Sum([]byte(artistInput))
	artistId = "ar-" + hex.EncodeToString(artistHash[:])[:20]

	albumHash := sha1.Sum([]byte(artistInput + "\x00" + browseNorm(album)))
	albumId = "al-" + hex.EncodeToString(albumHash[:])[:20]

	return albumId, artistId
}

// browseTrackSeed describes one Track document to seed: relPath inside the
// folder plus the tag fields getSong returns and the listings display.
type browseTrackSeed struct {
	relPath     string // inside the folder, e.g. "/Sub/deep song.mp3"
	title       string
	artist      string
	album       string
	genre       string
	year        int
	trackNumber int
}

// browseSeedTrack inserts a live, tag-clean Track document under the folder's
// physical location with the derived albumId/artistId, matching the indexes
// and state the visibility rule reads from data-model.md (deleted=false, no
// tagError). Returns the stable song id (the _id, a 24-hex ObjectID).
func browseSeedTrack(t *testing.T, db *mongo.Database, f browseFolder, s browseTrackSeed) bson.ObjectID {
	t.Helper()

	physicalPath := f.physical(s.relPath)
	albumId, artistId := browseGroupIDs(s.artist, s.artist, s.album)

	track := music.Track{
		Id:           bson.NewObjectID(),
		ProviderId:   f.physicalProviderId(),
		Path:         physicalPath,
		Dir:          path.Dir(physicalPath),
		Size:         4711,
		ModTime:      time.Now().UnixMilli(),
		Mime:         "audio/mpeg",
		Suffix:       "mp3",
		Title:        s.title,
		Artist:       s.artist,
		Album:        s.album,
		AlbumArtist:  s.artist,
		Genre:        s.genre,
		Year:         s.year,
		Track:        s.trackNumber,
		Disc:         1,
		DurationMs:   245000,
		BitRateKbps:  320,
		SampleRateHz: 44100,
		Channels:     2,
		AlbumId:      albumId,
		ArtistId:     artistId,
		Search:       strings.ToLower(s.title + " " + s.artist + " " + s.album),
		CreatedAt:    time.Now().UnixMilli(),
	}
	_, err := db.Collection("tracks").InsertOne(context.Background(), track)
	require.NoError(t, err)

	return track.Id
}

// browseStartProvider brings up the music provider for a browse test: it
// wipes this run's own records, seeds the given Music Folders directly into
// Mongo (filling in each folder's id in place), installs the stub Space
// resolver and only then starts the provider, so the startup prefix-cache
// refresh resolves the seeded folders. Cleanup removes the seeded records
// again, keeping the shared collections isolated per test.
func browseStartProvider(t *testing.T, accessible map[string][]string, folders []browseFolder) (*nats.Conn, *mongo.Database) {
	t.Helper()

	userIds := make([]string, 0, len(accessible))
	for userId := range accessible {
		userIds = append(userIds, userId)
	}
	providerIds := make([]string, 0, len(folders))
	for _, f := range folders {
		pid := f.physicalProviderId()
		found := false
		for _, existing := range providerIds {
			found = found || existing == pid
		}
		if !found {
			providerIds = append(providerIds, pid)
		}
	}

	provider, nc, db := getMusicProvider(t)

	wipe := func() {
		ctx := context.Background()
		_, err := db.Collection("musicFolders").DeleteMany(ctx, bson.M{"userId": bson.M{"$in": userIds}})
		require.NoError(t, err)
		_, err = db.Collection("tracks").DeleteMany(ctx, bson.M{"providerId": bson.M{"$in": providerIds}})
		require.NoError(t, err)
	}
	wipe()

	for i := range folders {
		folders[i].id = bson.NewObjectID()
		_, err := db.Collection("musicFolders").InsertOne(context.Background(), bson.M{
			"_id":                folders[i].id,
			"userId":             folders[i].userId,
			"spaceProviderId":    folders[i].spaceProviderId,
			"path":               folders[i].path,
			"physicalProviderId": folders[i].physicalProviderId(),
			"physicalPath":       path.Join("/mounted/"+folders[i].spaceProviderId, folders[i].path),
			"backfillDone":       true,
			"backfillCursor":     "",
			"rescanRunning":      false,
			"createdAt":          time.Now().UnixMilli(),
		})
		require.NoError(t, err)
	}

	subscribeSpaceResolve(t, nc, accessible)

	require.NoError(t, provider.Start())
	t.Cleanup(func() {
		provider.Stop()
		nc.Close()
		wipe()
	})

	return nc, db
}

// ---------------------------------------------------------------------------
// (1) getMusicFolders returns the caller's folders
// ---------------------------------------------------------------------------

// browseMusicFoldersPayload decodes the getMusicFolders payload. Local
// mirror, because spec.MusicFolder pins ID as an int (gonic heritage) while
// research.md R6 keys Music Folders by their 24-hex ObjectID - decoding
// through the copied struct would reject exactly the ids the contract
// demands.
type browseMusicFoldersPayload struct {
	MusicFolders *struct {
		List []struct {
			ID   string `json:"id"`
			Name string `json:"name,omitempty"`
		} `json:"musicFolder"`
	} `json:"musicFolders,omitempty"`
}

// browseGetMusicFolders calls getMusicFolders once and returns the decoded
// folder entries. It fails cleanly - naming the method and error code - while
// the handler is still unimplemented (the red state of this work package).
func browseGetMusicFolders(t *testing.T, nc *nats.Conn, userId string) []browseMusicFoldersEntry {
	t.Helper()

	res := subsonicCall(t, nc, userId, "getMusicFolders", nil)
	if res != nil && res.Error != nil {
		require.FailNowf(t, "unexpected Subsonic error",
			"getMusicFolders must be implemented by the music service (until the browse handlers land), got error %d: %s",
			res.Error.Code, res.Error.Message)
	}
	require.Nil(t, res.Error, "getMusicFolders must succeed, got %+v", res.Error)

	payload := browseMusicFoldersPayload{}
	require.NoErrorf(t, json.Unmarshal(res.Body, &payload),
		"decoding getMusicFolders body: %s", res.Body)
	if payload.MusicFolders == nil {
		return nil
	}
	entries := make([]browseMusicFoldersEntry, 0, len(payload.MusicFolders.List))
	for _, f := range payload.MusicFolders.List {
		entries = append(entries, browseMusicFoldersEntry{ID: f.ID, Name: f.Name})
	}
	return entries
}

type browseMusicFoldersEntry struct {
	ID   string
	Name string
}

// TestBrowseGetMusicFoldersReturnsCallerFoldersOnly covers T030 bullet 1:
// getMusicFolders lists exactly the caller's Music Folders - never another
// user's - keyed by their 24-hex ObjectIDs (R6), and empty for a user without
// folders.
func TestBrowseGetMusicFoldersReturnsCallerFoldersOnly(t *testing.T) {
	requireIntegration(t)

	const alice = "browse-mf-alice"
	const bob = "browse-mf-bob"
	const stranger = "browse-mf-stranger"

	folders := []browseFolder{
		{userId: alice, spaceProviderId: "sp-br-mfa", path: "/Rock"},
		{userId: alice, spaceProviderId: "sp-br-mfa", path: "/Jazz"},
		{userId: bob, spaceProviderId: "sp-br-mfb", path: "/Classical"},
	}
	accessible := map[string][]string{
		alice: {"sp-br-mfa"},
		bob:   {"sp-br-mfb"},
	}
	nc, _ := browseStartProvider(t, accessible, folders)

	aliceFolders := browseGetMusicFolders(t, nc, alice)
	require.Len(t, aliceFolders, 2, "getMusicFolders returns the caller's complete set")
	ids := make([]string, 0, 2)
	for _, f := range aliceFolders {
		require.Truef(t, browseHex24.MatchString(f.ID),
			"musicFolderId must be the folder's 24-hex ObjectID per R6, got %q", f.ID)
		ids = append(ids, f.ID)
	}
	require.ElementsMatch(t, []string{folders[0].id.Hex(), folders[1].id.Hex()}, ids,
		"only alice's two folders come back, no foreign ones")

	bobFolders := browseGetMusicFolders(t, nc, bob)
	require.Len(t, bobFolders, 1, "getMusicFolders returns the caller's complete set")
	require.Equal(t, folders[2].id.Hex(), bobFolders[0].ID)

	strangerFolders := browseGetMusicFolders(t, nc, stranger)
	require.Empty(t, strangerFolders, "a user without folders sees none of anyone's folders (FR-002)")
}

// ---------------------------------------------------------------------------
// (2) getIndexes/getMusicDirectory derive the tree from track dirs (R6)
// ---------------------------------------------------------------------------

// TestBrowseDirectoryTreeDerivedFromTrackDirs covers T030 bullet 2:
// getIndexes at the folder root and getMusicDirectory below it derive the
// children from live tracks' dir values (R6) - nested children appear under
// their parent directory id, directory ids encode the musicFolderId plus the
// relative path (never a physical location), and folders/directories without
// visible tracks do not appear.
func TestBrowseDirectoryTreeDerivedFromTrackDirs(t *testing.T) {
	requireIntegration(t)

	const userId = "browse-tree-user"

	folders := []browseFolder{
		{userId: userId, spaceProviderId: "sp-br-tree", path: "/Albums"},
		{userId: userId, spaceProviderId: "sp-br-tree", path: "/Quiet"},
	}
	accessible := map[string][]string{userId: {"sp-br-tree"}}
	nc, db := browseStartProvider(t, accessible, folders)

	albums := folders[0]
	quiet := folders[1]

	rootSong := browseSeedTrack(t, db, albums, browseTrackSeed{
		relPath: "/root song.mp3", title: "Root Song", artist: "Tree Artist", album: "Tree Album",
	})
	browseSeedTrack(t, db, albums, browseTrackSeed{
		relPath: "/Sub/deep song.mp3", title: "Deep Song", artist: "Tree Artist", album: "Tree Album",
	})
	require.NotEmpty(t, rootSong)

	rootDirId := albums.dirID(t, "")
	subDirId := albums.dirID(t, "/Sub")

	// getIndexes at the folder root answers with the typed indexes payload;
	// the artist/album grouping inside it belongs to T041, so only the shape
	// is asserted here.
	indexesOut := browseCall(t, nc, userId, "getIndexes", browseParams("musicFolderId", albums.id.Hex()))
	require.NotNil(t, indexesOut.Indexes, "getIndexes must carry the indexes element")

	// The folder root: its own id, holding the root-level track and the
	// nested "Sub" directory - never a flat list of everything underneath.
	rootOut := browseCall(t, nc, userId, "getMusicDirectory", browseParams("id", rootDirId))
	require.NotNil(t, rootOut.Directory, "getMusicDirectory must carry the directory element")
	root := rootOut.Directory
	require.Equal(t, rootDirId, browseDerefString(root.ID), "the root directory reports its own id")
	require.Len(t, root.Children, 2, "the root holds the root-level track and the Sub directory")

	var gotRootSong *spec.TrackChild
	var subDir *spec.TrackChild
	for _, child := range root.Children {
		if child.IsDir {
			require.Nil(t, subDir, "exactly one child directory")
			subDir = child
		} else {
			require.Nil(t, gotRootSong, "exactly one root-level track")
			gotRootSong = child
		}
	}
	require.NotNil(t, gotRootSong, "the root-level track is a child of the root directory")
	require.NotNil(t, subDir, "the nested directory is a child of its parent directory")
	require.Equal(t, rootSong.Hex(), browseDerefString(gotRootSong.ID))
	require.NotEmpty(t, browseDerefString(subDir.ID), "the child directory carries an id")

	// Nested children appear under their parent dir id: the child's id is a
	// directory id encoding the musicFolderId and the relative path below the
	// folder - never a physical path (R6, contracts Id formats).
	subParsed, err := specid.New(browseDerefString(subDir.ID))
	require.NoError(t, err, "a directory child must carry a `d:`-prefixed directory id")
	require.Equal(t, specid.Directory, subParsed.Type)
	folderId, err := subParsed.FolderID()
	require.NoError(t, err)
	require.Equal(t, albums.id.Hex(), folderId,
		"the directory id encodes the musicFolderId, not a physical path")
	relPath, err := subParsed.RelPath()
	require.NoError(t, err)
	require.Equal(t, "Sub", relPath, "nested children appear under their parent dir id")

	// Descending into "Sub" shows only its own track, parented at the root.
	subOut := browseCall(t, nc, userId, "getMusicDirectory", browseParams("id", subDirId))
	require.NotNil(t, subOut.Directory, "getMusicDirectory must carry the directory element")
	sub := subOut.Directory
	require.Equal(t, subDirId, browseDerefString(sub.ID))
	require.Equal(t, rootDirId, browseDerefString(sub.ParentID), "the nested directory is parented at the root")
	require.Len(t, sub.Children, 1, "only the track living directly in Sub")
	require.False(t, sub.Children[0].IsDir)

	// R6: the tree is derived from track dirs, so directories without
	// visible tracks do not appear - the empty folder's root is valid but
	// childless.
	quietOut := browseCall(t, nc, userId, "getMusicDirectory", browseParams("id", quiet.dirID(t, "")))
	require.NotNil(t, quietOut.Directory, "getMusicDirectory must carry the directory element")
	require.Empty(t, quietOut.Directory.Children, "a folder without music lists no phantom children")

	require.Equal(t, "Root Song", gotRootSong.Title)
	require.Equal(t, "Deep Song", sub.Children[0].Title)
}

// ---------------------------------------------------------------------------
// (3) getSong returns tag fields; child paths are Space paths
// ---------------------------------------------------------------------------

// TestBrowseGetSongReturnsTagsAndSpacePath covers T030 bullet 3: getSong
// returns the track's tag fields, the song id is the Track _id as a 24-hex
// ObjectID, and any child/path element carries the Space path
// (`<spaceProviderId>/<path in space>`, contracts/subsonic-api.md "Id
// formats"), never the physical one.
func TestBrowseGetSongReturnsTagsAndSpacePath(t *testing.T) {
	requireIntegration(t)

	const userId = "browse-song-user"

	folders := []browseFolder{
		{userId: userId, spaceProviderId: "sp-br-song", path: "/Songs"},
	}
	accessible := map[string][]string{userId: {"sp-br-song"}}
	nc, db := browseStartProvider(t, accessible, folders)

	songs := folders[0]

	seed := browseTrackSeed{
		relPath:     "/Tagged Song.mp3",
		title:       "Tagged Song",
		artist:      "Seeded Artist",
		album:       "Seeded Album",
		genre:       "Electronic",
		year:        2001,
		trackNumber: 7,
	}
	songId := browseSeedTrack(t, db, songs, seed)

	out := browseCall(t, nc, userId, "getSong", browseParams("id", songId.Hex()))
	require.NotNil(t, out.Track, "getSong must carry the song element")
	song := out.Track

	require.NotNil(t, song.ID)
	require.Equal(t, songId.Hex(), *song.ID, "the song id is the Track _id (24-hex ObjectID)")
	require.Equal(t, "Tagged Song", song.Title)
	require.Equal(t, "Seeded Artist", song.Artist)
	require.Equal(t, "Seeded Album", song.Album)
	require.Equal(t, "Electronic", song.Genre)
	require.Equal(t, 2001, song.Year)
	require.Equal(t, 7, song.TrackNumber)
	require.Equal(t, 320, song.BitRate)
	require.Equal(t, "audio/mpeg", song.ContentType)
	require.Equal(t, "mp3", song.Suffix)
	require.Equal(t, 4711, song.Size)

	// The path is the Space path rooted at the Space provider id, never the
	// physical location. Leading-slash-tolerant: the contract pins
	// `<spaceProviderId>/<path in space>`, not whether a leading "/" is kept.
	require.NotEmpty(t, song.Path, "child elements carry the Space path")
	require.NotContains(t, song.Path, "physical-", "child path must never leak the physical provider")
	require.NotContains(t, song.Path, "/mounted/", "child path must never leak the physical mount")

	trimmed := strings.TrimPrefix(song.Path, "/")
	require.Truef(t, strings.HasPrefix(trimmed, songs.spaceProviderId+"/"),
		"the child path leads with the Space provider id (%q), got %q", songs.spaceProviderId, song.Path)
	inSpace := strings.TrimPrefix(trimmed, songs.spaceProviderId)
	require.Equal(t, songs.path+"/Tagged Song.mp3", inSpace,
		"below the provider id, the path is the path in space")
}

// ---------------------------------------------------------------------------
// (4) search3 with query="" pages through all visible tracks
// ---------------------------------------------------------------------------

// TestBrowseSearch3EmptyQueryPagesAllVisibleTracks covers T030 bullet 4:
// search3 with query="" lists everything visible (contracts/subsonic-api.md:
// 'query="" lists everything (paged), as clients doing a full sync expect'),
// paging consistently via songOffset/songCount across multiple pages with the
// returned counts adding up to the full visible set exactly once.
func TestBrowseSearch3EmptyQueryPagesAllVisibleTracks(t *testing.T) {
	requireIntegration(t)

	const userId = "browse-search-user"

	folders := []browseFolder{
		{userId: userId, spaceProviderId: "sp-br-search", path: "/Library"},
	}
	accessible := map[string][]string{userId: {"sp-br-search"}}
	nc, db := browseStartProvider(t, accessible, folders)

	lib := folders[0]

	expectedIds := make([]string, 0, 5)
	for i := 1; i <= 5; i++ {
		relPath := fmt.Sprintf("/Track %02d.mp3", i)
		if i%2 == 0 {
			relPath = fmt.Sprintf("/Disc %d/Track %02d.mp3", i/2, i)
		}
		id := browseSeedTrack(t, db, lib, browseTrackSeed{
			relPath: relPath,
			title:   fmt.Sprintf("Page Song %02d", i),
			artist:  "Paging Artist",
			album:   "Paging Album",
		})
		expectedIds = append(expectedIds, id.Hex())
	}
	require.Len(t, expectedIds, 5)

	const pageSize = 2
	seen := map[string]bool{}
	offset := 0
	pages := 0
	for {
		pageOut := browseCall(t, nc, userId, "search3", browseParams(
			"query", "",
			"songCount", strconv.Itoa(pageSize),
			"songOffset", strconv.Itoa(offset),
		))
		require.NotNil(t, pageOut.SearchResultThree, "search3 must carry the searchResult3 element")
		songs := pageOut.SearchResultThree.Tracks

		// Paging arithmetic: a page never exceeds songCount, stops where the
		// visible set runs out, and every entry is new.
		require.LessOrEqualf(t, len(songs), pageSize,
			"a page never returns more than songCount=%d entries", pageSize)
		wantHere := len(expectedIds) - offset
		if wantHere > pageSize {
			wantHere = pageSize
		}
		if wantHere < 0 {
			wantHere = 0
		}
		require.Lenf(t, songs, wantHere,
			"page at offset %d carries the remaining %d visible tracks, capped at songCount", offset, wantHere)

		for _, song := range songs {
			require.NotNil(t, song.ID)
			require.Falsef(t, seen[*song.ID], "track %s listed twice across pages", *song.ID)
			seen[*song.ID] = true
		}
		offset += len(songs)
		pages++
		if len(songs) < pageSize {
			break
		}
		require.Less(t, pages, 10, "paging must terminate")
	}

	require.GreaterOrEqual(t, pages, 2, "5 visible tracks at 2 per page span at least two pages")
	require.Len(t, seen, len(expectedIds), "every visible track appears exactly once")
	for _, id := range expectedIds {
		require.Truef(t, seen[id], "visible track %s is served by the empty-query listing", id)
	}
}

// ---------------------------------------------------------------------------
// (5) a nested-folder overlap doesn't list a track twice
// ---------------------------------------------------------------------------

// TestBrowseNestedFolderDoesNotListTrackTwice covers T030 bullet 5: a track
// reachable through a nested-folder overlap - here a Music Folder and one
// nested inside it, same user - appears exactly once in the results, not
// once per folder that covers it.
func TestBrowseNestedFolderDoesNotListTrackTwice(t *testing.T) {
	requireIntegration(t)

	const userId = "browse-nest-user"

	folders := []browseFolder{
		{userId: userId, spaceProviderId: "sp-br-nest", path: "/Library"},
		{userId: userId, spaceProviderId: "sp-br-nest", path: "/Library/Rock"},
	}
	accessible := map[string][]string{userId: {"sp-br-nest"}}
	nc, db := browseStartProvider(t, accessible, folders)

	lib := folders[0]

	tracks := []browseTrackSeed{
		{relPath: "/Top Track.mp3", title: "Top Track", artist: "Nest Artist", album: "Nest Album"},
		{relPath: "/Rock/Rock Track.mp3", title: "Rock Track", artist: "Nest Artist", album: "Nest Album"},
		{relPath: "/Rock/Deeper/Nested Track.mp3", title: "Nested Track", artist: "Nest Artist", album: "Nest Album"},
	}
	expectedIds := make([]string, 0, len(tracks))
	for _, s := range tracks {
		expectedIds = append(expectedIds, browseSeedTrack(t, db, lib, s).Hex())
	}

	out := browseCall(t, nc, userId, "search3", browseParams("query", "", "songCount", "50"))
	require.NotNil(t, out.SearchResultThree, "search3 must carry the searchResult3 element")
	songs := out.SearchResultThree.Tracks

	seen := map[string]bool{}
	for _, song := range songs {
		require.NotNil(t, song.ID)
		require.Falsef(t, seen[*song.ID],
			"track %s lies under both /Library and /Library/Rock but was listed twice", *song.ID)
		seen[*song.ID] = true
	}
	for i, s := range tracks {
		require.Truef(t, seen[expectedIds[i]],
			"the track %s is visible and must be listed exactly once", s.relPath)
	}
	require.Len(t, songs, len(tracks), "each visible track appears once despite the nested-folder overlap")
}
