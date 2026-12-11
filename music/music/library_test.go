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
	"encoding/base64"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
	"umbasa.net/seraph/subsonic/spec"
	"umbasa.net/seraph/subsonic/specid"
)

// Unit tests for the browse handlers' pure core in library.go (T038): the
// directory-id encode/decode helpers (research.md R6), the folder-relative
// path helpers, the subtree filter and the TrackChild builder. Everything
// here runs without NATS, Mongo or Docker.

func TestDirectoryIDRoundTrip(t *testing.T) {
	folderHex := "6617cd6f1c5f4a2b3c4d5e6f" // any 24-hex ObjectID hex

	for _, relPath := range []string{"", "jazz", "jazz/live", "Sub", "a b/c"} {
		encoded, ok := encodeDirectoryID(folderHex, relPath)
		if !ok {
			t.Fatalf("encodeDirectoryID(%q) failed", relPath)
		}
		if !strings.HasPrefix(encoded, "d:") {
			t.Errorf("directory id %q must carry the d: prefix", encoded)
		}

		gotFolder, gotRel, ok := parseDirectoryID(encoded)
		if !ok {
			t.Fatalf("parseDirectoryID(%q) rejected its own encoding", encoded)
		}
		if gotFolder != folderHex {
			t.Errorf("relPath %q: folderId = %q, want %q", relPath, gotFolder, folderHex)
		}
		if gotRel != relPath {
			t.Errorf("folderId %q: relPath = %q, want %q", folderHex, gotRel, relPath)
		}
	}
}

func TestDirectoryIDEncodingMatchesSpecid(t *testing.T) {
	// The ids the handlers emit must be exactly the ids specid computes -
	// the shared encoder is the contract (contracts/subsonic-api.md,
	// "Id formats"), the same one browse_integration_test.go verifies with.
	folderHex := "6617cd6f1c5f4a2b3c4d5e6f"
	want, err := specid.NewDirectoryID(folderHex, "Sub")
	if err != nil {
		t.Fatal(err)
	}
	got, ok := encodeDirectoryID(folderHex, "Sub")
	if !ok || got != want.String() {
		t.Errorf("encodeDirectoryID = (%q, %v), want %q", got, ok, want.String())
	}
}

func TestParseDirectoryIDToleratesLeadingSlash(t *testing.T) {
	// The id grammar (musicFolderId + "/" + relPath) admits relPaths written
	// with or without a leading "/" - both spellings name the same directory
	// (the T030 fixtures build nested ids with a leading slash).
	folderHex := "6617cd6f1c5f4a2b3c4d5e6f"
	for _, payload := range []string{folderHex + "/Sub", folderHex + "//Sub"} {
		raw := "d:" + base64.URLEncoding.WithPadding(base64.NoPadding).EncodeToString([]byte(payload))
		gotFolder, gotRel, ok := parseDirectoryID(raw)
		if !ok || gotFolder != folderHex || gotRel != "Sub" {
			t.Errorf("parseDirectoryID(%q) = (%q, %q, %v), want (%q, Sub, true)", raw, gotFolder, gotRel, ok, folderHex)
		}
	}
}

func TestParseDirectoryIDRejectsInvalid(t *testing.T) {
	folderHex := "6617cd6f1c5f4a2b3c4d5e6f"

	// raw directory ids an attacker (or a buggy client) could send: every
	// one of these must be rejected, exactly like an unknown id.
	for _, raw := range []string{
		"",                        // empty
		"d:",                      // empty payload
		"d:!!!not-base64!!!",      // undecodable payload
		bson.NewObjectID().Hex(),  // a song id: not a directory id
		"al-000000000000000000a1", // an album id
		"ar-000000000000000000b1", // an artist id
		"garbage",                 // not any known id shape
	} {
		if _, _, ok := parseDirectoryID(raw); ok {
			t.Errorf("parseDirectoryID(%q) must be rejected", raw)
		}
	}

	// Decodable payloads whose relPath escapes the folder or is otherwise
	// not a clean relative path are rejected too.
	for _, payload := range []string{
		folderHex + "/../etc",
		folderHex + "/../../etc/passwd",
		folderHex + "/jazz/..",
		folderHex + "/jazz/./live",
		folderHex + "/jazz//live",
		folderHex + "/jazz/live/",
		folderHex + "/.",
	} {
		raw := "d:" + base64.URLEncoding.WithPadding(base64.NoPadding).EncodeToString([]byte(payload))
		if _, _, ok := parseDirectoryID(raw); ok {
			t.Errorf("parseDirectoryID(payload %q) must be rejected", payload)
		}
	}
}

func TestValidFolderRelPath(t *testing.T) {
	for _, rel := range []string{"", "jazz", "Sub", "jazz/live", "a b/c"} {
		if !validFolderRelPath(rel) {
			t.Errorf("validFolderRelPath(%q) = false, want true", rel)
		}
	}
	for _, rel := range []string{"/abs", "../x", "a/../b", ".", "..", "a/", "a//b", "./a"} {
		if validFolderRelPath(rel) {
			t.Errorf("validFolderRelPath(%q) = true, want false", rel)
		}
	}
}

func TestParentRelPath(t *testing.T) {
	// A top-level directory's parent is the folder root itself - never the
	// directory itself, which would make the id self-referencing.
	for relPath, want := range map[string]string{
		"":      "",
		"jazz":  "",
		"Sub":   "",
		"a/b":   "a",
		"a/b/c": "a/b",
	} {
		if got := parentRelPath(relPath); got != want {
			t.Errorf("parentRelPath(%q) = %q, want %q", relPath, got, want)
		}
	}
}

func TestFolderRelPathAndPhysicalDir(t *testing.T) {
	folder := resolvedFolder{
		folderId:        "6617cd6f1c5f4a2b3c4d5e6f",
		providerId:      "phys",
		path:            "/mounted/space/albums",
		spaceProviderId: "space1",
		spacePath:       "/albums",
	}

	// The folder root maps to "" / back to itself.
	if rel, ok := folder.relPathOf("/mounted/space/albums"); !ok || rel != "" {
		t.Errorf("root relPath = (%q, %v), want (\"\", true)", rel, ok)
	}
	if physDir, ok := folder.physicalDir(""); !ok || physDir != "/mounted/space/albums" {
		t.Errorf("root physicalDir = (%q, %v), want (/mounted/space/albums, true)", physDir, ok)
	}

	// A nested path round-trips.
	if rel, ok := folder.relPathOf("/mounted/space/albums/jazz/live"); !ok || rel != "jazz/live" {
		t.Errorf("nested relPath = (%q, %v), want (jazz/live, true)", rel, ok)
	}
	if physDir, ok := folder.physicalDir("jazz/live"); !ok || physDir != "/mounted/space/albums/jazz/live" {
		t.Errorf("nested physicalDir = (%q, %v), want the joined path", physDir, ok)
	}

	// Paths outside the folder (and other providers) are not found.
	if _, ok := folder.relPathOf("/mounted/space/other/x"); ok {
		t.Error("path outside the folder must not map to a relPath")
	}
	if _, ok := folder.relPathOf("/elsewhere/x"); ok {
		t.Error("path on another provider must not map to a relPath")
	}
	if _, ok := folder.physicalDir("../escape"); ok {
		t.Error("physicalDir must reject an escaping relPath")
	}
}

func TestDirectorySubtreeFilter(t *testing.T) {
	// The subtree filter composes onto the visibility rule via $and and
	// selects physDir plus everything below it - exactly, evaluated with the
	// same operator evaluator as the access tests.
	folders := []resolvedFolder{{
		folderId:   "6617cd6f1c5f4a2b3c4d5e6f",
		providerId: "phys",
		path:       "/music",
	}}
	base := visibleTracksFilter(folders)
	filter := directorySubtreeFilter(base, "phys", "/music/jazz")

	doc := func(providerId string, dir string) bson.M {
		return bson.M{"providerId": providerId, "path": dir + "/x.mp3", "dir": dir, "deleted": false, "tagError": ""}
	}

	matches := []bson.M{
		doc("phys", "/music/jazz"),           // the directory itself
		doc("phys", "/music/jazz/live"),      // nested below it
		doc("phys", "/music/jazz/live/2024"), // deeper still
	}
	for _, d := range matches {
		if !filterMatches(filter, d) {
			t.Errorf("subtree filter must match %v", d)
		}
	}

	nonMatches := []bson.M{
		doc("phys", "/music"),       // above the directory
		doc("phys", "/music/jazzx"), // sibling sorting just after the prefix
		doc("phys", "/music/jazz!"), // near-miss sibling admitted by a loose range
		doc("other", "/music/jazz"), // another provider
		doc("phys", "/elsewhere"),   // outside the music folder entirely
		// A tombstoned or tag-errored track stays invisible even under the
		// directory: the visibility rule was composed, not replaced.
		bson.M{"providerId": "phys", "path": "/music/jazz/x.mp3", "dir": "/music/jazz", "deleted": true, "tagError": ""},
		bson.M{"providerId": "phys", "path": "/music/jazz/x.mp3", "dir": "/music/jazz", "deleted": false, "tagError": "boom"},
	}
	for _, d := range nonMatches {
		if filterMatches(filter, d) {
			t.Errorf("subtree filter must not match %v", d)
		}
	}
}

func TestDirectorySubtreeFilterRootFolder(t *testing.T) {
	// A folder resolved to the physical root "/" must select every path of
	// its provider - a ["/", "/0") range would silently drop subdirectories
	// whose names start with a digit ("1rock" >= "/0").
	folders := []resolvedFolder{{
		folderId:   "6617cd6f1c5f4a2b3c4d5e6f",
		providerId: "phys",
		path:       "/",
	}}
	base := visibleTracksFilter(folders)
	filter := directorySubtreeFilter(base, "phys", "/")

	doc := func(providerId string, dir string) bson.M {
		return bson.M{"providerId": providerId, "path": dir + "/x.mp3", "dir": dir, "deleted": false, "tagError": ""}
	}
	for _, d := range []bson.M{
		doc("phys", "/"),
		doc("phys", "/1rock"),
		doc("phys", "/9to5/deep"),
		doc("phys", "/anything"),
	} {
		if !filterMatches(filter, d) {
			t.Errorf("root-folder subtree filter must match %v", d)
		}
	}
	if filterMatches(filter, doc("other", "/anything")) {
		t.Error("root-folder subtree filter must not match another provider")
	}
}

func TestFolderByID(t *testing.T) {
	folders := []resolvedFolder{
		{folderId: "6617cd6f1c5f4a2b3c4d5e6f"},
		{folderId: "7728de702d604b3c4d5e6f70"},
	}
	if _, ok := folderByID(folders, "7728de702d604b3c4d5e6f70"); !ok {
		t.Error("known folder id must be found")
	}
	// A foreign, revoked or never-existing folder id is not found - the
	// callers report that exactly like a missing id (error 70).
	if _, ok := folderByID(folders, "000000000000000000000000"); ok {
		t.Error("unknown folder id must not be found")
	}
	if _, ok := folderByID(nil, "6617cd6f1c5f4a2b3c4d5e6f"); ok {
		t.Error("no folders must find nothing")
	}
}

func TestTrackChildOf(t *testing.T) {
	folder := resolvedFolder{
		folderId:        "6617cd6f1c5f4a2b3c4d5e6f",
		providerId:      "phys",
		path:            "/mounted/space/albums",
		spaceProviderId: "space1",
		spacePath:       "/albums",
	}
	folders := []resolvedFolder{folder}

	songID := bson.NewObjectID()
	tr := Track{
		Id:          songID,
		ProviderId:  "phys",
		Path:        "/mounted/space/albums/jazz/song.mp3",
		Dir:         "/mounted/space/albums/jazz",
		Size:        4711,
		Mime:        "audio/mpeg",
		Suffix:      "mp3",
		Title:       "Jazz Song",
		Artist:      "Jazz Artist",
		Album:       "Jazz Album",
		Genre:       "Jazz",
		Year:        2001,
		Track:       7,
		Disc:        1,
		DurationMs:  245000,
		BitRateKbps: 320,
		AlbumId:     "al-000000000000000000a1",
		ArtistId:    "ar-000000000000000000b1",
	}

	child, ok := trackChildOf(folders, tr)
	if !ok {
		t.Fatal("trackChildOf rejected a visible track")
	}

	if child.ID == nil || *child.ID != songID.Hex() {
		t.Errorf("id = %v, want %q", child.ID, songID.Hex())
	}
	// The path is the SPACE path, never the physical one.
	if child.Path != "space1/albums/jazz/song.mp3" {
		t.Errorf("path = %q, want the Space path space1/albums/jazz/song.mp3", child.Path)
	}
	if strings.Contains(child.Path, "/mounted/") || strings.Contains(child.Path, "phys") {
		t.Errorf("path %q leaks the physical location", child.Path)
	}

	// parent is the directory id of the track's parent directory.
	wantParent, _ := encodeDirectoryID(folder.folderId, "jazz")
	if child.ParentID == nil || *child.ParentID != wantParent {
		t.Errorf("parent = %v, want directory id %q", child.ParentID, wantParent)
	}

	if child.Title != "Jazz Song" || child.Artist != "Jazz Artist" || child.Album != "Jazz Album" {
		t.Errorf("tag fields not carried: %+v", child)
	}
	if child.TrackNumber != 7 || child.DiscNumber != 1 || child.Year != 2001 {
		t.Errorf("track/disc/year not carried: %+v", child)
	}
	if child.Genre != "Jazz" {
		t.Errorf("genre not carried: %+v", child)
	}
	if child.Duration != 245 { // DurationMs/1000, seconds per Subsonic semantics
		t.Errorf("duration = %d, want 245 seconds", child.Duration)
	}
	if child.BitRate != 320 { // kbps
		t.Errorf("bitRate = %d, want 320 kbps", child.BitRate)
	}
	if child.ContentType != "audio/mpeg" || child.Suffix != "mp3" || child.Size != 4711 {
		t.Errorf("mime/suffix/size not carried: %+v", child)
	}
	if child.AlbumID == nil || *child.AlbumID != "al-000000000000000000a1" {
		t.Errorf("albumId = %v, want al-000000000000000000a1", child.AlbumID)
	}
	if child.ArtistID == nil || *child.ArtistID != "ar-000000000000000000b1" {
		t.Errorf("artistId = %v, want ar-000000000000000000b1", child.ArtistID)
	}
	if child.Type != spec.TypeMusic || child.MediaType != spec.MediaTypeSong {
		t.Errorf("type/mediaType = (%q, %q), want (music, song)", child.Type, child.MediaType)
	}
}

func TestTrackChildOfInvisibleTrack(t *testing.T) {
	// A track under no resolved folder cannot be built: callers report
	// that exactly like a missing track (error 70).
	tr := Track{
		Id:         bson.NewObjectID(),
		ProviderId: "phys",
		Path:       "/elsewhere/x.mp3",
		Dir:        "/elsewhere",
	}
	if _, ok := trackChildOf(nil, tr); ok {
		t.Error("trackChildOf must reject a track outside every folder")
	}
	folders := []resolvedFolder{{
		folderId:        "6617cd6f1c5f4a2b3c4d5e6f",
		providerId:      "phys",
		path:            "/mounted/space/albums",
		spaceProviderId: "space1",
		spacePath:       "/albums",
	}}
	if _, ok := trackChildOf(folders, tr); ok {
		t.Error("trackChildOf must reject a track on another provider")
	}
}

func TestTrackChildOfRootFolderTrack(t *testing.T) {
	// A track directly in the Music Folder root has the folder root as its
	// parent directory; a folder resolved to the physical root "/" still
	// yields a folder-relative path.
	folders := []resolvedFolder{
		{
			folderId:        "6617cd6f1c5f4a2b3c4d5e6f",
			providerId:      "phys",
			path:            "/mounted/space/albums",
			spaceProviderId: "space1",
			spacePath:       "/albums",
		},
		{
			folderId:        "7728de702d604b3c4d5e6f70",
			providerId:      "phys",
			path:            "/",
			spaceProviderId: "space2",
			spacePath:       "/",
		},
	}

	tr := Track{
		Id:         bson.NewObjectID(),
		ProviderId: "phys",
		Path:       "/mounted/space/albums/song.mp3",
		Dir:        "/mounted/space/albums",
	}
	child, ok := trackChildOf(folders, tr)
	if !ok {
		t.Fatal("trackChildOf rejected a visible track")
	}
	wantParent, _ := encodeDirectoryID("6617cd6f1c5f4a2b3c4d5e6f", "")
	if child.ParentID == nil || *child.ParentID != wantParent {
		t.Errorf("parent = %v, want the folder root id %q", child.ParentID, wantParent)
	}
	if child.Path != "space1/albums/song.mp3" {
		t.Errorf("path = %q, want space1/albums/song.mp3", child.Path)
	}

	// Physical root "/" folder: the relPath is the path below the mount.
	rootTrack := Track{
		Id:         bson.NewObjectID(),
		ProviderId: "phys",
		Path:       "/anything/x.mp3",
		Dir:        "/anything",
	}
	child, ok = trackChildOf(folders, rootTrack)
	if !ok {
		t.Fatal("trackChildOf rejected a track under the physical-root folder")
	}
	wantParent, _ = encodeDirectoryID("7728de702d604b3c4d5e6f70", "anything")
	if child.ParentID == nil || *child.ParentID != wantParent {
		t.Errorf("parent = %v, want directory id %q", child.ParentID, wantParent)
	}
}

func TestAndFilterKeepsVisibilityPredicates(t *testing.T) {
	folders := []resolvedFolder{{
		folderId:   "6617cd6f1c5f4a2b3c4d5e6f",
		providerId: "phys",
		path:       "/music",
	}}
	base := visibleTracksFilter(folders)
	combined := andFilter(base, bson.M{"_id": bson.NewObjectID()})

	and, ok := combined["$and"].(bson.A)
	if !ok || len(and) != 4 {
		t.Fatalf("andFilter must append to the visibility $and, got %v", combined)
	}
	// The original visibility predicates are still there.
	if _, ok := base["$and"].(bson.A); !ok || len(base["$and"].(bson.A)) != 3 {
		t.Error("visibleTracksFilter must keep its 3 base predicates")
	}
}

func TestBuildSubsonicHandlersRegistersBrowseMethods(t *testing.T) {
	// The six browse methods of T038, the twelve derived-view methods of
	// T045, the five listening-state methods of T074, the seven annotation
	// methods of T046 and the five playlist methods of T047 must be
	// registered in the dispatch table; everything else keeps reporting as
	// unsupported.
	table := buildSubsonicHandlers(&MusicProvider{})
	for _, method := range []string{
		"getMusicFolders", "getIndexes", "getMusicDirectory",
		"getSong", "search2", "search3",
		// T045 derived views:
		"getArtists", "getArtist", "getAlbum", "getGenres",
		"getAlbumList", "getAlbumList2", "getRandomSongs", "getSongsByGenre",
		"getArtistInfo", "getArtistInfo2", "getAlbumInfo", "getAlbumInfo2",
		// T074 bookmark and play-queue handlers:
		"getBookmarks", "createBookmark", "deleteBookmark",
		"getPlayQueue", "savePlayQueue",
		// T046 annotation handlers:
		"star", "unstar", "setRating", "scrobble",
		"getStarred", "getStarred2", "getNowPlaying",
		// T047 playlist handlers:
		"getPlaylists", "getPlaylist", "createPlaylist",
		"updatePlaylist", "deletePlaylist",
		// and the system methods stay registered:
		"ping", "getLicense", "getUser",
	} {
		if _, ok := table[method]; !ok {
			t.Errorf("%s must be registered in the dispatch table", method)
		}
	}
	if len(table) != 38 {
		t.Errorf("dispatch table has %d entries, want exactly 38", len(table))
	}
}

// TestParseAlbumListType covers the type/order mapping of every
// getAlbumList2 type of contracts/subsonic-api.md: all ten are recognized
// (case-insensitively), an absent type defaults to alphabeticalByName and
// an unrecognized one is rejected.
func TestParseAlbumListType(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want albumListKind
		ok   bool
	}{
		{"", albumListAlphabeticalByName, true},
		{"random", albumListRandom, true},
		{"newest", albumListNewest, true},
		{"highest", albumListHighest, true},
		{"frequent", albumListFrequent, true},
		{"recent", albumListRecent, true},
		{"alphabeticalByName", albumListAlphabeticalByName, true},
		{"alphabeticalByArtist", albumListAlphabeticalByArtist, true},
		{"starred", albumListStarred, true},
		{"byYear", albumListByYear, true},
		{"byGenre", albumListByGenre, true},
		{"NEWEST", albumListNewest, true},
		{"  frequent ", albumListFrequent, true},
		{"bogus", albumListAlphabeticalByName, false},
	} {
		got, ok := parseAlbumListType(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseAlbumListType(%q) = (%v, %v), want (%v, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}

	// Every ordered kind has a sort spec, random does not.
	for _, kind := range []albumListKind{
		albumListAlphabeticalByName, albumListAlphabeticalByArtist, albumListNewest,
		albumListHighest, albumListFrequent, albumListRecent, albumListStarred,
		albumListByYear, albumListByGenre,
	} {
		if _, ordered := albumListSort(kind); !ordered {
			t.Errorf("album list kind %v must have a sort spec", kind)
		}
	}
	if _, ordered := albumListSort(albumListRandom); ordered {
		t.Error("random must not carry a sort spec")
	}
}

// TestValidDerivedViewIDs checks the al-/ar- id grammar of
// contracts/subsonic-api.md ("Id formats").
func TestValidDerivedViewIDs(t *testing.T) {
	validAlbum := "al-0123456789abcdef0123"
	validArtist := "ar-0123456789abcdef0123"
	if !validAlbumID(validAlbum) || validAlbumID(validArtist) {
		t.Error("well-formed ids must validate under their own grammar")
	}
	if !validArtistID(validArtist) || validArtistID(validAlbum) {
		t.Error("well-formed ids must validate under their own grammar")
	}
	for _, bad := range []string{
		"", "al-", "al-0123456789abcdef012", "al-0123456789abcdef01234",
		"ar-0123456789ABCDEF0123", "al-0123456789abcdeF0123", "xx-0123456789abcdef0123",
		" d:abc", validAlbum + "/x",
	} {
		if validAlbumID(bad) {
			t.Errorf("album id %q must be rejected", bad)
		}
		if validArtistID(strings.ReplaceAll(bad, "al-", "ar-")) && strings.HasPrefix(bad, "al-") {
			t.Errorf("artist id %q must be rejected", bad)
		}
	}
}

// TestPickMostFrequentGenre covers the tie rules of the album's genre
// derivation: highest count wins, ties prefer a non-empty genre, then the
// lexicographically smallest name.
func TestPickMostFrequentGenre(t *testing.T) {
	for _, tc := range []struct {
		name    string
		buckets []genreBucket
		want    string
	}{
		{"single", []genreBucket{{G: "Rock", N: 3}}, "Rock"},
		{"highest count wins", []genreBucket{{G: "Jazz", N: 1}, {G: "Rock", N: 5}}, "Rock"},
		{"tie prefers non-empty", []genreBucket{{G: "", N: 2}, {G: "Pop", N: 2}}, "Pop"},
		{"tie smallest name", []genreBucket{{G: "Soul", N: 2}, {G: "Funk", N: 2}}, "Funk"},
		{"empty histogram", nil, ""},
	} {
		if got := pickMostFrequentGenre(tc.buckets); got != tc.want {
			t.Errorf("%s: pickMostFrequentGenre(%v) = %q, want %q", tc.name, tc.buckets, got, tc.want)
		}
	}
}

// TestArtistIndexes folds sorted artists into letter indexes: an artist
// files under its first ASCII letter upper-cased (digits skipped, so
// "1st Bank" files under S), names without any letter under "#".
func TestArtistIndexes(t *testing.T) {
	artists := []*spec.Artist{
		{ID: strPtr("a1"), Name: "Alice"},
		{ID: strPtr("b1"), Name: "Banana"},
		{ID: strPtr("b2"), Name: "beatles"},
		{ID: strPtr("u1"), Name: "Unknown Artist"},
		{ID: strPtr("h1"), Name: "1st Bank"},
		{ID: strPtr("p1"), Name: "!!!"},
	}
	indexes := artistIndexes(artists)

	var letters []string
	for _, index := range indexes {
		letters = append(letters, index.Name)
	}
	want := []string{"A", "B", "U", "S", "#"}
	if len(letters) != len(want) {
		t.Fatalf("index letters = %v, want %v", letters, want)
	}
	for i, letter := range want {
		if letters[i] != letter {
			t.Errorf("index %d = %q, want %q", i, letters[i], letter)
		}
	}

	var flat []*spec.Artist
	for _, index := range indexes {
		flat = append(flat, index.Artists...)
	}
	if len(flat) != len(artists) {
		t.Errorf("flattened %d artists, want %d", len(flat), len(artists))
	}
}

func strPtr(s string) *string { return &s }

func TestSubsonicErrorHelpers(t *testing.T) {
	// Not-found is always the plain 70 - never 40 or 50 - and the internal
	// error carries no internals.
	if e := subsonicNotFound(); e.Code != 70 {
		t.Errorf("subsonicNotFound code = %d, want 70", e.Code)
	}
	if e := subsonicMissingParam("id"); e.Code != 10 {
		t.Errorf("subsonicMissingParam code = %d, want 10", e.Code)
	}
	if e := subsonicInternal(); e.Code != 0 || strings.Contains(e.Message, "mongo") {
		t.Errorf("subsonicInternal = %+v, want code 0 with an opaque message", e)
	}
}
