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
	"log/slog"

	"go.uber.org/fx"
	"umbasa.net/seraph/logging"
)

// Params are the dependencies the music provider is constructed from.
// Minimal stub so the fx wiring in main.go compiles; superseded by the
// Phase 2 skeleton (T016/T017).
type Params struct {
	fx.In

	Logger *logging.Logger
}

// Result carries the music provider out of New.
type Result struct {
	fx.Out

	MusicProvider *MusicProvider
}

// MusicProvider is the music service. Stub: no-op until Phase 2 lands.
type MusicProvider struct {
	log *slog.Logger
}

// New constructs the music provider. Stub.
func New(p Params) (Result, error) {
	return Result{
		MusicProvider: &MusicProvider{
			log: p.Logger.GetLogger("music"),
		},
	}, nil
}

// Start is a no-op stub; superseded by the Phase 2 skeleton.
func (m *MusicProvider) Start() error {
	return nil
}

// Stop is a no-op stub; superseded by the Phase 2 skeleton.
func (m *MusicProvider) Stop() error {
	return nil
}
