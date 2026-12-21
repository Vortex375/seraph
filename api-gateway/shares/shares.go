// Copyright © 2024 Benjamin Schmitz

// This file is part of Seraph <https://github.com/Vortex375/seraph>.

// Seraph is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License
// as published by the Free Software Foundation,
// either version 3 of the License, or (at your option) any later version.

// Seraph is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.

// You should have received a copy of the GNU Affero General Public License
// along with Seraph.  If not, see <http://www.gnu.org/licenses/>.

package shares

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats.go"
	"go.uber.org/fx"
	"umbasa.net/seraph/api-gateway/auth"
	"umbasa.net/seraph/api-gateway/gateway-handler"
	"umbasa.net/seraph/entities"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/shares/shares"
)

var Module = fx.Module("shares",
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

	Handler gateway.GatewayHandler `group:"gatewayhandlers"`
}

type sharesHandler struct {
	logger *logging.Logger
	log    *slog.Logger
	nc     *nats.Conn
	auth   auth.Auth
}

func New(p Params) Result {
	return Result{
		Handler: &sharesHandler{
			logger: p.Log,
			log:    p.Log.GetLogger("shares"),
			nc:     p.Nc,
			auth:   p.Auth,
		},
	}
}

const (
	// validationErrorPrefix marks the shares service's validation errors,
	// which the gateway maps to 400 (contracts/shares-api.md).
	validationErrorPrefix = "invalid "
	// notFoundError is the shares service's error string for a share that
	// does not exist or does not belong to the caller.
	notFoundError = "share not found"
)

// abortWithCrudError aborts the request with the status contracts/shares-api.md
// assigns to the shares service's error string: validation errors are 400, a
// missing or foreign share on PUT/DELETE is 404, anything else is 500.
// single enables the 404 mapping for the operations that address a single
// share by id.
func abortWithCrudError(ctx *gin.Context, errMsg string, single bool) {
	switch {
	case strings.HasPrefix(errMsg, validationErrorPrefix):
		ctx.AbortWithError(http.StatusBadRequest, errors.New(errMsg))
	case single && errMsg == notFoundError:
		ctx.AbortWithError(http.StatusNotFound, errors.New(errMsg))
	default:
		ctx.AbortWithError(http.StatusInternalServerError, errors.New(errMsg))
	}
}

// ownedShareResponse is a [shares.Share] as returned to its owner, adding the
// share's creation time derived from its internal ObjectID.
type ownedShareResponse struct {
	shares.Share
	CreatedAt string `json:"createdAt"`
}

// publicShareView is what GET /public-api/shares/:shareId returns: the only
// fields a share recipient needs. It never carries the owner account, the
// internal ObjectID, or the items' provider IDs and paths (FR-023, R6).
type publicShareView struct {
	ShareId     string `json:"shareId"`
	Title       string `json:"title"`
	Description string `json:"description"`
	ReadOnly    bool   `json:"readOnly"`
	IsDir       bool   `json:"isDir"`
}

// readShares performs a READ against the shares service and returns the shares
// it found, aborting the request on transport or service errors. The service
// returns them newest first.
func (h *sharesHandler) readShares(ctx *gin.Context, share *shares.SharePrototype) []shares.Share {
	req := shares.ShareCrudRequest{
		Operation: "READ",
		Share:     entities.MakePrototype(share),
	}

	res := shares.ShareCrudResponse{}
	err := messaging.Request(ctx.Request.Context(), h.nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		ctx.AbortWithError(http.StatusInternalServerError, err)
		return nil
	}

	if res.Error != "" {
		abortWithCrudError(ctx, res.Error, false)
		return nil
	}

	if res.Share == nil {
		// a nil slice encodes as null, which the app cannot iterate
		res.Share = []shares.Share{}
	}
	return res.Share
}

// ownedShares adds each share's creation time, derived from its internal
// ObjectID, to the shares as returned to the owner.
func ownedShares(found []shares.Share) []ownedShareResponse {
	out := make([]ownedShareResponse, 0, len(found))
	for _, s := range found {
		out = append(out, ownedShareResponse{Share: s, CreatedAt: s.Id.Timestamp().Format(time.RFC3339)})
	}
	return out
}

func (h *sharesHandler) Setup(app *gin.Engine, apiGroup *gin.RouterGroup, publicApiGroup *gin.RouterGroup) {
	publicApiGroup.GET("shares/:shareId", func(ctx *gin.Context) {
		shareId := ctx.Param("shareId")

		if shareId == "" {
			ctx.AbortWithError(http.StatusBadRequest, errors.New("shareId is required"))
			return
		}

		share := entities.MakePrototype(&shares.SharePrototype{})

		share.ShareId.Set(shareId)

		found := h.readShares(ctx, share)
		if ctx.IsAborted() {
			return
		}

		views := make([]publicShareView, 0, len(found))
		for _, s := range found {
			views = append(views, publicShareView{
				ShareId:     s.ShareId,
				Title:       s.Title,
				Description: s.Description,
				ReadOnly:    s.ReadOnly,
				// isDir is false only for a share of a single file (R6);
				// every other share - including a share of one folder -
				// opens a folder browser.
				IsDir: !(len(s.Items) == 1 && !s.Items[0].IsDir),
			})
		}
		ctx.JSON(http.StatusOK, views)
	})

	apiGroup.GET("shares", func(ctx *gin.Context) {
		owner := h.auth.GetUserId(ctx.Request.Context())

		share := entities.MakePrototype(&shares.SharePrototype{})

		share.Owner.Set(owner)

		found := h.readShares(ctx, share)
		if ctx.IsAborted() {
			return
		}
		ctx.JSON(http.StatusOK, ownedShares(found))
	})

	apiGroup.GET("shares/:shareId", func(ctx *gin.Context) {
		shareId := ctx.Param("shareId")
		owner := h.auth.GetUserId(ctx.Request.Context())

		share := entities.MakePrototype(&shares.SharePrototype{})

		share.ShareId.Set(shareId)
		share.Owner.Set(owner)

		found := h.readShares(ctx, share)
		if ctx.IsAborted() {
			return
		}
		ctx.JSON(http.StatusOK, ownedShares(found))
	})

	apiGroup.POST("shares", func(ctx *gin.Context) {
		share := entities.MakePrototype(&shares.SharePrototype{})
		err := ctx.BindJSON(share)

		if err != nil {
			h.log.Error("While creating share: error reading request", "error", err)
			ctx.AbortWithError(http.StatusBadRequest, err)
			return
		}

		owner := h.auth.GetUserId(ctx.Request.Context())
		share.Owner.Set(owner)

		req := shares.ShareCrudRequest{
			Operation: "CREATE",
			Share:     share,
		}
		res := shares.ShareCrudResponse{}
		err = messaging.Request(ctx.Request.Context(), h.nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
		if err != nil {
			ctx.AbortWithError(http.StatusInternalServerError, err)
			return
		}

		if res.Error != "" {
			abortWithCrudError(ctx, res.Error, false)
			return
		}

		ctx.JSON(http.StatusCreated, res.Share)
	})

	apiGroup.PUT("shares/:shareId", func(ctx *gin.Context) {
		shareId := ctx.Param("shareId")

		share := entities.MakePrototype(&shares.SharePrototype{})
		err := ctx.BindJSON(share)

		if err != nil {
			h.log.Error("While updating share: error reading request", "error", err)
			ctx.AbortWithError(http.StatusBadRequest, err)
			return
		}

		owner := h.auth.GetUserId(ctx.Request.Context())
		share.Owner.Set(owner)
		share.ShareId.Set(shareId)

		req := shares.ShareCrudRequest{
			Operation: "UPDATE",
			Share:     share,
		}
		res := shares.ShareCrudResponse{}
		err = messaging.Request(ctx.Request.Context(), h.nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
		if err != nil {
			ctx.AbortWithError(http.StatusInternalServerError, err)
			return
		}

		if res.Error != "" {
			abortWithCrudError(ctx, res.Error, true)
			return
		}

		ctx.JSON(http.StatusOK, res.Share)
	})

	apiGroup.DELETE("shares/:shareId", func(ctx *gin.Context) {
		shareId := ctx.Param("shareId")
		share := entities.MakePrototype(&shares.SharePrototype{})
		owner := h.auth.GetUserId(ctx.Request.Context())
		share.ShareId.Set(shareId)
		share.Owner.Set(owner)

		req := shares.ShareCrudRequest{
			Operation: "DELETE",
			Share:     share,
		}
		res := shares.ShareCrudResponse{}
		err := messaging.Request(ctx.Request.Context(), h.nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
		if err != nil {
			ctx.AbortWithError(http.StatusInternalServerError, err)
			return
		}

		if res.Error != "" {
			abortWithCrudError(ctx, res.Error, true)
			return
		}

		ctx.JSON(http.StatusOK, res.Share)
	})

}
