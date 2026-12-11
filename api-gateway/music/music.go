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
	"umbasa.net/seraph/music/musicapi"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats.go"
	"go.uber.org/fx"
	"umbasa.net/seraph/api-gateway/auth"
	"umbasa.net/seraph/api-gateway/gateway-handler"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/messaging"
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
		req := musicapi.MusicFolderCrudRequest{
			Operation: musicapi.MusicFolderOperationList,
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

		// The contract's shape: a bare array, [] when there are no folders.
		folders := res.Folders
		if folders == nil {
			folders = []musicapi.MusicFolderInfo{}
		}
		ctx.JSON(http.StatusOK, folders)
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

		req := musicapi.MusicFolderCrudRequest{
			Operation: musicapi.MusicFolderOperationAdd,
			UserId:    h.auth.GetUserId(ctx.Request.Context()),
			Folder: musicapi.MusicFolderRef{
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

		if len(res.Folders) == 0 {
			ctx.AbortWithError(http.StatusInternalServerError, errors.New("music service returned no folder"))
			return
		}
		ctx.JSON(http.StatusCreated, res.Folders[0])
	})

	apiGroup.DELETE("music/folders/:id", func(ctx *gin.Context) {
		req := musicapi.MusicFolderCrudRequest{
			Operation: musicapi.MusicFolderOperationRemove,
			UserId:    h.auth.GetUserId(ctx.Request.Context()),
			Folder: musicapi.MusicFolderRef{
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
		req := musicapi.MusicFolderCrudRequest{
			Operation: musicapi.MusicFolderOperationRescan,
			UserId:    h.auth.GetUserId(ctx.Request.Context()),
			Folder: musicapi.MusicFolderRef{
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

// errorStatus maps a [musicapi.MusicFolderCrudResponse] to its HTTP status code,
// per the Music Folders table in specs/001-subsonic-music-library/contracts/
// rest-api.md. It returns the success status of the operation when the
// response carries no error. Anything unmapped falls back to 500.
func errorStatus(operation string, res *musicapi.MusicFolderCrudResponse) int {
	switch operation {
	case musicapi.MusicFolderOperationList:
		if res.ErrorClass != "" {
			return http.StatusInternalServerError
		}
		return http.StatusOK
	case musicapi.MusicFolderOperationAdd:
		switch res.ErrorClass {
		case "":
			return http.StatusCreated
		case musicapi.MusicFolderErrorClassForbidden:
			return http.StatusForbidden
		case musicapi.MusicFolderErrorClassInvalid:
			// the folder is already added
			return http.StatusConflict
		}
	case musicapi.MusicFolderOperationRemove:
		switch res.ErrorClass {
		case "":
			return http.StatusNoContent
		case musicapi.MusicFolderErrorClassNotFound:
			return http.StatusNotFound
		}
	case musicapi.MusicFolderOperationRescan:
		switch res.ErrorClass {
		case "":
			return http.StatusAccepted
		case musicapi.MusicFolderErrorClassNotFound:
			return http.StatusNotFound
		case musicapi.MusicFolderErrorClassBusy:
			// a rescan of that folder is already running
			return http.StatusConflict
		}
	}
	return http.StatusInternalServerError
}

// abortServiceError reports a service errorClass as JSON, mirroring the
// gateway's AbortWithStatusJSON convention.
func abortServiceError(ctx *gin.Context, status int, res *musicapi.MusicFolderCrudResponse) {
	ctx.AbortWithStatusJSON(status, gin.H{"error": res.Error, "errorClass": res.ErrorClass})
}

func (h *musicHandler) request(ctx *gin.Context, req *musicapi.MusicFolderCrudRequest) (*musicapi.MusicFolderCrudResponse, error) {
	res := musicapi.MusicFolderCrudResponse{}
	err := messaging.Request(ctx.Request.Context(), h.nc, musicapi.MusicFolderCrudTopic, messaging.Json(req), messaging.Json(&res))
	if err != nil {
		return nil, err
	}
	return &res, nil
}
