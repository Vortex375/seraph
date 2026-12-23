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
package auth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/memstore"
	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/client/rs"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/oauth2"
)

// ---- fake OIDC provider (discovery, token, introspection) ----

type fakeToken struct {
	clientID string
	aud      []string
	sub      string
}

type fakeOIDC struct {
	srv      *httptest.Server
	mu       sync.Mutex
	seq      int
	access   map[string]fakeToken
	refresh  map[string]string // refresh token -> subject; a refresh token is single use
	users    map[string]string // OIDC username -> OIDC password (direct access grant)
	subjects map[string]string // username -> subject
}

func newFakeOIDC(t *testing.T) *fakeOIDC {
	f := &fakeOIDC{
		access:   map[string]fakeToken{},
		refresh:  map[string]string{},
		users:    map[string]string{"alice": "oidc-pw", "bob": "oidc-pw-bob"},
		subjects: map[string]string{"alice": "alice-sub", "bob": "bob-sub"},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, map[string]any{
			"issuer":                                f.srv.URL,
			"authorization_endpoint":                f.srv.URL + "/auth",
			"token_endpoint":                        f.srv.URL + "/token",
			"introspection_endpoint":                f.srv.URL + "/introspect",
			"userinfo_endpoint":                     f.srv.URL + "/userinfo",
			"jwks_uri":                              f.srv.URL + "/jwks",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/token", f.handleToken)
	mux.HandleFunc("/introspect", f.handleIntrospect)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func writeTestJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func writeTestError(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	io.WriteString(w, `{"error":"invalid_grant"}`)
}

// issueLocked creates an access token and a refresh token for sub. Caller holds f.mu.
func (f *fakeOIDC) issueLocked(clientID string, aud []string, sub string) map[string]any {
	f.seq++
	access := fmt.Sprintf("access-%d", f.seq)
	refresh := fmt.Sprintf("refresh-%d", f.seq)
	f.access[access] = fakeToken{clientID: clientID, aud: aud, sub: sub}
	f.refresh[refresh] = sub
	return map[string]any{
		"access_token":  access,
		"refresh_token": refresh,
		"token_type":    "Bearer",
		"expires_in":    300,
	}
}

func (f *fakeOIDC) handleToken(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.PostForm.Get("grant_type") {
	case "password":
		user := r.PostForm.Get("username")
		if pw, ok := f.users[user]; !ok || pw != r.PostForm.Get("password") {
			writeTestError(w)
			return
		}
		writeTestJSON(w, f.issueLocked("seraph", nil, f.subjects[user]))
	case "refresh_token":
		old := r.PostForm.Get("refresh_token")
		sub, ok := f.refresh[old]
		if !ok {
			writeTestError(w)
			return
		}
		delete(f.refresh, old) // rotation
		writeTestJSON(w, f.issueLocked("seraph", nil, sub))
	default:
		writeTestError(w)
	}
}

func (f *fakeOIDC) handleIntrospect(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	f.mu.Lock()
	defer f.mu.Unlock()
	info, ok := f.access[r.PostForm.Get("token")]
	if !ok {
		writeTestJSON(w, map[string]any{"active": false})
		return
	}
	resp := map[string]any{
		"active": true,
		"scope":  "openid profile email",
		"exp":    time.Now().Add(time.Hour).Unix(),
		"iss":    f.srv.URL,
		"sub":    info.sub,
	}
	if info.clientID != "" {
		resp["client_id"] = info.clientID
	}
	if info.aud != nil {
		resp["aud"] = info.aud
	}
	writeTestJSON(w, resp)
}

// issue creates a valid access token for alice issued to clientID with the given audience
func (f *fakeOIDC) issue(clientID string, aud []string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	tok := f.issueLocked(clientID, aud, "alice-sub")
	return tok["access_token"].(string)
}

// addRefresh makes a refresh token (as stored by the token store) known to the provider
func (f *fakeOIDC) addRefresh(token, sub string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refresh[token] = sub
}

// ---- fake app password store ----

type fakeAppPassword struct {
	userId, hash, refresh string
}

type fakeTokenStore struct {
	mu     sync.Mutex
	byUser map[string]fakeAppPassword
}

func (s *fakeTokenStore) registerTokenWithPassword(_ context.Context, userId, username, password, refreshToken string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byUser[username] = fakeAppPassword{userId: userId, hash: string(hash), refresh: refreshToken}
	return nil
}

func (s *fakeTokenStore) getTokenWithPassword(_ context.Context, username, password string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.byUser[username]
	if !ok {
		return "", false, nil
	}
	if bcrypt.CompareHashAndPassword([]byte(entry.hash), []byte(password)) != nil {
		return "", true, nil
	}
	return entry.refresh, true, nil
}

func (s *fakeTokenStore) getPasswordHash(_ context.Context, username string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byUser[username].hash, nil
}

func (s *fakeTokenStore) deleteToken(_ context.Context, userId string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, entry := range s.byUser {
		if entry.userId == userId {
			delete(s.byUser, name)
		}
	}
	return nil
}

// ---- test environment: real handlers behind a gin engine ----

type testEnv struct {
	t        *testing.T
	fake     *fakeOIDC
	a        *oidcAuth
	store    *fakeTokenStore
	engine   *gin.Engine
	logs     *bytes.Buffer
	seed     *oauth2.Token
	js       jetstream.JetStream
	passKV   jetstream.KeyValue
	redirect string
}

func newTestJetStream(t *testing.T) jetstream.JetStream {
	ns, err := server.NewServer(&server.Options{
		Port:      server.RANDOM_PORT,
		JetStream: true,
		StoreDir:  t.TempDir(),
		NoLog:     true,
		NoSigs:    true,
	})
	require.NoError(t, err)
	ns.Start()
	require.True(t, ns.ReadyForConnections(10*time.Second))
	t.Cleanup(ns.Shutdown)

	nc, err := nats.Connect(ns.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)

	js, err := jetstream.New(nc)
	require.NoError(t, err)
	return js
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()

	fake := newFakeOIDC(t)
	rsrv, err := rs.NewResourceServerClientCredentials(ctx, fake.srv.URL, "seraph", "secret")
	require.NoError(t, err)

	endpoint := oauth2.Endpoint{AuthURL: fake.srv.URL + "/auth", TokenURL: fake.srv.URL + "/token"}
	scopes := []string{oidc.ScopeOpenID, "profile", "email"}
	redirect := "https://app.example.org/auth/callback"
	cfg := &oauth2.Config{ClientID: "seraph", ClientSecret: "secret", RedirectURL: redirect, Endpoint: endpoint, Scopes: scopes}
	offline := &oauth2.Config{ClientID: "seraph", ClientSecret: "secret", RedirectURL: redirect, Endpoint: endpoint, Scopes: append(scopes, oidc.ScopeOfflineAccess)}

	js := newTestJetStream(t)
	passKV, err := js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{Bucket: "SERAPH_AUTH_PASSWORD", TTL: passwordCacheTTL})
	require.NoError(t, err)
	introKV, err := js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{Bucket: "SERAPH_AUTH_INTROSPECTION", TTL: passwordCacheTTL})
	require.NoError(t, err)

	logs := &bytes.Buffer{}
	env := &testEnv{t: t, fake: fake, store: &fakeTokenStore{byUser: map[string]fakeAppPassword{}}, logs: logs, js: js, passKV: passKV}
	env.a = &oidcAuth{
		log:                slog.New(slog.NewTextHandler(logs, nil)),
		configUrl:          fake.srv.URL,
		resourceServer:     rsrv,
		config:             cfg,
		offlineConfig:      offline,
		appClientId:        "seraph-app",
		passwordCacheKey:   bytes.Repeat([]byte{7}, 32),
		passwordCache:      passKV,
		introspectionCache: introKV,
		tokenStore:         env.store,
		spaceAdminClaimKey: "roles",
	}

	engine := gin.New()
	engine.Use(sessions.Sessions("seraphsession", memstore.NewStore([]byte("test-session-secret-0123456789ab"))))
	env.a.Setup(engine, nil, nil)
	engine.GET("/api/guarded", func(ctx *gin.Context) {
		if !env.a.AuthMiddleware(true, "seraph")(ctx) {
			return
		}
		ctx.String(http.StatusOK, env.a.GetUserId(ctx.Request.Context()))
	})
	engine.GET("/api/redirect-guard", func(ctx *gin.Context) {
		if !env.a.AuthMiddleware(false, "")(ctx) {
			return
		}
		ctx.String(http.StatusOK, "ok")
	})
	// installs env.seed as the session's token
	engine.GET("/test/seed", func(ctx *gin.Context) {
		sess := sessions.Default(ctx)
		storeTokenToSession(sess, env.seed)
		sess.Save()
	})
	engine.GET("/test/redirect-value", func(ctx *gin.Context) {
		v, _ := sessions.Default(ctx).Get("auth_callback_redirect").(string)
		ctx.String(http.StatusOK, v)
	})
	env.engine = engine
	return env
}

// testClient keeps cookies between requests like a browser
type testClient struct {
	env     *testEnv
	cookies map[string]*http.Cookie
}

func (env *testEnv) client() *testClient {
	return &testClient{env: env, cookies: map[string]*http.Cookie{}}
}

func (c *testClient) do(method, target string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for _, ck := range c.cookies {
		req.AddCookie(ck)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	c.env.engine.ServeHTTP(w, req)
	for _, ck := range w.Result().Cookies() {
		if ck.Value == "" || ck.MaxAge < 0 {
			delete(c.cookies, ck.Name)
		} else {
			c.cookies[ck.Name] = ck
		}
	}
	return w
}

func basicHeader(user, password string) map[string]string {
	return map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))}
}

func bearerHeader(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

func (c *testClient) nonce() string {
	w := c.do(http.MethodGet, "/auth/password", nil)
	require.Equal(c.env.t, http.StatusOK, w.Code)
	var resp struct {
		Nonce string `json:"nonce"`
	}
	require.NoError(c.env.t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp.Nonce
}

func (env *testEnv) passwordEntry(username, password string) (passwordCacheEntry, uint64, bool) {
	kv, err := env.passKV.Get(context.Background(), env.a.passwordCacheKeyFor(username, password))
	if err != nil {
		return passwordCacheEntry{}, 0, false
	}
	entry := passwordCacheEntry{}
	require.NoError(env.t, json.Unmarshal(kv.Value(), &entry))
	return entry, kv.Revision(), true
}

// ---- tests ----

func TestLoginReturnsNoTokensAndStoresRotatedToken(t *testing.T) {
	env := newTestEnv(t)
	c := env.client()

	env.seed = &oauth2.Token{AccessToken: env.fake.issue("seraph", nil), RefreshToken: "unused"}
	c.do(http.MethodGet, "/test/seed", nil)

	w := c.do(http.MethodGet, "/auth/login", nil)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{}`, w.Body.String())
	assert.NotContains(t, w.Body.String(), "access-")

	// an expired token is refreshed; the rotated token must be stored back to the session
	fake := env.fake
	fake.addRefresh("old-refresh", "alice-sub")
	env.seed = &oauth2.Token{AccessToken: "expired", RefreshToken: "old-refresh", Expiry: time.Now().Add(-time.Hour)}
	c = env.client()
	c.do(http.MethodGet, "/test/seed", nil)
	assert.Equal(t, http.StatusOK, c.do(http.MethodGet, "/auth/login", nil).Code)
	// the old refresh token was rotated away: only the stored rotated token can still log in
	assert.Equal(t, http.StatusOK, c.do(http.MethodGet, "/auth/login", nil).Code)
}

func TestLoginRedirectUsesSafeRedirect(t *testing.T) {
	env := newTestEnv(t)
	c := env.client()
	env.seed = &oauth2.Token{AccessToken: env.fake.issue("seraph", nil)}
	c.do(http.MethodGet, "/test/seed", nil)

	w := c.do(http.MethodGet, "/auth/login?to="+"https%3A%2F%2Fevil.example%2F", nil)
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/", w.Header().Get("Location"))
}

func TestSafeRedirect(t *testing.T) {
	env := newTestEnv(t)
	req := httptest.NewRequest(http.MethodGet, "http://gateway.example/auth/login", nil)
	cases := map[string]string{
		"/app":                                   "/app",
		"/app?x=1#frag":                          "/app?x=1#frag",
		"https://gateway.example/app":            "https://gateway.example/app",
		"http://gateway.example/app":             "http://gateway.example/app",
		"https://app.example.org/app":            "https://app.example.org/app",
		"//evil.example":                         "/",
		"/\\evil.example":                        "/",
		"\\\\evil.example":                       "/",
		"https://gateway.example/\\evil":         "/",
		"https://evil.example\\@gateway.example": "/",
		"https://evil.example/":                  "/",
		"http://gateway.example:8080/app":        "/",
		"https://user@gateway.example/":          "/",
		"https://user:pw@evil.example/":          "/",
		"javascript:alert(1)":                    "/",
		"ftp://gateway.example/x":                "/",
		"mailto:someone@example.org":             "/",
		"app":                                    "/",
		"":                                       "/",
		"/app\n":                                 "/",
		"/app\x00":                               "/",
		"http://[::1":                            "/",
	}
	for in, want := range cases {
		assert.Equal(t, want, env.a.safeRedirect(req, in), "input %q", in)
	}
}

func TestDeleteAuthPassword(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	register := func() {
		require.NoError(t, env.store.registerTokenWithPassword(ctx, "alice-sub", "alice", "app-pw", "refresh-x"))
	}
	registered := func() bool {
		h, _ := env.store.getPasswordHash(ctx, "alice")
		return h != ""
	}

	// anonymous: refused, nothing deleted
	register()
	anon := env.client()
	w := anon.do(http.MethodDelete, "/auth/password?nonce=whatever", nil)
	assert.NotEqual(t, http.StatusNoContent, w.Code)
	assert.True(t, registered())

	// session: works once, the nonce is single-use
	env.seed = &oauth2.Token{AccessToken: env.fake.issue("seraph", nil)}
	sess := env.client()
	sess.do(http.MethodGet, "/test/seed", nil)
	nonce := sess.nonce()
	assert.Equal(t, http.StatusNoContent, sess.do(http.MethodDelete, "/auth/password?nonce="+nonce, nil).Code)
	assert.False(t, registered())
	register()
	assert.Equal(t, http.StatusBadRequest, sess.do(http.MethodDelete, "/auth/password?nonce="+nonce, nil).Code)
	assert.True(t, registered())

	// bearer: the nonce comes from the session cookie
	bearer := env.client()
	nonce = bearer.nonce()
	w = bearer.do(http.MethodDelete, "/auth/password?nonce="+nonce, bearerHeader(env.fake.issue("seraph", nil)))
	assert.Equal(t, http.StatusNoContent, w.Code)
	assert.False(t, registered())

	// a missing nonce is refused without a panic
	register()
	w = sess.do(http.MethodDelete, "/auth/password", nil)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.True(t, registered())
}

func TestRedirectTargetLongerThan2048IsNotStored(t *testing.T) {
	env := newTestEnv(t)
	c := env.client()

	short := "/api/redirect-guard?x=" + strings.Repeat("a", 100)
	assert.Equal(t, http.StatusFound, c.do(http.MethodGet, short, nil).Code)
	assert.Equal(t, short, c.do(http.MethodGet, "/test/redirect-value", nil).Body.String())

	long := "/api/redirect-guard?x=" + strings.Repeat("b", 3000)
	assert.Equal(t, http.StatusFound, c.do(http.MethodGet, long, nil).Code)
	assert.Empty(t, c.do(http.MethodGet, "/test/redirect-value", nil).Body.String())
}

func TestRevokedAndChangedAppPasswordStopWorkingImmediately(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.fake.addRefresh("refresh-1", "alice-sub")
	require.NoError(t, env.store.registerTokenWithPassword(ctx, "alice-sub", "alice", "app-pw-1", "refresh-1"))

	// first request populates the password cache
	assert.Equal(t, http.StatusOK, env.client().do(http.MethodGet, "/api/guarded", basicHeader("alice", "app-pw-1")).Code)
	_, _, cached := env.passwordEntry("alice", "app-pw-1")
	require.True(t, cached, "entry must be cached")
	// the cache key is not derived from the cleartext password
	kv, err := env.passKV.Get(ctx, env.a.passwordCacheKeyFor("alice", "app-pw-1"))
	require.NoError(t, err)
	assert.NotContains(t, string(kv.Value()), "app-pw-1")
	assert.Equal(t, http.StatusOK, env.client().do(http.MethodGet, "/api/guarded", basicHeader("alice", "app-pw-1")).Code)

	// changed password: the old one stops working at once although the entry is still cached
	require.NoError(t, env.store.registerTokenWithPassword(ctx, "alice-sub", "alice", "app-pw-2", "refresh-2"))
	env.fake.addRefresh("refresh-2", "alice-sub")
	assert.Equal(t, http.StatusUnauthorized, env.client().do(http.MethodGet, "/api/guarded", basicHeader("alice", "app-pw-1")).Code)
	assert.Equal(t, http.StatusOK, env.client().do(http.MethodGet, "/api/guarded", basicHeader("alice", "app-pw-2")).Code)

	// revoked password: stops working at once
	require.NoError(t, env.store.deleteToken(ctx, "alice-sub"))
	assert.Equal(t, http.StatusUnauthorized, env.client().do(http.MethodGet, "/api/guarded", basicHeader("alice", "app-pw-2")).Code)
}

func TestPasswordCacheEntryExpiryIsNotExtended(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.fake.addRefresh("refresh-a", "alice-sub")
	require.NoError(t, env.store.registerTokenWithPassword(ctx, "alice-sub", "alice", "app-pw", "refresh-a"))

	// first use caches the token with a 5 minute expiry
	require.Equal(t, http.StatusOK, env.client().do(http.MethodGet, "/api/guarded", basicHeader("alice", "app-pw")).Code)
	first, _, ok := env.passwordEntry("alice", "app-pw")
	require.True(t, ok)
	assert.WithinDuration(t, time.Now().Add(passwordCacheTTL), first.Expires, time.Minute)

	// put back an entry that expires soon and whose token needs a refresh
	soon := time.Now().Add(90 * time.Second).Truncate(time.Second)
	data, err := json.Marshal(passwordCacheEntry{
		Token:        &oauth2.Token{AccessToken: "stale", RefreshToken: first.Token.RefreshToken, Expiry: time.Now().Add(-time.Minute)},
		PasswordHash: first.PasswordHash,
		Expires:      soon,
	})
	require.NoError(t, err)
	_, err = env.passKV.Put(ctx, env.a.passwordCacheKeyFor("alice", "app-pw"), data)
	require.NoError(t, err)

	// the refresh changes the token; the entry is written again but keeps its expiry
	require.Equal(t, http.StatusOK, env.client().do(http.MethodGet, "/api/guarded", basicHeader("alice", "app-pw")).Code)
	after, _, ok := env.passwordEntry("alice", "app-pw")
	require.True(t, ok)
	assert.True(t, after.Expires.Equal(soon), "expiry was extended: %v", after.Expires)
	assert.NotEqual(t, "stale", after.Token.AccessToken, "refreshed token should be cached")
}

func TestPasswordCacheExpiredEntryIsAMiss(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.fake.addRefresh("refresh-e", "alice-sub")
	require.NoError(t, env.store.registerTokenWithPassword(ctx, "alice-sub", "alice", "app-pw", "refresh-e"))
	hash, _ := env.store.getPasswordHash(ctx, "alice")

	data, _ := json.Marshal(passwordCacheEntry{
		Token:        &oauth2.Token{AccessToken: "old", RefreshToken: "refresh-bogus"},
		PasswordHash: hash,
		Expires:      time.Now().Add(-time.Second),
	})
	_, err := env.passKV.Put(ctx, env.a.passwordCacheKeyFor("alice", "app-pw"), data)
	require.NoError(t, err)

	// the expired entry is ignored: the request authenticates via the token store
	assert.Equal(t, http.StatusOK, env.client().do(http.MethodGet, "/api/guarded", basicHeader("alice", "app-pw")).Code)
	entry, _, ok := env.passwordEntry("alice", "app-pw")
	require.True(t, ok)
	assert.True(t, entry.Expires.After(time.Now()))
}

func TestUnchangedCachedTokenIsNotWrittenAgain(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.fake.addRefresh("refresh-u", "alice-sub")
	require.NoError(t, env.store.registerTokenWithPassword(ctx, "alice-sub", "alice", "app-pw", "refresh-u"))
	require.Equal(t, http.StatusOK, env.client().do(http.MethodGet, "/api/guarded", basicHeader("alice", "app-pw")).Code)

	_, rev, ok := env.passwordEntry("alice", "app-pw")
	require.True(t, ok)
	require.Equal(t, http.StatusOK, env.client().do(http.MethodGet, "/api/guarded", basicHeader("alice", "app-pw")).Code)
	_, rev2, _ := env.passwordEntry("alice", "app-pw")
	assert.Equal(t, rev, rev2, "a cache hit with an unchanged token must not write the entry")
}

func TestPasswordWithBase64PlusWorks(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	pw := ""
	for i := 0; ; i++ {
		pw = fmt.Sprintf("pw~%d~>>", i)
		if strings.Contains(base64.StdEncoding.EncodeToString([]byte("alice:"+pw)), "+") {
			break
		}
	}
	env.fake.addRefresh("refresh-p", "alice-sub")
	require.NoError(t, env.store.registerTokenWithPassword(ctx, "alice-sub", "alice", pw, "refresh-p"))

	for i := 0; i < 2; i++ {
		assert.Equal(t, http.StatusOK, env.client().do(http.MethodGet, "/api/guarded", basicHeader("alice", pw)).Code)
	}
}

func TestMalformedBasicHeaderIsAuthFailure(t *testing.T) {
	env := newTestEnv(t)
	for _, h := range []string{"Basic !!!notbase64", "Basic", "Basic YWxpY2U="} {
		w := env.client().do(http.MethodGet, "/api/guarded", map[string]string{"Authorization": h})
		assert.Equal(t, http.StatusUnauthorized, w.Code, "header %q", h)
	}
}

func TestTokensOfOtherClientsAreRejected(t *testing.T) {
	env := newTestEnv(t)
	check := func(name string, token string, want int) {
		t.Helper()
		w := env.client().do(http.MethodGet, "/api/guarded", bearerHeader(token))
		assert.Equal(t, want, w.Code, name)
	}

	check("configured client", env.fake.issue("seraph", nil), http.StatusOK)
	check("app client", env.fake.issue("seraph-app", nil), http.StatusOK)
	check("audience contains configured client", env.fake.issue("other-client", []string{"seraph"}), http.StatusOK)

	foreign := env.fake.issue("other-client", nil)
	check("foreign client", foreign, http.StatusForbidden)
	assert.Contains(t, env.logs.String(), "other-client", "rejected client id is logged so an operator can add it")
	assert.NotContains(t, env.logs.String(), foreign, "the token itself must never be logged")

	env.a.allowedClients = []string{"other-client"}
	check("allowed client", foreign, http.StatusOK)
}

func TestTokenWithoutClientOrAudienceIsAcceptedWithWarning(t *testing.T) {
	env := newTestEnv(t)
	anonymousClient := env.fake.issue("", nil)
	assert.Equal(t, http.StatusOK, env.client().do(http.MethodGet, "/api/guarded", bearerHeader(anonymousClient)).Code)
	assert.Equal(t, http.StatusOK, env.client().do(http.MethodGet, "/api/guarded", bearerHeader(env.fake.issue("", nil))).Code)
	assert.Equal(t, 1, strings.Count(env.logs.String(), "neither client_id nor aud"), "warned once")
}

func TestTwoUsersCanRegisterAppPasswords(t *testing.T) {
	requireIntegration(t)
	ctx := context.Background()
	store := NewTokenStore(apiKeyDb)
	_, _ = apiKeyDb.Collection("tokens").DeleteMany(ctx, map[string]any{})

	require.NoError(t, store.registerTokenWithPassword(ctx, "alice-sub", "alice", "pw-a", "refresh-a"))
	require.NoError(t, store.registerTokenWithPassword(ctx, "bob-sub", "bob", "pw-b", "refresh-b"))

	hashA, err := store.getPasswordHash(ctx, "alice")
	require.NoError(t, err)
	assert.NotEmpty(t, hashA)
	hashB, err := store.getPasswordHash(ctx, "bob")
	require.NoError(t, err)
	assert.NotEmpty(t, hashB)
}
