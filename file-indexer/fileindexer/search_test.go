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

package fileindexer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"go.mongodb.org/mongo-driver/v2/bson"
	"umbasa.net/seraph/spaces/spaces"
)

func TestPhysicalRootFilterShape(t *testing.T) {
	assert.Equal(t, bson.M{"providerId": "p"}, physicalRootFilter("p", "/"))
	assert.Equal(t, bson.M{"providerId": "p"}, physicalRootFilter("p", ""))
	assert.Equal(t, bson.M{"providerId": "p"}, physicalRootFilter("p", "/a/.."))
	assert.Equal(t, bson.M{
		"providerId": "p",
		"$or": bson.A{
			bson.M{"path": "/alice"},
			bson.M{"path": bson.M{"$gte": "/alice/", "$lt": "/alice0"}},
		},
	}, physicalRootFilter("p", "/alice/"))
}

func TestToSpaceCoordinates(t *testing.T) {
	userSpaces := []spaces.Space{{FileProviders: []spaces.SpaceFileProvider{
		{SpaceProviderId: "alice-files", ProviderId: "data", Path: "/alice"},
		{SpaceProviderId: "other-space", ProviderId: "alice-files", Path: ""},
	}}}

	cases := []struct {
		name     string
		file     File
		wantId   string
		wantPath string
		wantOk   bool
	}{
		{"child", File{ProviderId: "data", Path: "/alice/x/y.txt"}, "alice-files", "x/y.txt", true},
		{"root itself", File{ProviderId: "data", Path: "/alice"}, "alice-files", "", true},
		{"sibling prefix", File{ProviderId: "data", Path: "/alice2/x"}, "", "", false},
		{"dash sibling", File{ProviderId: "data", Path: "/alice-notes/x"}, "", "", false},
		{"no translate twice", File{ProviderId: "alice-files", Path: "/x"}, "other-space", "x", true},
		{"unknown provider", File{ProviderId: "nope", Path: "/alice/x"}, "", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			id, p, ok := toSpaceCoordinates(userSpaces, c.file)
			assert.Equal(t, c.wantOk, ok)
			assert.Equal(t, c.wantId, id)
			assert.Equal(t, c.wantPath, p)
		})
	}
}
