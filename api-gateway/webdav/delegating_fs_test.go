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
	"archive/zip"
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/webdav"
	"umbasa.net/seraph/file-provider/fileprovider"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/shares/shares"
	"umbasa.net/seraph/tracing"
)

// newShareResolveRig starts an embedded NATS with a stubbed
// seraph.shares.resolves responder and returns a delegatingFs wired like the
// gateway wires it, plus the request context carrying the resolve cache.
func newShareResolveRig(t *testing.T, respond func(req shares.ShareResolveRequest) shares.ShareResolveResponse) (*delegatingFs, context.Context) {
	t.Helper()

	natsServer, err := server.NewServer(&server.Options{Port: server.RANDOM_PORT})
	require.NoError(t, err)
	natsServer.Start()
	t.Cleanup(natsServer.Shutdown)

	nc, err := nats.Connect(natsServer.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)

	_, err = nc.Subscribe(shares.ShareResolveTopic, func(msg *nats.Msg) {
		req := shares.ShareResolveRequest{}
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			t.Errorf("shares resolve stub: decoding request: %v", err)
			return
		}
		data, err := json.Marshal(respond(req))
		if err != nil {
			t.Errorf("shares resolve stub: marshalling response: %v", err)
			return
		}
		if err := msg.Respond(data); err != nil {
			t.Errorf("shares resolve stub: responding: %v", err)
		}
	})
	require.NoError(t, err)

	log := logging.New(logging.Params{})
	slog := log.GetLogger("webdav.fs")
	fs := &delegatingFs{
		server:  &webDavServer{logger: log, nc: nc, clients: &sync.Map{}},
		log:     *slog,
		sweeper: newStagingSweeper(slog),
	}

	ctx := context.WithValue(context.Background(), shareResolveCacheKey{}, newShareRequestCache())
	return fs, ctx
}

// startProvider serves a temp dir with the given files (a name ending in "/"
// is a directory) as file provider "prov-1" on the rig's NATS and returns it.
func startProvider(t *testing.T, dfs *delegatingFs, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		full := filepath.Join(dir, name)
		if strings.HasSuffix(name, "/") {
			require.NoError(t, os.MkdirAll(full, 0755))
			continue
		}
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0644))
	}
	srv, err := fileprovider.NewFileProviderServer(fileprovider.ServerParams{
		Logger:  logging.New(logging.Params{}),
		Tracing: tracing.NewNoopTracing(),
		Nc:      dfs.server.nc,
	}, "prov-1", webdav.Dir(dir), false)
	require.NoError(t, err)
	require.NoError(t, srv.Start())
	t.Cleanup(func() { srv.Stop(true) })
	return dir
}

// The review finding: the case "s" glue itself must be exercised. A share
// whose root resolve carries entries is served as the read-only virtual
// directory - listing, omission of unreachable entries, and refused
// mutations - through delegatingFs, not through shareRootFs in isolation.
func TestDelegatingFsShareRootServesVirtualDirectory(t *testing.T) {
	respond := func(req shares.ShareResolveRequest) shares.ShareResolveResponse {
		assert.Equal(t, "multi", req.ShareId)
		if req.Path == "" {
			return shares.ShareResolveResponse{
				ReadOnly: true,
				Entries: []shares.ShareEntry{
					{Name: "IMG_1.jpg", IsDir: false},
					{Name: "Docs", IsDir: true},
					{Name: "gone.txt", IsDir: false},
				},
			}
		}
		// the entry-level resolves: everything is reachable but gone.txt
		if req.Path == "gone.txt" {
			return shares.ShareResolveResponse{}
		}
		return shares.ShareResolveResponse{
			ProviderId: "prov-1",
			Path:       "/" + req.Path,
			ReadOnly:   true,
		}
	}
	dfs, ctx := newShareResolveRig(t, respond)
	startProvider(t, dfs, map[string]string{"IMG_1.jpg": "picture", "Docs/": ""})

	// the glue serves the virtual root itself, not a provider file system
	rootFs, rootPath, err := dfs.getFsAndPath(ctx, "Stat", "s/multi")
	require.NoError(t, err)
	assert.IsType(t, &shareRootFs{}, rootFs)
	assert.Equal(t, "multi", rootPath)

	// the root stats as a read-only directory
	info, err := dfs.Stat(ctx, "s/multi")
	require.NoError(t, err)
	assert.True(t, info.IsDir())
	assert.Equal(t, fs.FileMode(0555), info.Mode())

	// listing shows the reachable entries only
	file, err := dfs.OpenFile(ctx, "s/multi", os.O_RDONLY, 0)
	require.NoError(t, err)
	infos, err := file.Readdir(-1)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	require.Len(t, infos, 2, "the unreachable entry is omitted")
	assert.Equal(t, "IMG_1.jpg", infos[0].Name())
	assert.False(t, infos[0].IsDir())
	assert.Equal(t, int64(len("picture")), infos[0].Size())
	assert.Equal(t, "Docs", infos[1].Name())
	assert.True(t, infos[1].IsDir())

	// mutations and write opens against the root are refused
	assert.ErrorIs(t, dfs.Mkdir(ctx, "s/multi", 0755), fs.ErrPermission)
	assert.ErrorIs(t, dfs.RemoveAll(ctx, "s/multi"), fs.ErrPermission)
	// same provider on both sides, so the rename reaches the root fs
	assert.ErrorIs(t, dfs.Rename(ctx, "s/multi", "s/multi/newname"), fs.ErrPermission)
	_, err = dfs.OpenFile(ctx, "s/multi", os.O_WRONLY, 0644)
	assert.ErrorIs(t, err, fs.ErrPermission)
}

// A one-file share's root resolves to the file's triple, so the glue must
// serve the provider file system, never the virtual root.
func TestDelegatingFsOneFileShareIsNotVirtualRoot(t *testing.T) {
	respond := func(req shares.ShareResolveRequest) shares.ShareResolveResponse {
		assert.Equal(t, "single", req.ShareId)
		assert.Empty(t, req.Path, "a one-file share resolves its file at the root")
		return shares.ShareResolveResponse{
			ProviderId: "prov-1",
			Path:       "/space/photo.jpg",
			ReadOnly:   true,
		}
	}
	dfs, ctx := newShareResolveRig(t, respond)

	servedFs, servedPath, err := dfs.getFsAndPath(ctx, "Stat", "s/single")
	require.NoError(t, err)
	_, isVirtualRoot := servedFs.(*shareRootFs)
	assert.False(t, isVirtualRoot, "a one-file share must not be served as a virtual root")
	var _ *fileprovider.LimitedFs = servedFs.(*fileprovider.LimitedFs)
	assert.Equal(t, "/space/photo.jpg", servedPath)
}

// A root whose entries are all unreachable answers fs.ErrNotExist, and an
// unknown share does too.
func TestDelegatingFsRootWithoutReachableEntries(t *testing.T) {
	respond := func(req shares.ShareResolveRequest) shares.ShareResolveResponse {
		if req.ShareId == "unknown" {
			return shares.ShareResolveResponse{}
		}
		if req.Path == "" {
			return shares.ShareResolveResponse{
				Entries: []shares.ShareEntry{{Name: "a.txt"}, {Name: "b.txt"}},
			}
		}
		// neither entry resolves
		return shares.ShareResolveResponse{}
	}
	dfs, ctx := newShareResolveRig(t, respond)

	_, _, err := dfs.getFsAndPath(ctx, "Stat", "s/empty")
	assert.ErrorIs(t, err, fs.ErrNotExist)

	_, _, err = dfs.getFsAndPath(ctx, "Stat", "s/unknown")
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

// shareWithFiles stubs a share "multi" whose entries are the given
// name -> provider path pairs, in order; paths missing at the provider model
// deleted targets. resolves counts the entry-level resolve requests.
func shareWithFiles(t *testing.T, names []string, paths map[string]string, files map[string]string) (*delegatingFs, context.Context, *atomic.Int32) {
	t.Helper()
	var resolves atomic.Int32
	respond := func(req shares.ShareResolveRequest) shares.ShareResolveResponse {
		if req.Path == "" {
			entries := make([]shares.ShareEntry, 0, len(names))
			for _, n := range names {
				entries = append(entries, shares.ShareEntry{Name: n})
			}
			return shares.ShareResolveResponse{ReadOnly: true, Entries: entries}
		}
		resolves.Add(1)
		return shares.ShareResolveResponse{ProviderId: "prov-1", Path: paths[req.Path], ReadOnly: true}
	}
	dfs, ctx := newShareResolveRig(t, respond)
	startProvider(t, dfs, files)
	return dfs, ctx, &resolves
}

// A target deleted at the provider is omitted: PROPFIND lists the rest with
// real sizes and ends cleanly, and zipping the share works.
func TestShareRootWithDeletedItem(t *testing.T) {
	names := []string{"a.txt", "gone.txt", "z.txt"}
	paths := map[string]string{"a.txt": "/a.txt", "gone.txt": "/gone.txt", "z.txt": "/z.txt"}
	dfs, ctx, _ := shareWithFiles(t, names, paths, map[string]string{"a.txt": "aaa", "z.txt": "zzzzz"})

	h := &webdav.Handler{Prefix: "/dav", FileSystem: dfs, LockSystem: webdav.NewMemLS()}
	req := httptest.NewRequest("PROPFIND", "/dav/s/multi", nil).WithContext(ctx)
	req.Header.Set("Depth", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	require.Equal(t, http.StatusMultiStatus, w.Code)
	body := w.Body.String()
	assert.NotContains(t, body, "Internal Server Error")
	assert.NoError(t, xml.Unmarshal(w.Body.Bytes(), new(any)), "well-formed XML")
	assert.Contains(t, body, "/dav/s/multi/a.txt")
	assert.Contains(t, body, "/dav/s/multi/z.txt")
	assert.NotContains(t, body, "gone.txt")
	assert.Contains(t, body, "<D:getcontentlength>3</D:getcontentlength>")
	assert.Contains(t, body, "<D:getcontentlength>5</D:getcontentlength>")

	var zipped strings.Builder
	zw := zip.NewWriter(&zipped)
	require.NoError(t, zw.AddFS(AsFs(ctx, dfs, "s/multi")))
	require.NoError(t, zw.Close())
	zr, err := zip.NewReader(strings.NewReader(zipped.String()), int64(zipped.Len()))
	require.NoError(t, err)
	got := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		b, err := io.ReadAll(rc)
		require.NoError(t, err)
		rc.Close()
		got[f.Name] = string(b)
	}
	assert.Equal(t, map[string]string{"a.txt": "aaa", "z.txt": "zzzzz"}, got)
}

// All targets gone: the root is not found, over WebDAV as 404.
func TestShareRootAllItemsGone(t *testing.T) {
	names := []string{"a.txt", "b.txt"}
	paths := map[string]string{"a.txt": "/a.txt", "b.txt": "/b.txt"}
	dfs, ctx, _ := shareWithFiles(t, names, paths, nil)

	_, err := dfs.Stat(ctx, "s/multi")
	assert.ErrorIs(t, err, fs.ErrNotExist)

	h := &webdav.Handler{Prefix: "/dav", FileSystem: dfs, LockSystem: webdav.NewMemLS()}
	req := httptest.NewRequest("PROPFIND", "/dav/s/multi", nil).WithContext(ctx)
	req.Header.Set("Depth", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// A de-duplicated entry keeps its entry name, with the file's real size.
func TestShareRootKeepsEntryName(t *testing.T) {
	names := []string{"a.txt", "a (2).txt"}
	paths := map[string]string{"a.txt": "/one/a.txt", "a (2).txt": "/two/a.txt"}
	dfs, ctx, _ := shareWithFiles(t, names, paths, map[string]string{"one/a.txt": "1", "two/a.txt": "22"})

	file, err := dfs.OpenFile(ctx, "s/multi", os.O_RDONLY, 0)
	require.NoError(t, err)
	defer file.Close()
	infos, err := file.Readdir(-1)
	require.NoError(t, err)
	require.Len(t, infos, 2)
	assert.Equal(t, "a.txt", infos[0].Name())
	assert.Equal(t, int64(1), infos[0].Size())
	assert.Equal(t, "a (2).txt", infos[1].Name())
	assert.Equal(t, int64(2), infos[1].Size())
	assert.Equal(t, fs.FileMode(0444), infos[1].Mode())
}

// The root is built once per request: further accesses do not resolve or
// stat the entries again.
func TestShareRootBuiltOncePerRequest(t *testing.T) {
	names := []string{"a.txt", "z.txt"}
	paths := map[string]string{"a.txt": "/a.txt", "z.txt": "/z.txt"}
	dfs, ctx, resolves := shareWithFiles(t, names, paths, map[string]string{"a.txt": "a", "z.txt": "z"})

	_, err := dfs.Stat(ctx, "s/multi")
	require.NoError(t, err)
	assert.Equal(t, int32(2), resolves.Load())

	file, err := dfs.OpenFile(ctx, "s/multi", os.O_RDONLY, 0)
	require.NoError(t, err)
	file.Close()
	_, err = dfs.Stat(ctx, "s/multi")
	require.NoError(t, err)
	assert.Equal(t, int32(2), resolves.Load(), "no per-entry resolve on later root accesses")
}
