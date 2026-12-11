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

// Smoke test for the T038 browse handlers (WP-038): the full client round
// trip through the real harness - getMusicFolders -> directory id ->
// getMusicDirectory -> getSong - and a search3 walk with songCount=1 that
// visits every visible track exactly once. It complements the official T030
// tests (which page with songCount=2 and never chain the calls); here the
// ids produced by one call feed straight into the next, the way a client
// browses. Helpers come from browse_integration_test.go (same package).

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"umbasa.net/seraph/subsonic/spec"
)

func TestBrowseSmokeRoundTripWalksEveryTrackOnce(t *testing.T) {
	requireIntegration(t)

	const userId = "browse-smoke-user"

	folders := []browseFolder{
		{userId: userId, spaceProviderId: "sp-br-smoke", path: "/Mix"},
	}
	accessible := map[string][]string{userId: {"sp-br-smoke"}}
	nc, db := browseStartProvider(t, accessible, folders)
	folder := folders[0] // browseStartProvider fills in the seeded _id in place

	var wantIds []string
	wantIds = append(wantIds, browseSeedTrack(t, db, folder, browseTrackSeed{
		relPath: "/top.mp3", title: "Top", artist: "Smoke Artist", album: "Smoke Album",
	}).Hex())
	wantIds = append(wantIds, browseSeedTrack(t, db, folder, browseTrackSeed{
		relPath: "/Sub/nested.mp3", title: "Nested", artist: "Smoke Artist", album: "Smoke Album",
	}).Hex())

	// 1. getMusicFolders -> the caller's folder id.
	listed := browseGetMusicFolders(t, nc, userId)
	require.Len(t, listed, 1)
	folderId := listed[0].ID
	require.Regexp(t, `^[0-9a-f]{24}$`, folderId)

	// 2. The folder root browses to its children: the root-level track and
	// the Sub directory.
	rootOut := browseCall(t, nc, userId, "getMusicDirectory", browseParams("id", folder.dirID(t, "")))
	require.NotNil(t, rootOut.Directory)
	require.Len(t, rootOut.Directory.Children, 2)

	var trackChild, dirChild *spec.TrackChild
	for _, child := range rootOut.Directory.Children {
		if child.IsDir {
			dirChild = child
		} else {
			trackChild = child
		}
	}
	require.NotNil(t, trackChild)
	require.NotNil(t, dirChild)
	require.Equal(t, wantIds[0], *trackChild.ID)

	// 3. The track child resolves back through getSong.
	songOut := browseCall(t, nc, userId, "getSong", browseParams("id", *trackChild.ID))
	require.NotNil(t, songOut.Track)
	require.Equal(t, "Top", songOut.Track.Title)
	require.NotContains(t, songOut.Track.Path, "/mounted/")

	// 4. Descending into the directory lists its own track only.
	subOut := browseCall(t, nc, userId, "getMusicDirectory", browseParams("id", *dirChild.ID))
	require.NotNil(t, subOut.Directory)
	require.Len(t, subOut.Directory.Children, 1)
	require.False(t, subOut.Directory.Children[0].IsDir)
	require.Equal(t, wantIds[1], *subOut.Directory.Children[0].ID)
	require.Equal(t, folder.dirID(t, "Sub"), *dirChild.ID,
		"the child directory id navigates to the same directory")

	// 5. search3 with songCount=1 walks every visible track exactly once.
	seen := map[string]int{}
	offset := 0
	for pages := 0; ; pages++ {
		pageOut := browseCall(t, nc, userId, "search3", browseParams(
			"query", "",
			"songCount", "1",
			"songOffset", strconv.Itoa(offset),
		))
		require.NotNil(t, pageOut.SearchResultThree)
		songs := pageOut.SearchResultThree.Tracks
		if len(songs) == 0 {
			break
		}
		require.Len(t, songs, 1, "songCount=1 pages one track at a time")
		seen[*songs[0].ID]++
		offset += len(songs)
		require.Less(t, pages, 10, "the walk terminates")
	}
	require.Len(t, seen, len(wantIds), "every visible track walked exactly once")
	for _, id := range wantIds {
		require.Equal(t, 1, seen[id], "track %s visited exactly once", id)
	}
}
