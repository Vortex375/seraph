// Copyright © 2026 Benjamin Schmitz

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

package fileprovider

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/net/webdav"
)

// ErrNoReplaceUnsupported means that a filesystem cannot guarantee atomic
// create-only publication. Callers must fail the write rather than falling
// back to a replacing rename.
var ErrNoReplaceUnsupported = errors.New("file provider does not support create-only rename")

// NoReplaceRenamer atomically publishes oldName at newName only when newName
// does not exist. An existing destination returns an error matching fs.ErrExist
// and remains untouched.
type NoReplaceRenamer interface {
	RenameNoReplace(ctx context.Context, oldName, newName string) error
}

// RenameNoReplace uses the filesystem's atomic create-only operation. It never
// falls back to Rename, whose replacement semantics differ by provider.
func RenameNoReplace(ctx context.Context, fileSystem webdav.FileSystem, oldName, newName string) error {
	if renamer, ok := fileSystem.(NoReplaceRenamer); ok {
		return renamer.RenameNoReplace(ctx, oldName, newName)
	}
	return fmt.Errorf("%w: %s -> %s", ErrNoReplaceUnsupported, oldName, newName)
}

// LocalDir is a webdav.Dir with atomic create-only publication for regular
// files. A hard link publishes the complete staged inode only if the target
// name is still absent; removing the staging name then leaves one complete
// file at the destination. Filesystems without hard-link support fail safely.
type LocalDir struct {
	webdav.Dir
}

var _ webdav.FileSystem = (*LocalDir)(nil)
var _ NoReplaceRenamer = (*LocalDir)(nil)

func NewLocalDir(root string) *LocalDir {
	return &LocalDir{Dir: webdav.Dir(root)}
}

func (d *LocalDir) resolve(name string) string {
	// Match webdav.Dir's path resolution, including its virtual-root and
	// platform-separator checks.
	if filepath.Separator != '/' && strings.ContainsRune(name, filepath.Separator) ||
		strings.Contains(name, "\x00") {
		return ""
	}
	dir := string(d.Dir)
	if dir == "" {
		dir = "."
	}
	if name == "" || name[0] != '/' {
		name = "/" + name
	}
	return filepath.Join(dir, filepath.FromSlash(path.Clean(name)))
}

func (d *LocalDir) RenameNoReplace(_ context.Context, oldName, newName string) error {
	oldPath := d.resolve(oldName)
	newPath := d.resolve(newName)
	if oldPath == "" || newPath == "" {
		return fs.ErrNotExist
	}
	if root := filepath.Clean(string(d.Dir)); root == oldPath || root == newPath {
		return fs.ErrInvalid
	}

	if err := os.Link(oldPath, newPath); err != nil {
		return err
	}
	return os.Remove(oldPath)
}
