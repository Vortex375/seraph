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

package events_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"umbasa.net/seraph/events"
)

// Pins the wire shape of GalleryPhotoChangedEvent as specified in
// specs/002-ask-your-photos/contracts/nats.md.
func TestGalleryPhotoChangedEventWireShape(t *testing.T) {
	t.Run("metadata kind exists", func(t *testing.T) {
		assert.Equal(t, "metadata", events.GalleryPhotoMetadata)
	})

	t.Run("meta omitted on deleted", func(t *testing.T) {
		data, err := json.Marshal(events.GalleryPhotoChangedEvent{
			ProviderID: "p1",
			Path:       "/DCIM/a.jpg",
			Change:     events.GalleryPhotoDeleted,
			Seq:        812,
		})
		assert.NoError(t, err)
		assert.NotContains(t, string(data), `"meta"`)
	})

	t.Run("meta carries the contract fields", func(t *testing.T) {
		offset := 3600
		data, err := json.Marshal(events.GalleryPhotoChangedEvent{
			ProviderID: "p1",
			Path:       "/DCIM/a.jpg",
			Change:     events.GalleryPhotoMetadata,
			Seq:        812,
			Meta: &events.GalleryPhotoMeta{
				CapturedAt:       1719835200,
				CapturedAtOffset: &offset,
				Place: &events.GalleryPhotoPlace{
					CountryCode: "PT",
					Country:     "Portugal",
					Admin1Code:  "14",
					Admin1:      "Lisbon",
					LocalityId:  2267057,
					Locality:    "Lisbon",
				},
			},
		})
		assert.NoError(t, err)
		assert.JSONEq(t, `{
			"providerId": "p1", "path": "/DCIM/a.jpg", "change": "metadata", "seq": 812,
			"meta": { "capturedAt": 1719835200, "capturedAtOffset": 3600,
				"place": { "countryCode": "PT", "country": "Portugal", "admin1Code": "14",
					"admin1": "Lisbon", "localityId": 2267057, "locality": "Lisbon" } }
		}`, string(data))
	})

	t.Run("place null when the photo has none", func(t *testing.T) {
		data, err := json.Marshal(events.GalleryPhotoMeta{CapturedAt: 1719835200})
		assert.NoError(t, err)
		assert.Contains(t, string(data), `"place":null`)
	})
}
