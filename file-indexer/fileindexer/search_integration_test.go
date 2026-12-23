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

package fileindexer_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.uber.org/fx/fxtest"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/file-indexer/fileindexer"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/mongodb"
	"umbasa.net/seraph/spaces/spaces"
	"umbasa.net/seraph/tracing"
)

// searchEnv wires up a fresh database (so tests don't see each other's data),
// a stubbed seraph.spaces.crud (the search resolves the user's Spaces over
// NATS), and a running fileindexer.Search NATS handler backed by it.
type searchEnv struct {
	nc     *nats.Conn
	db     *mongo.Database
	dbName string
}

func setupSearch(t *testing.T, userId string, spaceProviderId string, providerId string, providerPath string) *searchEnv {
	t.Helper()
	return setupSearchProviders(t, userId, []spaces.SpaceFileProvider{
		{SpaceProviderId: spaceProviderId, ProviderId: providerId, Path: providerPath},
	})
}

// setupSearchProviders is setupSearch with an arbitrary list of Space file
// providers (all in the user's single Space; the search flattens them).
func setupSearchProviders(t *testing.T, userId string, fileProviders []spaces.SpaceFileProvider) *searchEnv {
	t.Helper()

	nc, err := nats.Connect(natsServer.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)

	// Stub the Spaces service: answer READ with one Space holding fileProviders.
	crudSub, err := nc.Subscribe(spaces.SpaceCrudTopic, func(msg *nats.Msg) {
		req := spaces.SpaceCrudRequest{}
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			t.Errorf("invalid spaces crud request: %v", err)
			return
		}
		assert.Equal(t, "READ", req.Operation)
		resp := spaces.SpaceCrudResponse{
			Space: []spaces.Space{
				{
					Users:         []string{userId},
					FileProviders: fileProviders,
				},
			},
		}
		data, err := json.Marshal(resp)
		if err != nil {
			t.Errorf("marshalling spaces crud response: %v", err)
			return
		}
		if err := msg.Respond(data); err != nil {
			t.Errorf("responding to spaces crud request: %v", err)
		}
	})
	require.NoError(t, err)
	t.Cleanup(func() { crudSub.Unsubscribe() })

	dbName := fmt.Sprintf("file_indexer_test_%s", uniqueSuffix())

	localV := viper.New()
	localV.Set("mongo.url", mongoUrl)
	localV.Set("mongo.db", dbName)

	migrations, err := fileindexer.NewMigrations(localV)
	require.NoError(t, err) // also applies the migrations, incl. the searchWords text index
	_ = migrations

	res, err := mongodb.NewClient(mongodb.ClientParams{
		Viper:   localV,
		Tracing: tracing.NewNoopTracing(),
		Lc:      fxtest.NewLifecycle(t),
	})
	require.NoError(t, err)

	db := res.Client.Database(dbName)

	logger := logging.New(logging.Params{})
	logger.SetLevel(slog.LevelDebug)

	lc := fxtest.NewLifecycle(t)

	_, err = fileindexer.NewSearch(fileindexer.SearchParams{
		Nc:      nc,
		Db:      db,
		Logger:  logger,
		Tracing: tracing.NewNoopTracing(),
		Mig:     migrations,
		Lc:      lc,
	})
	require.NoError(t, err)

	require.NoError(t, lc.Start(context.Background()))
	t.Cleanup(func() {
		_ = lc.Stop(context.Background())
	})

	return &searchEnv{nc: nc, db: db, dbName: dbName}
}

func (e *searchEnv) seed(t *testing.T, files []seedFile) {
	t.Helper()
	coll := e.db.Collection("files")
	docs := make([]any, 0, len(files))
	for _, f := range files {
		docs = append(docs, bson.M{
			"providerId":    f.providerId,
			"path":          f.path,
			"searchWords":   f.mime, // reused as free text; the test sets it to the query words
			"size":          f.size,
			"modTime":       f.modTime,
			"isDir":         f.isDir,
			"mime":          f.mime,
			"mode":          int64(0),
			"pending":       false,
		})
	}
	_, err := coll.InsertMany(context.Background(), docs)
	require.NoError(t, err)
}

// doSearch performs one search round trip and collects the file replies until "last".
func doSearch(t *testing.T, nc *nats.Conn, req events.SearchRequest) []map[string]any {
	t.Helper()

	if req.RequestId == "" {
		req.RequestId = uniqueSuffix()
	}

	ackChan := make(chan *nats.Msg, 1)
	replyChan := make(chan *nats.Msg, 16)

	ackSub, err := nc.ChanSubscribe(fmt.Sprintf(events.SearchAckTopicPattern, req.RequestId), ackChan)
	require.NoError(t, err)
	defer ackSub.Unsubscribe()

	replySub, err := nc.Subscribe(fmt.Sprintf(events.SearchReplyTopicPattern, req.RequestId), func(msg *nats.Msg) {
		select {
		case replyChan <- msg:
		case <-time.After(10 * time.Second):
		}
	})
	require.NoError(t, err)
	defer replySub.Unsubscribe()

	data, err := json.Marshal(req)
	require.NoError(t, err)
	require.NoError(t, nc.Publish(events.SearchRequestTopic, data))

	select {
	case msg := <-ackChan:
		ack := events.SearchAck{}
		require.NoError(t, json.Unmarshal(msg.Data, &ack))
		assert.True(t, ack.Ack)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for search ack")
	}

	replies := []map[string]any{}
	deadline := time.After(10 * time.Second)
	for {
		select {
		case msg := <-replyChan:
			reply := events.SearchReply{}
			require.NoError(t, json.Unmarshal(msg.Data, &reply))
			assert.Empty(t, reply.Error)
			if reply.Last {
				return replies
			}
			require.Equal(t, events.SearchTypeFiles, reply.Type)
			replies = append(replies, reply.Reply)
		case <-deadline:
			t.Fatal("timed out waiting for search replies")
		}
	}
}

func TestSearchReplyCarriesIsDir(t *testing.T) {
	env := setupSearch(t, "search-user", "test-space", "prov1", "/")

	env.seed(t, []seedFile{
		{providerId: "prov1", path: "/taxes/2024", isDir: true, mime: "taxes"},
		{providerId: "prov1", path: "/taxes/2024/report.pdf", isDir: false, mime: "taxes"},
		{providerId: "prov1", path: "/other/holiday.txt", isDir: false, mime: "holiday"},
	})

	replies := doSearch(t, env.nc, events.SearchRequest{
		UserId: "search-user",
		Query:  "taxes",
		Types:  []string{events.SearchTypeFiles},
	})

	require.Len(t, replies, 2)
	byPath := map[string]map[string]any{}
	for _, reply := range replies {
		byPath[fmt.Sprint(reply["path"])] = reply
	}

	dir, ok := byPath["taxes/2024"]
	require.True(t, ok, "directory hit missing: %v", byPath)
	assert.Equal(t, true, dir["isDir"])
	assert.Equal(t, "test-space", dir["providerId"], "hits are reported in Space coordinates")

	file, ok := byPath["taxes/2024/report.pdf"]
	require.True(t, ok, "file hit missing: %v", byPath)
	assert.Equal(t, false, file["isDir"])
}

// searchPaths returns the "providerId:path" of every reply, sorted.
func searchPaths(replies []map[string]any) []string {
	out := []string{}
	for _, r := range replies {
		out = append(out, fmt.Sprintf("%v:%v", r["providerId"], r["path"]))
	}
	sort.Strings(out)
	return out
}

// A Space root must match at a segment boundary: "/alice" finds itself and its
// children, never the sibling "/alice2" or "/alice-notes".
func TestSearchRootMatchesSegmentBoundaryOnly(t *testing.T) {
	env := setupSearchProviders(t, "search-user", []spaces.SpaceFileProvider{
		{SpaceProviderId: "alice-files", ProviderId: "prov1", Path: "/alice"},
	})

	env.seed(t, []seedFile{
		{providerId: "prov1", path: "/alice", isDir: true, mime: "quartz"},
		{providerId: "prov1", path: "/alice/doc.txt", mime: "quartz"},
		{providerId: "prov1", path: "/alice2/doc.txt", mime: "quartz"},
		{providerId: "prov1", path: "/alice-notes/doc.txt", mime: "quartz"},
	})

	replies := doSearch(t, env.nc, events.SearchRequest{
		UserId: "search-user",
		Query:  "quartz",
		Types:  []string{events.SearchTypeFiles},
	})

	assert.Equal(t, []string{"alice-files:", "alice-files:doc.txt"}, searchPaths(replies))
}

// A Space root is a physical path and may contain regex metacharacters; it must
// be matched literally.
func TestSearchRootWithRegexCharacters(t *testing.T) {
	env := setupSearchProviders(t, "search-user", []spaces.SpaceFileProvider{
		{SpaceProviderId: "odd-files", ProviderId: "prov1", Path: "/a.b (c)"},
	})

	env.seed(t, []seedFile{
		{providerId: "prov1", path: "/a.b (c)/x.txt", mime: "quartz"},
		{providerId: "prov1", path: "/axb c/y.txt", mime: "quartz"},
		{providerId: "prov1", path: "/a.b (c)2/z.txt", mime: "quartz"},
	})

	replies := doSearch(t, env.nc, events.SearchRequest{
		UserId: "search-user",
		Query:  "quartz",
		Types:  []string{events.SearchTypeFiles},
	})

	assert.Equal(t, []string{"odd-files:x.txt"}, searchPaths(replies))
}

// A Space whose ID equals another Space's physical provider ID must not confuse
// the mapping: the hit is reported under the Space it physically belongs to,
// translated exactly once.
func TestSearchSpaceIdEqualsOtherPhysicalProviderId(t *testing.T) {
	env := setupSearchProviders(t, "search-user", []spaces.SpaceFileProvider{
		{SpaceProviderId: "alice-files", ProviderId: "data", Path: "/alice"},
		// Physical provider "alice-files" (a Space ID above) with root "": would
		// wrongly re-map the already translated path if the mapping compared IDs.
		{SpaceProviderId: "other-space", ProviderId: "alice-files", Path: ""},
	})

	env.seed(t, []seedFile{
		{providerId: "data", path: "/alice/x.txt", mime: "quartz"},
	})

	replies := doSearch(t, env.nc, events.SearchRequest{
		UserId: "search-user",
		Query:  "quartz",
		Types:  []string{events.SearchTypeFiles},
	})

	assert.Equal(t, []string{"alice-files:x.txt"}, searchPaths(replies))
}

// Root "/" makes the whole physical provider visible, with Space paths relative
// to the root.
func TestSearchRootSlashMatchesWholeProvider(t *testing.T) {
	env := setupSearch(t, "search-user", "all-files", "prov1", "/")

	env.seed(t, []seedFile{
		{providerId: "prov1", path: "/any/file.txt", mime: "quartz"},
		{providerId: "other", path: "/any/else.txt", mime: "quartz"},
	})

	replies := doSearch(t, env.nc, events.SearchRequest{
		UserId: "search-user",
		Query:  "quartz",
		Types:  []string{events.SearchTypeFiles},
	})

	assert.Equal(t, []string{"all-files:any/file.txt"}, searchPaths(replies))
}
