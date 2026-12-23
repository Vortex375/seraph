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

package smbprovider

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"golang.org/x/net/webdav"
	"umbasa.net/seraph/logging"

	"github.com/hirochachacha/go-smb2"
)

type SmbFileSystem struct {
	factory    *shareFactory
	pathPrefix string
}

func NewSmbFileSystem(log *logging.Logger, addr string, sharename string, username string, password string, pathPrefix string) *SmbFileSystem {
	factory := &shareFactory{
		log:       log,
		addr:      addr,
		username:  username,
		password:  password,
		sharename: sharename,
	}

	factory.init()

	return &SmbFileSystem{
		factory:    factory,
		pathPrefix: strings.TrimPrefix(pathPrefix, "/"),
	}
}

// getPath maps a name to its path on the share, below pathPrefix. go-smb2
// treats a backslash as a separator, so a backslash in a name would step past
// the slash-based cleaning below; no valid SMB file name contains one, so such
// names are rejected rather than converted.
func (smbfs *SmbFileSystem) getPath(p string) (string, error) {
	if strings.Contains(p, `\`) {
		return "", fs.ErrNotExist
	}
	return path.Join(smbfs.pathPrefix, strings.TrimPrefix(path.Clean("/"+p), "/")), nil
}

func (smbfs *SmbFileSystem) Close() {
	smbfs.factory.close()
}

func (smbfs *SmbFileSystem) Mkdir(ctx context.Context, name string, perm os.FileMode) error {
	name, err := smbfs.getPath(name)
	if err != nil {
		return err
	}

	return retryVoid(smbfs.factory, func(share *smb2.Share) error {
		return share.Mkdir(name, perm)
	})
}

func (smbfs *SmbFileSystem) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	// smbFile keeps the name as given: its reopen calls OpenFile again, which
	// applies getPath itself
	smbPath, err := smbfs.getPath(name)
	if err != nil {
		return nil, err
	}

	file, err := retry(smbfs.factory, func(share *smb2.Share) (*smb2.File, error) {
		return share.OpenFile(smbPath, flag, perm)
	})

	if err != nil {
		return nil, err
	}

	return &smbFile{
		fs:     smbfs,
		name:   name,
		flag:   flag,
		perm:   perm,
		offset: 0,
		file:   file,
	}, nil

}

func (smbfs *SmbFileSystem) RemoveAll(ctx context.Context, name string) error {
	name, err := smbfs.getPath(name)
	if err != nil {
		return err
	}

	return retryVoid(smbfs.factory, func(share *smb2.Share) error {
		return share.RemoveAll(name)
	})
}

func (smbfs *SmbFileSystem) Rename(ctx context.Context, oldName string, newName string) error {
	oldPath, err := smbfs.getPath(oldName)
	if err != nil {
		return err
	}
	newPath, err := smbfs.getPath(newName)
	if err != nil {
		return err
	}

	return retryVoid(smbfs.factory, func(share *smb2.Share) error {
		return share.Rename(oldPath, newPath)
	})
}

// RenameNoReplace uses SMB's native ReplaceIfExists=false rename. Unlike
// LocalDir, SMB already refuses to replace the destination atomically.
func (smbfs *SmbFileSystem) RenameNoReplace(ctx context.Context, oldName, newName string) error {
	return smbfs.Rename(ctx, oldName, newName)
}

func (smbfs *SmbFileSystem) Stat(ctx context.Context, name string) (fs.FileInfo, error) {
	name, err := smbfs.getPath(name)
	if err != nil {
		return nil, err
	}

	info, err := retry(smbfs.factory, func(share *smb2.Share) (fs.FileInfo, error) {
		return share.Stat(name)
	})

	// it seems some clients abort when failing to stat due to permission
	// they should just show the inaccesible entry instead
	if errors.Is(err, fs.ErrPermission) {
		return &fileInfo{
			name:    name,
			size:    0,
			mode:    0,
			modTime: time.Time{},
		}, nil
	}

	return info, err
}
