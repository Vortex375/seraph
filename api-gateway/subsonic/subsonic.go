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

// Package subsonic serves the Subsonic API at /subsonic/rest/:method,
// forwarding each call over NATS to the music service (see
// specs/001-subsonic-music-library/contracts/subsonic-api.md and
// contracts/music-nats.md).
package subsonic

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats.go"
	"go.uber.org/fx"
	"umbasa.net/seraph/api-gateway/auth"
	gateway "umbasa.net/seraph/api-gateway/gateway-handler"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/music/music"
	"umbasa.net/seraph/subsonic/spec"
)

var Module = fx.Module("subsonic",
	fx.Provide(
		New,
		NewApiKeyHandler,
	),
)

type Params struct {
	fx.In

	Log  *logging.Logger
	Nc   *nats.Conn
	Auth auth.Auth

	// ApiKeys resolves the client-supplied Subsonic API key (R7 step 1,
	// contracts/subsonic-api.md). It is optional so the gateway starts
	// unchanged until the US2 auth steps (T072) wire the store in; a nil
	// store resolves no key.
	ApiKeys auth.ApiKeyStore `optional:"true"`
}

type Result struct {
	fx.Out

	Handler gateway.GatewayHandler `group:"gatewayhandlers"`
}

type subsonicHandler struct {
	logger *logging.Logger
	log    *slog.Logger
	nc     *nats.Conn
	auth   auth.Auth
	// apiKeys resolves Subsonic API keys for R7 step 1; nil until T072
	// wires the Mongo-backed store in.
	apiKeys auth.ApiKeyStore
}

func New(p Params) Result {
	return Result{
		Handler: &subsonicHandler{
			logger:  p.Log,
			log:     p.Log.GetLogger("subsonic"),
			nc:      p.Nc,
			auth:    p.Auth,
			apiKeys: p.ApiKeys,
		},
	}
}

// authParams are stripped before forwarding: they carry the client's own
// credential material, and the music service only ever acts on the userId
// taken from the authenticated session. (apiKey and u/p/t/s handling itself
// is US2; stripping happens now so nothing credential-shaped is forwarded.)
var authParams = []string{"u", "p", "t", "s", "apiKey"}

func (h *subsonicHandler) Setup(app *gin.Engine, apiGroup *gin.RouterGroup, publicApiGroup *gin.RouterGroup) {
	// The /subsonic prefix keeps the protocol out of the gateway's root
	// namespace (R12); nothing is served at /rest.
	handler := func(ctx *gin.Context) { h.handle(ctx) }
	app.GET("/subsonic/rest/:method", handler)
	app.POST("/subsonic/rest/:method", handler)
}

func (h *subsonicHandler) handle(ctx *gin.Context) {
	// The method is reachable with or without the .view suffix.
	method := strings.TrimSuffix(ctx.Param("method"), ".view")

	params := collectParams(ctx)

	// Common parameter validation.
	version := params.Get("v")
	if version == "" {
		h.writeResponse(ctx, params, spec.NewError(10, "required parameter missing: %s", "v"))
		return
	}
	if _, _, _, ok := parseVersion(version); !ok {
		// A malformed version is treated like a missing one: the client
		// cannot have stated a usable protocol version.
		h.writeResponse(ctx, params, spec.NewError(10, "required parameter missing: %s", "v"))
		return
	}
	// Only versions strictly below 1.0.0 are rejected; any major >= 1 is fine.
	if major, _, _, _ := parseVersion(version); major < 1 {
		h.writeResponse(ctx, params, spec.NewError(20, "incompatible subsonic rest protocol version: %s; client must upgrade", version))
		return
	}
	client := params.Get("c")
	if client == "" {
		// Seraph's own clients may omit c.
		client = "seraph"
	}

	// getOpenSubsonicExtensions is answered by the gateway itself and needs
	// no authentication (OpenSubsonic extension negotiation); it is never
	// forwarded to the music service. Only formPost v1 is advertised so far;
	// apiKeyAuthentication arrives with US2.
	if method == "getOpenSubsonicExtensions" {
		extensions := spec.OpenSubsonicExtensions{
			{Name: "formPost", Versions: []int{1}},
		}
		resp := spec.NewResponse()
		resp.OpenSubsonicExtensions = &extensions
		h.writeResponse(ctx, params, resp)
		return
	}

	// R7 step 3 only: Seraph's existing auth (bearer, app password, session
	// cookie). apiKey and u/p/t/s handling is added in US2. Any HTTP-level
	// auth failure becomes Subsonic error 40, never a raw 4xx/5xx.
	if !h.authenticate(ctx) {
		h.writeResponse(ctx, params, spec.NewError(40, "authentication failed"))
		return
	}
	userId := h.auth.GetUserId(ctx.Request.Context())
	if userId == "" {
		h.writeResponse(ctx, params, spec.NewError(40, "authentication failed"))
		return
	}

	// Forward one request per call, minus the auth parameters.
	for _, p := range authParams {
		params.Del(p)
	}

	// getCoverArt is served by the gateway itself: it resolves the id and
	// serves the rendered image bytes over HTTP, so it is never forwarded to
	// the music service (music does not register it in its dispatch table).
	// Like preview, it runs after the v/c checks and authentication.
	if method == "getCoverArt" {
		h.handleGetCoverArt(ctx, params, userId)
		return
	}

	// stream and download are served by the gateway itself: they resolve
	// the id and serve the original audio bytes over HTTP (with Range
	// support), so they are never forwarded to the music service. Like
	// getCoverArt, they run after the v/c checks and authentication.
	if method == "stream" {
		h.handleStream(ctx, params, userId)
		return
	}
	if method == "download" {
		h.handleDownload(ctx, params, userId)
		return
	}

	req := music.MusicSubsonicRequest{
		UserId: userId,
		Client: client,
		Method: method,
		Params: params,
	}
	res := music.MusicSubsonicResponse{}
	if err := messaging.Request(ctx.Request.Context(), h.nc, music.MusicSubsonicTopic, messaging.Json(&req), messaging.Json(&res)); err != nil {
		h.log.Error("subsonic request failed", "method", method, "error", err)
		h.writeResponse(ctx, params, spec.NewError(0, "internal error"))
		return
	}

	if res.Error != nil {
		resp := spec.NewResponse()
		resp.Status = "failed"
		resp.Error = res.Error
		h.writeResponse(ctx, params, resp)
		return
	}

	// Wrap the music service's payload in a fresh envelope.
	resp := spec.NewResponse()
	if len(res.Body) > 0 && !bytes.Equal(res.Body, []byte("null")) {
		payload := &spec.Response{}
		if err := json.Unmarshal(res.Body, payload); err != nil {
			h.log.Error("malformed subsonic payload", "method", method, "error", err)
			h.writeResponse(ctx, params, spec.NewError(0, "internal error"))
			return
		}
		copyPayload(resp, payload)
	}
	h.writeResponse(ctx, params, resp)
}

// authenticate runs the Seraph auth middleware and maps any failure to false.
// The middleware aborts the request itself (AbortWithError/AbortWithStatus/
// Redirect), so its response writer is swapped for a suppressing one while it
// runs: whatever it would have written is discarded and the caller writes the
// Subsonic error envelope instead.
func (h *subsonicHandler) authenticate(ctx *gin.Context) bool {
	middleware := h.auth.AuthMiddleware(true, "Seraph")

	original := ctx.Writer
	ctx.Writer = newSuppressedResponseWriter()
	ok := middleware(ctx)
	ctx.Writer = original

	return ok && !ctx.IsAborted()
}

// writeResponse encodes the envelope as XML (default) or JSON (f=json),
// always with HTTP 200 - every outcome, including errors, uses the
// subsonic-response envelope.
func (h *subsonicHandler) writeResponse(ctx *gin.Context, params url.Values, resp *spec.Response) {
	if params.Get("f") == "json" {
		ctx.JSON(http.StatusOK, spec.SubsonicResponse{Response: *resp})
	} else {
		ctx.XML(http.StatusOK, resp)
	}
}

// collectParams merges the query string and a form-encoded POST body into one
// url.Values (the OpenSubsonic formPost behaviour); body values win.
func collectParams(ctx *gin.Context) url.Values {
	params := url.Values{}
	for k, vs := range ctx.Request.URL.Query() {
		params[k] = vs
	}
	// ParseForm populates PostForm from the body for form-encoded POSTs.
	if err := ctx.Request.ParseForm(); err != nil {
		// A malformed body contributes no parameters; the common-parameter
		// checks report a missing v if that matters.
		return params
	}
	for k, vs := range ctx.Request.PostForm {
		params[k] = vs
	}
	return params
}

// parseVersion splits a dotted protocol version ("1.16.1") into its numbers;
// ok is false when the string is not a parseable version.
func parseVersion(v string) (major, minor, revision int, ok bool) {
	parts := strings.Split(v, ".")
	if len(parts) > 3 {
		return 0, 0, 0, false
	}
	nums := [3]int{}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return 0, 0, 0, false
		}
		nums[i] = n
	}
	return nums[0], nums[1], nums[2], true
}

// envelopeFields are the fields of spec.Response owned by the envelope;
// everything else is copied from the music service's payload.
var envelopeFields = map[string]bool{
	"XMLName": true,
	"Status":  true,
	"Version": true,
	"XMLNS":   true,
}

func copyPayload(dst, src *spec.Response) {
	srcValue := reflect.ValueOf(src).Elem()
	dstValue := reflect.ValueOf(dst).Elem()
	for i := 0; i < srcValue.NumField(); i++ {
		if envelopeFields[srcValue.Type().Field(i).Name] {
			continue
		}
		dstValue.Field(i).Set(srcValue.Field(i))
	}
}

// suppressedResponseWriter discards everything written to it, so the auth
// middleware's own failure responses (statuses, bodies, headers such as
// WWW-Authenticate) never reach the wire.
type suppressedResponseWriter struct {
	header http.Header
	body   bytes.Buffer
}

func newSuppressedResponseWriter() *suppressedResponseWriter {
	return &suppressedResponseWriter{header: make(http.Header)}
}

func (w *suppressedResponseWriter) Header() http.Header { return w.header }
func (w *suppressedResponseWriter) Write(b []byte) (int, error) {
	return w.body.Write(b)
}
func (w *suppressedResponseWriter) WriteString(s string) (int, error) {
	return w.body.WriteString(s)
}
func (w *suppressedResponseWriter) WriteHeader(statusCode int) {}
func (w *suppressedResponseWriter) WriteHeaderNow()            {}
func (w *suppressedResponseWriter) Status() int                { return http.StatusOK }
func (w *suppressedResponseWriter) Size() int                  { return w.body.Len() }
func (w *suppressedResponseWriter) Written() bool              { return w.body.Len() > 0 }
func (w *suppressedResponseWriter) Flush()                     {}
func (w *suppressedResponseWriter) CloseNotify() <-chan bool {
	return make(chan bool)
}
func (w *suppressedResponseWriter) Pusher() http.Pusher { return nil }
func (w *suppressedResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("subsonic: hijacking not supported")
}

var _ gin.ResponseWriter = (*suppressedResponseWriter)(nil)
