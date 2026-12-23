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
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"time"
	"umbasa.net/seraph/music/musicapi"

	"github.com/gin-gonic/gin"
	"umbasa.net/seraph/file-provider/fileprovider"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/subsonic/spec"
	"umbasa.net/seraph/thumbnailer/thumbnailer"
	"umbasa.net/seraph/util"
)

// handleGetCoverArt serves one cover art image (R8). It resolves the song,
// album or artist id to a single physical file via seraph.music.resolve
// (purpose "cover"), renders it through the thumbnailer exactly like
// api-gateway/preview does, and serves the bytes. Every failure path -
// including "the item has no cover" - is a Subsonic error envelope with
// HTTP 200 (contracts/subsonic-api.md); raw 4xx/5xx are never returned.
//
// The userId always comes from the authenticated session; the client can
// never steer the access check.
func (h *subsonicHandler) handleGetCoverArt(ctx *gin.Context, params url.Values, userId string) {
	id := params.Get("id")
	if id == "" {
		h.writeResponse(ctx, params, spec.NewError(10, "required parameter missing: %s", "id"))
		return
	}

	// kind=none asks for no cover art: answer it the same way an item
	// without cover art is answered (error 70, data not found).
	if params.Get("kind") == "none" {
		h.writeResponse(ctx, params, spec.NewError(70, "the requested data was not found"))
		return
	}

	// size sets the thumbnail's width and height. Absent or unparseable it
	// falls back to the size the thumbnailer pre-generates, so pre-warmed
	// thumbnails are hit.
	size := thumbnailer.DefaultWarmSize
	if s := params.Get("size"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			size = n
		} else {
			h.log.Warn("ignoring unparseable getCoverArt size", "size", s, "fallback", size)
		}
	}

	resolveReq := musicapi.MusicResolveRequest{
		UserId:  userId,
		Id:      id,
		Purpose: musicapi.MusicResolvePurposeCover,
	}
	resolveRes := musicapi.MusicResolveResponse{}
	if err := messaging.Request(ctx.Request.Context(), h.nc, musicapi.MusicResolveTopic, messaging.Json(&resolveReq), messaging.Json(&resolveRes)); err != nil {
		h.log.Error("cover art resolve failed", "id", id, "error", err)
		h.writeResponse(ctx, params, spec.NewError(0, "internal error"))
		return
	}
	if resolveRes.Error != nil {
		// The resolver's own verdict (e.g. error 70 for a foreign or
		// invisible id) is passed through unchanged.
		h.writeResponse(ctx, params, spec.NewError(resolveRes.Error.Code, "%s", resolveRes.Error.Message))
		return
	}
	if resolveRes.Kind != musicapi.MusicResolveKindFile {
		h.writeResponse(ctx, params, spec.NewError(70, "the requested data was not found"))
		return
	}

	// Render through the thumbnailer, exactly like api-gateway/preview: it
	// normalises embedded art and images alike to JPEG and caches the
	// result keyed by (provider, path, size).
	thumbReq := thumbnailer.ThumbnailRequest{
		ProviderID: resolveRes.ProviderId,
		Path:       resolveRes.Path,
		Width:      size,
		Height:     size,
	}
	thumbRes := thumbnailer.ThumbnailResponse{}
	if err := messaging.Request(ctx.Request.Context(), h.nc, thumbnailer.ThumbnailRequestTopic, &thumbReq, &thumbRes); err != nil {
		h.log.Error("cover art thumbnail request failed", "id", id, "error", err)
		h.writeResponse(ctx, params, spec.NewError(0, "internal error"))
		return
	}
	if thumbRes.Error != "" {
		h.log.Error("cover art thumbnail failed", "id", id, "error", thumbRes.Error)
		h.writeResponse(ctx, params, spec.NewError(0, "internal error"))
		return
	}

	// Serve the rendered thumbnail from its file provider.
	client := fileprovider.NewFileProviderClient(thumbRes.ProviderID, h.nc, h.logger)
	defer client.Close()
	file, err := client.OpenFile(ctx.Request.Context(), thumbRes.Path, os.O_RDONLY, 0)
	if err != nil {
		h.log.Error("error opening cover art thumbnail", "error", err)
		h.writeResponse(ctx, params, spec.NewError(0, "internal error"))
		return
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		h.log.Error("error accessing cover art thumbnail", "error", err)
		h.writeResponse(ctx, params, spec.NewError(0, "internal error"))
		return
	}

	fastReader := &util.FastReader{Reader: file}
	ctx.DataFromReader(http.StatusOK, stat.Size(), thumbnailer.ContentType, fastReader, map[string]string{
		"Cache-Control": "private, max-age=604800",
	})
}

// handleStream serves the original audio bytes of one song (R8, FR-012).
// maxBitRate, format and timeOffset are ignored entirely (FR-015): no
// transcoding is performed or advertised. Every failure path is a Subsonic
// error envelope with HTTP 200 (contracts/subsonic-api.md); raw 4xx/5xx are
// never returned.
//
// The userId always comes from the authenticated session; the client can
// never steer the access check.
func (h *subsonicHandler) handleStream(ctx *gin.Context, params url.Values, userId string) {
	h.serveAudioFile(ctx, params, userId, false)
}

// handleDownload serves the complete original file bytes of one song
// (R8). It is the same code path as handleStream: both differ only in
// client intent.
func (h *subsonicHandler) handleDownload(ctx *gin.Context, params url.Values, userId string) {
	h.serveAudioFile(ctx, params, userId, true)
}

// serveAudioFile resolves the song id via seraph.music.resolve (purpose
// "audio"), opens the resolved physical file and serves it with
// http.ServeContent (Range/206, If-Modified-Since, Content-Length). All
// error detection happens before any byte is served.
func (h *subsonicHandler) serveAudioFile(ctx *gin.Context, params url.Values, userId string, attachment bool) {
	id := params.Get("id")
	if id == "" {
		h.writeResponse(ctx, params, spec.NewError(10, "required parameter missing: %s", "id"))
		return
	}

	resolveReq := musicapi.MusicResolveRequest{
		UserId:  userId,
		Id:      id,
		Purpose: musicapi.MusicResolvePurposeAudio,
	}
	resolveRes := musicapi.MusicResolveResponse{}
	if err := messaging.Request(ctx.Request.Context(), h.nc, musicapi.MusicResolveTopic, messaging.Json(&resolveReq), messaging.Json(&resolveRes)); err != nil {
		h.log.Error("audio resolve failed", "id", id, "error", err)
		h.writeResponse(ctx, params, spec.NewError(0, "internal error"))
		return
	}
	if resolveRes.Error != nil {
		// The resolver's own verdict (e.g. error 70 for a foreign or
		// invisible id) is passed through unchanged.
		h.writeResponse(ctx, params, spec.NewError(resolveRes.Error.Code, "%s", resolveRes.Error.Message))
		return
	}
	if resolveRes.Kind != musicapi.MusicResolveKindFile {
		h.writeResponse(ctx, params, spec.NewError(70, "the requested data was not found"))
		return
	}

	source, err := h.selectMediaSource(ctx, &resolveRes)
	if err != nil {
		h.log.Error("error opening audio file", "id", id, "error", err)
		h.writeResponse(ctx, params, spec.NewError(0, "internal error"))
		return
	}
	defer source.close()

	ctx.Header("Content-Type", source.mime)
	if attachment {
		// download saves the file: name it after the stored file.
		ctx.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(resolveRes.Path)}))
	}
	http.ServeContent(ctx.Writer, ctx.Request, "", source.modTime, source.reader)
}

// mediaSource is an opened audio file with the metadata http.ServeContent
// needs. close releases both the file and its file provider client.
type mediaSource struct {
	reader  io.ReadSeekCloser
	size    int64
	modTime time.Time
	mime    string
	close   func()
}

// selectMediaSource is the single reader-selection seam for audio bytes
// (R8). It always returns the raw file provider file today.
//
// This is where a future transcoder plugs in: when transcoding is
// implemented (maxBitRate / format / timeOffset from the request), this
// function - and only this function - decides which reader serves the bytes.
func (h *subsonicHandler) selectMediaSource(ctx *gin.Context, resolveRes *musicapi.MusicResolveResponse) (*mediaSource, error) {
	client := fileprovider.NewFileProviderClient(resolveRes.ProviderId, h.nc, h.logger)
	file, err := client.OpenFile(ctx.Request.Context(), resolveRes.Path, os.O_RDONLY, 0)
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("error opening audio file: %w", err)
	}

	mime := resolveRes.Mime
	if mime == "" {
		mime = "application/octet-stream"
	}
	return &mediaSource{
		reader:  file,
		size:    resolveRes.Size,
		modTime: time.UnixMilli(resolveRes.ModTime),
		mime:    mime,
		close: func() {
			file.Close()
			client.Close()
		},
	}, nil
}
