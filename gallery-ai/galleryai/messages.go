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

package galleryai

import (
	"errors"
	"fmt"
	"time"
)

// Internal request/reply topics (JSON). Every request carries the caller's
// physical Prefixes and only rows under one of them are visible; every
// response has an Error that is empty on success. The gallery service fronts
// these with user-scoped topics.
const (
	SearchTopic       = "seraph.gallery.ai.search"
	StatusTopic       = "seraph.gallery.ai.status"
	PeopleTopic       = "seraph.gallery.ai.people"
	PersonRenameTopic = "seraph.gallery.ai.person.rename"
	PhotoTopic        = "seraph.gallery.ai.photo"
	FaceAssignTopic   = "seraph.gallery.ai.face.assign"
	PlacesTopic       = "seraph.gallery.ai.places"
)

const (
	DefaultSearchLimit = 200
	MaxSearchLimit     = 1000
)

// Prefix is a physical folder: a photo is under it when it has the same provider and its
// path is the prefix or below it. Path "/" is the whole provider.
type Prefix struct {
	ProviderID string `json:"providerId"`
	Path       string `json:"path"`
}

// Place levels a PlaceFilter names: country, region (admin1) or city
// (locality), matching the app's GalleryPlaceFilter one-to-one. A filter at
// one level matches every photo inside it.
const (
	PlaceLevelCountry  = "country"
	PlaceLevelAdmin1   = "admin1"
	PlaceLevelLocality = "locality"
)

// captureDayLayout is the wire format of CapturedFrom/CapturedTo: inclusive
// capture wall days as YYYY-MM-DD.
const captureDayLayout = "2006-01-02"

// PlaceFilter identifies a Place the way the mirror stores it: country and
// region by code (countryCode, and admin1Code in the GeoNames "CC.code" form),
// city by GeoNames id (LocalityID). countryCode is always set; admin1Code is
// set for admin1 and locality; LocalityID is set for locality. Photos with no
// Place (NULL columns) never match.
type PlaceFilter struct {
	Level       string `json:"level"`
	CountryCode string `json:"countryCode"`
	Admin1Code  string `json:"admin1Code,omitempty"`
	LocalityID  int64  `json:"localityId,omitempty"`
}

// Validate rejects a filter whose codes don't fit its level.
func (p *PlaceFilter) Validate() error {
	if p == nil {
		return nil
	}
	switch p.Level {
	case PlaceLevelCountry:
		if p.CountryCode == "" {
			return errors.New("place filter: countryCode is required")
		}
		if p.Admin1Code != "" || p.LocalityID != 0 {
			return errors.New("place filter: admin1/locality codes do not fit level country")
		}
	case PlaceLevelAdmin1:
		if p.CountryCode == "" || p.Admin1Code == "" {
			return errors.New("place filter: countryCode and admin1Code are required")
		}
		if p.LocalityID != 0 {
			return errors.New("place filter: localityId does not fit level admin1")
		}
	case PlaceLevelLocality:
		if p.CountryCode == "" || p.Admin1Code == "" || p.LocalityID <= 0 {
			return errors.New("place filter: countryCode, admin1Code and localityId are required")
		}
	default:
		return fmt.Errorf("place filter: unknown level %q", p.Level)
	}
	return nil
}

// parseCaptureDay parses a wire date into its UTC midnight.
func parseCaptureDay(s string) (time.Time, error) {
	day, err := time.Parse(captureDayLayout, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid date %q: want YYYY-MM-DD", s)
	}
	return day, nil
}

type SearchRequest struct {
	Prefixes []Prefix `json:"prefixes"`
	Text     string   `json:"text,omitempty"`
	Tag      string   `json:"tag,omitempty"`
	// PersonIDs are ANDed: every listed person must appear in a hit. Clusters
	// sharing a name are one person.
	PersonIDs []string `json:"personIds,omitempty"`
	// CapturedFrom/CapturedTo are inclusive capture wall days (YYYY-MM-DD);
	// UTCOffset stands in for photos whose capture offset is unknown.
	CapturedFrom string       `json:"capturedFrom,omitempty"`
	CapturedTo   string       `json:"capturedTo,omitempty"`
	UTCOffset    int          `json:"utcOffset,omitempty"`
	Place        *PlaceFilter `json:"place,omitempty"`
	// Limit defaults to DefaultSearchLimit and is capped at MaxSearchLimit.
	Limit int `json:"limit"`
}

// Validate rejects a malformed date range, a from date after the to date and
// a Place filter whose codes don't fit its level.
func (req *SearchRequest) Validate() error {
	var from, to time.Time
	var err error
	if req.CapturedFrom != "" {
		if from, err = parseCaptureDay(req.CapturedFrom); err != nil {
			return err
		}
	}
	if req.CapturedTo != "" {
		if to, err = parseCaptureDay(req.CapturedTo); err != nil {
			return err
		}
	}
	if !from.IsZero() && !to.IsZero() && to.Before(from) {
		return fmt.Errorf("capturedFrom %s is after capturedTo %s", req.CapturedFrom, req.CapturedTo)
	}
	return req.Place.Validate()
}

type SearchItem struct {
	ProviderID string `json:"providerId"`
	Path       string `json:"path"`
	// Score is 1 - cosine distance to the text embedding; 0 without text.
	Score float64 `json:"score"`
}

type SearchResponse struct {
	Error string       `json:"error"`
	Items []SearchItem `json:"items"`
}

// PlaceCount is one distinct Place with the number of non-deleted photos at
// it. Unknown parts of a Place are the empty string resp. 0.
type PlaceCount struct {
	CountryCode string `json:"countryCode"`
	Country     string `json:"country"`
	Admin1Code  string `json:"admin1Code"`
	Admin1      string `json:"admin1"`
	LocalityID  int64  `json:"localityId"`
	Locality    string `json:"locality"`
	Count       int    `json:"count"`
}

type PlacesRequest struct {
	Prefixes []Prefix `json:"prefixes"`
}

type PlacesResponse struct {
	Error  string       `json:"error"`
	Places []PlaceCount `json:"places"`
}

type StatusRequest struct {
	Prefixes []Prefix `json:"prefixes"`
}

// StatusResponse counts live photos gallery-ai has received. Pending are those with neither an
// embedding nor an error; photos not yet delivered to gallery-ai are not counted. Tags lists the
// configured tag names, the values search accepts as tag.
type StatusResponse struct {
	Error    string   `json:"error"`
	Analysed int      `json:"analysed"`
	Pending  int      `json:"pending"`
	Failed   int      `json:"failed"`
	Tags     []string `json:"tags"`
}

// Box is a normalised face bounding box.
type Box struct {
	X1 float32 `json:"x1"`
	Y1 float32 `json:"y1"`
	X2 float32 `json:"x2"`
	Y2 float32 `json:"y2"`
}

type Cover struct {
	ProviderID string `json:"providerId"`
	Path       string `json:"path"`
	Box        Box    `json:"box"`
}

type Person struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	PhotoCount int    `json:"photoCount"`
	Cover      Cover  `json:"cover"`
}

type PeopleRequest struct {
	Prefixes []Prefix `json:"prefixes"`
}

type PeopleResponse struct {
	Error  string   `json:"error"`
	People []Person `json:"people"`
}

type PersonRenameRequest struct {
	Prefixes []Prefix `json:"prefixes"`
	ID       string   `json:"id"`
	// Name may be empty, which makes the person unnamed.
	Name string `json:"name"`
}

type PersonResponse struct {
	Error  string  `json:"error"`
	Person *Person `json:"person"`
}

type PhotoRequest struct {
	Prefixes   []Prefix `json:"prefixes"`
	ProviderID string   `json:"providerId"`
	Path       string   `json:"path"`
}

type PhotoTag struct {
	Tag   string  `json:"tag"`
	Score float64 `json:"score"`
}

// PhotoFace omits personId/personName while the face is unassigned: clients read a
// missing personId as "no person".
type PhotoFace struct {
	ID         string `json:"id"`
	Box        Box    `json:"box"`
	PersonID   string `json:"personId,omitempty"`
	PersonName string `json:"personName,omitempty"`
	Manual     bool   `json:"manual"`
}

type PhotoResponse struct {
	// Error is a failed request ("not found" when the photo is not visible); AnalysisError is the
	// photo's recorded analysis failure.
	Error         string      `json:"error"`
	Analysed      bool        `json:"analysed"`
	AnalysisError string      `json:"analysisError"`
	Tags          []PhotoTag  `json:"tags"`
	Faces         []PhotoFace `json:"faces"`
}

// FaceAssignRequest sets exactly one of PersonID, NewPersonName and Unassign.
type FaceAssignRequest struct {
	Prefixes      []Prefix `json:"prefixes"`
	FaceID        string   `json:"faceId"`
	PersonID      string   `json:"personId,omitempty"`
	NewPersonName string   `json:"newPersonName,omitempty"`
	Unassign      bool     `json:"unassign,omitempty"`
}

type FaceResponse struct {
	Error string     `json:"error"`
	Face  *PhotoFace `json:"face"`
}
