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
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.uber.org/fx"
	"umbasa.net/seraph/api-gateway/auth"
	gateway "umbasa.net/seraph/api-gateway/gateway-handler"
	"umbasa.net/seraph/logging"
)

// The Subsonic API key management routes of
// specs/001-subsonic-music-library/contracts/rest-api.md:
//
//	GET    /api/subsonic/api-keys      -> 200 [{id, name, prefix, createdAt, lastUsedAt}], never the key
//	POST   /api/subsonic/api-keys      -> 201 {id, name, prefix, createdAt, key}; key appears only here
//	DELETE /api/subsonic/api-keys/:id  -> 204; 404 for unknown ids and other users' keys
//
// They register on the authenticated apiGroup only: /api/* accepts session,
// bearer and app-password auth, never Subsonic API keys, and creating a key
// requires an interactive Seraph sign-in. The raw key is exposed in the POST
// response and nowhere else (FR-013a); it is never logged.

// maxApiKeyKeyNameChars is the upper bound of SubsonicApiKey.name
// (data-model.md: user label, 1-100 chars). The store (T070) validates the
// same rule, but the route rejects invalid names before touching the store.
const maxApiKeyKeyNameChars = 100

type ApiKeysParams struct {
	fx.In

	Log     *logging.Logger
	Auth    auth.Auth
	ApiKeys auth.ApiKeyStore
}

type ApiKeysResult struct {
	fx.Out

	Handler gateway.GatewayHandler `group:"gatewayhandlers"`
}

// NewApiKeyHandler builds the /api/subsonic/api-keys handler.
func NewApiKeyHandler(p ApiKeysParams) ApiKeysResult {
	return ApiKeysResult{
		Handler: &apiKeysHandler{
			log:     p.Log.GetLogger("subsonic-api-keys"),
			auth:    p.Auth,
			apiKeys: p.ApiKeys,
		},
	}
}

// apiKey is the wire shape shared by all three routes. It deliberately has no
// key field: the raw key is opted into only in the POST response (see
// createdApiKey). auth.ApiKey.Key already carries json:"-", so the stored
// struct is never serialized blindly.
type apiKey struct {
	Id         string `json:"id"`
	Name       string `json:"name"`
	Prefix     string `json:"prefix"`
	CreatedAt  int64  `json:"createdAt"`
	LastUsedAt int64  `json:"lastUsedAt"`
}

// createdApiKey is the POST response: the apiKey fields plus the raw key,
// which the contract lets appear exactly once, here.
type createdApiKey struct {
	apiKey
	Key string `json:"key"`
}

type apiKeysHandler struct {
	log     *slog.Logger
	auth    auth.Auth
	apiKeys auth.ApiKeyStore
}

func (h *apiKeysHandler) Setup(app *gin.Engine, apiGroup *gin.RouterGroup, publicApiGroup *gin.RouterGroup) {
	// The routes live on the authenticated apiGroup only; app and
	// publicApiGroup are deliberately ignored.
	apiGroup.GET("/subsonic/api-keys", func(ctx *gin.Context) { h.list(ctx) })
	apiGroup.POST("/subsonic/api-keys", func(ctx *gin.Context) { h.create(ctx) })
	apiGroup.DELETE("/subsonic/api-keys/:id", func(ctx *gin.Context) { h.delete(ctx) })
}

func (h *apiKeysHandler) list(ctx *gin.Context) {
	userId := h.auth.GetUserId(ctx.Request.Context())

	keys, err := h.apiKeys.List(ctx.Request.Context(), userId)
	if err != nil {
		h.log.Error("while listing api keys", "error", err)
		ctx.AbortWithError(http.StatusInternalServerError, fmt.Errorf("while listing api keys: %w", err))
		return
	}

	// Never null, and never the key: only the metadata fields are marshaled.
	resp := make([]apiKey, 0, len(keys))
	for _, key := range keys {
		resp = append(resp, apiKey{
			Id:         key.Id.Hex(),
			Name:       key.Name,
			Prefix:     key.Prefix,
			CreatedAt:  key.CreatedAt,
			LastUsedAt: key.LastUsedAt,
		})
	}
	ctx.JSON(http.StatusOK, resp)
}

type createApiKeyRequest struct {
	Name string `json:"name"`
}

func (h *apiKeysHandler) create(ctx *gin.Context) {
	req := createApiKeyRequest{}
	if err := ctx.BindJSON(&req); err != nil {
		h.log.Error("while creating api key: error reading request", "error", err)
		ctx.AbortWithError(http.StatusBadRequest, errors.New("invalid body"))
		return
	}

	// The name is a 1-100 character user label (data-model.md
	// SubsonicApiKey.name), counted rune-wise. The store validates too, but
	// the route must not rely on it.
	nameLen := utf8.RuneCountInString(req.Name)
	if nameLen == 0 || nameLen > maxApiKeyKeyNameChars {
		ctx.AbortWithError(http.StatusBadRequest, fmt.Errorf("name must be 1-%d characters long", maxApiKeyKeyNameChars))
		return
	}

	userId := h.auth.GetUserId(ctx.Request.Context())
	key, err := h.apiKeys.Create(ctx.Request.Context(), userId, req.Name)
	if err != nil {
		h.log.Error("while creating api key", "error", err)
		ctx.AbortWithError(http.StatusInternalServerError, fmt.Errorf("while creating api key: %w", err))
		return
	}

	// The raw key is opted in here and nowhere else; key is never logged.
	ctx.JSON(http.StatusCreated, createdApiKey{
		apiKey: apiKey{
			Id:        key.Id.Hex(),
			Name:      key.Name,
			Prefix:    key.Prefix,
			CreatedAt: key.CreatedAt,
		},
		Key: key.Key,
	})
}

func (h *apiKeysHandler) delete(ctx *gin.Context) {
	id, err := bson.ObjectIDFromHex(ctx.Param("id"))
	if err != nil {
		// Malformed input, distinct from the contract's 404 "not found/not
		// yours"; repo convention (spaces) maps this to 400.
		ctx.AbortWithError(http.StatusBadRequest, fmt.Errorf("invalid api key id: %w", err))
		return
	}

	userId := h.auth.GetUserId(ctx.Request.Context())
	deleted, err := h.apiKeys.Delete(ctx.Request.Context(), userId, id)
	if err != nil {
		h.log.Error("while deleting api key", "error", err)
		ctx.AbortWithError(http.StatusInternalServerError, fmt.Errorf("while deleting api key: %w", err))
		return
	}
	if !deleted {
		// Unknown id or another user's key: the store is scoped to userId, so
		// both cases look identical and map to 404 (contracts/rest-api.md).
		ctx.AbortWithStatus(http.StatusNotFound)
		return
	}

	ctx.Status(http.StatusNoContent)
}
