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

package agents

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	apiAuth "umbasa.net/seraph/api-gateway/auth"
	"umbasa.net/seraph/logging"
)

func newAgentsTestApp(t *testing.T, upstreamURL string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	logger := logging.New(logging.Params{})
	config := viper.New()
	config.Set("auth.enabled", false)
	config.Set("gateway.agents.baseURL", upstreamURL)

	authResult, err := apiAuth.New(apiAuth.Params{
		Log:   logger,
		Viper: config,
	})
	if err != nil {
		t.Fatal(err)
	}

	result, err := New(Params{
		Log:   logger,
		Viper: config,
		Auth:  authResult.Auth,
	})
	if err != nil {
		t.Fatal(err)
	}

	app := gin.New()
	apiGroup := app.Group("/api")
	publicGroup := app.Group("/public")
	result.Handler.Setup(app, apiGroup, publicGroup)
	return app
}

func TestChatRequestsAreProxiedToAgentsAPI(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/chat/sessions", r.URL.Path)
		assert.Equal(t, "limit=10", r.URL.RawQuery)
		assert.Equal(t, "anonymous", r.Header.Get("X-Seraph-User"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `[{"id":"session-1"}]`)
	}))
	defer upstream.Close()

	app := newAgentsTestApp(t, upstream.URL)
	server := httptest.NewServer(app)
	defer server.Close()

	response, err := http.Get(server.URL + "/api/v1/chat/sessions?limit=10")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.JSONEq(t, `[{"id":"session-1"}]`, string(body))
}

func TestPhotoQueryRequestsAreProxiedToAgentsAPI(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/v1/photos/query", r.URL.Path)
		assert.Equal(t, "anonymous", r.Header.Get("X-Seraph-User"))
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
			return
		}
		assert.Contains(t, string(body), `"q":"Anna at the beach"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"text":"beach","tag":null,"persons":[],"place":null,"unresolved":{"people":[],"place":null}}`)
	}))
	defer upstream.Close()

	app := newAgentsTestApp(t, upstream.URL)
	server := httptest.NewServer(app)
	defer server.Close()

	response, err := http.Post(server.URL+"/api/v1/photos/query", "application/json",
		strings.NewReader(`{"q":"Anna at the beach","today":"2026-12-19","utcOffset":3600}`))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Contains(t, string(body), `"text":"beach"`)
}
