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

import (
	"testing"
	"umbasa.net/seraph/music/musicapi"
)

// Unit tests for the scan-state derivation in folders.go: they run without
// NATS, Mongo or Docker, and pin the precedence documented in
// contracts/music-nats.md ("idle" | "backfilling" | "rescanning") and
// data-model.md: a running rescan wins, otherwise an unfinished backfill
// reports "backfilling", otherwise "idle".

func TestMusicScanStatePrecedence(t *testing.T) {
	tests := []struct {
		name          string
		backfillDone  bool
		rescanRunning bool
		want          string
	}{
		{"fresh folder is backfilling", false, false, musicapi.MusicScanStateBackfilling},
		{"finished backfill is idle", true, false, musicapi.MusicScanStateIdle},
		{"running rescan wins over unfinished backfill", false, true, musicapi.MusicScanStateRescanning},
		{"running rescan wins over finished backfill", true, true, musicapi.MusicScanStateRescanning},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			folder := MusicFolder{
				BackfillDone:  tt.backfillDone,
				RescanRunning: tt.rescanRunning,
			}
			if got := musicScanState(folder); got != tt.want {
				t.Errorf("musicScanState(BackfillDone=%v, RescanRunning=%v) = %q, want %q",
					tt.backfillDone, tt.rescanRunning, got, tt.want)
			}
		})
	}
}

// TestCountTracksUnderPrefixWithoutCachedPrefix verifies the LIST constraint
// that a folder without a cached physical prefix reports 0 tracks without
// touching anything: the provider here has a nil database, so a hit on the
// Mongo count would panic - the shortcut must return before any query (and
// certainly before any NATS call, of which there are none in this path).
func TestCountTracksUnderPrefixWithoutCachedPrefix(t *testing.T) {
	m := newTestProvider()

	count, err := m.countTracksUnderPrefix(t.Context(), "", "")
	if err != nil {
		t.Fatalf("countTracksUnderPrefix without cached prefix: unexpected error: %v", err)
	}
	if count != 0 {
		t.Errorf("countTracksUnderPrefix without cached prefix = %d, want 0", count)
	}

	// A provider id without a path counts nothing either.
	count, err = m.countTracksUnderPrefix(t.Context(), "dir-provider", "")
	if err != nil {
		t.Fatalf("countTracksUnderPrefix without cached path: unexpected error: %v", err)
	}
	if count != 0 {
		t.Errorf("countTracksUnderPrefix without cached path = %d, want 0", count)
	}
}
