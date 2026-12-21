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
	"io"
	"io/fs"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"umbasa.net/seraph/shares/shares"
)

// stubEntryResolver is the entry statter stand-in of T010: it reports the
// reachability the test fixed per entry name, and records the names it was
// asked about.
type stubEntryResolver struct {
	mu        sync.Mutex
	reachable map[string]bool
	calls     []string
}

type stubInfo struct {
	name  string
	isDir bool
}

func (i stubInfo) Name() string       { return i.name }
func (i stubInfo) Size() int64        { return int64(len(i.name)) }
func (i stubInfo) Mode() fs.FileMode  { return 0644 }
func (i stubInfo) ModTime() time.Time { return time.Unix(1000, 0) }
func (i stubInfo) IsDir() bool        { return i.isDir }
func (i stubInfo) Sys() any           { return nil }

func (s *stubEntryResolver) resolve(_ context.Context, name string) (fs.FileInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, name)
	if !s.reachable[name] {
		return nil, fs.ErrNotExist
	}
	return stubInfo{name: name, isDir: name == "Docs"}, nil
}

func testEntries() []shares.ShareEntry {
	return []shares.ShareEntry{
		{Name: "IMG_1.jpg", IsDir: false},
		{Name: "Docs", IsDir: true},
		{Name: "gone.txt", IsDir: false},
	}
}

func newTestShareRootFs(t *testing.T, entries []shares.ShareEntry, reachable map[string]bool) (*shareRootFs, *stubEntryResolver) {
	t.Helper()
	resolver := &stubEntryResolver{reachable: reachable}
	root, err := newShareRootFs(context.Background(), entries, resolver.resolve)
	require.NoError(t, err)
	return root, resolver
}

// T010: the reachable entries are listed, each with real Stat info; an
// unreachable entry is omitted, and every entry is offered to the resolver.
func TestShareRootFsListsReachableEntries(t *testing.T) {
	reachable := map[string]bool{"IMG_1.jpg": true, "Docs": true, "gone.txt": false}
	root, resolver := newTestShareRootFs(t, testEntries(), reachable)

	// every entry was checked for reachability
	assert.ElementsMatch(t, []string{"IMG_1.jpg", "Docs", "gone.txt"}, resolver.calls)

	file, err := root.OpenFile(context.Background(), "share-id", os.O_RDONLY, 0)
	require.NoError(t, err)
	defer file.Close()

	infos, err := file.Readdir(-1)
	require.NoError(t, err)
	require.Len(t, infos, 2, "the unreachable entry is omitted")

	assert.Equal(t, "IMG_1.jpg", infos[0].Name())
	assert.False(t, infos[0].IsDir())
	assert.Equal(t, fs.FileMode(0444), infos[0].Mode())
	assert.Equal(t, int64(len("IMG_1.jpg")), infos[0].Size(), "size comes from the real file info")
	assert.Equal(t, time.Unix(1000, 0), infos[0].ModTime())

	assert.Equal(t, "Docs", infos[1].Name())
	assert.True(t, infos[1].IsDir())
	assert.Equal(t, fs.FileMode(0555), infos[1].Mode())

	for _, info := range infos {
		assert.NotContains(t, info.Name(), "/")
	}
}

// The root itself stats as a read-only directory.
func TestShareRootFsStatRoot(t *testing.T) {
	root, _ := newTestShareRootFs(t, testEntries(), map[string]bool{"IMG_1.jpg": true, "Docs": true, "gone.txt": true})

	info, err := root.Stat(context.Background(), "share-id")
	require.NoError(t, err)
	assert.True(t, info.IsDir())
	assert.Equal(t, fs.FileMode(0555), info.Mode())
}

// T010: a root with zero reachable entries answers fs.ErrNotExist, which the
// gateway turns into 404.
func TestShareRootFsNoReachableEntries(t *testing.T) {
	_, err := newShareRootFs(context.Background(), testEntries(), func(_ context.Context, _ string) (fs.FileInfo, error) {
		return nil, fs.ErrNotExist
	})
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

// T010: every mutation on the root is refused.
func TestShareRootFsRefusesMutations(t *testing.T) {
	root, _ := newTestShareRootFs(t, testEntries(), map[string]bool{"IMG_1.jpg": true, "Docs": true, "gone.txt": true})
	ctx := context.Background()

	assert.ErrorIs(t, root.Mkdir(ctx, "share-id", 0755), fs.ErrPermission)
	assert.ErrorIs(t, root.RemoveAll(ctx, "share-id"), fs.ErrPermission)
	assert.ErrorIs(t, root.Rename(ctx, "share-id", "other"), fs.ErrPermission)

	// opening the root for writing is refused, in every write shape
	for _, flag := range []int{os.O_WRONLY, os.O_RDWR, os.O_CREATE, os.O_TRUNC, os.O_APPEND} {
		_, err := root.OpenFile(ctx, "share-id", flag, 0644)
		assert.ErrorIs(t, err, fs.ErrPermission, "flag %d", flag)
	}
}

// A read-only open of the root yields a readable directory file whose data
// operations are refused, like the spaces file system's.
func TestShareRootFsReadOnlyFile(t *testing.T) {
	root, _ := newTestShareRootFs(t, testEntries(), map[string]bool{"IMG_1.jpg": true, "Docs": true, "gone.txt": true})
	ctx := context.Background()

	file, err := root.OpenFile(ctx, "share-id", os.O_RDONLY, 0)
	require.NoError(t, err)

	_, err = file.Write([]byte("x"))
	assert.ErrorIs(t, err, fs.ErrInvalid)

	info, err := file.Stat()
	require.NoError(t, err)
	assert.True(t, info.IsDir())

	require.NoError(t, file.Close())
}

// Readdir follows os.File.Readdir: io.EOF at the end for count > 0, an empty
// slice and nil for count <= 0.
func TestShareRootFileReaddirPagination(t *testing.T) {
	root, _ := newTestShareRootFs(t, testEntries(), map[string]bool{"IMG_1.jpg": true, "Docs": true, "gone.txt": true})
	file, err := root.OpenFile(context.Background(), "share-id", os.O_RDONLY, 0)
	require.NoError(t, err)

	infos, err := file.Readdir(2)
	require.NoError(t, err)
	assert.Len(t, infos, 2)
	infos, err = file.Readdir(2)
	require.NoError(t, err)
	assert.Len(t, infos, 1)
	infos, err = file.Readdir(2)
	assert.Empty(t, infos)
	assert.ErrorIs(t, err, io.EOF)

	infos, err = file.Readdir(-1)
	assert.NoError(t, err)
	assert.Empty(t, infos)
}
