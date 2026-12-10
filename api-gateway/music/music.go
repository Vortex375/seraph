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

package music

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats.go"
	"go.uber.org/fx"
	"umbasa.net/seraph/api-gateway/auth"
	"umbasa.net/seraph/api-gateway/gateway-handler"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/messaging"
	music "umbasa.net/seraph/music/music"
)

var Module = fx.Module("music",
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

type musicHandler struct {
	log  *slog.Logger
	nc   *nats.Conn
	auth auth.Auth
}

// addMusicFolderRequest is the request body for adding a music folder. The
// folder is given in Space terms, exactly as picked in the folder picker. The
// owning user is never taken from the body - always from the authenticated
// session.
type addMusicFolderRequest struct {
	SpaceProviderId string `json:"spaceProviderId"`
	Path            string `json:"path"`
}

func New(p Params) Result {
	return Result{
		Handler: &musicHandler{
			log:  p.Log.GetLogger("music"),
			nc:   p.Nc,
			auth: p.Auth,
		},
	}
}

func (h *musicHandler) Setup(app *gin.Engine, apiGroup *gin.RouterGroup, publicApiGroup *gin.RouterGroup) {
	apiGroup.GET("music/folders", func(ctx *gin.Context) {
		req := music.MusicFolderCrudRequest{
			Operation: music.MusicFolderOperationList,
			UserId:    h.auth.GetUserId(ctx.Request.Context()),
		}

		res, err := h.request(ctx, &req)
		if err != nil {
			ctx.AbortWithError(http.StatusInternalServerError, err)
			return
		}

		if status := errorStatus(req.Operation, res); status != http.StatusOK {
			abortServiceError(ctx, status, res)
			return
		}

		ctx.JSON(http.StatusOK, res)
	})

	apiGroup.POST("music/folders", func(ctx *gin.Context) {
		body := addMusicFolderRequest{}
		if err := ctx.BindJSON(&body); err != nil {
			h.log.Error("while adding music folder: error reading request", "error", err)
			ctx.AbortWithError(http.StatusBadRequest, errors.New("invalid body"))
			return
		}

		if body.SpaceProviderId == "" {
			ctx.AbortWithError(http.StatusBadRequest, errors.New("spaceProviderId is required"))
			return
		}
		if body.Path == "" || !strings.HasPrefix(body.Path, "/") {
			ctx.AbortWithError(http.StatusBadRequest, errors.New("path is required and must start with '/'"))
			return
		}

		req := music.MusicFolderCrudRequest{
			Operation: music.MusicFolderOperationAdd,
			UserId:    h.auth.GetUserId(ctx.Request.Context()),
			Folder: music.MusicFolderRef{
				SpaceProviderId: body.SpaceProviderId,
				Path:            body.Path,
			},
		}

		res, err := h.request(ctx, &req)
		if err != nil {
			ctx.AbortWithError(http.StatusInternalServerError, err)
			return
		}

		if status := errorStatus(req.Operation, res); status != http.StatusCreated {
			abortServiceError(ctx, status, res)
			return
		}

		ctx.JSON(http.StatusCreated, res)
	})

	apiGroup.DELETE("music/folders/:id", func(ctx *gin.Context) {
		req := music.MusicFolderCrudRequest{
			Operation: music.MusicFolderOperationRemove,
			UserId:    h.auth.GetUserId(ctx.Request.Context()),
			Folder: music.MusicFolderRef{
				Id: ctx.Param("id"),
			},
		}

		res, err := h.request(ctx, &req)
		if err != nil {
			ctx.AbortWithError(http.StatusInternalServerError, err)
			return
		}

		if status := errorStatus(req.Operation, res); status != http.StatusNoContent {
			abortServiceError(ctx, status, res)
			return
		}

		ctx.AbortWithStatus(http.StatusNoContent)
	})

	apiGroup.POST("music/folders/:id/rescan", func(ctx *gin.Context) {
		req := music.MusicFolderCrudRequest{
			Operation: music.MusicFolderOperationRescan,
			UserId:    h.auth.GetUserId(ctx.Request.Context()),
			Folder: music.MusicFolderRef{
				Id: ctx.Param("id"),
			},
		}

		res, err := h.request(ctx, &req)
		if err != nil {
			ctx.AbortWithError(http.StatusInternalServerError, err)
			return
		}

		if status := errorStatus(req.Operation, res); status != http.StatusAccepted {
			abortServiceError(ctx, status, res)
			return
		}

		ctx.JSON(http.StatusAccepted, res)
	})
}

// errorStatus maps a [music.MusicFolderCrudResponse] to its HTTP status code,
// per the Music Folders table in specs/001-subsonic-music-library/contracts/
// rest-api.md. It returns the success status of the operation when the
// response carries no error. Anything unmapped falls back to 500.
func errorStatus(operation string, res *music.MusicFolderCrudResponse) int {
	switch operation {
	case music.MusicFolderOperationList:
		if res.ErrorClass != "" {
			return http.StatusInternalServerError
		}
		return http.StatusOK
	case music.MusicFolderOperationAdd:
		switch res.ErrorClass {
		case "":
			return http.StatusCreated
		case music.MusicFolderErrorClassForbidden:
			return http.StatusForbidden
		case music.MusicFolderErrorClassInvalid:
			// the folder is already added
			return http.StatusConflict
		}
	case music.MusicFolderOperationRemove:
		switch res.ErrorClass {
		case "":
			return http.StatusNoContent
		case music.MusicFolderErrorClassNotFound:
			return http.StatusNotFound
		}
	case music.MusicFolderOperationRescan:
		switch res.ErrorClass {
		case "":
			return http.StatusAccepted
		case music.MusicFolderErrorClassNotFound:
			return http.StatusNotFound
		case music.MusicFolderErrorClassBusy:
			// a rescan of that folder is already running
			return http.StatusConflict
		}
	}
	return http.StatusInternalServerError
}

// abortServiceError reports a service errorClass as JSON, mirroring the
// gateway's AbortWithStatusJSON convention.
func abortServiceError(ctx *gin.Context, status int, res *music.MusicFolderCrudResponse) {
	ctx.AbortWithStatusJSON(status, gin.H{"error": res.Error, "errorClass": res.ErrorClass})
}

func (h *musicHandler) request(ctx *gin.Context, req *music.MusicFolderCrudRequest) (*music.MusicFolderCrudResponse, error) {
	res := music.MusicFolderCrudResponse{}
	err := messaging.Request(ctx.Request.Context(), h.nc, music.MusicFolderCrudTopic, messaging.Json(req), messaging.Json(&res))
	if err != nil {
		return nil, err
	}
	return &res, nil
}
