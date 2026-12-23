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
	"umbasa.net/seraph/music/musicapi"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/webdav"
	"umbasa.net/seraph/file-provider/fileprovider"
	"umbasa.net/seraph/logging"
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

// audioPath is the physical file behind the seeded song id; audioContent is
// its deterministic content. The file is larger than 2000 bytes so byte-range
// assertions (bytes=1000-1999) are meaningful.
const audioPath = "audio/track-4096.mp3"

func audioContent() []byte {
	content := make([]byte, 4096)
	for i := range content {
		content[i] = byte((i * 7) % 251)
	}
	return content
}

type mediaRig struct {
	engine *gin.Engine
	nc     *nats.Conn

	mu           sync.Mutex
	resolveCalls []musicapi.MusicResolveRequest
	thumbCalls   []thumbnailer.ThumbnailRequest

	// resolve overrides the resolver's response; nil means the default
	// (a visible item resolving to a physical file).
	resolve func(musicapi.MusicResolveRequest) musicapi.MusicResolveResponse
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
	require.NoError(t, os.MkdirAll(filepath.Join(tmpDir, "audio"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, audioPath), audioContent(), 0o644))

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
	resolveSub, err := nc.Subscribe(musicapi.MusicResolveTopic, func(msg *nats.Msg) {
		req := musicapi.MusicResolveRequest{}
		require.NoError(t, json.Unmarshal(msg.Data, &req))

		r.mu.Lock()
		r.resolveCalls = append(r.resolveCalls, req)
		res := r.resolve
		r.mu.Unlock()

		var out musicapi.MusicResolveResponse
		if res != nil {
			out = res(req)
		} else {
			out = musicapi.MusicResolveResponse{
				Kind:       musicapi.MusicResolveKindFile,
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

	subsonicSub, err := nc.Subscribe(musicapi.MusicSubsonicTopic, func(msg *nats.Msg) {
		req := musicapi.MusicSubsonicRequest{}
		require.NoError(t, json.Unmarshal(msg.Data, &req))

		res := musicapi.MusicSubsonicResponse{
			Error: &spec.Error{Code: 0, Message: req.Method + " is not supported by Seraph"},
			Body:  json.RawMessage("{}"),
		}
		data, err := json.Marshal(&res)
		require.NoError(t, err)
		require.NoError(t, msg.Respond(data))
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = subsonicSub.Unsubscribe() })

	result := New(Params{Log: logger, Nc: nc, Auth: fakeAuth{userId: "user-42"}, ApiKeys: newFakeApiKeyStore(nil)})
	engine := gin.New()
	result.Handler.Setup(engine, engine.Group("/api"), engine.Group("/public-api"))
	r.engine = engine
	return r
}

func (r *mediaRig) calls() ([]musicapi.MusicResolveRequest, []thumbnailer.ThumbnailRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.resolveCalls, r.thumbCalls
}

func (r *mediaRig) setResolve(res func(musicapi.MusicResolveRequest) musicapi.MusicResolveResponse) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resolve = res
}

// get performs one authenticated GET against /subsonic/rest/<method>. The
// method is arbitrary so both the cover-art and the stream/download tests
// share this rig. The request carries a bearer Authorization header: under
// the R7 classification (contracts/subsonic-api.md "Authentication") a
// credential-less request is rejected with error 10 before the auth
// middleware runs.
func (r *mediaRig) get(t *testing.T, method, query string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	target := "/subsonic/rest/" + method
	if query != "" {
		target += "?" + query
	}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Authorization", "Bearer test-token")
	r.engine.ServeHTTP(rec, req)
	return rec
}

// seedAudioResolve makes the resolve stub answer every request with the
// seeded audio file (kind "file", mime audio/mpeg, size and modTime from the
// response model), the verdict the stream/download tests need.
func (r *mediaRig) seedAudioResolve() {
	content := audioContent()
	r.setResolve(func(musicapi.MusicResolveRequest) musicapi.MusicResolveResponse {
		return musicapi.MusicResolveResponse{
			Kind:       musicapi.MusicResolveKindFile,
			ProviderId: mediaProviderID,
			Path:       audioPath,
			Mime:       "audio/mpeg",
			Size:       int64(len(content)),
			ModTime:    1735689600000,
		}
	})
}

// TestGetCoverArtServesRenderedCoverArt is the happy path: a resolvable,
// visible id returns the rendered JPEG with the preview-style cache headers.
func TestGetCoverArtServesRenderedCoverArt(t *testing.T) {
	r := newMediaRig(t)

	// Credential parameters must never steer the resolve: the userId comes
	// from the authenticated session only. Combinations (u+p, u+t+s,
	// apiKey + anything) are rejected by the R7 classification before the
	// request runs, so a lone u is sent here; stripping itself is covered
	// by TestForwardedRequestCarriesStrippedMethodUserAndParams.
	rec := r.get(t, "getCoverArt", "v=1.16.1&c=DSub&id=song-1&u=someone")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "private, max-age=604800", rec.Header().Get("Cache-Control"))
	assert.Equal(t, thumbnailer.ContentType, rec.Header().Get("Content-Type"))
	assert.Equal(t, "jpeg-512-bytes", rec.Body.String())

	resolveCalls, thumbCalls := r.calls()
	require.Len(t, resolveCalls, 1)
	assert.Equal(t, "user-42", resolveCalls[0].UserId)
	assert.Equal(t, "song-1", resolveCalls[0].Id)
	assert.Equal(t, musicapi.MusicResolvePurposeCover, resolveCalls[0].Purpose)

	// Absent size: the thumbnailer pre-warmed default.
	require.Len(t, thumbCalls, 1)
	assert.Equal(t, mediaProviderID, thumbCalls[0].ProviderID)
	assert.Equal(t, "source/cover.jpg", thumbCalls[0].Path)
	assert.Equal(t, thumbnailer.DefaultWarmSize, thumbCalls[0].Width)
	assert.Equal(t, thumbnailer.DefaultWarmSize, thumbCalls[0].Height)

	// The .view suffix behaves like everywhere else; the happy path still
	// serves bytes.
	rec = r.get(t, "getCoverArt", "v=1.16.1&id=song-1.view")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "jpeg-512-bytes", rec.Body.String())
}

// TestGetCoverArtSizeHonouredAndDefault checks size=N is passed through as
// the thumbnail's width and height, and that a malformed size falls back to
// the pre-warmed default instead of erroring.
func TestGetCoverArtSizeHonouredAndDefault(t *testing.T) {
	r := newMediaRig(t)

	rec := r.get(t, "getCoverArt", "v=1.16.1&id=album-1&size=300")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "jpeg-300-bytes", rec.Body.String())

	// Unparseable size: the 512 default, not an error.
	rec = r.get(t, "getCoverArt", "v=1.16.1&id=album-1&size=abc")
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

	rec := r.get(t, "getCoverArt", "v=1.16.1&id=album-1&kind=none")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 70, env.Error.Code)

	_, thumbCalls := r.calls()
	assert.Empty(t, thumbCalls, "no thumbnail is rendered when the client asks for none")

	// In the requested JSON format too.
	rec = r.get(t, "getCoverArt", "v=1.16.1&id=album-1&kind=none&f=json")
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
	r.setResolve(func(musicapi.MusicResolveRequest) musicapi.MusicResolveResponse {
		return musicapi.MusicResolveResponse{
			Error: &spec.Error{Code: 70, Message: "the requested data was not found"},
		}
	})

	rec := r.get(t, "getCoverArt", "v=1.16.1&id=foreign-1")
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
	r2.setResolve(func(musicapi.MusicResolveRequest) musicapi.MusicResolveResponse {
		return musicapi.MusicResolveResponse{Kind: musicapi.MusicResolveKindNone}
	})
	rec = r2.get(t, "getCoverArt", "v=1.16.1&id=song-without-art")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env = decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 70, env.Error.Code)
}

// TestGetCoverArtMissingIdGivesError10: without an id nothing is resolved.
func TestGetCoverArtMissingIdGivesError10(t *testing.T) {
	r := newMediaRig(t)

	rec := r.get(t, "getCoverArt", "v=1.16.1&c=DSub")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 10, env.Error.Code)

	resolveCalls, thumbCalls := r.calls()
	assert.Empty(t, resolveCalls, "no resolve runs without an id")
	assert.Empty(t, thumbCalls)

	// In the requested JSON format too.
	rec = r.get(t, "getCoverArt", "v=1.16.1&c=DSub&f=json")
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
	result := New(Params{Log: logger, Nc: nc, Auth: fakeAuth{fail: true}, ApiKeys: newFakeApiKeyStore(nil)})
	engine := gin.New()
	result.Handler.Setup(engine, engine.Group("/api"), engine.Group("/public-api"))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/subsonic/rest/getCoverArt?v=1.16.1&id=song-1", nil)
	// The request carries a bearer token, so the auth failure maps to 40
	// (a credential-less request is classified as 10 before the middleware).
	req.Header.Set("Authorization", "Bearer test-token")
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 40, env.Error.Code)
}

// ---------------------------------------------------------------------------
// User Story 2: stream and download (R8, FR-012, FR-015).
// ---------------------------------------------------------------------------

// TestStreamRangeReturns206 is the happy path for HTTP Range streaming
// (FR-012): "Range: bytes=1000-1999" is answered with HTTP 206, exactly the
// requested 1000 bytes of the source file, and a Content-Range header. The
// resolve runs under the authenticated user with purpose "audio" (credential
// stripping itself is covered by
// TestForwardedRequestCarriesStrippedMethodUserAndParams; the R7
// classification rejects credential combinations like u+p before the
// endpoint runs).
func TestStreamRangeReturns206(t *testing.T) {
	r := newMediaRig(t)
	r.seedAudioResolve()
	content := audioContent()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/subsonic/rest/stream?v=1.16.1&c=DSub&id=song-1", nil)
	req.Header.Set("Range", "bytes=1000-1999")
	req.Header.Set("Authorization", "Bearer test-token")
	r.engine.ServeHTTP(rec, req)

	require.Equal(t, http.StatusPartialContent, rec.Code, rec.Body.String())
	assert.Len(t, rec.Body.Bytes(), 1000)
	assert.Equal(t, content[1000:2000], rec.Body.Bytes())
	assert.Equal(t, fmt.Sprintf("bytes 1000-1999/%d", len(content)), rec.Header().Get("Content-Range"))
	assert.Contains(t, rec.Header().Get("Content-Type"), "audio/mpeg")

	streamRec := r.get(t, "stream", "v=1.16.1&c=DSub&id=song-1")
	assert.Empty(t, streamRec.Header().Get("Content-Disposition"), "stream is not an attachment")

	resolveCalls, _ := r.calls()
	require.GreaterOrEqual(t, len(resolveCalls), 1)
	assert.Equal(t, "user-42", resolveCalls[0].UserId)
	assert.Equal(t, "song-1", resolveCalls[0].Id)
	assert.Equal(t, musicapi.MusicResolvePurposeAudio, resolveCalls[0].Purpose)

	// The .view suffix reaches the same handler; Range still applies.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/subsonic/rest/stream.view?v=1.16.1&id=song-1", nil)
	req.Header.Set("Range", "bytes=0-99")
	req.Header.Set("Authorization", "Bearer test-token")
	r.engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusPartialContent, rec.Code, rec.Body.String())
	assert.Equal(t, content[:100], rec.Body.Bytes())
}

// TestDownloadReturnsFullFile: download serves the complete original file
// bytes with HTTP 200 and the mime from the resolve response.
func TestDownloadReturnsFullFile(t *testing.T) {
	r := newMediaRig(t)
	r.seedAudioResolve()

	rec := r.get(t, "download", "v=1.16.1&c=DSub&id=song-1")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, audioContent(), rec.Body.Bytes())
	assert.Contains(t, rec.Header().Get("Content-Type"), "audio/mpeg")
	assert.Equal(t, `attachment; filename=track-4096.mp3`, rec.Header().Get("Content-Disposition"),
		"download names the saved file")

	streamRec := r.get(t, "stream", "v=1.16.1&c=DSub&id=song-1")
	assert.Empty(t, streamRec.Header().Get("Content-Disposition"), "stream is not an attachment")

	resolveCalls, _ := r.calls()
	require.GreaterOrEqual(t, len(resolveCalls), 1)
	assert.Equal(t, "user-42", resolveCalls[0].UserId)
	assert.Equal(t, "song-1", resolveCalls[0].Id)
	assert.Equal(t, musicapi.MusicResolvePurposeAudio, resolveCalls[0].Purpose)

	// The .view suffix behaves like everywhere else.
	rec = r.get(t, "download.view", "v=1.16.1&id=song-1")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, audioContent(), rec.Body.Bytes())
}

// TestStreamIgnoresMaxBitRateAndFormat is FR-015: maxBitRate and format are
// ignored - the original bytes come back unchanged, with no transcoding
// performed or advertised.
func TestStreamIgnoresMaxBitRateAndFormat(t *testing.T) {
	r := newMediaRig(t)
	r.seedAudioResolve()

	rec := r.get(t, "stream", "v=1.16.1&id=song-1&maxBitRate=64&format=mp3")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, audioContent(), rec.Body.Bytes())

	rec = r.get(t, "download", "v=1.16.1&id=song-1&maxBitRate=320&format=flc")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, audioContent(), rec.Body.Bytes())
}

// TestStreamForeignIdGivesError70: a resolve error (foreign or invisible id)
// is surfaced as a Subsonic error envelope with HTTP 200 and zero audio
// bytes, on both byte endpoints.
func TestStreamForeignIdGivesError70(t *testing.T) {
	r := newMediaRig(t)
	r.setResolve(func(musicapi.MusicResolveRequest) musicapi.MusicResolveResponse {
		return musicapi.MusicResolveResponse{
			Error: &spec.Error{Code: 70, Message: "the requested data was not found"},
		}
	})

	rec := r.get(t, "stream", "v=1.16.1&id=foreign-1")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 70, env.Error.Code)
	assert.Equal(t, "the requested data was not found", env.Error.Message)
	assert.NotContains(t, string(rec.Body.Bytes()), string(audioContent()), "no audio bytes are served on failure")

	resolveCalls, _ := r.calls()
	require.Len(t, resolveCalls, 1)
	assert.Equal(t, "foreign-1", resolveCalls[0].Id)
	assert.Equal(t, musicapi.MusicResolvePurposeAudio, resolveCalls[0].Purpose)

	// download fails the same way: HTTP 200 + failed envelope, no bytes.
	rec = r.get(t, "download", "v=1.16.1&id=foreign-1")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env = decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 70, env.Error.Code)
	assert.NotContains(t, string(rec.Body.Bytes()), string(audioContent()))
}

// TestStreamMissingIdGivesError10: without an id nothing is resolved and the
// required-parameter error is returned.
func TestStreamMissingIdGivesError10(t *testing.T) {
	r := newMediaRig(t)

	rec := r.get(t, "stream", "v=1.16.1&c=DSub")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env := decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 10, env.Error.Code)

	resolveCalls, _ := r.calls()
	assert.Empty(t, resolveCalls, "no resolve runs without an id")

	rec = r.get(t, "download", "v=1.16.1&c=DSub")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	env = decodeXML(t, rec.Body.String())
	assert.Equal(t, "failed", env.Status)
	require.NotNil(t, env.Error)
	assert.Equal(t, 10, env.Error.Code)

	resolveCalls, _ = r.calls()
	assert.Empty(t, resolveCalls)
}
