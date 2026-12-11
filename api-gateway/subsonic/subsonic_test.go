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
	"encoding/xml"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"umbasa.net/seraph/music/musicapi"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"umbasa.net/seraph/api-gateway/auth"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/subsonic/spec"
)

// fakeAuth is a local stand-in for auth.Auth: it succeeds (reporting a fixed
// userId) or aborts the request itself the way oidcAuth does, so the handler's
// error-40 mapping and output suppression are both exercised.
type fakeAuth struct {
	userId string
	fail   bool
}

func (a fakeAuth) AuthMiddleware(passwordAuth bool, realm string) func(*gin.Context) bool {
	return func(ctx *gin.Context) bool {
		if a.fail {
			ctx.AbortWithStatus(http.StatusForbidden)
			return false
		}
		return true
	}
}
func (a fakeAuth) GetUserId(context.Context) string  { return a.userId }
func (a fakeAuth) IsSpaceAdmin(context.Context) bool { return false }

type rig struct {
	engine *gin.Engine
	calls  []musicapi.MusicSubsonicRequest
	nc     *nats.Conn
}

func newRig(t *testing.T, a auth.Auth) *rig {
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

		var res musicapi.MusicSubsonicResponse
		switch req.Method {
		case "notFound":
			res = musicapi.MusicSubsonicResponse{Error: &spec.Error{Code: 70, Message: "the requested data was not found"}}
		default:
			res = musicapi.MusicSubsonicResponse{Body: json.RawMessage(`{}`)}
		}
		data, err := json.Marshal(&res)
		require.NoError(t, err)
		require.NoError(t, msg.Respond(data))
	})
	require.NoError(t, err)
	t.Cleanup(func() { sub.Unsubscribe() })

	result := New(Params{Log: logging.New(logging.Params{}), Nc: nc, Auth: a, ApiKeys: newFakeApiKeyStore(nil)})
	engine := gin.New()
	result.Handler.Setup(engine, engine.Group("/api"), engine.Group("/public-api"))
	r.engine = engine
	return r
}

func (r *rig) do(t *testing.T, method, query string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	target := "/subsonic/rest/" + method
	if query != "" {
		target += "?" + query
	}
	r.engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

// doWithAuth issues the same request as do but carries a bearer
// Authorization header, so the request counts as a Seraph-auth delegation
// in the R7 classification (contracts/subsonic-api.md "Authentication").
// fakeAuth ignores the header's content; it only routes the request past
// the credential-less (error 10) classification.
func (r *rig) doWithAuth(t *testing.T, method, query string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/subsonic/rest/"+method, nil)
	if query != "" {
		req.URL.RawQuery = query
	}
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	r.engine.ServeHTTP(rec, req)
	return rec
}

// xmlEnvelope decodes the XML subsonic-response envelope.
type xmlEnvelope struct {
	XMLName       xml.Name  `xml:"subsonic-response"`
	Status        string    `xml:"status,attr"`
	Type          string    `xml:"type,attr"`
	ServerVersion string    `xml:"serverVersion,attr"`
	OpenSubsonic  string    `xml:"openSubsonic,attr"`
	Error         *xmlError `xml:"error"`
}
type xmlError struct {
	Code    int    `xml:"code,attr"`
	Message string `xml:"message,attr"`
}

func decodeXML(t *testing.T, body string) xmlEnvelope {
	t.Helper()
	var env xmlEnvelope
	require.NoError(t, xml.Unmarshal([]byte(body), &env))
	return env
}

func decodeJSON(t *testing.T, body string) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &out))
	return out
}

func TestPingSucceedsWithAuth(t *testing.T) {
	r := newRig(t, fakeAuth{userId: "user-1"})

	// XML (no f, and f=xml), over Seraph auth (bearer). The envelope keeps
	// its own fields (type, serverVersion, openSubsonic) even though the
	// music service's payload is empty: a forwarded success response must
	// look exactly like a gateway-local one (contracts/subsonic-api.md
	// "Envelope"; quickstart §4.2 checks openSubsonic: true on ping).
	for _, query := range []string{"v=1.16.1&c=DSub", "v=1.16.1&c=DSub&f=xml"} {
		rec := r.doWithAuth(t, "ping", query)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Header().Get("Content-Type"), "xml")
		env := decodeXML(t, rec.Body.String())
		assert.Equal(t, "ok", env.Status)
		assert.Nil(t, env.Error)
		assert.Equal(t, "seraph", env.Type)
		assert.NotEmpty(t, env.ServerVersion)
		assert.Equal(t, "true", env.OpenSubsonic)
	}

	// JSON.
	rec := r.doWithAuth(t, "ping", "v=1.16.1&c=DSub&f=json")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Header().Get("Content-Type"), "json")
	env := decodeJSON(t, rec.Body.String())
	resp, ok := env["subsonic-response"].(map[string]any)
	require.True(t, ok, rec.Body.String())
	assert.Equal(t, "ok", resp["status"])
	assert.NotContains(t, resp, "error")
	assert.Equal(t, "seraph", resp["type"])
	assert.Equal(t, spec.ServerVersion, resp["serverVersion"])
	assert.Equal(t, true, resp["openSubsonic"])
}

func TestForwardedRequestCarriesStrippedMethodUserAndParams(t *testing.T) {
	r := newRig(t, fakeAuth{userId: "user-42"})

	// Each credential parameter is stripped before forwarding. They are
	// sent one at a time: combinations (u+p, u+t+s, apiKey + any of them)
	// are rejected by the R7 classification before the request ever reaches
	// the auth chain, and apiKey stripping is covered by TestFormPostBody.
	for _, param := range []struct{ name, value string }{
		{"u", "someone"},
		{"p", "secret"},
		{"t", "token"},
		{"s", "abc"},
	} {
		rec := r.doWithAuth(t, "ping.view", "v=1.16.1&c=DSub&"+param.name+"="+param.value+"&u2=kept")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		require.Len(t, r.calls, 1)
		call := r.calls[0]

		// The .view suffix is stripped from the forwarded method name.
		assert.Equal(t, "ping", call.Method)

		// The userId comes from the authenticated session, never from client input.
		assert.Equal(t, "user-42", call.UserId)
		assert.Equal(t, "DSub", call.Client)

		// The client's credential parameter is stripped; everything else is
		// forwarded verbatim.
		assert.NotContains(t, call.Params, param.name)
		assert.Equal(t, []string{"kept"}, call.Params["u2"])
		assert.Equal(t, []string{"1.16.1"}, call.Params["v"])
		assert.Equal(t, []string{"DSub"}, call.Params["c"])

		r.calls = nil
	}
}

func TestMissingVersionGivesError10(t *testing.T) {
	r := newRig(t, fakeAuth{userId: "user-1"})

	rec := r.do(t, "ping", "c=DSub")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 10, env.Error.Code)
	assert.Empty(t, r.calls, "no call is forwarded for an invalid request")

	// And in the requested JSON format.
	rec = r.do(t, "ping", "c=DSub&f=json")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	resp := decodeJSON(t, rec.Body.String())["subsonic-response"].(map[string]any)
	assert.Equal(t, "failed", resp["status"])
	errObj := resp["error"].(map[string]any)
	assert.InDelta(t, float64(10), errObj["code"], 0.0001)
}

func TestTooOldVersionGivesError20(t *testing.T) {
	r := newRig(t, fakeAuth{userId: "user-1"})

	rec := r.doWithAuth(t, "ping", "v=0.9.0&c=DSub")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 20, env.Error.Code)

	// Only versions strictly below 1.0.0 are rejected; 1.0.0 exactly succeeds.
	rec = r.doWithAuth(t, "ping", "v=1.0.0&c=DSub")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env = decodeXML(t, rec.Body.String())
	assert.Equal(t, "ok", env.Status)
	assert.Nil(t, env.Error)
	require.Len(t, r.calls, 1)
	assert.Equal(t, "ping", r.calls[0].Method)
}

func TestFailedAuthGivesError40WithHTTPOk(t *testing.T) {
	r := newRig(t, fakeAuth{fail: true})

	// The auth middleware aborts with HTTP 403 itself; the handler must
	// suppress that and serve a failed envelope with HTTP 200 instead. The
	// request carries a bearer token, so the failure maps to 40 (a request
	// without any credential is classified as 10 before the middleware runs).
	rec := r.doWithAuth(t, "ping", "v=1.16.1&c=DSub")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, rec.Header().Get("WWW-Authenticate"))
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 40, env.Error.Code)

	// In the requested JSON format too.
	rec = r.doWithAuth(t, "ping", "v=1.16.1&f=json")
	require.Equal(t, http.StatusOK, rec.Code)
	resp := decodeJSON(t, rec.Body.String())["subsonic-response"].(map[string]any)
	assert.Equal(t, "failed", resp["status"])
	errObj := resp["error"].(map[string]any)
	assert.InDelta(t, float64(40), errObj["code"], 0.0001)

	assert.Empty(t, r.calls, "nothing is forwarded when authentication fails")
}

func TestViewSuffixAndNoBareRest(t *testing.T) {
	r := newRig(t, fakeAuth{userId: "user-1"})

	// /subsonic/rest/ping.view behaves like /subsonic/rest/ping.
	plain := r.doWithAuth(t, "ping", "v=1.16.1&c=DSub&f=json")
	withView := r.doWithAuth(t, "ping.view", "v=1.16.1&c=DSub&f=json")
	require.Equal(t, http.StatusOK, withView.Code, withView.Body.String())
	assert.Equal(t, plain.Body.String(), withView.Body.String())

	// Nothing is served at /rest.
	rec := httptest.NewRecorder()
	r.engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/rest/ping?v=1.16.1&c=DSub", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestStubErrorSurfacesAsFailedEnvelope(t *testing.T) {
	r := newRig(t, fakeAuth{userId: "user-1"})

	rec := r.doWithAuth(t, "notFound", "v=1.16.1&c=DSub")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 70, env.Error.Code)
	assert.Equal(t, "the requested data was not found", env.Error.Message)

	// The forwarded error is surfaced in the requested JSON format too.
	rec = r.doWithAuth(t, "notFound", "v=1.16.1&c=DSub&f=json")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	resp := decodeJSON(t, rec.Body.String())["subsonic-response"].(map[string]any)
	assert.Equal(t, "failed", resp["status"])
	errObj := resp["error"].(map[string]any)
	assert.InDelta(t, float64(70), errObj["code"], 0.0001)
	assert.Equal(t, "the requested data was not found", errObj["message"])
}

// xmlExtensions decodes just the OpenSubsonic extension advertisement of
// the subsonic-response envelope. Every advertised extension is one
// openSubsonicExtensions element carrying the name attribute and its version
// list.
type xmlExtensions struct {
	XMLName xml.Name `xml:"subsonic-response"`
	Status  string   `xml:"status,attr"`
	OpenSS  bool     `xml:"openSubsonic,attr"`
	Ext     []struct {
		Name     string `xml:"name,attr"`
		Versions int    `xml:"versions"`
	} `xml:"openSubsonicExtensions"`
}

// assertExtensions checks that the response advertises exactly formPost v1
// and apiKeyAuthentication v1 (contracts/subsonic-api.md "Extensions
// advertised"), in whichever format the envelope was rendered as.
func assertExtensions(t *testing.T, rec *httptest.ResponseRecorder, json bool) {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	if json {
		resp := decodeJSON(t, rec.Body.String())["subsonic-response"].(map[string]any)
		assert.Equal(t, "ok", resp["status"])
		assert.Equal(t, true, resp["openSubsonic"])
		extensions, ok := resp["openSubsonicExtensions"].([]any)
		require.True(t, ok, rec.Body.String())
		require.Len(t, extensions, 2)
		versions := map[string]any{}
		for _, e := range extensions {
			ext := e.(map[string]any)
			name, ok := ext["name"].(string)
			require.True(t, ok, rec.Body.String())
			versions[name] = ext["versions"]
		}
		assert.ElementsMatch(t, []string{"formPost", "apiKeyAuthentication"}, slices.Sorted(maps.Keys(versions)))
		for _, vs := range versions {
			list, ok := vs.([]any)
			require.True(t, ok, rec.Body.String())
			require.Len(t, list, 1)
			assert.InDelta(t, float64(1), list[0], 0.0001)
		}
		return
	}
	assert.Contains(t, rec.Header().Get("Content-Type"), "xml")
	var env xmlExtensions
	require.NoError(t, xml.Unmarshal(rec.Body.Bytes(), &env))
	assert.Equal(t, "ok", env.Status)
	assert.True(t, env.OpenSS)
	require.Len(t, env.Ext, 2)
	byName := map[string]int{}
	for _, e := range env.Ext {
		byName[e.Name] = e.Versions
	}
	assert.ElementsMatch(t, []string{"formPost", "apiKeyAuthentication"}, slices.Sorted(maps.Keys(byName)))
	assert.Equal(t, 1, byName["formPost"])
	assert.Equal(t, 1, byName["apiKeyAuthentication"])
}

func TestGetOpenSubsonicExtensionsNeedsNoAuth(t *testing.T) {
	// The call succeeds even though the configured auth would reject it:
	// getOpenSubsonicExtensions never touches authentication.
	r := newRig(t, fakeAuth{fail: true})

	rec := r.do(t, "getOpenSubsonicExtensions", "v=1.16.1&c=DSub")
	assertExtensions(t, rec, false)

	rec = r.do(t, "getOpenSubsonicExtensions", "v=1.16.1&c=DSub&f=json")
	assertExtensions(t, rec, true)

	assert.Empty(t, r.calls, "nothing is forwarded for getOpenSubsonicExtensions")
}

func TestGetOpenSubsonicExtensionsStillValidatesCommonParams(t *testing.T) {
	r := newRig(t, fakeAuth{userId: "user-1"})

	// Missing v: the common-parameter validation runs before the method is
	// intercepted, so this still yields error 10.
	rec := r.do(t, "getOpenSubsonicExtensions", "c=DSub")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 10, env.Error.Code)
	assert.Empty(t, r.calls)

	// Malformed v likewise.
	rec = r.do(t, "getOpenSubsonicExtensions", "v=abc&c=DSub")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env = decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 10, env.Error.Code)
	assert.Empty(t, r.calls)
}

func TestGetOpenSubsonicExtensionsViaViewSuffixAndPostForm(t *testing.T) {
	r := newRig(t, fakeAuth{fail: true})

	// The .view suffix works like every other method.
	rec := r.do(t, "getOpenSubsonicExtensions.view", "v=1.16.1&f=json")
	assertExtensions(t, rec, true)

	// Form-encoded POST delivery (the formPost behaviour itself).
	form := url.Values{"v": {"1.16.1"}, "c": {"DSub"}}
	req := httptest.NewRequest(http.MethodPost, "/subsonic/rest/getOpenSubsonicExtensions", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	r.engine.ServeHTTP(rec, req)
	assertExtensions(t, rec, false)

	assert.Empty(t, r.calls, "nothing is forwarded for getOpenSubsonicExtensions")
}

func TestFormPostBody(t *testing.T) {
	// The form body carries a valid apiKey (delivered form-encoded, the
	// formPost behaviour), so the request passes the R7 classification.
	r := newAuthMatrixRig(t, fakeAuth{userId: "user-1"}, newFakeApiKeyStore(map[string]string{testApiKey: testKeyOwner}))

	form := url.Values{
		"v":      {"1.16.1"},
		"c":      {"DSub"},
		"apiKey": {testApiKey},
	}
	req := httptest.NewRequest(http.MethodPost, "/subsonic/rest/ping", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	r.engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "ok", env.Status)

	require.Len(t, r.calls, 1)
	assert.Equal(t, "ping", r.calls[0].Method)
	assert.NotContains(t, r.calls[0].Params, "apiKey")
	assert.Equal(t, testKeyOwner, r.calls[0].UserId)
	assert.Equal(t, []string{"1.16.1"}, r.calls[0].Params["v"])
}
