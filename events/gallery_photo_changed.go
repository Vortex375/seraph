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

package events

const (
	GalleryPhotoUpserted = "upserted"
	GalleryPhotoDeleted  = "deleted"

	// GalleryPhotoMetadata signals a metadata-only change: consumers update
	// the photo's metadata without re-running analysis.
	GalleryPhotoMetadata = "metadata"
)

// GalleryPhotoChangedEvent tells consumers that a photo entered, changed in
// or left the gallery read model. It is published fire-and-forget onto
// GalleryPhotoChangedTopic, a durable JetStream work queue, for the same
// silent-loss reasons ThumbnailWarmRequest documents.
//
// ProviderID/Path are PHYSICAL coordinates, like ThumbnailWarmRequest. Seq
// is the photo's gallery seq after the write; consumers drop an event whose
// Seq is not newer than what they have already processed for that photo, so
// redelivery, replay and reordering are all harmless.
//
// Meta is set on upserted and metadata events and never on deleted.
type GalleryPhotoChangedEvent struct {
	ProviderID string            `json:"providerId"`
	Path       string            `json:"path"`
	Change     string            `json:"change"`
	Seq        int64             `json:"seq"`
	Meta       *GalleryPhotoMeta `json:"meta,omitempty"`
}

// GalleryPhotoMeta carries the photo's metadata alongside a
// GalleryPhotoChangedEvent. CapturedAt/CapturedAtOffset follow ADR 0003
// semantics: a true instant plus, where the photo allows it, the UTC offset
// (in seconds) at the place of capture; a nil offset means a true instant
// with an unknown offset.
type GalleryPhotoMeta struct {
	CapturedAt       int64              `json:"capturedAt"`
	CapturedAtOffset *int               `json:"capturedAtOffset"`
	Place            *GalleryPhotoPlace `json:"place"`
}

// GalleryPhotoPlace mirrors geo.Place (the six resolved geo fields), defined
// here so the events module does not depend on gallery/geo. Place is nil when
// the photo resolves to no Place.
type GalleryPhotoPlace struct {
	CountryCode string `json:"countryCode"`
	Country     string `json:"country"`

	Admin1Code string `json:"admin1Code"`
	Admin1     string `json:"admin1"`

	LocalityId int64  `json:"localityId"`
	Locality   string `json:"locality"`
}
