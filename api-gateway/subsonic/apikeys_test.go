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

package subsonic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"umbasa.net/seraph/api-gateway/auth"
	"umbasa.net/seraph/logging"
)

// This file covers the REST routes of
// specs/001-subsonic-music-library/contracts/rest-api.md:
//
//	GET    /api/subsonic/api-keys      200 [{id, name, prefix, createdAt, lastUsedAt}], never the key
//	POST   /api/subsonic/api-keys      201 {id, name, prefix, createdAt, key}; key appears only here
//	DELETE /api/subsonic/api-keys/:id  204; 404 for unknown ids and other users' keys
//
// plus the route-layer name validation (1-100 chars, rune-wise) and the
// requirement that the routes live on the authenticated apiGroup only. The
// real store (T070) is not exercised here; a fake stands in. Key material is
// never logged, and no test requires such logging.

// apiKeysFakeStore is an in-memory double for auth.ApiKeyStore. Create issues
// sequentially numbered raw keys; List and Delete are scoped to the userId,
// mirroring the real store's contract.
type apiKeysFakeStore struct {
	keys        []auth.ApiKey
	createCalls int
	nextKey     int
}

func (s *apiKeysFakeStore) Create(_ context.Context, userId string, name string) (auth.ApiKey, error) {
	s.createCalls++
	s.nextKey++
	key := auth.ApiKey{
		Id:        bson.NewObjectID(),
		UserId:    userId,
		Name:      name,
		Hash:      fmt.Sprintf("%064x", s.nextKey),
		Prefix:    fmt.Sprintf("%08d", s.nextKey),
		CreatedAt: 1700000000000,
		Key:       fmt.Sprintf("seraph_fakekey%d", s.nextKey),
	}
	s.keys = append(s.keys, key)
	return key, nil
}

func (s *apiKeysFakeStore) List(_ context.Context, userId string) ([]auth.ApiKey, error) {
	var out []auth.ApiKey
	for _, key := range s.keys {
		if key.UserId == userId {
			out = append(out, key)
		}
	}
	return out, nil
}

func (s *apiKeysFakeStore) Delete(_ context.Context, userId string, id bson.ObjectID) (bool, error) {
	for i, key := range s.keys {
		if key.UserId == userId && key.Id == id {
			s.keys = append(s.keys[:i], s.keys[i+1:]...)
			return true, nil
		}
	}
	// Unknown id or another user's key: indistinguishable to the caller.
	return false, nil
}

func (s *apiKeysFakeStore) Lookup(context.Context, string) (string, bool, error) {
	return "", false, nil
}

const apiKeysOwner = "user-api-keys-owner"

// newApiKeysEngine builds the handler over a fake store and the same auth
// shape the gateway uses for its /api group: AuthMiddleware(false, "") guards
// every route, and the routes must not appear on the public group.
func newApiKeysEngine(t *testing.T, a auth.Auth, store auth.ApiKeyStore) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	result := NewApiKeyHandler(ApiKeysParams{Log: logging.New(logging.Params{}), Auth: a, ApiKeys: store})
	engine := gin.New()
	// Mirror gateway/gateway.go: the authenticated group wraps
	// AuthMiddleware(false, ""); the public group gets nothing.
	authMiddleware := a.AuthMiddleware(false, "")
	apiGroup := engine.Group("/api", func(ctx *gin.Context) { authMiddleware(ctx) })
	publicApiGroup := engine.Group("/public-api")
	result.Handler.Setup(engine, apiGroup, publicApiGroup)
	return engine
}

func doRequest(t *testing.T, engine *gin.Engine, method string, path string, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func decodeJSONBody(t *testing.T, rec *httptest.ResponseRecorder) any {
	t.Helper()
	var out any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return out
}

// The list response carries only {id, name, prefix, createdAt, lastUsedAt}
// and only the caller's own keys; the raw key (and hash) never appear.
func TestApiKeysListReturnsOwnKeysWithoutKey(t *testing.T) {
	store := &apiKeysFakeStore{}
	_, err := store.Create(context.Background(), apiKeysOwner, "phone")
	require.NoError(t, err)
	_, err = store.Create(context.Background(), apiKeysOwner, "laptop")
	require.NoError(t, err)
	_, err = store.Create(context.Background(), "other-user", "not mine")
	require.NoError(t, err)

	engine := newApiKeysEngine(t, fakeAuth{userId: apiKeysOwner}, store)
	rec := doRequest(t, engine, http.MethodGet, "/api/subsonic/api-keys", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	items, ok := decodeJSONBody(t, rec).([]any)
	require.True(t, ok, rec.Body.String())
	require.Len(t, items, 2, "only the caller's own keys are listed")
	for _, item := range items {
		obj, ok := item.(map[string]any)
		require.True(t, ok)
		assert.NotContains(t, obj, "key", "the raw key must never appear in the list")
		assert.NotContains(t, obj, "hash")
		assert.Contains(t, obj, "id")
		assert.Contains(t, obj, "name")
		assert.Contains(t, obj, "prefix")
		assert.Contains(t, obj, "createdAt")
		assert.Contains(t, obj, "lastUsedAt")
		assert.NotContains(t, rec.Body.String(), "seraph_fakekey")
	}

	// An empty list is [], not null.
	emptyEngine := newApiKeysEngine(t, fakeAuth{userId: "no-keys-user"}, &apiKeysFakeStore{})
	rec = doRequest(t, emptyEngine, http.MethodGet, "/api/subsonic/api-keys", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "[]", strings.TrimSpace(rec.Body.String()))
}

// The POST response is 201 with the raw key exactly once; no other response
// of the same key ever carries it.
func TestApiKeysCreateReturnsKeyOnce(t *testing.T) {
	store := &apiKeysFakeStore{}
	engine := newApiKeysEngine(t, fakeAuth{userId: apiKeysOwner}, store)

	rec := doRequest(t, engine, http.MethodPost, "/api/subsonic/api-keys", `{"name": "phone"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	obj, ok := decodeJSONBody(t, rec).(map[string]any)
	require.True(t, ok, rec.Body.String())
	assert.Equal(t, "seraph_fakekey1", obj["key"], "the raw key appears in the POST response")
	assert.Equal(t, "phone", obj["name"])
	assert.NotEmpty(t, obj["id"])
	assert.NotEmpty(t, obj["prefix"])
	assert.NotContains(t, obj, "hash")
	assert.Equal(t, 1, strings.Count(rec.Body.String(), "seraph_fakekey1"), "the key appears exactly once")

	// A later GET never carries the key again.
	rec = doRequest(t, engine, http.MethodGet, "/api/subsonic/api-keys", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "seraph_fakekey1")
	assert.NotContains(t, rec.Body.String(), `"key"`)
}

// The route validates the name itself (1-100 chars, rune-wise) and rejects
// before calling the store.
func TestApiKeysCreateValidatesName(t *testing.T) {
	store := &apiKeysFakeStore{}
	engine := newApiKeysEngine(t, fakeAuth{userId: apiKeysOwner}, store)

	// Missing/empty name.
	rec := doRequest(t, engine, http.MethodPost, "/api/subsonic/api-keys", `{"name": ""}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	rec = doRequest(t, engine, http.MethodPost, "/api/subsonic/api-keys", `{}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	// Malformed body.
	rec = doRequest(t, engine, http.MethodPost, "/api/subsonic/api-keys", `not json`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Equal(t, 0, store.createCalls, "the store is never called for invalid names")

	// 101 ASCII chars is too long...
	rec = doRequest(t, engine, http.MethodPost, "/api/subsonic/api-keys", `{"name": "`+strings.Repeat("a", 101)+`"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	// ...but 100 multi-byte runes (200 bytes) is within the rune-wise limit.
	rec = doRequest(t, engine, http.MethodPost, "/api/subsonic/api-keys", `{"name": "`+strings.Repeat("ä", 100)+`"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	// 101 multi-byte runes is over the limit even though... no, it is over both ways;
	// the byte-wise check would already have rejected the 100-rune name above.
	rec = doRequest(t, engine, http.MethodPost, "/api/subsonic/api-keys", `{"name": "`+strings.Repeat("ä", 101)+`"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Equal(t, 1, store.createCalls, "only the valid name reached the store")
}

// DELETE returns 204 for the owner, 404 for unknown ids and other users'
// keys, and 400 for a malformed id.
func TestApiKeysDelete(t *testing.T) {
	store := &apiKeysFakeStore{}
	mine, err := store.Create(context.Background(), apiKeysOwner, "mine")
	require.NoError(t, err)
	theirs, err := store.Create(context.Background(), "other-user", "theirs")
	require.NoError(t, err)

	engine := newApiKeysEngine(t, fakeAuth{userId: apiKeysOwner}, store)

	// Another user's key: 404, and it survives.
	rec := doRequest(t, engine, http.MethodDelete, "/api/subsonic/api-keys/"+theirs.Id.Hex(), "")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Len(t, store.keys, 2)

	// Unknown but well-formed id: 404.
	rec = doRequest(t, engine, http.MethodDelete, "/api/subsonic/api-keys/"+bson.NewObjectID().Hex(), "")
	assert.Equal(t, http.StatusNotFound, rec.Code)

	// Malformed id: 400 (repo convention for unparseable ObjectIDs, cf. spaces).
	rec = doRequest(t, engine, http.MethodDelete, "/api/subsonic/api-keys/nope", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// The owner's own key: 204, and it is gone.
	rec = doRequest(t, engine, http.MethodDelete, "/api/subsonic/api-keys/"+mine.Id.Hex(), "")
	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Empty(t, rec.Body.Bytes())
	assert.Len(t, store.keys, 1)

	// Deleting again: 404.
	rec = doRequest(t, engine, http.MethodDelete, "/api/subsonic/api-keys/"+mine.Id.Hex(), "")
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// POST → GET → DELETE → GET round trip through the routes: the key appears
// exactly once, in the POST response, and never afterwards.
func TestApiKeysRoundTrip(t *testing.T) {
	store := &apiKeysFakeStore{}
	engine := newApiKeysEngine(t, fakeAuth{userId: apiKeysOwner}, store)

	rec := doRequest(t, engine, http.MethodPost, "/api/subsonic/api-keys", `{"name": "round trip"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	obj, ok := decodeJSONBody(t, rec).(map[string]any)
	require.True(t, ok, rec.Body.String())
	id, _ := obj["id"].(string)
	require.NotEmpty(t, id)

	rec = doRequest(t, engine, http.MethodGet, "/api/subsonic/api-keys", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), id)
	assert.NotContains(t, rec.Body.String(), "seraph_fakekey1")

	rec = doRequest(t, engine, http.MethodDelete, "/api/subsonic/api-keys/"+id, "")
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())

	rec = doRequest(t, engine, http.MethodGet, "/api/subsonic/api-keys", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "[]", strings.TrimSpace(rec.Body.String()))
}

// Every route requires interactive Seraph auth: when the auth middleware
// refuses the request, all three routes are refused too.
func TestApiKeysRequireAuth(t *testing.T) {
	store := &apiKeysFakeStore{}
	engine := newApiKeysEngine(t, fakeAuth{userId: apiKeysOwner, fail: true}, store)

	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		path := "/api/subsonic/api-keys"
		if method == http.MethodDelete {
			path += "/" + bson.NewObjectID().Hex()
		}
		rec := doRequest(t, engine, method, path, `{"name": "x"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code, "%s %s", method, path)
	}
	assert.Equal(t, 0, store.createCalls)

	// And no route leaks onto the public group or the root engine: without
	// the auth middleware they are simply not registered.
	publicEngine := gin.New()
	result := NewApiKeyHandler(ApiKeysParams{Log: logging.New(logging.Params{}), Auth: fakeAuth{userId: apiKeysOwner}, ApiKeys: store})
	result.Handler.Setup(publicEngine, gin.New().Group("/api"), publicEngine.Group("/public-api"))
	for _, path := range []string{"/public-api/subsonic/api-keys", "/subsonic/api-keys"} {
		rec := doRequest(t, publicEngine, http.MethodGet, path, "")
		assert.Equal(t, http.StatusNotFound, rec.Code, path)
	}
}
