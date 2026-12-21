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

package download

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/webdav"
	"umbasa.net/seraph/logging"
)

// ---- a minimal in-memory webdav.FileSystem standing in for the gateway's
// delegating file system, shaped like what the virtual share root and the
// resolved item paths hand the download handler ----

type fakeNode struct {
	name     string
	isDir    bool
	content  []byte
	children map[string]*fakeNode
}

func (n *fakeNode) find(name string) *fakeNode {
	parts := strings.Split(strings.Trim(name, "/"), "/")
	if len(parts) > 0 && parts[0] == n.name {
		// the first segment names the root itself
		parts = parts[1:]
	}
	cur := n
	for _, part := range parts {
		if part == "" {
			continue
		}
		if !cur.isDir {
			return nil
		}
		next, ok := cur.children[part]
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func dir(name string, children ...*fakeNode) *fakeNode {
	m := make(map[string]*fakeNode, len(children))
	for _, c := range children {
		m[c.name] = c
	}
	return &fakeNode{name: name, isDir: true, children: m}
}

func file(name string, content string) *fakeNode {
	return &fakeNode{name: name, content: []byte(content)}
}

type fakeShareFs struct {
	root *fakeNode
}

var _ webdav.FileSystem = &fakeShareFs{}

type fakeInfo struct{ node *fakeNode }

var _ fs.FileInfo = &fakeInfo{}

func (i fakeInfo) Name() string       { return i.node.name }
func (i fakeInfo) Size() int64        { return int64(len(i.node.content)) }
func (i fakeInfo) Mode() fs.FileMode  { return fs.FileMode(0444) }
func (i fakeInfo) ModTime() time.Time { return time.Time{} }
func (i fakeInfo) IsDir() bool        { return i.node.isDir }
func (i fakeInfo) Sys() any           { return nil }

func (f *fakeShareFs) Stat(_ context.Context, name string) (os.FileInfo, error) {
	n := f.root.find(name)
	if n == nil {
		return nil, fs.ErrNotExist
	}
	return fakeInfo{n}, nil
}

func (f *fakeShareFs) OpenFile(_ context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	n := f.root.find(name)
	if n == nil {
		return nil, fs.ErrNotExist
	}
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE) != 0 {
		return nil, fs.ErrPermission
	}
	if n.isDir {
		return &fakeDirFile{node: n}, nil
	}
	return &fakeFileFile{node: n}, nil
}

func (f *fakeShareFs) Mkdir(context.Context, string, os.FileMode) error { return fs.ErrPermission }
func (f *fakeShareFs) RemoveAll(context.Context, string) error          { return fs.ErrPermission }
func (f *fakeShareFs) Rename(context.Context, string, string) error     { return fs.ErrPermission }

type fakeFileFile struct {
	node   *fakeNode
	offset int
}

var _ webdav.File = &fakeFileFile{}

func (f *fakeFileFile) Close() error { return nil }
func (f *fakeFileFile) Read(p []byte) (int, error) {
	if f.offset >= len(f.node.content) {
		return 0, io.EOF
	}
	n := copy(p, f.node.content[f.offset:])
	f.offset += n
	return n, nil
}
func (f *fakeFileFile) Seek(offset int64, _ int) (int64, error) {
	f.offset = int(offset)
	return offset, nil
}
func (f *fakeFileFile) Write([]byte) (int, error) { return 0, fs.ErrInvalid }
func (f *fakeFileFile) Readdir(int) ([]fs.FileInfo, error) {
	return nil, fs.ErrInvalid
}
func (f *fakeFileFile) Stat() (fs.FileInfo, error) { return fakeInfo{f.node}, nil }

type fakeDirFile struct {
	node    *fakeNode
	listed  bool
	readDir bool
}

var _ webdav.File = &fakeDirFile{}

func (f *fakeDirFile) Close() error { return nil }
func (f *fakeDirFile) Read([]byte) (int, error) {
	return 0, fs.ErrInvalid
}
func (f *fakeDirFile) Seek(int64, int) (int64, error) { return 0, fs.ErrInvalid }
func (f *fakeDirFile) Write([]byte) (int, error)      { return 0, fs.ErrInvalid }
func (f *fakeDirFile) Stat() (fs.FileInfo, error)     { return fakeInfo{f.node}, nil }
func (f *fakeDirFile) Readdir(count int) ([]fs.FileInfo, error) {
	names := make([]string, 0, len(f.node.children))
	for name := range f.node.children {
		names = append(names, name)
	}
	sort.Strings(names)
	infos := make([]fs.FileInfo, 0, len(names))
	for _, name := range names {
		infos = append(infos, fakeInfo{f.node.children[name]})
	}
	return infos, nil
}

type fakeWebDavServer struct {
	fileSystem webdav.FileSystem
}

func (s fakeWebDavServer) FileSystem() webdav.FileSystem { return s.fileSystem }

type fakeAuth struct{}

func (fakeAuth) AuthMiddleware(passwordAuth bool, realm string) func(*gin.Context) bool {
	return func(*gin.Context) bool { return true }
}
func (fakeAuth) GetUserId(context.Context) string  { return "tester" }
func (fakeAuth) IsSpaceAdmin(context.Context) bool { return false }

// newDownloadRig starts the download handler over the given file system.
func newDownloadRig(t *testing.T, fileSystem webdav.FileSystem) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	log := logging.New(logging.Params{})
	res := New(Params{
		Log:    log,
		WebDav: fakeWebDavServer{fileSystem: fileSystem},
		Auth:   fakeAuth{},
	})
	h := res.Handler.(*downloadHandler)

	engine := gin.New()
	h.Setup(engine, engine.Group("/api"), engine.Group("/public-api"))
	return engine
}

func get(t *testing.T, engine *gin.Engine, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func readZip(t *testing.T, body []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	require.NoError(t, err)
	out := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		content, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.NoError(t, rc.Close())
		out[f.Name] = string(content)
	}
	return out
}

// T012: /download/s/<id> on a share root with entries streams a ZIP of the
// reachable entries, folders and their contents included.
func TestDownloadShareRootZipsEntries(t *testing.T) {
	fileSystem := &fakeShareFs{root: dir("s",
		dir("abc",
			file("IMG_1.jpg", "picture"),
			dir("Docs", file("report.txt", "the report")),
		),
	)}
	engine := newDownloadRig(t, fileSystem)

	w := get(t, engine, "/download/s/abc")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/zip", w.Header().Get("Content-Type"))
	assert.Equal(t, "attachment; filename=abc.zip", w.Header().Get("Content-Disposition"))

	assert.Equal(t, map[string]string{
		"IMG_1.jpg":       "picture",
		"Docs/":           "",
		"Docs/report.txt": "the report",
	}, readZip(t, w.Body.Bytes()))
}

// T012: the one-file path is unchanged: the share's file is zipped as before.
func TestDownloadOneFileUnchanged(t *testing.T) {
	fileSystem := &fakeShareFs{root: dir("s", file("single", "the file"))}
	engine := newDownloadRig(t, fileSystem)

	w := get(t, engine, "/download/s/single")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "attachment; filename=single.zip", w.Header().Get("Content-Disposition"))
	assert.Equal(t, map[string]string{"single": "the file"}, readZip(t, w.Body.Bytes()))
}

// An unknown share is not found; the download path keeps its existing
// error behaviour (unchanged by T012).
func TestDownloadUnknownShare(t *testing.T) {
	fileSystem := &fakeShareFs{root: dir("s")}
	engine := newDownloadRig(t, fileSystem)

	w := get(t, engine, "/download/s/nope")
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}
