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
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"umbasa.net/seraph/music/musicapi"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"umbasa.net/seraph/api-gateway/auth"
	"umbasa.net/seraph/logging"
)

// This file covers the authentication matrix of
// specs/001-subsonic-music-library/contracts/subsonic-api.md "Authentication
// (R7)", one test per row:
//
//	| apiKey only                  | key valid -> runs as the key's user; unknown/revoked -> 44 |
//	| apiKey + any of u,p,t,s      | 43                                                        |
//	| u+p or u+t+s, no apiKey      | 42 (password/token auth not supported)                    |
//	| Authorization Bearer/Basic   |                                                                  |
//	  or session cookie            | Seraph's existing auth; failure -> 40                       |
//	| nothing at all               | 10                                                          |

// fakeApiKeyStore is an in-memory double for auth.ApiKeyStore whose Lookup
// reports validity from a fixed key->user map. Revocation semantics live in
// the real store; at this layer a revoked key is simply a lookup
// miss, which is what both the unknown and revoked variants produce.
type fakeApiKeyStore struct {
	users map[string]string
}

func newFakeApiKeyStore(users map[string]string) *fakeApiKeyStore {
	return &fakeApiKeyStore{users: users}
}

func (s *fakeApiKeyStore) Create(context.Context, string, string) (auth.ApiKey, error) {
	return auth.ApiKey{}, errors.New("not implemented in the fake")
}

func (s *fakeApiKeyStore) List(context.Context, string) ([]auth.ApiKey, error) {
	return nil, errors.New("not implemented in the fake")
}

func (s *fakeApiKeyStore) Delete(context.Context, string, bson.ObjectID) (bool, error) {
	return false, errors.New("not implemented in the fake")
}

func (s *fakeApiKeyStore) Lookup(_ context.Context, key string) (string, bool, error) {
	if userId, ok := s.users[key]; ok {
		return userId, true, nil
	}
	return "", false, nil
}

const (
	testApiKey        = "seraph_validkey"
	testKeyOwner      = "user-key-owner"
	testSessionUserId = "user-session"
)

var testAuthMatrixParams = []string{"u", "p", "t", "s", "apiKey"}

// newAuthMatrixRig builds the same harness as newRig in subsonic_test.go but
// additionally injects the API key store into the handler (newRig keeps its
// existing signature so every pre-existing test is untouched).
func newAuthMatrixRig(t *testing.T, a auth.Auth, keyStore auth.ApiKeyStore) *rig {
	t.Helper()
	gin.SetMode(gin.TestMode)

	natsServer, err := server.NewServer(&server.Options{
		Host:   "127.0.0.1",
		Port:   -1,
		NoLog:  true,
		NoSigs: true,
	})
	require.NoError(t, err)
	natsServer.Start()
	t.Cleanup(natsServer.Shutdown)

	nc, err := nats.Connect(natsServer.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)

	r := &rig{nc: nc}
	sub, err := nc.Subscribe(musicapi.MusicSubsonicTopic, func(msg *nats.Msg) {
		req := musicapi.MusicSubsonicRequest{}
		require.NoError(t, json.Unmarshal(msg.Data, &req))
		r.calls = append(r.calls, req)

		data, err := json.Marshal(&musicapi.MusicSubsonicResponse{Body: json.RawMessage(`{}`)})
		require.NoError(t, err)
		require.NoError(t, msg.Respond(data))
	})
	require.NoError(t, err)
	t.Cleanup(func() { sub.Unsubscribe() })

	result := New(Params{Log: logging.New(logging.Params{}), Nc: nc, Auth: a, ApiKeys: keyStore})
	engine := gin.New()
	result.Handler.Setup(engine, engine.Group("/api"), engine.Group("/public-api"))
	r.engine = engine
	return r
}

// assertSubsonicError checks the full envelope contract for a rejection:
// HTTP 200 always, status failed, and exactly the contract's error code -
// rendered as XML or as JSON when jsonFormat is set.
func assertSubsonicError(t *testing.T, rec *httptest.ResponseRecorder, wantCode int, jsonFormat bool) {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	if jsonFormat {
		assert.Contains(t, rec.Header().Get("Content-Type"), "json")
		resp, ok := decodeJSON(t, rec.Body.String())["subsonic-response"].(map[string]any)
		require.True(t, ok, rec.Body.String())
		assert.Equal(t, "failed", resp["status"])
		errObj, ok := resp["error"].(map[string]any)
		require.True(t, ok, rec.Body.String())
		assert.InDelta(t, float64(wantCode), errObj["code"], 0.0001)
		return
	}
	assert.Contains(t, rec.Header().Get("Content-Type"), "xml")
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, wantCode, env.Error.Code)
}

// errorCase pairs a request query with the envelope format it requests;
// wantJSON is explicit because f=json can appear at any position in the
// query string.
type errorCase struct {
	query    string
	wantJSON bool
}

// Row 1: apiKey only, key valid -> request runs as the key's user.
func TestApiKeyValidRunsAsKeyOwner(t *testing.T) {
	// The configured Seraph auth deliberately reports a different session
	// user: with a valid apiKey the call must run as the key's owner, and
	// credential-shaped parameters are stripped before forwarding.
	store := newFakeApiKeyStore(map[string]string{testApiKey: testKeyOwner})
	r := newAuthMatrixRig(t, fakeAuth{userId: testSessionUserId}, store)

	rec := r.do(t, "ping", "v=1.16.1&c=DSub&apiKey="+testApiKey)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "ok", env.Status)
	assert.Nil(t, env.Error)

	rec = r.do(t, "ping", "v=1.16.1&c=DSub&f=json&apiKey="+testApiKey)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	resp := decodeJSON(t, rec.Body.String())["subsonic-response"].(map[string]any)
	require.True(t, resp != nil, rec.Body.String())
	assert.Equal(t, "ok", resp["status"])
	assert.NotContains(t, resp, "error")

	require.Len(t, r.calls, 2)
	for _, call := range r.calls {
		assert.Equal(t, "ping", call.Method)
		assert.Equal(t, testKeyOwner, call.UserId, "the call runs as the key's owner, not as anyone else")
		assert.Equal(t, "DSub", call.Client)
		for _, p := range testAuthMatrixParams {
			assert.NotContains(t, call.Params, p)
		}
	}
}

// OpenSubsonic: API key callers must name their client; signed-in Seraph
// callers may omit c.
func TestApiKeyCallerWithoutClientIsError10(t *testing.T) {
	store := newFakeApiKeyStore(map[string]string{testApiKey: testKeyOwner})
	r := newAuthMatrixRig(t, fakeAuth{userId: testSessionUserId}, store)

	rec := r.do(t, "ping", "v=1.16.1&apiKey="+testApiKey)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env := decodeXML(t, rec.Body.String())
	require.NotNil(t, env.Error)
	assert.Equal(t, 10, env.Error.Code)
	assert.Empty(t, r.calls, "the request is not forwarded")

	rec = r.doWithAuth(t, "ping", "v=1.16.1")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Nil(t, decodeXML(t, rec.Body.String()).Error, "Seraph's own callers may omit c")
}

// Row 2: unknown or revoked apiKey -> 44. Revocation lives in the key store
// : a revoked key is a lookup miss here, same as an unknown one.
func TestApiKeyUnknownOrRevokedGivesError44(t *testing.T) {
	store := newFakeApiKeyStore(map[string]string{"other": testKeyOwner})
	r := newAuthMatrixRig(t, fakeAuth{fail: true}, store)

	for _, c := range []errorCase{
		{query: "v=1.16.1&c=DSub&apiKey=seraph_unknownkey"},
		{query: "v=1.16.1&c=DSub&f=json&apiKey=seraph_revokedkey", wantJSON: true},
	} {
		rec := r.do(t, "ping", c.query)
		assertSubsonicError(t, rec, 44, c.wantJSON)
	}
	assert.Empty(t, r.calls, "nothing is forwarded for an invalid api key")
}

// Row 3: apiKey together with any of u, p, t, s -> 43. Every offending
// parameter is checked against an otherwise-valid key, plus the full mix.
func TestApiKeyWithCredentialParamGivesError43(t *testing.T) {
	store := newFakeApiKeyStore(map[string]string{testApiKey: testKeyOwner})
	r := newAuthMatrixRig(t, fakeAuth{userId: testSessionUserId}, store)

	cases := []struct {
		name  string
		extra string
	}{
		{"user-alongside-apiKey", "u=someone"},
		{"password-alongside-apiKey", "p=secret"},
		{"token-alongside-apiKey", "t=token"},
		{"salt-alongside-apiKey", "s=abc"},
		{"all-four-alongside-apiKey", "u=someone&p=secret&t=token&s=abc"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := len(r.calls)
			rec := r.do(t, "ping", "v=1.16.1&c=DSub&apiKey="+testApiKey+"&"+c.extra)
			assertSubsonicError(t, rec, 43, false)
			assert.Len(t, r.calls, before, "nothing is forwarded when apiKey meets u/p/t/s")
		})
	}

	// Counter-case: non-credential parameters next to a valid apiKey still
	// succeed (43 is only about u/p/t/s themselves).
	rec := r.do(t, "ping", "v=1.16.1&c=DSub&apiKey="+testApiKey+"&u2=kept")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "ok", decodeXML(t, rec.Body.String()).Status)
}

// Row 4: u+p without apiKey -> 42 (password auth not supported). Checked
// against a working Seraph auth on purpose: the rejection happens before
// Seraph auth is ever consulted.
func TestPasswordAuthGivesError42(t *testing.T) {
	r := newAuthMatrixRig(t, fakeAuth{userId: testSessionUserId}, nil)

	for _, c := range []errorCase{
		{query: "v=1.16.1&c=DSub&u=jane&p=hunter2"},
		{query: "v=1.16.1&c=DSub&f=json&u=jane&p=hunter2", wantJSON: true},
	} {
		rec := r.do(t, "ping", c.query)
		assertSubsonicError(t, rec, 42, c.wantJSON)
	}
	assert.Empty(t, r.calls, "nothing is forwarded for password authentication")
}

// Row 5: u+t+s without apiKey -> 42 (token auth not supported).
func TestTokenAuthGivesError42(t *testing.T) {
	r := newAuthMatrixRig(t, fakeAuth{userId: testSessionUserId}, nil)

	for _, c := range []errorCase{
		{query: "v=1.16.1&c=DSub&u=jane&t=authtoken&s=a1b2c3"},
		{query: "v=1.16.1&c=DSub&f=json&u=jane&t=authtoken&s=a1b2c3", wantJSON: true},
	} {
		rec := r.do(t, "ping", c.query)
		assertSubsonicError(t, rec, 42, c.wantJSON)
	}
	assert.Empty(t, r.calls, "nothing is forwarded for token authentication")
}

// authShape decorates a ping request the way one of the delegated
// credential carriers would (Authorization Bearer/Basic header or session
// cookie).
type authShape struct {
	name   string
	mutate func(*http.Request)
}

// Rows 6a-6c: Authorization Bearer, Basic (app password) and the session
// cookie delegate to Seraph's existing auth middleware: success forwards
// with the authenticated user's id, failure yields Subsonic error 40 with
// HTTP 200. At this unit-test layer the three shapes are one mechanism -
// the real bearer/Basic/session distinction lives in oidcAuth/AuthMiddleware
// - so each shape gets the same pair of expectations.
func TestSeraphAuthDelegationSuccessForwardsAndFailureGivesError40(t *testing.T) {
	shapes := []authShape{
		{
			name:   "bearer",
			mutate: func(req *http.Request) { req.Header.Set("Authorization", "Bearer seraph-token") },
		},
		{
			name:   "basic-app-password",
			mutate: func(req *http.Request) { req.Header.Set("Authorization", "Basic dXNlcjpwYXNz") }, // base64("user:pass")
		},
		{
			name:   "session-cookie",
			mutate: func(req *http.Request) { req.AddCookie(&http.Cookie{Name: "seraph_session", Value: "xyz"}) },
		},
	}
	for _, shape := range shapes {
		t.Run(shape.name+"-delegates-on-success", func(t *testing.T) {
			r := newAuthMatrixRig(t, fakeAuth{userId: testSessionUserId}, nil)
			rec := serveShaped(t, r, "v=1.16.1&c=DSub", shape)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			env := decodeXML(t, rec.Body.String())
			assert.Equal(t, "ok", env.Status)
			require.Len(t, r.calls, 1)
			assert.Equal(t, testSessionUserId, r.calls[0].UserId)
		})
		t.Run(shape.name+"-failure-gives-error-40", func(t *testing.T) {
			r := newAuthMatrixRig(t, fakeAuth{fail: true}, nil)
			rec := serveShaped(t, r, "v=1.16.1&c=DSub", shape)
			assertSubsonicError(t, rec, 40, false)
			assertSubsonicError(t, serveShaped(t, r, "v=1.16.1&c=DSub&f=json", shape), 40, true)
			assert.Empty(t, r.calls, "nothing is forwarded when Seraph auth fails")
		})
	}
}

// serveShaped issues GET /subsonic/rest/ping with v/c applied through the
// shape's mutation (Authorization header or cookie).
func serveShaped(t *testing.T, r *rig, query string, shape authShape) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/subsonic/rest/ping?"+query, nil)
	shape.mutate(req)
	rec := httptest.NewRecorder()
	r.engine.ServeHTTP(rec, req)
	return rec
}

func TestNoCredentialsGivesError10(t *testing.T) {
	r := newAuthMatrixRig(t, fakeAuth{userId: testSessionUserId}, newFakeApiKeyStore(map[string]string{testApiKey: testKeyOwner}))

	for _, c := range []errorCase{
		{query: "v=1.16.1&c=DSub"},
		{query: "v=1.16.1&c=DSub&f=json", wantJSON: true},
	} {
		rec := r.do(t, "ping", c.query)
		assertSubsonicError(t, rec, 10, c.wantJSON)
	}
	assert.Empty(t, r.calls, "nothing is forwarded for a request without credentials")
}

// Extensions requirement: getOpenSubsonicExtensions answers successfully
// even though the configured auth would reject the call, and credential-
// shaped parameters do not break it (needs-no-auth beyond what
// TestGetOpenSubsonicExtensionsNeedsNoAuth already asserts).
func TestGetOpenSubsonicExtensionsIgnoresCredentialParams(t *testing.T) {
	r := newAuthMatrixRig(t, fakeAuth{fail: true}, newFakeApiKeyStore(nil))

	rec := r.do(t, "getOpenSubsonicExtensions", "v=1.16.1&c=DSub&apiKey=seraph_unknownkey&u=jane&p=hunter2&t=token&s=abc")
	assertExtensions(t, rec, false)

	rec = r.do(t, "getOpenSubsonicExtensions", "v=1.16.1&c=DSub&f=json&apiKey=&u=jane&p=x")
	assertExtensions(t, rec, true)

	assert.Empty(t, r.calls, "nothing is forwarded for getOpenSubsonicExtensions")
}
