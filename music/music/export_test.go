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

package music

import "time"

// Seams for the external integration tests, which seed Track documents
// directly and must compute the same ids and tokens the ingest pipeline does.
var (
	AlbumIdFor      = albumIdFor
	ArtistIdFor     = artistIdFor
	SearchTokensFor = searchTokensFor
)

const (
	CurrentTagVersion = currentTagVersion
)

// SetBackfillRetryInterval overrides backfillRetryInterval for a test and
// returns a restore function, so a retry-on-transient-resolution-failure
// test does not have to wait out the production interval.
func SetBackfillRetryInterval(d time.Duration) func() {
	prev := backfillRetryInterval
	backfillRetryInterval = d
	return func() { backfillRetryInterval = prev }
}

// SetRescanRetryInterval overrides rescanRetryInterval for a test and
// returns a restore function, so a retry-on-transient-resolution-failure
// test does not have to wait out the production interval.
func SetRescanRetryInterval(d time.Duration) func() {
	prev := rescanRetryInterval
	rescanRetryInterval = d
	return func() { rescanRetryInterval = prev }
}

// SetPrefixCacheRetryInterval overrides prefixCacheRetryInterval for a test
// and returns a restore function, so a test whose events only flow once the
// prefix cache recovers does not have to wait out the production interval.
func SetPrefixCacheRetryInterval(d time.Duration) func() {
	prev := prefixCacheRetryInterval
	prefixCacheRetryInterval = d
	return func() { prefixCacheRetryInterval = prev }
}
