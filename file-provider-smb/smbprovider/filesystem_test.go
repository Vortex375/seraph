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

package smbprovider

import (
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGetPath(t *testing.T) {
	cases := []struct {
		name       string
		pathPrefix string
		in         string
		want       string
	}{
		{"plain below prefix", "data/alice", "docs/a.txt", "data/alice/docs/a.txt"},
		{"root of share", "", "", ""},
		{"root of prefix", "data/alice", "", "data/alice"},
		{"parent cannot leave prefix", "data/alice", "../bob/secret.txt", "data/alice/bob/secret.txt"},
		{"nested parent cannot leave prefix", "data/alice", "a/../../../../etc", "data/alice/etc"},
		{"parent at root without prefix", "", "../x", "x"},
		{"leading slash", "data/alice", "/docs/a.txt", "data/alice/docs/a.txt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			smbfs := &SmbFileSystem{pathPrefix: tc.pathPrefix}
			got, err := smbfs.getPath(tc.in)
			assert.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGetPathRejectsBackslash(t *testing.T) {
	smbfs := &SmbFileSystem{pathPrefix: "data/alice"}
	for _, in := range []string{`alice/..\bob`, `\bob`, `docs\a.txt`, `..\..\etc`} {
		got, err := smbfs.getPath(in)
		assert.ErrorIs(t, err, fs.ErrNotExist, in)
		assert.Empty(t, got, in)
	}
}
