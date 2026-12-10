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
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"umbasa.net/seraph/api-gateway/auth"
	"umbasa.net/seraph/logging"
	music "umbasa.net/seraph/music/music"
)

var natsServer *server.Server

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	setup()
	code := m.Run()
	shutdown()
	os.Exit(code)
}

func setup() {
	opts := &server.Options{
		// random port: a local NATS on 4222 (dev compose) would otherwise
		// make the embedded server fail to start
		Port: server.RANDOM_PORT,
	}
	var err error
	natsServer, err = server.NewServer(opts)
	if err != nil {
		panic(err)
	}

	natsServer.Start()
	if !natsServer.ReadyForConnections(10 * time.Second) {
		panic("embedded NATS server did not become ready")
	}
}

func shutdown() {
	if natsServer != nil {
		natsServer.Shutdown()
		natsServer = nil
	}
}

func connectNats(t *testing.T) *nats.Conn {
	t.Helper()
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

	res := New(Params{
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

// stubMusicService answers the music CRUD topic, recording the requests it
// received so the test can assert on what the gateway sent.
func stubMusicService(t *testing.T, nc *nats.Conn, respond func(music.MusicFolderCrudRequest) music.MusicFolderCrudResponse) *[]music.MusicFolderCrudRequest {
	t.Helper()

	received := make([]music.MusicFolderCrudRequest, 0)

	sub, err := nc.Subscribe(music.MusicFolderCrudTopic, func(msg *nats.Msg) {
		req := music.MusicFolderCrudRequest{}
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

func TestListFolders(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	received := stubMusicService(t, nc, func(req music.MusicFolderCrudRequest) music.MusicFolderCrudResponse {
		return music.MusicFolderCrudResponse{
			Folders: []music.MusicFolderInfo{
				{Id: "folder-1", SpaceProviderId: "nextcloud", Path: "/music", TrackCount: 42, ScanState: music.MusicScanStateIdle},
			},
		}
	})

	resp, err := http.Get(srv.URL + "/api/music/folders")
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, 1, len(*received))
	assert.Equal(t, music.MusicFolderOperationList, (*received)[0].Operation)
	// the user id comes from the authenticated session, never from the client
	assert.Equal(t, "anonymous", (*received)[0].UserId)

	var body music.MusicFolderCrudResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	require.Len(t, body.Folders, 1)
	assert.Equal(t, "folder-1", body.Folders[0].Id)
	assert.Equal(t, int64(42), body.Folders[0].TrackCount)
}

func TestAddFolder(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	received := stubMusicService(t, nc, func(req music.MusicFolderCrudRequest) music.MusicFolderCrudResponse {
		return music.MusicFolderCrudResponse{
			Folders: []music.MusicFolderInfo{
				{Id: "folder-1", SpaceProviderId: "nextcloud", Path: "/music", ScanState: music.MusicScanStateBackfilling},
			},
		}
	})

	resp, err := http.Post(srv.URL+"/api/music/folders", "application/json",
		bytes.NewReader([]byte(`{"spaceProviderId":"nextcloud","path":"/music"}`)))
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusCreated, resp.StatusCode)
	require.Equal(t, 1, len(*received))
	assert.Equal(t, music.MusicFolderOperationAdd, (*received)[0].Operation)
	assert.Equal(t, "nextcloud", (*received)[0].Folder.SpaceProviderId)
	assert.Equal(t, "/music", (*received)[0].Folder.Path)
}

func TestAddFolderRejectsInvalidBody(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"missing spaceProviderId", `{"path":"/music"}`},
		{"empty spaceProviderId", `{"spaceProviderId":"","path":"/music"}`},
		{"missing path", `{"spaceProviderId":"nextcloud"}`},
		{"path not absolute", `{"spaceProviderId":"nextcloud","path":"music"}`},
		{"malformed json", `not json`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nc := connectNats(t)
			app := newMusicApp(t, nc)
			srv := httptest.NewServer(app)
			defer srv.Close()

			received := stubMusicService(t, nc, func(req music.MusicFolderCrudRequest) music.MusicFolderCrudResponse {
				return music.MusicFolderCrudResponse{}
			})

			resp, err := http.Post(srv.URL+"/api/music/folders", "application/json",
				bytes.NewReader([]byte(tc.body)))
			require.NoError(t, err)
			defer resp.Body.Close()

			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
			// body-validation failures never reach NATS
			assert.Equal(t, 0, len(*received))
		})
	}
}

func TestAddFolderForbidden(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	stubMusicService(t, nc, func(req music.MusicFolderCrudRequest) music.MusicFolderCrudResponse {
		return music.MusicFolderCrudResponse{
			Error:      "no access to space",
			ErrorClass: music.MusicFolderErrorClassForbidden,
		}
	})

	resp, err := http.Post(srv.URL+"/api/music/folders", "application/json",
		bytes.NewReader([]byte(`{"spaceProviderId":"nextcloud","path":"/music"}`)))
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
}

func TestAddFolderDuplicate(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	stubMusicService(t, nc, func(req music.MusicFolderCrudRequest) music.MusicFolderCrudResponse {
		return music.MusicFolderCrudResponse{
			Error:      "folder already added",
			ErrorClass: music.MusicFolderErrorClassInvalid,
		}
	})

	resp, err := http.Post(srv.URL+"/api/music/folders", "application/json",
		bytes.NewReader([]byte(`{"spaceProviderId":"nextcloud","path":"/music"}`)))
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusConflict, resp.StatusCode)
}

func TestDeleteFolder(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	received := stubMusicService(t, nc, func(req music.MusicFolderCrudRequest) music.MusicFolderCrudResponse {
		return music.MusicFolderCrudResponse{
			Folders: []music.MusicFolderInfo{{Id: "folder-1", SpaceProviderId: "nextcloud", Path: "/music"}},
		}
	})

	req, err := http.NewRequest(http.MethodDelete, srv.URL+"/api/music/folders/folder-1", nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
	require.Equal(t, 1, len(*received))
	assert.Equal(t, music.MusicFolderOperationRemove, (*received)[0].Operation)
	assert.Equal(t, "folder-1", (*received)[0].Folder.Id)
}

func TestDeleteFolderNotFound(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	stubMusicService(t, nc, func(req music.MusicFolderCrudRequest) music.MusicFolderCrudResponse {
		return music.MusicFolderCrudResponse{
			Error:      "folder not found",
			ErrorClass: music.MusicFolderErrorClassNotFound,
		}
	})

	req, err := http.NewRequest(http.MethodDelete, srv.URL+"/api/music/folders/missing", nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestRescanFolder(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	received := stubMusicService(t, nc, func(req music.MusicFolderCrudRequest) music.MusicFolderCrudResponse {
		return music.MusicFolderCrudResponse{
			Folders: []music.MusicFolderInfo{{Id: "folder-1", SpaceProviderId: "nextcloud", Path: "/music", ScanState: music.MusicScanStateRescanning}},
		}
	})

	resp, err := http.Post(srv.URL+"/api/music/folders/folder-1/rescan", "application/json", nil)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusAccepted, resp.StatusCode)
	require.Equal(t, 1, len(*received))
	assert.Equal(t, music.MusicFolderOperationRescan, (*received)[0].Operation)
	assert.Equal(t, "folder-1", (*received)[0].Folder.Id)
}

func TestRescanFolderBusy(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	stubMusicService(t, nc, func(req music.MusicFolderCrudRequest) music.MusicFolderCrudResponse {
		return music.MusicFolderCrudResponse{
			Error:      "rescan already running",
			ErrorClass: music.MusicFolderErrorClassBusy,
		}
	})

	resp, err := http.Post(srv.URL+"/api/music/folders/folder-1/rescan", "application/json", nil)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusConflict, resp.StatusCode)
}

func TestRescanFolderNotFound(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	stubMusicService(t, nc, func(req music.MusicFolderCrudRequest) music.MusicFolderCrudResponse {
		return music.MusicFolderCrudResponse{
			Error:      "folder not found",
			ErrorClass: music.MusicFolderErrorClassNotFound,
		}
	})

	resp, err := http.Post(srv.URL+"/api/music/folders/missing/rescan", "application/json", nil)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestListFolderUnmappedErrorIs500(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	stubMusicService(t, nc, func(req music.MusicFolderCrudRequest) music.MusicFolderCrudResponse {
		return music.MusicFolderCrudResponse{
			Error:      "something went wrong",
			ErrorClass: music.MusicFolderErrorClassBusy, // not mapped on LIST
		}
	})

	resp, err := http.Get(srv.URL + "/api/music/folders")
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
}

func TestAddFolderUnmappedErrorIs500(t *testing.T) {
	nc := connectNats(t)
	app := newMusicApp(t, nc)
	srv := httptest.NewServer(app)
	defer srv.Close()

	stubMusicService(t, nc, func(req music.MusicFolderCrudRequest) music.MusicFolderCrudResponse {
		return music.MusicFolderCrudResponse{
			Error:      "something went wrong",
			ErrorClass: music.MusicFolderErrorClassNotFound, // not mapped on ADD
		}
	})

	resp, err := http.Post(srv.URL+"/api/music/folders", "application/json",
		bytes.NewReader([]byte(`{"spaceProviderId":"nextcloud","path":"/music"}`)))
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
}
