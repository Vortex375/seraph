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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/webdav"
	"umbasa.net/seraph/file-provider/fileprovider"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/music/music"
	"umbasa.net/seraph/subsonic/spec"
	"umbasa.net/seraph/thumbnailer/thumbnailer"
	"umbasa.net/seraph/tracing"
)

// The media (getCoverArt) integration tests exercise the full gateway path -
// resolve, thumbnailer, file provider - against an embedded NATS server, an
// in-process file provider server and stubs for seraph.music.resolve and
// seraph.thumbnail.request (the same stubbing pattern subsonic_test.go uses
// for seraph.music.subsonic). The stubs make the resolver's verdict and the
// rendered thumbnail deterministic; no Docker daemon is required.

const mediaProviderID = "testprovider"

// thumbName is the stubbed thumbnailer's output path for a (width, height)
// request; the rig pre-creates one file per size so the served bytes prove
// which size reached the thumbnailer.
func thumbName(width, height int) string {
	return fmt.Sprintf("thumb-%d-%d.jpg", width, height)
}

type mediaRig struct {
	engine *gin.Engine
	nc     *nats.Conn

	mu           sync.Mutex
	resolveCalls []music.MusicResolveRequest
	thumbCalls   []thumbnailer.ThumbnailRequest

	// resolve overrides the resolver's response; nil means the default
	// (a visible item resolving to a physical file).
	resolve func(music.MusicResolveRequest) music.MusicResolveResponse
}

func newMediaRig(t *testing.T) *mediaRig {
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

	logger := logging.New(logging.Params{})

	// An in-process file provider serves the rendered thumbnails, exactly
	// like the real one would (same NATS protocol, no JetStream needed).
	tmpDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, thumbName(thumbnailer.DefaultWarmSize, thumbnailer.DefaultWarmSize)), []byte("jpeg-512-bytes"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, thumbName(300, 300)), []byte("jpeg-300-bytes"), 0o644))

	provider, err := fileprovider.NewFileProviderServer(fileprovider.ServerParams{
		Nc:      nc,
		Js:      nil,
		Logger:  logger,
		Tracing: tracing.NewNoopTracing(),
	}, mediaProviderID, webdav.Dir(tmpDir), false)
	require.NoError(t, err)
	require.NoError(t, provider.Start())
	t.Cleanup(func() { _ = provider.Stop(true) })

	r := &mediaRig{nc: nc}

	// Stub seraph.music.resolve: the resolver's verdict is the test's input.
	resolveSub, err := nc.Subscribe(music.MusicResolveTopic, func(msg *nats.Msg) {
		req := music.MusicResolveRequest{}
		require.NoError(t, json.Unmarshal(msg.Data, &req))

		r.mu.Lock()
		r.resolveCalls = append(r.resolveCalls, req)
		res := r.resolve
		r.mu.Unlock()

		var out music.MusicResolveResponse
		if res != nil {
			out = res(req)
		} else {
			out = music.MusicResolveResponse{
				Kind:       music.MusicResolveKindFile,
				ProviderId: mediaProviderID,
				Path:       "source/cover.jpg",
			}
		}
		data, err := json.Marshal(&out)
		require.NoError(t, err)
		require.NoError(t, msg.Respond(data))
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = resolveSub.Unsubscribe() })

	// Stub seraph.thumbnail.request (avro-encoded like the real service):
	// the rendered thumbnail for (width, height) lives at thumbName(w, h).
	thumbSub, err := nc.Subscribe(thumbnailer.ThumbnailRequestTopic, func(msg *nats.Msg) {
		req := thumbnailer.ThumbnailRequest{}
		require.NoError(t, req.Unmarshal(msg.Data))

		r.mu.Lock()
		r.thumbCalls = append(r.thumbCalls, req)
		r.mu.Unlock()

		res := thumbnailer.ThumbnailResponse{
			ProviderID: mediaProviderID,
			Path:       thumbName(req.Width, req.Height),
		}
		data, err := res.Marshal()
		require.NoError(t, err)
		require.NoError(t, msg.Respond(data))
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = thumbSub.Unsubscribe() })

	result := New(Params{Log: logger, Nc: nc, Auth: fakeAuth{userId: "user-42"}})
	engine := gin.New()
	result.Handler.Setup(engine, engine.Group("/api"), engine.Group("/public-api"))
	r.engine = engine
	return r
}

func (r *mediaRig) calls() ([]music.MusicResolveRequest, []thumbnailer.ThumbnailRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.resolveCalls, r.thumbCalls
}

func (r *mediaRig) setResolve(res func(music.MusicResolveRequest) music.MusicResolveResponse) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resolve = res
}

func (r *mediaRig) get(t *testing.T, query string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	r.engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/subsonic/rest/getCoverArt?"+query, nil))
	return rec
}

// TestGetCoverArtServesRenderedCoverArt is the happy path: a resolvable,
// visible id returns the rendered JPEG with the preview-style cache headers.
func TestGetCoverArtServesRenderedCoverArt(t *testing.T) {
	r := newMediaRig(t)

	// Credential parameters must never steer the resolve: the userId comes
	// from the authenticated session only.
	rec := r.get(t, "v=1.16.1&c=DSub&id=song-1&u=someone&p=secret&t=token&s=abc&apiKey=key")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "max-age=604800", rec.Header().Get("Cache-Control"))
	assert.Equal(t, thumbnailer.ContentType, rec.Header().Get("Content-Type"))
	assert.Equal(t, "jpeg-512-bytes", rec.Body.String())

	resolveCalls, thumbCalls := r.calls()
	require.Len(t, resolveCalls, 1)
	assert.Equal(t, "user-42", resolveCalls[0].UserId)
	assert.Equal(t, "song-1", resolveCalls[0].Id)
	assert.Equal(t, music.MusicResolvePurposeCover, resolveCalls[0].Purpose)

	// Absent size: the thumbnailer pre-warmed default.
	require.Len(t, thumbCalls, 1)
	assert.Equal(t, mediaProviderID, thumbCalls[0].ProviderID)
	assert.Equal(t, "source/cover.jpg", thumbCalls[0].Path)
	assert.Equal(t, thumbnailer.DefaultWarmSize, thumbCalls[0].Width)
	assert.Equal(t, thumbnailer.DefaultWarmSize, thumbCalls[0].Height)

	// The .view suffix behaves like everywhere else; the happy path still
	// serves bytes.
	rec = r.get(t, "v=1.16.1&id=song-1.view")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "jpeg-512-bytes", rec.Body.String())
}

// TestGetCoverArtSizeHonouredAndDefault checks size=N is passed through as
// the thumbnail's width and height, and that a malformed size falls back to
// the pre-warmed default instead of erroring.
func TestGetCoverArtSizeHonouredAndDefault(t *testing.T) {
	r := newMediaRig(t)

	rec := r.get(t, "v=1.16.1&id=album-1&size=300")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "jpeg-300-bytes", rec.Body.String())

	// Unparseable size: the 512 default, not an error.
	rec = r.get(t, "v=1.16.1&id=album-1&size=abc")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "jpeg-512-bytes", rec.Body.String())

	_, thumbCalls := r.calls()
	require.Len(t, thumbCalls, 2)
	assert.Equal(t, 300, thumbCalls[0].Width)
	assert.Equal(t, 300, thumbCalls[0].Height)
	assert.Equal(t, thumbnailer.DefaultWarmSize, thumbCalls[1].Width)
	assert.Equal(t, thumbnailer.DefaultWarmSize, thumbCalls[1].Height)
}

// TestGetCoverArtKindNoneGivesErrorEnvelope: kind=none never serves bytes.
func TestGetCoverArtKindNoneGivesErrorEnvelope(t *testing.T) {
	r := newMediaRig(t)

	rec := r.get(t, "v=1.16.1&id=album-1&kind=none")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 70, env.Error.Code)

	_, thumbCalls := r.calls()
	assert.Empty(t, thumbCalls, "no thumbnail is rendered when the client asks for none")

	// In the requested JSON format too.
	rec = r.get(t, "v=1.16.1&id=album-1&kind=none&f=json")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	resp := decodeJSON(t, rec.Body.String())["subsonic-response"].(map[string]any)
	assert.Equal(t, "failed", resp["status"])
	errObj := resp["error"].(map[string]any)
	assert.InDelta(t, float64(70), errObj["code"], 0.0001)
}

// TestGetCoverArtForeignIdGivesError70: a resolve error (foreign or
// invisible id) is surfaced as the resolver's own Subsonic error.
func TestGetCoverArtForeignIdGivesError70(t *testing.T) {
	r := newMediaRig(t)
	r.setResolve(func(music.MusicResolveRequest) music.MusicResolveResponse {
		return music.MusicResolveResponse{
			Error: &spec.Error{Code: 70, Message: "the requested data was not found"},
		}
	})

	rec := r.get(t, "v=1.16.1&id=foreign-1")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 70, env.Error.Code)
	assert.Equal(t, "the requested data was not found", env.Error.Message)

	// The resolve still ran under the authenticated user, but nothing was
	// rendered.
	resolveCalls, thumbCalls := r.calls()
	require.Len(t, resolveCalls, 1)
	assert.Equal(t, "foreign-1", resolveCalls[0].Id)
	assert.Empty(t, thumbCalls)

	// kind "none" from the resolver is answered the same way.
	r2 := newMediaRig(t)
	r2.setResolve(func(music.MusicResolveRequest) music.MusicResolveResponse {
		return music.MusicResolveResponse{Kind: music.MusicResolveKindNone}
	})
	rec = r2.get(t, "v=1.16.1&id=song-without-art")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env = decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 70, env.Error.Code)
}

// TestGetCoverArtMissingIdGivesError10: without an id nothing is resolved.
func TestGetCoverArtMissingIdGivesError10(t *testing.T) {
	r := newMediaRig(t)

	rec := r.get(t, "v=1.16.1&c=DSub")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 10, env.Error.Code)

	resolveCalls, thumbCalls := r.calls()
	assert.Empty(t, resolveCalls, "no resolve runs without an id")
	assert.Empty(t, thumbCalls)

	// In the requested JSON format too.
	rec = r.get(t, "v=1.16.1&c=DSub&f=json")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	resp := decodeJSON(t, rec.Body.String())["subsonic-response"].(map[string]any)
	assert.Equal(t, "failed", resp["status"])
	errObj := resp["error"].(map[string]any)
	assert.InDelta(t, float64(10), errObj["code"], 0.0001)
}

// TestGetCoverArtRequiresAuth: the endpoint runs after authentication, so an
// auth failure is a Subsonic error 40 with HTTP 200, never a raw 4xx.
func TestGetCoverArtRequiresAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)

	natsServer, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true})
	require.NoError(t, err)
	natsServer.Start()
	t.Cleanup(natsServer.Shutdown)

	nc, err := nats.Connect(natsServer.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)

	logger := logging.New(logging.Params{})
	result := New(Params{Log: logger, Nc: nc, Auth: fakeAuth{fail: true}})
	engine := gin.New()
	result.Handler.Setup(engine, engine.Group("/api"), engine.Group("/public-api"))

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/subsonic/rest/getCoverArt?v=1.16.1&id=song-1", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 40, env.Error.Code)
}
