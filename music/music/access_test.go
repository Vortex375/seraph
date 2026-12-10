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
	"log/slog"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
	"umbasa.net/seraph/spaces/spaces"
)

// Unit tests for the access-control core in access.go: folder containment,
// Space<->physical translation, the visibility-rule filter composition and
// the drop-on-failure resolution behavior. Everything here runs without
// NATS, Mongo or Docker: the resolve step is driven through the
// resolveMusicFolders seam, and the Mongo filter is evaluated by a small
// in-test evaluator that understands exactly the operators
// visibleTracksFilter emits ($and/$or, equality, $in, $ne, $gte/$lt ranges
// over strings - which is Mongo's own binary/byte order for strings).

func newTestProvider() *MusicProvider {
	return &MusicProvider{log: slog.New(slog.DiscardHandler)}
}

func TestResolvedFolderContains(t *testing.T) {
	// A folder resolved to the physical root matches every path below it.
	root := resolvedFolder{providerId: "dir", path: "/", spaceProviderId: "s1", spacePath: "/"}
	rest, ok := root.contains("dir", "/anything/x.flac")
	if !ok || rest != "/anything/x.flac" {
		t.Errorf("root folder: got (%q, %v), want (/anything/x.flac, true)", rest, ok)
	}
	if _, ok := root.contains("other", "/x.flac"); ok {
		t.Error("root folder must not match a different providerId")
	}

	folder := resolvedFolder{providerId: "dir", path: "/music", spaceProviderId: "s1", spacePath: "/music"}

	tests := []struct {
		name     string
		provider string
		path     string
		wantRest string
		wantOk   bool
	}{
		{"exact folder root matches", "dir", "/music", "", true},
		{"directly below root", "dir", "/music/a.flac", "/a.flac", true},
		{"nested below root", "dir", "/music/sub/b.flac", "/sub/b.flac", true},
		{"sibling sharing the name prefix is NOT contained", "dir", "/music2/x.flac", "", false},
		{"prefix-extension is NOT contained", "dir", "/musicx/y.flac", "", false},
		{"shorter prefix is NOT contained", "dir", "/mus", "", false},
		{"unrelated path", "dir", "/other/x.flac", "", false},
		{"different provider", "other", "/music/a.flac", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rest, ok := folder.contains(tc.provider, tc.path)
			if ok != tc.wantOk || rest != tc.wantRest {
				t.Errorf("contains(%q, %q) = (%q, %v), want (%q, %v)", tc.provider, tc.path, rest, ok, tc.wantRest, tc.wantOk)
			}
		})
	}
}

func TestJoinSpacePath(t *testing.T) {
	tests := []struct {
		spacePath string
		rest      string
		want      string
	}{
		{"/music", "", "/music"},
		{"/", "", "/"},
		{"", "a/b.flac", "/a/b.flac"},
		{"/music", "/sub/b.flac", "/music/sub/b.flac"},
		{"music", "a.flac", "/music/a.flac"},
		{"/music", "", "/music"},
	}
	for _, tc := range tests {
		if got := joinSpacePath(tc.spacePath, tc.rest); got != tc.want {
			t.Errorf("joinSpacePath(%q, %q) = %q, want %q", tc.spacePath, tc.rest, got, tc.want)
		}
	}
}

func TestTranslateFirstMatchWins(t *testing.T) {
	// Overlapping folders: /music and a sub-folder /music/sub. The first
	// folder in the user's list wins, even when a later one also matches.
	folders := []resolvedFolder{
		{providerId: "dir", path: "/music", spaceProviderId: "s1", spacePath: "/music"},
		{providerId: "dir", path: "/music/sub", spaceProviderId: "s2", spacePath: "/music/sub"},
	}

	providerId, spacePath, ok := translate(folders, "dir", "/music/sub/a.flac")
	if !ok || providerId != "s1" || spacePath != "/music/sub/a.flac" {
		t.Errorf("translate overlapping: got (%q, %q, %v), want (s1, /music/sub/a.flac, true)", providerId, spacePath, ok)
	}

	providerId, spacePath, ok = translate(folders, "dir", "/music/a.flac")
	if !ok || providerId != "s1" || spacePath != "/music/a.flac" {
		t.Errorf("translate direct child: got (%q, %q, %v), want (s1, /music/a.flac, true)", providerId, spacePath, ok)
	}

	if _, _, ok := translate(folders, "dir", "/other/x.flac"); ok {
		t.Error("translate must miss a path outside every folder")
	}
	if _, _, ok := translate(folders, "other", "/music/a.flac"); ok {
		t.Error("translate must miss a different providerId")
	}
	if _, _, ok := translate(nil, "dir", "/music/a.flac"); ok {
		t.Error("translate must miss when no folders are resolved")
	}
}

func TestToPhysical(t *testing.T) {
	folders := []resolvedFolder{
		{providerId: "dir", path: "/music", spaceProviderId: "s1", spacePath: "/music"},
	}

	tests := []struct {
		name            string
		spaceProviderId string
		spacePath       string
		wantProvider    string
		wantPath        string
		wantOk          bool
	}{
		{"exact folder path", "s1", "/music", "dir", "/music", true},
		{"child below folder", "s1", "/music/a.flac", "dir", "/music/a.flac", true},
		{"nested child", "s1", "/music/sub/b.flac", "dir", "/music/sub/b.flac", true},
		{"dot-dot escape is a miss", "s1", "/music/../../etc/passwd", "", "", false},
		{"sibling sharing the name prefix is a miss", "s1", "/music2/x.flac", "", "", false},
		{"unknown space provider is a miss", "other", "/music/a.flac", "", "", false},
		{"path without leading slash is a miss", "s1", "music/a.flac", "", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			providerId, filePath, ok := toPhysical(folders, tc.spaceProviderId, tc.spacePath)
			if ok != tc.wantOk || providerId != tc.wantProvider || filePath != tc.wantPath {
				t.Errorf("toPhysical(%q, %q) = (%q, %q, %v), want (%q, %q, %v)",
					tc.spaceProviderId, tc.spacePath, providerId, filePath, ok, tc.wantProvider, tc.wantPath, tc.wantOk)
			}
		})
	}

	if _, _, ok := toPhysical(nil, "s1", "/music/a.flac"); ok {
		t.Error("toPhysical must miss when no folders are resolved")
	}
}

// filterMatches evaluates the subset of the Mongo query language that
// visibleTracksFilter emits against a single document: $and, $or, field
// equality, $in, $ne and $gte/$lt range clauses. String comparisons are
// plain Go byte-order comparisons, which is exactly how Mongo orders
// strings - so the boundary-safety of the prefix ranges is checked for real.
func filterMatches(filter bson.M, doc bson.M) bool {
	for key, cond := range filter {
		switch key {
		case "$and":
			for _, sub := range cond.(bson.A) {
				if !filterMatches(sub.(bson.M), doc) {
					return false
				}
			}
		case "$or":
			any := false
			for _, sub := range cond.(bson.A) {
				if filterMatches(sub.(bson.M), doc) {
					any = true
					break
				}
			}
			if !any {
				return false
			}
		default:
			if !valueMatches(doc[key], cond) {
				return false
			}
		}
	}
	return true
}

func valueMatches(field any, cond any) bool {
	conds, isConds := cond.(bson.M)
	if !isConds {
		return field == cond
	}
	for op, arg := range conds {
		switch op {
		case "$in":
			found := false
			for _, v := range arg.(bson.A) {
				if field == v {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		case "$ne":
			if field == arg {
				return false
			}
		case "$gte", "$lt":
			fieldStr, fieldOk := field.(string)
			boundStr, boundOk := arg.(string)
			if !fieldOk || !boundOk {
				// A missing/non-string field never satisfies a range clause.
				return false
			}
			if op == "$gte" && fieldStr < boundStr {
				return false
			}
			if op == "$lt" && fieldStr >= boundStr {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func visibleTrackDoc(providerId string, path string) bson.M {
	return bson.M{"providerId": providerId, "path": path, "deleted": false, "tagError": ""}
}

func TestVisibleTracksFilter(t *testing.T) {
	folders := []resolvedFolder{
		{providerId: "dir", path: "/music", spaceProviderId: "s1", spacePath: "/music"},
		{providerId: "other", path: "/", spaceProviderId: "s2", spacePath: "/"},
	}
	filter := visibleTracksFilter(folders)

	mustMatch := []bson.M{
		visibleTrackDoc("dir", "/music/a.flac"),          // file at the folder root
		visibleTrackDoc("dir", "/music/sub/deep/b.flac"), // nested file
		visibleTrackDoc("other", "/whatever/x.flac"),     // root folder matches any path
		// deleted/tagError fields missing entirely (documents predating the
		// fields): still visible.
		{"providerId": "dir", "path": "/music/b.flac"},
	}
	// deleted tombstones and tag-errored tracks stay invisible even under
	// a folder: same location as the matches above, only these two fields
	// differ.
	deleted := visibleTrackDoc("dir", "/music/a.flac")
	deleted["deleted"] = true
	tagErrored := visibleTrackDoc("dir", "/music/a.flac")
	tagErrored["tagError"] = "read failed"
	mustNotMatch := []bson.M{
		visibleTrackDoc("dir", "/music2/x.flac"),    // sibling sharing a name prefix
		visibleTrackDoc("dir", "/musicx/y.flac"),    // prefix extension
		visibleTrackDoc("dir", "/other/x.flac"),     // outside every folder
		visibleTrackDoc("missing", "/music/a.flac"), // unknown provider
		visibleTrackDoc("dir", "/music"),            // the folder root itself is not a track
		deleted,
		tagErrored,
	}

	for _, doc := range mustMatch {
		if !filterMatches(filter, doc) {
			t.Errorf("expected match for %v, filter: %v", doc, filter)
		}
	}
	for _, doc := range mustNotMatch {
		if filterMatches(filter, doc) {
			t.Errorf("expected NO match for %v, filter: %v", doc, filter)
		}
	}

	// A tagError of "" (field present but empty) is still visible.
	emptyTagError := bson.M{"providerId": "dir", "path": "/music/a.flac", "deleted": false, "tagError": ""}
	if !filterMatches(filter, emptyTagError) {
		t.Errorf("expected match for empty tagError, doc: %v", emptyTagError)
	}
}

func TestVisibleTracksFilterWithoutFoldersMatchesNothing(t *testing.T) {
	// No resolvable folders -> the filter must match nothing, including a
	// track that would sit under a physical root: "nothing configured" and
	// "all access just revoked" are the same empty view.
	filter := visibleTracksFilter(nil)
	for _, doc := range []bson.M{
		visibleTrackDoc("dir", "/music/a.flac"),
		visibleTrackDoc("dir", "/"),
		visibleTrackDoc("anything", "/x.flac"),
	} {
		if filterMatches(filter, doc) {
			t.Errorf("zero-folder filter must match nothing, but matched %v", doc)
		}
	}
}

func TestResolveMusicFoldersDropsFailures(t *testing.T) {
	// The seam: resolution results are injected, so the drop-on-failure
	// access decision is testable without NATS.
	m := newTestProvider()
	folders := []MusicFolder{
		{UserId: "u1", SpaceProviderId: "ok", Path: "/albums"},
		{UserId: "u1", SpaceProviderId: "natted-error", Path: "/b"},
		{UserId: "u1", SpaceProviderId: "revoked", Path: "/c"},
		{UserId: "u1", SpaceProviderId: "empty-provider", Path: "/d"},
	}
	resolve := func(_ context.Context, req spaces.SpaceResolveRequest) (spaces.SpaceResolveResponse, error) {
		switch req.SpaceProviderId {
		case "natted-error":
			return spaces.SpaceResolveResponse{}, errors.New("space service unreachable")
		case "revoked":
			// Revoked access surfaces as an errored resolve response.
			return spaces.SpaceResolveResponse{Error: "no access to space"}, nil
		case "empty-provider":
			// ... or as an empty/errored resolve response.
			return spaces.SpaceResolveResponse{}, nil
		default:
			return spaces.SpaceResolveResponse{ProviderId: "dir", Path: "/srv/media"}, nil
		}
	}

	resolved := m.resolveMusicFolders(context.Background(), folders, resolve)
	if len(resolved) != 1 {
		t.Fatalf("expected exactly 1 resolved folder (the rest dropped), got %d: %+v", len(resolved), resolved)
	}
	got := resolved[0]
	if got.providerId != "dir" {
		t.Errorf("providerId = %q, want dir", got.providerId)
	}
	if got.path != "/srv/media/albums" {
		t.Errorf("path = %q, want /srv/media/albums", got.path)
	}
	if got.spaceProviderId != "ok" || got.spacePath != "/albums" {
		t.Errorf("space coordinates = (%q, %q), want (ok, /albums)", got.spaceProviderId, got.spacePath)
	}
}

func TestResolveMusicFoldersEmptyInput(t *testing.T) {
	m := newTestProvider()
	resolve := func(context.Context, spaces.SpaceResolveRequest) (spaces.SpaceResolveResponse, error) {
		t.Error("resolve must not be called when there are no folders")
		return spaces.SpaceResolveResponse{}, nil
	}
	resolved := m.resolveMusicFolders(context.Background(), nil, resolve)
	if len(resolved) != 0 {
		t.Errorf("expected no resolved folders, got %+v", resolved)
	}
}

func TestSpacesResolveRequest(t *testing.T) {
	req := spacesResolveRequest(MusicFolder{UserId: "u1", SpaceProviderId: "s1", Path: "/albums"})
	if req.UserId != "u1" || req.SpaceProviderId != "s1" {
		t.Errorf("spacesResolveRequest = %+v, want (u1, s1)", req)
	}
}

func TestJoinPhysicalPath(t *testing.T) {
	if got := joinPhysicalPath("/srv/media", "/albums"); got != "/srv/media/albums" {
		t.Errorf("joinPhysicalPath = %q, want /srv/media/albums", got)
	}
	if got := joinPhysicalPath("", ""); got != "/" {
		t.Errorf("joinPhysicalPath empty join = %q, want /", got)
	}
	// A path that resolves to nothing normalizes to the root.
	if got := joinPhysicalPath("", "/"); got != "/" {
		t.Errorf("joinPhysicalPath root = %q, want /", got)
	}
}
