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

package music

import (
	"strings"
	"testing"
)

// TestStartFailsFastWithoutJetStream verifies the JetStream fail-fast: Start
// must return a descriptive error rather than running half-configured when
// JetStream is absent. No NATS connection or Docker needed - the check runs
// before anything is subscribed.
func TestStartFailsFastWithoutJetStream(t *testing.T) {
	m := &MusicProvider{}

	err := m.Start()
	if err == nil {
		t.Fatal("expected Start to fail without JetStream")
	}
	if !strings.Contains(err.Error(), "music:") {
		t.Errorf("expected error prefixed with %q, got: %v", "music:", err)
	}
}

// TestStopWithoutStartIsSafe verifies Stop tolerates a provider that never
// started: no subscriptions to unsubscribe and nothing to wait on.
func TestStopWithoutStartIsSafe(t *testing.T) {
	m := &MusicProvider{}

	if err := m.Stop(); err != nil {
		t.Fatalf("expected Stop without Start to succeed, got: %v", err)
	}
}
