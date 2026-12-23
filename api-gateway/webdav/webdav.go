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

package webdav

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats.go"
	"go.uber.org/fx"
	"golang.org/x/net/webdav"
	"umbasa.net/seraph/api-gateway/auth"
	"umbasa.net/seraph/api-gateway/gateway-handler"
	"umbasa.net/seraph/file-provider/fileprovider"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/shares/shares"
	"umbasa.net/seraph/spaces/spaces"
)

const PathPrefix = "/dav"

var Module = fx.Module("webdav",
	fx.Provide(
		New,
	),
)

type Params struct {
	fx.In

	Log  *logging.Logger
	Nc   *nats.Conn
	Auth auth.Auth
}

type Result struct {
	fx.Out

	Server  WebDavServer
	Handler gateway.GatewayHandler `group:"gatewayhandlers"`
}

type WebDavServer interface {
	FileSystem() webdav.FileSystem
}

type webDavServer struct {
	logger     *logging.Logger
	nc         *nats.Conn
	auth       auth.Auth
	clients    *sync.Map
	fs         *delegatingFs
	lockSystem webdav.LockSystem
}

// key for request-scoped cache for delegatingFs.resolveSpace()
type spaceResolveCacheKey struct{}

// key for request-scoped cache for delegatingFs.resolveShare()
type shareResolveCacheKey struct{}

// shareRequestCache is the per-request share cache: resolve responses and
// built virtual share roots. Entry checks run concurrently, so it is locked.
type shareRequestCache struct {
	mu       sync.Mutex
	resolved map[string]shares.ShareResolveResponse
	roots    map[string]*shareRootFs
}

func newShareRequestCache() *shareRequestCache {
	return &shareRequestCache{
		resolved: make(map[string]shares.ShareResolveResponse),
		roots:    make(map[string]*shareRootFs),
	}
}

func shareCacheFrom(ctx context.Context) *shareRequestCache {
	return ctx.Value(shareResolveCacheKey{}).(*shareRequestCache)
}

func (c *shareRequestCache) get(key string) (shares.ShareResolveResponse, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	res, ok := c.resolved[key]
	return res, ok
}

func (c *shareRequestCache) put(key string, res shares.ShareResolveResponse) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resolved[key] = res
}

func (c *shareRequestCache) root(shareId string) *shareRootFs {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.roots[shareId]
}

func (c *shareRequestCache) setRoot(shareId string, root *shareRootFs) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.roots[shareId] = root
}

func New(p Params) Result {
	server := &webDavServer{
		logger:     p.Log,
		nc:         p.Nc,
		auth:       p.Auth,
		clients:    &sync.Map{},
		lockSystem: webdav.NewMemLS(),
	}
	log := server.logger.GetLogger("webdav.fs")
	server.fs = &delegatingFs{
		server:  server,
		log:     *log,
		sweeper: newStagingSweeper(log),
	}
	return Result{Server: server, Handler: server}
}

func (server *webDavServer) Setup(app *gin.Engine, apiGroup *gin.RouterGroup, publicApiGroup *gin.RouterGroup) {
	// Gin's router doesn't handle WebDAV methods like PROPFIND, so we must register a global middleware here
	passwordAuth := server.auth.AuthMiddleware(true, "Access to WebDAV")
	handler := withAtomicPut(server.withTransferCheck(withExistingCollectionMkcol(&webdav.Handler{
		Prefix:     PathPrefix,
		FileSystem: server.fs,
		LockSystem: server.lockSystem,
		Logger:     makeLogger(server.logger),
	})))
	app.Use(scoped(PathPrefix, false, func(ctx *gin.Context) {
		// redirect requests to "dav/" to "dav/p/"
		//TODO: doesn't seem to be understood by clients
		trimmed := strings.TrimPrefix(ctx.Request.URL.Path, PathPrefix)
		if trimmed == "" || trimmed == "/" {
			ctx.Redirect(http.StatusPermanentRedirect, PathPrefix+"/p")
		}
	}))
	app.Use(scoped(PathPrefix, false, withDavSecurityHeaders))
	app.Use(scoped(PathPrefix, false, func(ctx *gin.Context) {
		// access to shares "/dav/s" do not require authentication
		if !isSharePath(ctx.Request.URL.Path) {
			passwordAuth(ctx)
		}
	}))
	app.Use(scoped(PathPrefix, false, CacheMiddleware()),
		scoped(PathPrefix, true, func(ctx *gin.Context) {
			spaceCache := make(map[string]spaces.SpaceResolveResponse)
			shareCache := newShareRequestCache()
			r := ctx.Request.WithContext(context.WithValue(ctx.Request.Context(), spaceResolveCacheKey{}, spaceCache))
			r = r.WithContext(context.WithValue(r.Context(), shareResolveCacheKey{}, shareCache))
			w := &fastResponseWriter{ctx.Writer}

			handler.ServeHTTP(w, r)
			ctx.Abort()
		}))
	app.Any("/dav/*path", func(*gin.Context) {
		// dummy method to prevent GIN returning 404
	})
}

// withExistingCollectionMkcol answers MKCOL on a collection that already
// exists with 405 - what webdav.Handler answers as well - but without taking
// its lock first. webdav_client sends a MKCOL for the parent before every
// upload, so concurrent uploads into one folder race for that lock and the
// losers get 423 Locked, failing their upload.
func withExistingCollectionMkcol(h *webdav.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "MKCOL" {
			if name, ok := strings.CutPrefix(r.URL.Path, h.Prefix); ok {
				if info, err := h.FileSystem.Stat(r.Context(), name); err == nil && info.IsDir() {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
			}
		}
		h.ServeHTTP(w, r)
	})
}

// withTransferCheck refuses a MOVE or COPY that cannot succeed before
// [webdav.Handler] sees it, because the handler deletes an existing destination
// first. Requests with a Destination the handler rejects itself are passed on.
func (server *webDavServer) withTransferCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "MOVE" || r.Method == "COPY" {
			check := server.fs.checkMove
			if r.Method == "COPY" {
				check = server.fs.checkCopy
			}
			u, err := url.Parse(r.Header.Get("Destination"))
			src, srcOk := strings.CutPrefix(r.URL.Path, PathPrefix)
			if err == nil && srcOk && (u.Host == "" || u.Host == r.Host) {
				if dst, ok := strings.CutPrefix(u.Path, PathPrefix); ok {
					if err := check(r.Context(), src, dst); err != nil {
						status := http.StatusForbidden
						if errors.Is(err, fs.ErrNotExist) {
							status = http.StatusNotFound
						}
						http.Error(w, http.StatusText(status), status)
						return
					}
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (server *webDavServer) FileSystem() webdav.FileSystem {
	return server.fs
}

func (server *webDavServer) getClient(providerId string) fileprovider.Client {
	client, ok := server.clients.Load(providerId)
	if !ok {
		newClient := fileprovider.NewFileProviderClient(providerId, server.nc, server.logger)
		existingClient, loaded := server.clients.LoadOrStore(providerId, newClient)
		if loaded {
			newClient.Close()
			client = existingClient
		} else {
			client = newClient
		}
	}
	return client.(fileprovider.Client)
}

func CacheMiddleware() func(*gin.Context) {
	return func(ctx *gin.Context) {
		spaceCache := make(map[string]spaces.SpaceResolveResponse)
		shareCache := newShareRequestCache()
		r := ctx.Request.WithContext(context.WithValue(ctx.Request.Context(), spaceResolveCacheKey{}, spaceCache))
		r = r.WithContext(context.WithValue(r.Context(), shareResolveCacheKey{}, shareCache))
		w := &fastResponseWriter{ctx.Writer}
		ctx.Writer = w
		ctx.Request = r
	}
}

// isSharePath reports whether p addresses a share ("/dav/s" or below it).
// "/dav/sX" is a space, not a share, and must still require authentication.
func isSharePath(p string) bool {
	return p == PathPrefix+"/s" || strings.HasPrefix(p, PathPrefix+"/s/")
}

// withDavSecurityHeaders keeps files served under /dav from running script in
// the app's origin: a shared .html file would otherwise execute as the logged-in
// user (stored XSS). nosniff stops browsers from guessing a script type, and
// sandbox gives the document a unique opaque origin. PDFs are exempt from the
// sandbox because Chrome's PDF viewer does not load under it; PDFs do not run
// script in our origin.
func withDavSecurityHeaders(ctx *gin.Context) {
	ctx.Header("X-Content-Type-Options", "nosniff")
	if !strings.EqualFold(path.Ext(ctx.Request.URL.Path), ".pdf") {
		ctx.Header("Content-Security-Policy", "sandbox")
	}
}

func makeLogger(logger *logging.Logger) func(*http.Request, error) {
	log := logger.GetLogger("webdav")
	return func(r *http.Request, err error) {
		if err != nil {
			log.Error(err.Error())
		} else {
			// headers are not logged: they carry credentials (Authorization, Cookie)
			log.Debug("handling request", slog.Group("request", "method", r.Method, "path", r.URL.Path))
		}
	}
}

func scoped(prefix string, abort bool, handler func(*gin.Context)) func(*gin.Context) {
	return func(ctx *gin.Context) {
		if strings.HasPrefix(ctx.Request.URL.Path, prefix) {
			handler(ctx)
			if abort {
				ctx.Abort()
			}
		}
	}
}
