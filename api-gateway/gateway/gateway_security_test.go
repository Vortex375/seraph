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
package gateway

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/securecookie"
	sloggin "github.com/samber/slog-gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQueryRedactionKeepsSecretsOutOfLogOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logs := &bytes.Buffer{}
	redact, restore := queryRedaction()
	engine := gin.New()
	engine.Use(redact, sloggin.New(slog.New(slog.NewTextHandler(logs, nil))), restore)

	var seenSubsonic, seenOther string
	engine.GET("/subsonic/rest/ping", func(ctx *gin.Context) {
		seenSubsonic = ctx.Request.URL.RawQuery
		ctx.Status(http.StatusOK)
	})
	engine.GET("/auth/callback", func(ctx *gin.Context) {
		ctx.Status(http.StatusOK)
	})
	engine.GET("/public-api/test", func(ctx *gin.Context) {
		seenOther = ctx.Request.URL.RawQuery
		ctx.Status(http.StatusOK)
	})

	const query = "u=bob&apiKey=SECRETKEY123&t=SECRETTOKEN&s=SECRETSALT"
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/subsonic/rest/ping?"+query, nil))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, query, seenSubsonic, "the handler still sees the real query")
	assert.NotContains(t, logs.String(), "SECRET")
	assert.NotContains(t, logs.String(), "apiKey")
	assert.Contains(t, logs.String(), "REDACTED")

	w = httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/auth/callback?code=SECRETCODE&state=s", nil))
	assert.NotContains(t, logs.String(), "SECRETCODE")

	logs.Reset()
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/public-api/test?visible=yes", nil))
	assert.Equal(t, "visible=yes", seenOther)
	assert.Contains(t, logs.String(), "visible=yes", "queries of other paths are logged as before")
}

func TestSessionCookieSettings(t *testing.T) {
	store := newSessionStoreFromSecret("configured-secret")
	assert.Equal(t, http.SameSiteLaxMode, store.options.SameSite)
	assert.True(t, store.options.Secure)
	assert.True(t, store.options.HttpOnly)
	assert.Equal(t, "/", store.options.Path)

	// without a configured secret a random key is used (each store differs)
	a := newSessionStoreFromSecret("")
	b := newSessionStoreFromSecret("")
	assert.NotEqual(t, a.codecs, b.codecs)
}

// sessionEngine serves a few routes over the session store under test
func sessionEngine(store *sessionStore) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(sessions.Sessions("s", store))
	engine.GET("/set", func(ctx *gin.Context) {
		sess := sessions.Default(ctx)
		sess.Set("name", "value")
		sess.Set("blob", []byte{1, 2, 3})
		sess.Save()
	})
	engine.GET("/get", func(ctx *gin.Context) {
		sess := sessions.Default(ctx)
		ctx.String(http.StatusOK, sess.Get("name").(string))
		if blob, ok := sess.Get("blob").([]byte); ok {
			blob[0] = 9 // must not leak into the stored session
		}
		sess.Save()
	})
	engine.GET("/check", func(ctx *gin.Context) {
		sess := sessions.Default(ctx)
		v, _ := sess.Get("name").(string)
		ctx.String(http.StatusOK, v)
	})
	engine.GET("/auth", func(ctx *gin.Context) {
		sess := sessions.Default(ctx)
		sess.Set("auth_token", "x")
		sess.Save()
	})
	engine.GET("/has-auth", func(ctx *gin.Context) {
		if _, ok := sessions.Default(ctx).Get("auth_token").(string); ok {
			ctx.String(http.StatusOK, "yes")
		} else {
			ctx.String(http.StatusOK, "no")
		}
	})
	engine.GET("/logout", func(ctx *gin.Context) {
		sess := sessions.Default(ctx)
		sess.Options(sessions.Options{MaxAge: -1})
		sess.Save()
	})
	return engine
}

func doWithCookies(engine *gin.Engine, path string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

func TestSessionStoreRoundTripAndDeepCopy(t *testing.T) {
	store := newSessionStore([]byte("0123456789abcdef0123456789abcdef"))
	store.Options(sessions.Options{Path: "/"})
	engine := sessionEngine(store)

	w := doWithCookies(engine, "/set", nil)
	cookies := w.Result().Cookies()
	require.NotEmpty(t, cookies)
	assert.Equal(t, "value", doWithCookies(engine, "/get", cookies).Body.String())
	assert.Equal(t, "value", doWithCookies(engine, "/check", cookies).Body.String())
	// the blob mutated by /get was a copy: the stored value is unchanged
	assert.Equal(t, byte(1), store.sessionValues(t, cookies)["blob"].([]byte)[0])
}

func TestSessionStoreUnknownIDGetsNewID(t *testing.T) {
	store := newSessionStore([]byte("0123456789abcdef0123456789abcdef"))
	store.Options(sessions.Options{Path: "/"})

	// validly signed cookie for an id the store never saved
	encoded, err := securecookie.EncodeMulti("s", "never-saved", store.codecs...)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: "s", Value: encoded})

	sess, err := store.New(req, "s")
	require.NoError(t, err)
	assert.Empty(t, sess.ID)
	assert.True(t, sess.IsNew)

	w := httptest.NewRecorder()
	require.NoError(t, store.Save(req, w, sess))
	assert.NotEmpty(t, sess.ID)
	assert.NotEqual(t, "never-saved", sess.ID)
}

func TestSessionStoreExpiry(t *testing.T) {
	store := newSessionStore([]byte("0123456789abcdef0123456789abcdef"))
	store.Options(sessions.Options{Path: "/"})
	now := time.Now()
	store.now = func() time.Time { return now }
	engine := sessionEngine(store)

	anon := doWithCookies(engine, "/set", nil).Result().Cookies()
	now = now.Add(14 * time.Minute)
	assert.Equal(t, "value", doWithCookies(engine, "/check", anon).Body.String(), "anonymous session lives 15 minutes")
	now = now.Add(2 * time.Minute) // 16 minutes after the last save
	assert.Empty(t, doWithCookies(engine, "/check", anon).Body.String(), "anonymous session expired")

	authed := doWithCookies(engine, "/auth", nil).Result().Cookies()
	now = now.Add(29 * 24 * time.Hour) // 29 days after the last save
	assert.Equal(t, "yes", doWithCookies(engine, "/has-auth", authed).Body.String(), "session with auth_token lives 30 days")
	now = now.Add(2 * 24 * time.Hour) // 31 days after the last save
	assert.Equal(t, "no", doWithCookies(engine, "/has-auth", authed).Body.String(), "session with auth_token expired")
}

func TestSessionStoreSweepsExpiredEntries(t *testing.T) {
	store := newSessionStore([]byte("0123456789abcdef0123456789abcdef"))
	store.Options(sessions.Options{Path: "/"})
	now := time.Now()
	store.now = func() time.Time { return now }
	engine := sessionEngine(store)

	doWithCookies(engine, "/set", nil)
	require.Len(t, store.sessions, 1)
	now = now.Add(20 * time.Minute)
	doWithCookies(engine, "/set", nil) // a save after the sweep interval removes the expired session
	assert.Len(t, store.sessions, 1)
}

func TestSessionStoreMaxAgeMinusOneDeletes(t *testing.T) {
	store := newSessionStore([]byte("0123456789abcdef0123456789abcdef"))
	store.Options(sessions.Options{Path: "/"})
	engine := sessionEngine(store)

	cookies := doWithCookies(engine, "/set", nil).Result().Cookies()
	require.Len(t, store.sessions, 1)
	w := doWithCookies(engine, "/logout", cookies)
	assert.Len(t, store.sessions, 0)
	assert.True(t, strings.Contains(w.Header().Get("Set-Cookie"), "Max-Age=0") || strings.Contains(w.Header().Get("Set-Cookie"), "s=;"))
}

// sessionValues returns the values stored for the session of cookies (test helper)
func (s *sessionStore) sessionValues(t *testing.T, cookies []*http.Cookie) map[any]any {
	t.Helper()
	var id string
	require.NoError(t, securecookie.DecodeMulti("s", cookies[0].Value, &id, s.codecs...))
	stored, ok := s.sessions[id]
	require.True(t, ok)
	return stored.values
}
