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

package shares

type ShareResolveRequest struct {
	ShareId string `bson:"shareId" json:"shareId"`
	Path    string `bson:"path" json:"path"`
}

// One top-level entry of a share root that presents its items as a folder.
type ShareEntry struct {
	// the entry's name: the base name of the item's path, with " (2)",
	// " (3)"... before the extension when several items share a base name
	Name string `bson:"name" json:"name"`

	// whether the entry is a folder
	IsDir bool `bson:"isDir" json:"isDir"`
}

type ShareResolveResponse struct {
	Error      string `bson:"error" json:"error"`
	ProviderId string `bson:"providerId" json:"providerId"`
	Path       string `bson:"path" json:"path"`
	ReadOnly   bool   `bson:"readOnly" json:"readOnly"`

	// set when the request addresses the share root (path == "") of any
	// share except a one-file share; providerId is then empty
	Entries []ShareEntry `bson:"entries" json:"entries"`
}

type ShareCrudRequest struct {
	Operation string          `bson:"operation" json:"operation"`
	Share     *SharePrototype `bson:"share" json:"share"`
}

type ShareCrudResponse struct {
	Error string  `bson:"error" json:"error"`
	Share []Share `bson:"share" json:"share"`
}
