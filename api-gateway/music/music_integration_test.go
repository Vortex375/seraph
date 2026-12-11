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

// External test package: the api-gateway/music package's internal tests
// already own TestMain and the embedded-NATS harness, and Go allows only one
// TestMain per test binary, so the integration tests start their embedded
// server lazily instead.
package music_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
	"umbasa.net/seraph/music/musicapi"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"umbasa.net/seraph/api-gateway/auth"
	apigatewaymusic "umbasa.net/seraph/api-gateway/music"
	"umbasa.net/seraph/logging"
)

var (
	natsOnce   sync.Once
	natsServer *server.Server
	natsErr    error
)

func startNats() {
	gin.SetMode(gin.TestMode)
	natsOnce.Do(func() {
		opts := &server.Options{
			// random port: a local NATS on 4222 (dev compose) would otherwise
			// make the embedded server fail to start
			Port: server.RANDOM_PORT,
		}
		natsServer, natsErr = server.NewServer(opts)
		if natsErr != nil {
			return
		}
		natsServer.Start()
		if !natsServer.ReadyForConnections(10 * time.Second) {
			natsErr = assert.AnError
		}
	})
}

func connectNats(t *testing.T) *nats.Conn {
	t.Helper()
	startNats()
	if natsErr != nil {
		t.Fatal(natsErr)
	}
	nc, err := nats.Connect(natsServer.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	return nc
}

func newMusicApp(t *testing.T, nc *nats.Conn) *gin.Engine {
	t.Helper()
	logger := logging.New(logging.Params{})
	config := viper.New()
	config.Set("auth.enabled", false)

	authResult, err := auth.New(auth.Params{
		Log:   logger,
		Viper: config,
	})
	if err != nil {
		t.Fatal(err)
	}

	res := apigatewaymusic.New(apigatewaymusic.Params{
		Log:  logger,
		Nc:   nc,
		Auth: authResult.Auth,
	})

	app := gin.New()
	apiGroup := app.Group("/api")
	publicGroup := app.Group("/public")
	res.Handler.Setup(app, apiGroup, publicGroup)
	return app
}

// stubMusicFolderService answers the music folder CRUD topic (the "music
// provider"), recording the requests it received so the test can assert on
// what the gateway sent.
func stubMusicFolderService(t *testing.T, nc *nats.Conn, respond func(musicapi.MusicFolderCrudRequest) musicapi.MusicFolderCrudResponse) *[]musicapi.MusicFolderCrudRequest {
	t.Helper()

	received := make([]musicapi.MusicFolderCrudRequest, 0)

	sub, err := nc.Subscribe(musicapi.MusicFolderCrudTopic, func(msg *nats.Msg) {
		req := musicapi.MusicFolderCrudRequest{}
		json.Unmarshal(msg.Data, &req)
		received = append(received, req)

		res := respond(req)
		data, _ := json.Marshal(&res)
		msg.Respond(data)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sub.Unsubscribe()
	})

	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}

	return &received
}

func postJSON(t *testing.T, url string, body any) *http.Response {
	t.Helper()
	var reader *bytes.Buffer
	if body == nil {
		reader = bytes.NewBuffer(nil)
	} else {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewBuffer(data)
	}
	resp, err := http.Post(url, "application/json", reader)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestListMusicFoldersUsesAuthenticatedUser(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	received := stubMusicFolderService(t, nc, func(req musicapi.MusicFolderCrudRequest) musicapi.MusicFolderCrudResponse {
		return musicapi.MusicFolderCrudResponse{
			Folders: []musicapi.MusicFolderInfo{
				{
					Id:              "folder-1",
					SpaceProviderId: "space-1",
					Path:            "/music",
					TrackCount:      42,
					ScanState:       musicapi.MusicScanStateIdle,
				},
			},
		}
	})

	resp, err := http.Get(srv.URL + "/api/music/folders")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, 1, len(*received))
	// the user id comes from the authenticated session, never from the client
	assert.Equal(t, "anonymous", (*received)[0].UserId)
	assert.Equal(t, musicapi.MusicFolderOperationList, (*received)[0].Operation)

	// the contract: a bare array of folders
	var body []musicapi.MusicFolderInfo
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	require.Len(t, body, 1)
	assert.Equal(t, "folder-1", body[0].Id)
	assert.Equal(t, "space-1", body[0].SpaceProviderId)
	assert.Equal(t, "/music", body[0].Path)
	assert.Equal(t, int64(42), body[0].TrackCount)
	assert.Equal(t, musicapi.MusicScanStateIdle, body[0].ScanState)
}

func TestAddMusicFolder(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	received := stubMusicFolderService(t, nc, func(req musicapi.MusicFolderCrudRequest) musicapi.MusicFolderCrudResponse {
		return musicapi.MusicFolderCrudResponse{
			Folders: []musicapi.MusicFolderInfo{
				{
					Id:              "folder-1",
					SpaceProviderId: "space-1",
					Path:            "/music",
					ScanState:       musicapi.MusicScanStateBackfilling,
				},
			},
		}
	})

	resp := postJSON(t, srv.URL+"/api/music/folders", map[string]string{
		"spaceProviderId": "space-1",
		"path":            "/music",
	})
	defer resp.Body.Close()

	assert.Equal(t, http.StatusCreated, resp.StatusCode)
	require.Equal(t, 1, len(*received))
	assert.Equal(t, musicapi.MusicFolderOperationAdd, (*received)[0].Operation)
	assert.Equal(t, "anonymous", (*received)[0].UserId)
	assert.Equal(t, "space-1", (*received)[0].Folder.SpaceProviderId)
	assert.Equal(t, "/music", (*received)[0].Folder.Path)

	// the contract: the created folder object itself
	var resBody musicapi.MusicFolderInfo
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&resBody))
	assert.Equal(t, "folder-1", resBody.Id)
	assert.Equal(t, musicapi.MusicScanStateBackfilling, resBody.ScanState)
}

func TestAddMusicFolderAlreadyAdded(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	received := stubMusicFolderService(t, nc, func(req musicapi.MusicFolderCrudRequest) musicapi.MusicFolderCrudResponse {
		// the music provider reports a duplicate ADD as errorClass Invalid
		return musicapi.MusicFolderCrudResponse{
			Error:      "folder already added",
			ErrorClass: musicapi.MusicFolderErrorClassInvalid,
		}
	})

	resp := postJSON(t, srv.URL+"/api/music/folders", map[string]string{
		"spaceProviderId": "space-1",
		"path":            "/music",
	})
	defer resp.Body.Close()

	// rest-api.md requires 409 for an already-added folder
	assert.Equal(t, http.StatusConflict, resp.StatusCode)
	require.Equal(t, 1, len(*received))
	assert.Equal(t, musicapi.MusicFolderOperationAdd, (*received)[0].Operation)
	assert.Equal(t, "anonymous", (*received)[0].UserId)
	assert.Equal(t, "space-1", (*received)[0].Folder.SpaceProviderId)
	assert.Equal(t, "/music", (*received)[0].Folder.Path)
}

func TestAddMusicFolderForbidden(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	received := stubMusicFolderService(t, nc, func(req musicapi.MusicFolderCrudRequest) musicapi.MusicFolderCrudResponse {
		return musicapi.MusicFolderCrudResponse{
			Error:      "no access to space",
			ErrorClass: musicapi.MusicFolderErrorClassForbidden,
		}
	})

	resp := postJSON(t, srv.URL+"/api/music/folders", map[string]string{
		"spaceProviderId": "space-1",
		"path":            "/music",
	})
	defer resp.Body.Close()

	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	require.Equal(t, 1, len(*received))
	assert.Equal(t, musicapi.MusicFolderOperationAdd, (*received)[0].Operation)
	assert.Equal(t, "anonymous", (*received)[0].UserId)
	assert.Equal(t, "space-1", (*received)[0].Folder.SpaceProviderId)
	assert.Equal(t, "/music", (*received)[0].Folder.Path)
}

func TestAddMusicFolderRejectsMalformedRequests(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"malformed json", `{"spaceProviderId":`},
		{"missing spaceProviderId", `{"path": "/music"}`},
		{"missing path", `{"spaceProviderId": "space-1"}`},
		{"path not absolute", `{"spaceProviderId": "space-1", "path": "music"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nc := connectNats(t)
			app := newMusicApp(t, nc)
			srv := httptest.NewServer(app)
			defer srv.Close()

			received := stubMusicFolderService(t, nc, func(req musicapi.MusicFolderCrudRequest) musicapi.MusicFolderCrudResponse {
				return musicapi.MusicFolderCrudResponse{}
			})

			resp, err := http.Post(srv.URL+"/api/music/folders", "application/json", bytes.NewBufferString(tt.body))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()

			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
			// malformed requests are rejected locally and never reach the
			// music provider
			assert.Equal(t, 0, len(*received))
		})
	}
}

func TestDeleteMusicFolder(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	received := stubMusicFolderService(t, nc, func(req musicapi.MusicFolderCrudRequest) musicapi.MusicFolderCrudResponse {
		return musicapi.MusicFolderCrudResponse{
			Folders: []musicapi.MusicFolderInfo{{Id: "folder-1", SpaceProviderId: "space-1", Path: "/music"}},
		}
	})

	req, err := http.NewRequest(http.MethodDelete, srv.URL+"/api/music/folders/folder-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
	require.Equal(t, 1, len(*received))
	assert.Equal(t, musicapi.MusicFolderOperationRemove, (*received)[0].Operation)
	assert.Equal(t, "anonymous", (*received)[0].UserId)
	assert.Equal(t, "folder-1", (*received)[0].Folder.Id)
}

func TestDeleteMusicFolderNotFound(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	received := stubMusicFolderService(t, nc, func(req musicapi.MusicFolderCrudRequest) musicapi.MusicFolderCrudResponse {
		return musicapi.MusicFolderCrudResponse{
			Error:      "folder not found",
			ErrorClass: musicapi.MusicFolderErrorClassNotFound,
		}
	})

	req, err := http.NewRequest(http.MethodDelete, srv.URL+"/api/music/folders/missing", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	require.Equal(t, 1, len(*received))
	assert.Equal(t, musicapi.MusicFolderOperationRemove, (*received)[0].Operation)
	assert.Equal(t, "anonymous", (*received)[0].UserId)
	assert.Equal(t, "missing", (*received)[0].Folder.Id)
}

func TestRescanMusicFolder(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	received := stubMusicFolderService(t, nc, func(req musicapi.MusicFolderCrudRequest) musicapi.MusicFolderCrudResponse {
		return musicapi.MusicFolderCrudResponse{
			Folders: []musicapi.MusicFolderInfo{
				{Id: "folder-1", SpaceProviderId: "space-1", Path: "/music", ScanState: musicapi.MusicScanStateRescanning},
			},
		}
	})

	resp := postJSON(t, srv.URL+"/api/music/folders/folder-1/rescan", nil)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusAccepted, resp.StatusCode)
	require.Equal(t, 1, len(*received))
	assert.Equal(t, musicapi.MusicFolderOperationRescan, (*received)[0].Operation)
	assert.Equal(t, "anonymous", (*received)[0].UserId)
	assert.Equal(t, "folder-1", (*received)[0].Folder.Id)

	var resBody musicapi.MusicFolderCrudResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&resBody))
	require.Len(t, resBody.Folders, 1)
	assert.Equal(t, musicapi.MusicScanStateRescanning, resBody.Folders[0].ScanState)
}

func TestRescanMusicFolderNotFound(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	received := stubMusicFolderService(t, nc, func(req musicapi.MusicFolderCrudRequest) musicapi.MusicFolderCrudResponse {
		return musicapi.MusicFolderCrudResponse{
			Error:      "folder not found",
			ErrorClass: musicapi.MusicFolderErrorClassNotFound,
		}
	})

	resp := postJSON(t, srv.URL+"/api/music/folders/missing/rescan", nil)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	require.Equal(t, 1, len(*received))
	assert.Equal(t, musicapi.MusicFolderOperationRescan, (*received)[0].Operation)
	assert.Equal(t, "anonymous", (*received)[0].UserId)
	assert.Equal(t, "missing", (*received)[0].Folder.Id)
}

func TestRescanMusicFolderBusy(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	received := stubMusicFolderService(t, nc, func(req musicapi.MusicFolderCrudRequest) musicapi.MusicFolderCrudResponse {
		return musicapi.MusicFolderCrudResponse{
			Error:      "rescan already running",
			ErrorClass: musicapi.MusicFolderErrorClassBusy,
		}
	})

	resp := postJSON(t, srv.URL+"/api/music/folders/folder-1/rescan", nil)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusConflict, resp.StatusCode)
	require.Equal(t, 1, len(*received))
	assert.Equal(t, musicapi.MusicFolderOperationRescan, (*received)[0].Operation)
	assert.Equal(t, "anonymous", (*received)[0].UserId)
	assert.Equal(t, "folder-1", (*received)[0].Folder.Id)
}

func TestListMusicFoldersEmptyIsAnEmptyArray(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	stubMusicFolderService(t, nc, func(req musicapi.MusicFolderCrudRequest) musicapi.MusicFolderCrudResponse {
		return musicapi.MusicFolderCrudResponse{}
	})

	resp, err := http.Get(srv.URL + "/api/music/folders")
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.JSONEq(t, "[]", string(raw))
}
