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

package spaces

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResolvePath(t *testing.T) {
	cases := []struct {
		name     string
		root     string
		userPath string
		want     string
	}{
		{"plain", "/alice", "docs/a.txt", "/alice/docs/a.txt"},
		{"empty stays at root", "/alice", "", "/alice"},
		{"trailing slash", "/alice", "docs/", "/alice/docs"},
		{"parent escape is clamped", "/alice", "../bob/secret.txt", "/alice/bob/secret.txt"},
		{"nested parent escape is clamped", "/alice", "a/../../../../bob", "/alice/bob"},
		{"only parent is root", "/alice", "..", "/alice"},
		{"parent inside root", "/alice", "a/b/../c", "/alice/a/c"},
		{"root is slash", "/", "../x", "/x"},
		{"root is slash, empty", "/", "", "/"},
		{"leading slash in user path", "/alice", "/docs/a.txt", "/alice/docs/a.txt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ResolvePath(tc.root, tc.userPath))
		})
	}
}
