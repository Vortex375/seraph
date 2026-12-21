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

import (
	"go.mongodb.org/mongo-driver/v2/bson"
	"umbasa.net/seraph/entities"
)

// One item (a file or a folder) of a [Share]. Items may span spaces; a
// Share with a single item is what used to be called a "single" share.
type ShareItem struct {
	// the Space provider ID of the item's space
	ProviderId string `bson:"providerId" json:"providerId"`

	// the Path to the item, relative to its space
	Path string `bson:"path" json:"path"`

	// whether the item is a folder
	IsDir bool `bson:"isDir" json:"isDir"`

	// for folders: whether subfolders are shared as well. False for files.
	Recursive bool `bson:"recursive" json:"recursive"`
}

// Prototype object for creating or updating [Share]
type SharePrototype struct {
	entities.Prototype

	ShareId     entities.Definable[string]      `bson:"shareId" json:"shareId"`
	Owner       entities.Definable[string]      `bson:"owner" json:"owner"`
	Title       entities.Definable[string]      `bson:"title" json:"title"`
	Description entities.Definable[string]      `bson:"description" json:"description"`
	Items       entities.Definable[[]ShareItem] `bson:"items" json:"items"`
	ReadOnly    entities.Definable[bool]        `bson:"readOnly" json:"readOnly"`
}

// Entity representing a "share", i.e. information that makes
// a file or folder publicly available by sharing a link containig the shareId.
type Share struct {
	// internal Id of the Share entity
	Id bson.ObjectID `bson:"_id" json:"id"`

	// the ShareId is publicly visible (e.g. in share links) and must be unique
	ShareId string `bson:"shareId" json:"shareId"`

	// user id of the Owner of the Share. The owner must have access to the shared files
	// or else the share will not work
	Owner string `bson:"owner" json:"owner"`

	// an optional Title that can be shown when opening the share
	Title string `bson:"title" json:"title"`

	// an optional Description text that can be shown when opening the share
	Description string `bson:"description" json:"description"`

	// the items (files and folders) this share makes available. A share
	// always holds at least one item; a share of one file opens that file,
	// every other share opens a folder of its items.
	Items []ShareItem `bson:"items" json:"items"`

	// determines whether users can modify files using the share
	// TODO: support multiple modes, e.g. "upload only"
	ReadOnly bool `bson:"readOnly" json:"readOnly"`
}
