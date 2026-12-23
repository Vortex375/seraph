// Copyright © 2026 Benjamin Schmitz

// This file is part of Seraph <https://github.com/Vortex375/seraph>.

// Seraph is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License
// as published by the Free Software Foundation,
// either version 3 of the License, or (at your option) any later version.

// Seraph is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.

// You should have received a copy of the GNU Affero General Public License
// along with Seraph.  If not, see <http://www.gnu.org/licenses/>.

package resourcefile

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"umbasa.net/seraph/spaces/spaces"
)

type fakeAuth struct{}

func (fakeAuth) AuthMiddleware(enablePasswordAuth bool, realm string) func(*gin.Context) bool {
	return func(ctx *gin.Context) bool { return true }
}

func (fakeAuth) GetUserId(context.Context) string { return "alice" }

func (fakeAuth) IsSpaceAdmin(context.Context) bool { return false }

// A "p" parameter with ".." must not resolve above the space root.
func TestResolveSpacePathCannotEscapeSpace(t *testing.T) {
	natsServer, err := server.NewServer(&server.Options{Port: server.RANDOM_PORT})
	require.NoError(t, err)
	natsServer.Start()
	t.Cleanup(natsServer.Shutdown)
	nc, err := nats.Connect(natsServer.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)

	_, err = nc.Subscribe(spaces.SpaceResolveTopic, func(msg *nats.Msg) {
		req := spaces.SpaceResolveRequest{}
		_ = json.Unmarshal(msg.Data, &req)
		res := spaces.SpaceResolveResponse{}
		if req.SpaceProviderId == "alice-files" {
			res = spaces.SpaceResolveResponse{ProviderId: "prov-1", Path: "/alice"}
		}
		data, _ := json.Marshal(res)
		_ = msg.Respond(data)
	})
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	r := &Resolver{
		log:         slog.Default(),
		nc:          nc,
		auth:        fakeAuth{},
		authHandler: func(*gin.Context) bool { return true },
	}

	cases := map[string]string{
		"/x?p=alice-files/../bob/secret.txt":   "/alice/bob/secret.txt",
		"/x?p=alice-files/a/../../../bob/s.md": "/alice/bob/s.md",
		"/x?p=alice-files/docs/a.txt":          "/alice/docs/a.txt",
	}
	for target, want := range cases {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodGet, target, nil)

		providerId, filePath, ok := r.Resolve(ctx)
		require.True(t, ok, target)
		assert.Equal(t, "prov-1", providerId, target)
		assert.Equal(t, want, filePath, target)
	}
}
