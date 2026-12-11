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

package music_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"
	"umbasa.net/seraph/music/musicapi"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.uber.org/fx/fxtest"
	"umbasa.net/seraph/audio-metadata/audiometadata"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/mongodb"
	"umbasa.net/seraph/music/music"
	"umbasa.net/seraph/spaces/spaces"
	"umbasa.net/seraph/tracing"
)

var natsServer *server.Server
var mongoContainer testcontainers.Container
var mongoUrl string
var migrations music.Migrations
var v *viper.Viper

// setupOnce/setupErr make the integration environment LAZY: setup runs at
// the first test that actually needs it (requireIntegration), so pure unit
// tests (music_test.go, subsonic_test.go and the like) run - and integration
// tests skip with a clear reason - on a machine with no Docker daemon,
// instead of the whole package panicking in TestMain before any test ran.
var (
	setupOnce sync.Once
	setupErr  error
)

// natsStoreDir is this run's own JetStream store: a shared one (os.TempDir())
// keeps streams across runs and packages, so stale messages from an earlier
// run - or another package's tests - get consumed here.
var natsStoreDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "seraph-nats-")
	if err != nil {
		panic(err)
	}
	natsStoreDir = dir
	code := m.Run()
	shutdown()
	os.RemoveAll(natsStoreDir)
	os.Exit(code)
}

// requireIntegration brings up the shared integration environment on first
// use and skips the calling test when it cannot be brought up (no Docker
// daemon, no container runtime). Every integration test calls this first.
func requireIntegration(t *testing.T) {
	t.Helper()
	setupOnce.Do(func() {
		setupErr = setup()
	})
	if setupErr != nil {
		t.Skipf("integration environment unavailable: %v", setupErr)
	}
}

func setup() error {
	opts := &server.Options{
		JetStream: true,
		StoreDir:  natsStoreDir,
		// random port: a local NATS on 4222 (dev compose) would otherwise
		// make every integration test skip
		Port: server.RANDOM_PORT,
	}
	var err error
	natsServer, err = server.NewServer(opts)
	if err != nil {
		return fmt.Errorf("embedded NATS: %w", err)
	}

	natsServer.Start()
	if !natsServer.ReadyForConnections(10 * time.Second) {
		return fmt.Errorf("embedded NATS server did not become ready")
	}

	req := testcontainers.ContainerRequest{
		Image:        "mongo:8",
		ExposedPorts: []string{"27017/tcp"},
	}

	mongoContainer, err = testcontainers.GenericContainer(context.Background(), testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	if err != nil {
		return fmt.Errorf("starting mongo testcontainer (is Docker available?): %w", err)
	}

	endpoint, err := mongoContainer.Endpoint(context.Background(), "")
	if err != nil {
		return fmt.Errorf("mongo testcontainer endpoint: %w", err)
	}

	mongoUrl = fmt.Sprintf("mongodb://%s/", endpoint)

	v = viper.New()
	v.Set("mongo.url", mongoUrl)
	v.Set("mongo.db", "music_test")

	migrations, err = music.NewMigrations(v)
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	return nil
}

func shutdown() {
	if natsServer != nil {
		natsServer.Shutdown()
		natsServer = nil
	}
	if mongoContainer != nil {
		testcontainers.TerminateContainer(mongoContainer)
	}
}

// getMusicProvider builds a MusicProvider against the shared integration
// environment, modelled on gallery's getGalleryProvider.
func getMusicProvider(t *testing.T) (*music.MusicProvider, *nats.Conn, *mongo.Database) {
	t.Helper()

	nc, err := nats.Connect(natsServer.ClientURL())
	if err != nil {
		t.Fatal(err)
	}

	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}

	res, err := mongodb.NewClient(mongodb.ClientParams{
		Viper:   v,
		Tracing: tracing.NewNoopTracing(),
		Lc:      fxtest.NewLifecycle(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	mongoClient := res.Client

	logger := logging.New(logging.Params{})
	logger.SetLevel(slog.LevelDebug)
	db := mongoClient.Database("music_test")

	mv := viper.New()

	res2, err := music.New(music.Params{
		Viper:   mv,
		Nc:      nc,
		Js:      js,
		Logger:  logger,
		Tracing: tracing.NewNoopTracing(),
		Db:      db,
		Mig:     migrations,
	})
	if err != nil {
		t.Fatal(err)
	}

	return res2.MusicProvider, nc, db
}

// startMusicProvider brings up the provider together with a stub `spaces`
// service. accessible lists the spaceProviderIds the stub resolves for a given
// user; anything else resolves empty, which is how `spaces` reports "no access".
func startMusicProvider(t *testing.T, accessible map[string][]string) (*nats.Conn, *mongo.Database) {
	t.Helper()

	provider, nc, db := getMusicProvider(t)

	if err := provider.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		provider.Stop()
		nc.Close()
	})

	subscribeSpaceResolve(t, nc, accessible)

	return nc, db
}

// subscribeSpaceResolve installs the stub Space resolver every music test
// needs (Space -> physical provider mapping).
func subscribeSpaceResolve(t *testing.T, nc *nats.Conn, accessible map[string][]string) {
	t.Helper()

	sub, err := nc.Subscribe(spaces.SpaceResolveTopic, func(msg *nats.Msg) {
		req := spaces.SpaceResolveRequest{}
		json.Unmarshal(msg.Data, &req)

		resp := spaces.SpaceResolveResponse{}
		for _, spaceProviderId := range accessible[req.UserId] {
			if spaceProviderId == req.SpaceProviderId {
				resp.ProviderId = "physical-" + spaceProviderId
				resp.Path = "/mounted/" + spaceProviderId
				break
			}
		}

		data, _ := json.Marshal(&resp)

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
}

// fakeAudioTags installs a stub audio-metadata responder on
// [audiometadata.TagsRequestTopic] (seraph.audio.tags). The map is keyed by
// providerId + "/" + path; requests for keys in the map are answered with the
// mapped TagsResponse, unmapped paths with an error of class NotFound (the
// same shape the real service reports for a missing file). The protocol is
// Avro (generated structs), not JSON.
func fakeAudioTags(t *testing.T, nc *nats.Conn, tags map[string]audiometadata.TagsResponse) {
	t.Helper()

	sub, err := nc.Subscribe(audiometadata.TagsRequestTopic, func(msg *nats.Msg) {
		req := audiometadata.TagsRequest{}
		if err := req.Unmarshal(msg.Data); err != nil {
			t.Errorf("fakeAudioTags: decoding TagsRequest: %v", err)
			return
		}

		key := req.ProviderID + "/" + req.Path
		resp, ok := tags[key]
		if !ok {
			resp = audiometadata.TagsResponse{
				Error:      "not found",
				ErrorClass: audiometadata.ErrorClassNotFound,
			}
		}

		data, err := resp.Marshal()
		if err != nil {
			t.Errorf("fakeAudioTags: marshalling TagsResponse: %v", err)
			return
		}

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
}

// subsonicCall sends one Subsonic API call through MusicSubsonicTopic, the
// way the api-gateway does, and returns the response.
func subsonicCall(t *testing.T, nc *nats.Conn, userId, method string, params map[string][]string) *musicapi.MusicSubsonicResponse {
	t.Helper()

	res := musicapi.MusicSubsonicResponse{}
	err := messaging.Request(context.Background(), nc, musicapi.MusicSubsonicTopic,
		messaging.Json(&musicapi.MusicSubsonicRequest{
			UserId: userId,
			Client: "seraph-test",
			Method: method,
			Params: params,
		}),
		messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	return &res
}

// TestSubsonicCallPing is the harness smoke test: provider up, space-resolve
// stub up, one ping through MusicSubsonicTopic.
func TestSubsonicCallPing(t *testing.T) {
	requireIntegration(t)

	nc, _ := startMusicProvider(t, map[string][]string{})

	res := subsonicCall(t, nc, "pino", "ping", nil)

	require.Nil(t, res.Error)
}
