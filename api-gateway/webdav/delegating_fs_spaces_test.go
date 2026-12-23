// Copyright © 2026 Benjamin Schmitz

// This file is part of Seraph <https://github.com/Vortex375/seraph>.

// Seraph is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License
// as published by the Free Software Foundation,
// either version 3 of the License, or (at your option) any later version.

// Seraph is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.

// You should have received a copy of the GNU Affero General Public License
// along with Seraph.  If not, see <http://www.gnu.org/licenses/>.

package webdav

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/webdav"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/shares/shares"
	"umbasa.net/seraph/spaces/spaces"
)

// fakeAuth lets a request through when it carries an Authorization header and
// is the user "alice" otherwise anonymous.
type fakeAuth struct{}

func (fakeAuth) AuthMiddleware(enablePasswordAuth bool, realm string) func(*gin.Context) bool {
	return func(ctx *gin.Context) bool {
		if ctx.GetHeader("Authorization") == "" {
			ctx.AbortWithStatus(http.StatusUnauthorized)
			return false
		}
		return true
	}
}

func (fakeAuth) GetUserId(context.Context) string { return "alice" }

func (fakeAuth) IsSpaceAdmin(context.Context) bool { return false }

// withSpaceStub answers spaces.SpaceResolveTopic with respond on the rig's NATS
// and adds the request-scoped space resolve cache to ctx.
func withSpaceStub(t *testing.T, dfs *delegatingFs, ctx context.Context, respond func(req spaces.SpaceResolveRequest) spaces.SpaceResolveResponse) context.Context {
	t.Helper()
	_, err := dfs.server.nc.Subscribe(spaces.SpaceResolveTopic, func(msg *nats.Msg) {
		req := spaces.SpaceResolveRequest{}
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			t.Errorf("spaces resolve stub: decoding request: %v", err)
			return
		}
		data, err := json.Marshal(respond(req))
		if err != nil {
			t.Errorf("spaces resolve stub: marshalling response: %v", err)
			return
		}
		if err := msg.Respond(data); err != nil {
			t.Errorf("spaces resolve stub: responding: %v", err)
		}
	})
	require.NoError(t, err)
	dfs.server.auth = fakeAuth{}
	return context.WithValue(ctx, spaceResolveCacheKey{}, map[string]spaces.SpaceResolveResponse{})
}

// spacesFixture: "alice-files" is the root of provider prov-1's /alice,
// "subspace" is mounted on /team/sub, "ro-space" is a read-only mount of /ro.
func spacesFixture(req spaces.SpaceResolveRequest) spaces.SpaceResolveResponse {
	switch req.SpaceProviderId {
	case "alice-files":
		return spaces.SpaceResolveResponse{ProviderId: "prov-1", Path: "/alice"}
	case "subspace":
		return spaces.SpaceResolveResponse{ProviderId: "prov-1", Path: "/team/sub"}
	case "ro-space":
		return spaces.SpaceResolveResponse{ProviderId: "prov-1", Path: "/ro", ReadOnly: true}
	}
	return spaces.SpaceResolveResponse{}
}

// A ".." in a space path must not climb above the space root.
func TestDelegatingFsTraversalStaysInSpace(t *testing.T) {
	dfs, ctx := newShareResolveRig(t, nil)
	startProvider(t, dfs, map[string]string{"alice/docs/a.txt": "mine", "bob/secret.txt": "secret"})
	ctx = withSpaceStub(t, dfs, ctx, spacesFixture)

	_, resolved, err := dfs.getFsAndPath(ctx, "OpenFile", "p/alice-files/../bob/secret.txt")
	require.NoError(t, err)
	assert.Equal(t, "/alice/bob/secret.txt", resolved)

	_, err = dfs.Stat(ctx, "p/alice-files/../bob/secret.txt")
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

// Renaming inside a space mounted on a subfolder lands under that subfolder.
func TestDelegatingFsRenameInSubfolderSpace(t *testing.T) {
	dfs, ctx := newShareResolveRig(t, nil)
	dir := startProvider(t, dfs, map[string]string{"team/sub/a.txt": "A"})
	ctx = withSpaceStub(t, dfs, ctx, spacesFixture)

	require.NoError(t, dfs.Rename(ctx, "p/subspace/a.txt", "p/subspace/b.txt"))

	content, err := os.ReadFile(filepath.Join(dir, "team", "sub", "b.txt"))
	require.NoError(t, err)
	assert.Equal(t, "A", string(content))
	_, err = os.Stat(filepath.Join(dir, "team", "sub", "a.txt"))
	assert.ErrorIs(t, err, fs.ErrNotExist)
	_, err = os.Stat(filepath.Join(dir, "b.txt"))
	assert.ErrorIs(t, err, fs.ErrNotExist, "must not land at the provider root")
}

// The destination of a rename is confined to its space too.
func TestDelegatingFsRenameDestinationStaysInSpace(t *testing.T) {
	dfs, ctx := newShareResolveRig(t, nil)
	dir := startProvider(t, dfs, map[string]string{"alice/a.txt": "A", "alice/bob/": "", "bob/keep.txt": "keep"})
	ctx = withSpaceStub(t, dfs, ctx, spacesFixture)

	require.NoError(t, dfs.Rename(ctx, "p/alice-files/a.txt", "p/alice-files/../bob/planted.txt"))

	_, err := os.Stat(filepath.Join(dir, "alice", "bob", "planted.txt"))
	assert.NoError(t, err, "the destination resolves inside alice's space")
	_, err = os.Stat(filepath.Join(dir, "bob", "planted.txt"))
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

func TestDelegatingFsRenameRefusals(t *testing.T) {
	dfs, ctx := newShareResolveRig(t, nil)
	dir := startProvider(t, dfs, map[string]string{"alice/a.txt": "A", "ro/r.txt": "R"})
	ctx = withSpaceStub(t, dfs, ctx, spacesFixture)

	// between two spaces: a different space id is refused
	assert.ErrorIs(t, dfs.Rename(ctx, "p/alice-files/a.txt", "p/ro-space/x.txt"), fs.ErrInvalid)
	assert.ErrorIs(t, dfs.Rename(ctx, "p/alice-files/a.txt", "p/unknown/x.txt"), fs.ErrInvalid)
	// inside a read-only space
	assert.ErrorIs(t, dfs.Rename(ctx, "p/ro-space/r.txt", "p/ro-space/x.txt"), fs.ErrPermission)
	// the root of a space
	assert.ErrorIs(t, dfs.Rename(ctx, "p/alice-files", "p/alice-files/moved"), fs.ErrPermission)
	assert.ErrorIs(t, dfs.Rename(ctx, "p/alice-files/a.txt", "p/alice-files"), fs.ErrPermission)

	// nothing was moved by the refused renames
	_, err := os.Stat(filepath.Join(dir, "alice", "a.txt"))
	assert.NoError(t, err)
	_, err = os.Stat(filepath.Join(dir, "ro", "r.txt"))
	assert.NoError(t, err)
}

// shareRenameRig serves a writable share "pub": x.txt and other.txt are
// writable items, ro.txt is a read-only item, other.txt lives on prov-2.
func shareRenameRig(t *testing.T) (*delegatingFs, context.Context, string) {
	t.Helper()
	respond := func(req shares.ShareResolveRequest) shares.ShareResolveResponse {
		if req.ShareId != "pub" {
			return shares.ShareResolveResponse{}
		}
		switch req.Path {
		case "":
			return shares.ShareResolveResponse{Entries: []shares.ShareEntry{{Name: "x.txt"}, {Name: "ro.txt"}, {Name: "other.txt"}}}
		case "x.txt":
			return shares.ShareResolveResponse{ProviderId: "prov-1", Path: "/shared/x.txt"}
		case "ro.txt":
			return shares.ShareResolveResponse{ProviderId: "prov-1", Path: "/shared/ro.txt", ReadOnly: true}
		case "other.txt":
			return shares.ShareResolveResponse{ProviderId: "prov-2", Path: "/elsewhere/other.txt"}
		}
		return shares.ShareResolveResponse{}
	}
	dfs, ctx := newShareResolveRig(t, respond)
	dir := startProvider(t, dfs, map[string]string{"shared/x.txt": "X", "shared/ro.txt": "RO", "elsewhere/other.txt": "O"})
	return dfs, ctx, dir
}

// An anonymous visitor of a writable share cannot rename a file to a path
// outside the share's items.
func TestShareRenameToArbitraryPathIsRefused(t *testing.T) {
	dfs, ctx, dir := shareRenameRig(t)

	assert.ErrorIs(t, dfs.Rename(ctx, "s/pub/x.txt", "s/pub/../../secret.txt"), fs.ErrNotExist)

	_, statErr := os.Stat(filepath.Join(dir, "shared", "x.txt"))
	assert.NoError(t, statErr, "x.txt must not have been moved")
}

// Renaming onto a read-only item is refused, and the item is untouched.
func TestShareRenameIntoReadOnlyItemIsRefused(t *testing.T) {
	dfs, ctx, dir := shareRenameRig(t)

	assert.ErrorIs(t, dfs.Rename(ctx, "s/pub/x.txt", "s/pub/ro.txt"), fs.ErrPermission)

	content, err := os.ReadFile(filepath.Join(dir, "shared", "ro.txt"))
	require.NoError(t, err)
	assert.Equal(t, "RO", string(content))
}

// Two items on different providers cannot be renamed into each other.
func TestShareRenameAcrossProvidersIsRefused(t *testing.T) {
	dfs, ctx, dir := shareRenameRig(t)

	assert.ErrorIs(t, dfs.Rename(ctx, "s/pub/x.txt", "s/pub/other.txt"), fs.ErrInvalid)
	_, err := os.Stat(filepath.Join(dir, "shared", "x.txt"))
	assert.NoError(t, err)
}

// An unresolvable destination inside the share is not found.
func TestShareRenameToUnknownItemIsNotFound(t *testing.T) {
	dfs, ctx, dir := shareRenameRig(t)

	assert.ErrorIs(t, dfs.Rename(ctx, "s/pub/x.txt", "s/pub/missing.txt"), fs.ErrNotExist)
	// the virtual root of a share
	assert.ErrorIs(t, dfs.Rename(ctx, "s/pub", "s/pub"), fs.ErrPermission)
	_, err := os.Stat(filepath.Join(dir, "shared", "x.txt"))
	assert.NoError(t, err)
}

// The /dav/s rule: only "/dav/s" and "/dav/s/..." are shares. "/dav/sX" is a
// space path and must keep requiring authentication.
func TestIsSharePath(t *testing.T) {
	assert.True(t, isSharePath("/dav/s"))
	assert.True(t, isSharePath("/dav/s/"))
	assert.True(t, isSharePath("/dav/s/multi/file.txt"))
	assert.False(t, isSharePath("/dav/sX/file.txt"))
	assert.False(t, isSharePath("/dav/saved"))
	assert.False(t, isSharePath("/dav/p/s"))
}

// newDavHandler mounts the gateway's WebDAV routes on a gin engine over the rig.
func newDavHandler(t *testing.T, dfs *delegatingFs) http.Handler {
	t.Helper()
	server := dfs.server
	server.auth = fakeAuth{}
	server.fs = dfs
	server.lockSystem = webdav.NewMemLS()
	server.clients = &sync.Map{}
	server.logger = logging.New(logging.Params{})
	gin.SetMode(gin.TestMode)
	app := gin.New()
	server.Setup(app, nil, nil)
	return app
}

func serve(handler http.Handler, method string, target string, authorized bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if authorized {
		req.Header.Set("Authorization", "Bearer test")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// Every /dav response carries the anti-XSS headers, and anonymous access is
// limited to "/dav/s" and below.
func TestDavHandlerHeadersAndShareAuth(t *testing.T) {
	dfs, _ := newShareResolveRig(t, func(req shares.ShareResolveRequest) shares.ShareResolveResponse {
		return shares.ShareResolveResponse{}
	})
	withSpaceStub(t, dfs, context.Background(), func(req spaces.SpaceResolveRequest) spaces.SpaceResolveResponse {
		return spaces.SpaceResolveResponse{}
	})
	handler := newDavHandler(t, dfs)

	// anonymous share access passes the auth check (the share is unknown: 404)
	rec := serve(handler, http.MethodGet, "/dav/s/unknown/file.html", false)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, "sandbox", rec.Header().Get("Content-Security-Policy"))

	// "/dav/s" itself is a share path too
	rec = serve(handler, http.MethodGet, "/dav/s", false)
	assert.NotEqual(t, http.StatusUnauthorized, rec.Code)

	// "/dav/sX" is a space path: anonymous access is refused
	rec = serve(handler, http.MethodGet, "/dav/sX/file.txt", false)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	// a PDF is exempt from the sandbox, but still nosniff
	rec = serve(handler, http.MethodGet, "/dav/p/alice-files/doc.PDF", true)
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	assert.Empty(t, rec.Header().Get("Content-Security-Policy"))

	// authorized, non-PDF: sandboxed
	rec = serve(handler, http.MethodGet, "/dav/p/alice-files/index.html", true)
	assert.Equal(t, "sandbox", rec.Header().Get("Content-Security-Policy"))
}

// webdav.Handler deletes an existing destination before it moves or copies. A
// transfer that cannot succeed must be refused before that: nothing is lost.
func TestRefusedTransferKeepsDestination(t *testing.T) {
	files := map[string]string{"alice/docs/a.txt": "A", "alice/keep.txt": "KEEP", "team/sub/keep.txt": "KEEP", "ro/r.txt": "R"}
	cases := []struct{ name, method, src, dst string }{
		{"move to another space", "MOVE", "alice-files/docs/a.txt", "subspace/keep.txt"},
		{"move out of a read-only space", "MOVE", "ro-space/r.txt", "alice-files/keep.txt"},
		{"move onto the space root", "MOVE", "alice-files/docs/a.txt", "alice-files"},
		{"move a missing source", "MOVE", "alice-files/missing.txt", "alice-files/keep.txt"},
		{"move onto own parent", "MOVE", "alice-files/docs/a.txt", "alice-files/docs"},
		{"copy onto own parent", "COPY", "alice-files/docs/a.txt", "alice-files/docs"},
		{"copy into own child", "COPY", "alice-files", "alice-files/docs"},
		{"copy onto itself through another space", "COPY", "alice-files/docs/a.txt", "alice-docs/a.txt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dfs, _ := newShareResolveRig(t, nil)
			dir := startProvider(t, dfs, files)
			withSpaceStub(t, dfs, context.Background(), func(req spaces.SpaceResolveRequest) spaces.SpaceResolveResponse {
				if req.SpaceProviderId == "alice-docs" {
					return spaces.SpaceResolveResponse{ProviderId: "prov-1", Path: "/alice/docs"}
				}
				return spacesFixture(req)
			})
			rec := transfer(newDavHandler(t, dfs), tc.method, tc.src, tc.dst)
			assert.GreaterOrEqual(t, rec.Code, 400)
			for name, want := range files {
				got, err := os.ReadFile(filepath.Join(dir, name))
				assert.NoError(t, err)
				assert.Equal(t, want, string(got), name)
			}
		})
	}
}

// Transfers that are possible still overwrite.
func TestTransferOverwrites(t *testing.T) {
	for _, tc := range []struct{ method, dst, file string }{
		{"MOVE", "alice-files/keep.txt", "alice/keep.txt"},
		{"COPY", "alice-files/keep.txt", "alice/keep.txt"},
		{"COPY", "subspace/keep.txt", "team/sub/keep.txt"},
	} {
		dfs, _ := newShareResolveRig(t, nil)
		dir := startProvider(t, dfs, map[string]string{"alice/a.txt": "A", tc.file: "OLD"})
		withSpaceStub(t, dfs, context.Background(), spacesFixture)
		rec := transfer(newDavHandler(t, dfs), tc.method, "alice-files/a.txt", tc.dst)
		assert.Equal(t, http.StatusNoContent, rec.Code, tc)
		got, err := os.ReadFile(filepath.Join(dir, tc.file))
		assert.NoError(t, err)
		assert.Equal(t, "A", string(got), tc)
	}
}

func transfer(handler http.Handler, method, src, dst string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/dav/p/"+src, nil)
	req.Header.Set("Authorization", "Bearer test")
	req.Header.Set("Destination", "/dav/p/"+dst)
	req.Header.Set("Overwrite", "T")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}
