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
	"time"

	"golang.org/x/net/webdav"
	"umbasa.net/seraph/shares/shares"
)

// shareEntryStatter resolves one named entry of a share root and stats it at
// its file provider; any error means the entry is not reachable.
type shareEntryStatter func(ctx context.Context, name string) (fs.FileInfo, error)

// shareEntryCheckConcurrency bounds the parallel entry checks of one root.
const shareEntryCheckConcurrency = 16

// shareRootEntry is a reachable share entry with its target's real Stat info.
type shareRootEntry struct {
	entry shares.ShareEntry
	info  fs.FileInfo
}

// shareRootFs is the read-only virtual directory a share of several items -
// or of a single folder - presents at its root: one top-level entry per
// reachable item, modelled on [spacesFileSystem]. It is built from
// [shares.ShareResolveResponse.Entries]; entries whose target is gone are
// left out, and a root with no reachable entry answers fs.ErrNotExist.
//
// It represents the share root only: sub-paths are resolved by
// delegatingFs through the shares service and served from the item's file
// provider, so this file system never sees an entry name as a path. It is
// immutable once built, so it is safe to reuse within a request.
type shareRootFs struct {
	entries []shareRootEntry // the reachable entries, in share order
}

var _ webdav.FileSystem = &shareRootFs{}

// newShareRootFs builds the virtual root from the resolve response's
// entries, dropping every entry that cannot be statted at its provider.
// With no reachable entry left it returns fs.ErrNotExist, which the gateway
// serves as 404.
func newShareRootFs(ctx context.Context, entries []shares.ShareEntry, statEntry shareEntryStatter) (*shareRootFs, error) {
	infos := make([]fs.FileInfo, len(entries))
	var wg sync.WaitGroup
	sem := make(chan struct{}, shareEntryCheckConcurrency)
	for i, entry := range entries {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if info, err := statEntry(ctx, entry.Name); err == nil {
				infos[i] = info
			}
			// fail closed: an entry we cannot confirm is not listed
		}()
	}
	wg.Wait()

	reachable := make([]shareRootEntry, 0, len(entries))
	for i, info := range infos {
		if info != nil {
			reachable = append(reachable, shareRootEntry{entries[i], info})
		}
	}
	if len(reachable) == 0 {
		return nil, fs.ErrNotExist
	}
	return &shareRootFs{entries: reachable}, nil
}

func (f *shareRootFs) Mkdir(ctx context.Context, name string, perm os.FileMode) error {
	return fs.ErrPermission
}

func (f *shareRootFs) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0 {
		// writes to the share root itself are refused (contracts/shares-api.md)
		return nil, fs.ErrPermission
	}
	return &shareRootFile{entries: f.entries}, nil
}

func (f *shareRootFs) RemoveAll(ctx context.Context, name string) error {
	return fs.ErrPermission
}

func (f *shareRootFs) Rename(ctx context.Context, oldName, newName string) error {
	return fs.ErrPermission
}

func (f *shareRootFs) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	return &shareRootInfo{}, nil
}

// shareRootInfo is the Stat info of the share root itself.
type shareRootInfo struct{}

var _ fs.FileInfo = &shareRootInfo{}

func (i *shareRootInfo) Name() string {
	return "/"
}

func (i *shareRootInfo) Size() int64 {
	return 0
}

func (i *shareRootInfo) Mode() fs.FileMode {
	return 0555
}

func (i *shareRootInfo) ModTime() time.Time {
	return time.Time{}
}

func (i *shareRootInfo) IsDir() bool {
	return true
}

func (i *shareRootInfo) Sys() any {
	return nil
}

// shareRootFile is the open share root: a readable directory listing the
// reachable entries. Its content operations are refused, as the root holds
// no data of its own.
type shareRootFile struct {
	entries []shareRootEntry
	offset  int // entries already handed out by a paginated caller
}

var _ webdav.File = &shareRootFile{}

func (f *shareRootFile) Close() error {
	return nil
}

func (f *shareRootFile) Read(p []byte) (int, error) {
	return 0, fs.ErrInvalid
}

func (f *shareRootFile) Seek(offset int64, whence int) (int64, error) {
	return 0, fs.ErrInvalid
}

func (f *shareRootFile) Write(p []byte) (int, error) {
	return 0, fs.ErrInvalid
}

func (f *shareRootFile) Readdir(count int) ([]fs.FileInfo, error) {
	// like os.File.Readdir: count <= 0 returns all remaining entries (and a
	// nil error when none are left), count > 0 at most count, io.EOF at the end.
	remaining := len(f.entries) - f.offset
	if count > 0 && remaining > count {
		remaining = count
	}
	if remaining <= 0 {
		if count > 0 {
			return nil, io.EOF
		}
		return []fs.FileInfo{}, nil
	}

	infos := make([]fs.FileInfo, 0, remaining)
	for _, e := range f.entries[f.offset : f.offset+remaining] {
		infos = append(infos, &shareEntryInfo{e})
	}
	f.offset += remaining
	return infos, nil
}

func (f *shareRootFile) Stat() (fs.FileInfo, error) {
	return &shareRootInfo{}, nil
}

// shareEntryInfo is the Stat info of one top-level entry of a share root:
// the share entry's (de-duplicated) name with the target's real size and
// modification time, read-only.
type shareEntryInfo struct {
	shareRootEntry
}

var _ fs.FileInfo = &shareEntryInfo{}

func (i *shareEntryInfo) Name() string {
	return i.entry.Name
}

func (i *shareEntryInfo) Size() int64 {
	return i.info.Size()
}

func (i *shareEntryInfo) Mode() fs.FileMode {
	if i.info.IsDir() {
		return 0555
	}
	return 0444
}

func (i *shareEntryInfo) ModTime() time.Time {
	return i.info.ModTime()
}

func (i *shareEntryInfo) IsDir() bool {
	return i.info.IsDir()
}

func (i *shareEntryInfo) Sys() any {
	return nil
}
