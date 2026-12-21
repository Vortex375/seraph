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

package shares

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"umbasa.net/seraph/entities"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/shares/shares"
)

// fakeAuth is a minimal auth.Auth standing in for the gateway's OIDC auth:
// every request is authenticated as userId.
type fakeAuth struct {
	userId string
}

func (a fakeAuth) AuthMiddleware(passwordAuth bool, realm string) func(*gin.Context) bool {
	return func(ctx *gin.Context) bool { return true }
}
func (a fakeAuth) GetUserId(context.Context) string  { return a.userId }
func (a fakeAuth) IsSpaceAdmin(context.Context) bool { return false }

// sharesStub stands in for the shares service: it answers every request on
// the CRUD topic with whatever the test's respond function returns, and
// records the last request the gateway sent.
type sharesStub struct {
	mu      sync.Mutex
	respond func(req shares.ShareCrudRequest) shares.ShareCrudResponse
	lastReq shares.ShareCrudRequest
}

func (s *sharesStub) subscribe(t *testing.T, nc *nats.Conn) {
	t.Helper()
	_, err := nc.Subscribe(shares.ShareCrudTopic, func(msg *nats.Msg) {
		req := shares.ShareCrudRequest{Share: entities.MakePrototype(&shares.SharePrototype{})}
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			t.Errorf("shares stub: decoding request: %v", err)
			return
		}
		s.mu.Lock()
		s.lastReq = req
		respond := s.respond
		s.mu.Unlock()

		data, err := json.Marshal(respond(req))
		if err != nil {
			t.Errorf("shares stub: marshalling response: %v", err)
			return
		}
		if err := msg.Respond(data); err != nil {
			t.Errorf("shares stub: responding: %v", err)
		}
	})
	require.NoError(t, err)
}

func (s *sharesStub) last(t *testing.T) shares.ShareCrudRequest {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastReq
}

// newSharesRig starts an embedded NATS with the shares stub subscribed and
// returns a gin engine with the shares handler wired exactly like the gateway
// wires it: authenticated routes under /api, unauthenticated ones under
// /public-api.
func newSharesRig(t *testing.T, userId string, respond func(req shares.ShareCrudRequest) shares.ShareCrudResponse) (*gin.Engine, *sharesStub) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	natsServer, err := server.NewServer(&server.Options{Port: server.RANDOM_PORT})
	require.NoError(t, err)
	natsServer.Start()
	t.Cleanup(natsServer.Shutdown)

	nc, err := nats.Connect(natsServer.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)

	stub := &sharesStub{respond: respond}
	stub.subscribe(t, nc)

	log := logging.New(logging.Params{})
	h := &sharesHandler{
		logger: log,
		log:    log.GetLogger("shares"),
		nc:     nc,
		auth:   fakeAuth{userId: userId},
	}

	engine := gin.New()
	apiGroup := engine.Group("/api")
	publicApiGroup := engine.Group("/public-api")
	h.Setup(engine, apiGroup, publicApiGroup)
	return engine, stub
}

func doRequest(t *testing.T, engine *gin.Engine, method, path string, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// shareWith fixes a creation time so createdAt can be asserted exactly.
func shareWith(created time.Time, shareId string, items []shares.ShareItem) shares.Share {
	return shares.Share{
		Id:          bson.NewObjectIDFromTimestamp(created),
		ShareId:     shareId,
		Owner:       "secret-owner-42",
		Title:       "Holiday",
		Description: "a description",
		Items:       items,
		ReadOnly:    true,
	}
}

var oneFileItem = []shares.ShareItem{{ProviderId: "home-space", Path: "/private/photo.jpg", IsDir: false}}

// T009: the owner GETs return the Share plus createdAt, derived from the
// internal ObjectID and formatted RFC 3339.
func TestOwnerGetAddsCreatedAt(t *testing.T) {
	created := time.Date(2026, 12, 21, 10, 4, 0, 0, time.UTC)

	sharesFound := []shares.Share{
		shareWith(created, "share-a", oneFileItem),
		shareWith(created.Add(time.Hour), "share-b", oneFileItem),
	}

	engine, _ := newSharesRig(t, "owner-1", func(req shares.ShareCrudRequest) shares.ShareCrudResponse {
		assert.Equal(t, "READ", req.Operation)
		// the owner route filters by the authenticated caller
		assert.True(t, req.Share.Owner.IsDefined())
		assert.Equal(t, "owner-1", req.Share.Owner.Get())
		return shares.ShareCrudResponse{Share: sharesFound}
	})

	for _, path := range []string{"/api/shares", "/api/shares/share-a"} {
		w := doRequest(t, engine, http.MethodGet, path, "")
		require.Equal(t, http.StatusOK, w.Code, path)

		var got []map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got), path)
		require.Len(t, got, 2, path)

		wantCreatedAt := []string{"2026-12-21T10:04:00Z", "2026-12-21T11:04:00Z"}
		for i, want := range sharesFound {
			assert.Equal(t, wantCreatedAt[i], got[i]["createdAt"], path)
			assert.Equal(t, want.ShareId, got[i]["shareId"], path)
			// the owner keeps seeing the full share, items included
			assert.Equal(t, want.Title, got[i]["title"], path)
			assert.NotNil(t, got[i]["items"], path)
			assert.Equal(t, "secret-owner-42", got[i]["owner"], path)
		}
	}
}

// T009 / FR-023 / R6: the public GET returns only shareId, title,
// description, readOnly and isDir - never the owner account, the internal
// ObjectID, or the items' provider IDs and paths.
func TestPublicViewLeaksNothing(t *testing.T) {
	created := time.Date(2026, 12, 21, 10, 4, 0, 0, time.UTC)
	secret := shareWith(created, "pub-1", oneFileItem)

	engine, _ := newSharesRig(t, "anyone", func(req shares.ShareCrudRequest) shares.ShareCrudResponse {
		assert.Equal(t, "READ", req.Operation)
		// the public route must not filter by owner
		assert.False(t, req.Share.Owner.IsDefined())
		return shares.ShareCrudResponse{Share: []shares.Share{secret}}
	})

	w := doRequest(t, engine, http.MethodGet, "/public-api/shares/pub-1", "")
	require.Equal(t, http.StatusOK, w.Code)

	var got []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Len(t, got, 1)

	// exactly the five recipient-facing keys, nothing else
	assert.ElementsMatch(t, []string{"shareId", "title", "description", "readOnly", "isDir"}, mapKeys(got[0]))
	assert.Equal(t, "pub-1", got[0]["shareId"])
	assert.Equal(t, "Holiday", got[0]["title"])
	assert.Equal(t, "a description", got[0]["description"])
	assert.Equal(t, true, got[0]["readOnly"])
	// a share of a single file opens the file viewer
	assert.Equal(t, false, got[0]["isDir"])

	// no owner account, no internal ObjectID, no provider IDs, no paths
	body := w.Body.String()
	assert.NotContains(t, body, "secret-owner-42")
	assert.NotContains(t, body, "home-space")
	assert.NotContains(t, body, "/private/photo.jpg")
	assert.NotContains(t, body, secret.Id.Hex())
	assert.NotContains(t, body, "createdAt")
}

// isDir is false only for a one-file share: a share of one folder and a share
// of several items are folders.
func TestPublicViewIsDir(t *testing.T) {
	created := time.Date(2026, 12, 21, 10, 4, 0, 0, time.UTC)

	cases := []struct {
		name  string
		items []shares.ShareItem
		isDir bool
	}{
		{"one file", oneFileItem, false},
		{"one folder", []shares.ShareItem{{ProviderId: "home-space", Path: "/private/Docs", IsDir: true, Recursive: true}}, true},
		{"several items", append(append([]shares.ShareItem{}, oneFileItem...), shares.ShareItem{ProviderId: "home-space", Path: "/private/Docs", IsDir: true, Recursive: true}), true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine, _ := newSharesRig(t, "anyone", func(req shares.ShareCrudRequest) shares.ShareCrudResponse {
				return shares.ShareCrudResponse{Share: []shares.Share{shareWith(created, "pub-1", tc.items)}}
			})
			w := doRequest(t, engine, http.MethodGet, "/public-api/shares/pub-1", "")
			require.Equal(t, http.StatusOK, w.Code)
			var got []map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
			require.Len(t, got, 1)
			assert.Equal(t, tc.isDir, got[0]["isDir"])
		})
	}
}

// An unknown share is an empty array, never a null or an error.
func TestPublicViewUnknownShare(t *testing.T) {
	engine, _ := newSharesRig(t, "anyone", func(req shares.ShareCrudRequest) shares.ShareCrudResponse {
		return shares.ShareCrudResponse{}
	})
	w := doRequest(t, engine, http.MethodGet, "/public-api/shares/unknown", "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "[]", strings.TrimSpace(w.Body.String()))
}

// T009: validation errors are 400; a missing or foreign share on PUT/DELETE
// is 404; anything else stays 500.
func TestCrudErrorMapping(t *testing.T) {
	cases := []struct {
		name       string
		method     string
		path       string
		body       string
		serviceErr string
		want       int
	}{
		{"create without items is 400", http.MethodPost, "/api/shares", `{"shareId":"new-1"}`, "invalid items are required for CREATE operation", http.StatusBadRequest},
		{"create with invalid items is 400", http.MethodPost, "/api/shares", `{"shareId":"new-1","items":[{"providerId":"home","path":"/x"}]}`, "invalid duplicate item: home at /x", http.StatusBadRequest},
		{"create with malformed body is 400", http.MethodPost, "/api/shares", `{`, "", http.StatusBadRequest},
		{"update missing share is 404", http.MethodPut, "/api/shares/nope", `{"title":"t"}`, "share not found", http.StatusNotFound},
		{"update foreign share is 404", http.MethodPut, "/api/shares/nope", `{"title":"t"}`, "share not found", http.StatusNotFound},
		{"update with invalid items is 400", http.MethodPut, "/api/shares/nope", `{"title":"t"}`, "invalid at most 1000 items are allowed, got 1001", http.StatusBadRequest},
		{"update with empty body is 400", http.MethodPut, "/api/shares/nope", `{}`, "invalid at least one of title, description, readOnly or items must be set for UPDATE operation", http.StatusBadRequest},
		{"delete missing share is 404", http.MethodDelete, "/api/shares/nope", "", "share not found", http.StatusNotFound},
		{"service fault is 500", http.MethodPut, "/api/shares/nope", `{"title":"t"}`, "connection refused", http.StatusInternalServerError},
		{"create fault is 500", http.MethodPost, "/api/shares", `{"shareId":"new-1"}`, "connection refused", http.StatusInternalServerError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine, _ := newSharesRig(t, "owner-1", func(req shares.ShareCrudRequest) shares.ShareCrudResponse {
				if tc.serviceErr == "" {
					// malformed body: the handler must abort before reaching the service
					t.Error("service called despite malformed request body")
				}
				return shares.ShareCrudResponse{Error: tc.serviceErr}
			})
			w := doRequest(t, engine, tc.method, tc.path, tc.body)
			assert.Equal(t, tc.want, w.Code, w.Body.String())
		})
	}
}

// A successful create/update still returns the share the service produced.
func TestCrudSuccessPassesThrough(t *testing.T) {
	created := time.Date(2026, 12, 21, 10, 4, 0, 0, time.UTC)
	produced := shareWith(created, "new-1", oneFileItem)

	engine, _ := newSharesRig(t, "owner-1", func(req shares.ShareCrudRequest) shares.ShareCrudResponse {
		return shares.ShareCrudResponse{Share: []shares.Share{produced}}
	})

	w := doRequest(t, engine, http.MethodPost, "/api/shares", `{"shareId":"new-1","title":"Holiday","items":[{"providerId":"home-space","path":"/private/photo.jpg","isDir":false}]}`)
	require.Equal(t, http.StatusCreated, w.Code)
	var got []shares.Share
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Len(t, got, 1)
	assert.Equal(t, "new-1", got[0].ShareId)
}

func mapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
