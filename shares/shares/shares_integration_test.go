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

package shares_test

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/testcontainers/testcontainers-go"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.uber.org/fx/fxtest"
	"umbasa.net/seraph/entities"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/mongodb"
	"umbasa.net/seraph/shares/shares"
	"umbasa.net/seraph/spaces/spaces"
	"umbasa.net/seraph/tracing"
)

var natsServer *server.Server
var mongoContainer testcontainers.Container
var mongoUrl string
var sharesMigrations shares.Migrations
var spacesMigrations spaces.Migrations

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
	setup()
	code := m.Run()
	shutdown()
	os.RemoveAll(natsStoreDir)
	os.Exit(code)
}

func setup() {
	opts := &server.Options{
		Port:      server.RANDOM_PORT,
		JetStream: true,
		StoreDir:  natsStoreDir,
	}
	var err error
	natsServer, err = server.NewServer(opts)
	if err != nil {
		panic(err)
	}

	natsServer.Start()

	req := testcontainers.ContainerRequest{
		Image:        "mongo:8",
		ExposedPorts: []string{"27017/tcp"},
	}

	mongoContainer, err = testcontainers.GenericContainer(context.Background(), testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	if err != nil {
		panic(err)
	}

	endpoint, err := mongoContainer.Endpoint(context.Background(), "")
	if err != nil {
		panic(err)
	}

	mongoUrl = fmt.Sprintf("mongodb://%s/", endpoint)

	v := viper.New()
	v.Set("mongo.url", mongoUrl)
	v.Set("mongo.db", "shares_test")

	sharesMigrations, err = shares.NewMigrations(v)
	if err != nil {
		panic(err)
	}

	v.Set("mongo.db", "spaces_test")
	spacesMigrations, err = spaces.NewMigrations(v)
	if err != nil {
		panic(err)
	}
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

func getSharesProvider(t *testing.T) (*shares.SharesProvider, *nats.Conn, *mongo.Database) {
	nc, err := nats.Connect(natsServer.ClientURL())
	if err != nil {
		t.Fatal(err)
	}

	v := viper.New()
	v.Set("mongo.url", mongoUrl)
	v.Set("mongo.db", "shares_test")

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
	db := mongoClient.Database("shares_test")

	res2, _ := shares.New(shares.Params{
		Nc:      nc,
		Logger:  logger,
		Tracing: tracing.NewNoopTracing(),
		Db:      db,
		Mig:     sharesMigrations,
	})

	return res2.SharesProvider, nc, db
}

func getSpacesProvider(t *testing.T) (*spaces.SpacesProvider, *nats.Conn, *mongo.Database) {
	nc, err := nats.Connect(natsServer.ClientURL())
	if err != nil {
		t.Fatal(err)
	}

	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}

	v := viper.New()
	v.Set("mongo.url", mongoUrl)
	v.Set("mongo.db", "spaces_test")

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
	db := mongoClient.Database("spaces_test")

	res2, _ := spaces.New(spaces.Params{
		Nc:      nc,
		Js:      js,
		Logger:  logger,
		Tracing: tracing.NewNoopTracing(),
		Db:      db,
		Mig:     spacesMigrations,
	})

	return res2.SpacesProvider, nc, db
}

// objectIDWithTimestamp builds an ObjectID whose timestamp is ts, so tests can
// control creation order deterministically (ObjectID timestamps only have
// second granularity).
func objectIDWithTimestamp(t *testing.T, ts time.Time) bson.ObjectID {
	t.Helper()
	var bytes [12]byte
	binary.BigEndian.PutUint32(bytes[0:4], uint32(ts.Unix()))
	for i := 4; i < 12; i++ {
		bytes[i] = byte(i * 7)
	}
	id, err := bson.ObjectIDFromHex(hex.EncodeToString(bytes[:]))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestShareCrud(t *testing.T) {
	sharesProvider, nc, _ := getSharesProvider(t)

	sharesProvider.Start()
	defer sharesProvider.Stop()

	// CREATE

	req := shares.ShareCrudRequest{
		Operation: "CREATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}

	req.Share.ShareId.Set("test")
	req.Share.Owner.Set("user")
	req.Share.Title.Set("some title")
	req.Share.Description.Set("some description")
	req.Share.Items.Set([]shares.ShareItem{{
		ProviderId: "foo",
		Path:       "/bar/baz",
		IsDir:      true,
		Recursive:  true,
	}})

	res := shares.ShareCrudResponse{}
	err := messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.NotNil(t, res.Share)
	assert.Equal(t, 1, len(res.Share))
	assert.Equal(t, "test", res.Share[0].ShareId)
	assert.Equal(t, "user", res.Share[0].Owner)
	assert.Equal(t, "some title", res.Share[0].Title)
	assert.Equal(t, "some description", res.Share[0].Description)
	assert.Equal(t, []shares.ShareItem{{
		ProviderId: "foo",
		Path:       "/bar/baz",
		IsDir:      true,
		Recursive:  true,
	}}, res.Share[0].Items)

	// CREATE duplicate -> expect error

	req = shares.ShareCrudRequest{
		Operation: "CREATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}

	req.Share.ShareId.Set("test")
	req.Share.Owner.Set("user")
	req.Share.Title.Set("some title")
	req.Share.Description.Set("some description")
	req.Share.Items.Set([]shares.ShareItem{{
		ProviderId: "foo",
		Path:       "/bar/baz",
		IsDir:      true,
		Recursive:  true,
	}})

	err = messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.NotEqual(t, "", res.Error)

	// UPDATE

	req = shares.ShareCrudRequest{
		Operation: "UPDATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}

	req.Share.ShareId.Set("test")
	req.Share.Owner.Set("user")
	req.Share.Title.Set("some other title")
	req.Share.Description.Set("some other description")

	err = messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.NotNil(t, res.Share)
	assert.Equal(t, 1, len(res.Share))
	assert.Equal(t, "test", res.Share[0].ShareId)
	assert.Equal(t, "user", res.Share[0].Owner)
	assert.Equal(t, "some other title", res.Share[0].Title)
	assert.Equal(t, "some other description", res.Share[0].Description)
	assert.Equal(t, []shares.ShareItem{{
		ProviderId: "foo",
		Path:       "/bar/baz",
		IsDir:      true,
		Recursive:  true,
	}}, res.Share[0].Items)

	// READ

	req = shares.ShareCrudRequest{
		Operation: "READ",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test")

	err = messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.NotNil(t, res.Share)
	assert.Equal(t, 1, len(res.Share))
	assert.Equal(t, "test", res.Share[0].ShareId)
	assert.Equal(t, "user", res.Share[0].Owner)
	assert.Equal(t, "some other title", res.Share[0].Title)
	assert.Equal(t, "some other description", res.Share[0].Description)
	assert.Equal(t, []shares.ShareItem{{
		ProviderId: "foo",
		Path:       "/bar/baz",
		IsDir:      true,
		Recursive:  true,
	}}, res.Share[0].Items)

	// DELETE

	req = shares.ShareCrudRequest{
		Operation: "DELETE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test")
	req.Share.Owner.Set("user")

	err = messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)

	// READ again -> expect not found
	req = shares.ShareCrudRequest{
		Operation: "READ",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test")

	err = messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))

	assert.Equal(t, "", res.Error)
	assert.NotNil(t, res.Share)
	assert.Equal(t, 0, len(res.Share))
}

// TestShareCreateValidation covers the items validation rules from
// data-model.md: CREATE rejects a missing, empty, oversized or malformed
// items list, and UPDATE rejects the same on its items.
func TestShareCreateValidation(t *testing.T) {
	sharesProvider, nc, _ := getSharesProvider(t)

	sharesProvider.Start()
	defer sharesProvider.Stop()

	create := func(shareId string, items []shares.ShareItem, setItems bool) shares.ShareCrudResponse {
		req := shares.ShareCrudRequest{
			Operation: "CREATE",
			Share:     entities.MakePrototype(&shares.SharePrototype{}),
		}
		req.Share.ShareId.Set(shareId)
		req.Share.Owner.Set("user")
		if setItems {
			req.Share.Items.Set(items)
		}
		res := shares.ShareCrudResponse{}
		err := messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	// a body without items is rejected
	res := create("validation-no-items", nil, false)
	assert.NotEqual(t, "", res.Error)
	assert.True(t, strings.HasPrefix(res.Error, "invalid "), "validation errors carry the invalid prefix: %q", res.Error)

	// an empty items list is rejected
	res = create("validation-empty-items", []shares.ShareItem{}, true)
	assert.NotEqual(t, "", res.Error)
	assert.True(t, strings.HasPrefix(res.Error, "invalid "))

	// more than 1000 items is rejected
	tooMany := make([]shares.ShareItem, 1001)
	for i := range tooMany {
		tooMany[i] = shares.ShareItem{ProviderId: "foo", Path: fmt.Sprintf("/items/%04d", i)}
	}
	res = create("validation-too-many-items", tooMany, true)
	assert.NotEqual(t, "", res.Error)
	assert.True(t, strings.HasPrefix(res.Error, "invalid "))

	// a duplicate providerId+path is rejected
	res = create("validation-duplicate-item", []shares.ShareItem{
		{ProviderId: "foo", Path: "/bar/baz"},
		{ProviderId: "foo", Path: "/bar/baz"},
	}, true)
	assert.NotEqual(t, "", res.Error)
	assert.True(t, strings.HasPrefix(res.Error, "invalid "))

	// an empty path is rejected
	res = create("validation-empty-path", []shares.ShareItem{
		{ProviderId: "foo", Path: ""},
	}, true)
	assert.NotEqual(t, "", res.Error)
	assert.True(t, strings.HasPrefix(res.Error, "invalid "))

	// an empty providerId is rejected
	res = create("validation-empty-provider", []shares.ShareItem{
		{ProviderId: "", Path: "/bar/baz"},
	}, true)
	assert.NotEqual(t, "", res.Error)
	assert.True(t, strings.HasPrefix(res.Error, "invalid "))

	// UPDATE validates its items the same way
	req := shares.ShareCrudRequest{
		Operation: "UPDATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("validation-empty-items")
	req.Share.Owner.Set("user")
	req.Share.Items.Set([]shares.ShareItem{})
	res = shares.ShareCrudResponse{}
	err := messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	assert.NotEqual(t, "", res.Error)
	assert.True(t, strings.HasPrefix(res.Error, "invalid "))

	// exactly 1000 items is fine
	exactly := make([]shares.ShareItem, 1000)
	for i := range exactly {
		exactly[i] = shares.ShareItem{ProviderId: "foo", Path: fmt.Sprintf("/items/%04d", i)}
	}
	res = create("validation-max-items", exactly, true)
	assert.Equal(t, "", res.Error)
	assert.Equal(t, 1, len(res.Share))

	// clean up the created share
	req = shares.ShareCrudRequest{
		Operation: "DELETE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("validation-max-items")
	req.Share.Owner.Set("user")
	res = shares.ShareCrudResponse{}
	err = messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, "", res.Error)
}

// TestShareUpdateOwnership is the R7 regression test: user B's UPDATE of user
// A's share must change nothing and leave the owner as A. On the pre-fix code
// this test fails: the update matched on shareId alone and $set the caller's
// owner, reassigning the share.
func TestShareUpdateOwnership(t *testing.T) {
	sharesProvider, nc, _ := getSharesProvider(t)

	sharesProvider.Start()
	defer sharesProvider.Stop()

	// CREATE as user-a
	req := shares.ShareCrudRequest{
		Operation: "CREATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("r7-share")
	req.Share.Owner.Set("user-a")
	req.Share.Title.Set("a's title")
	req.Share.Items.Set([]shares.ShareItem{{
		ProviderId: "foo",
		Path:       "/bar/baz",
		IsDir:      false,
		Recursive:  false,
	}})

	res := shares.ShareCrudResponse{}
	err := messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, "", res.Error)

	// UPDATE by user-b, who knows only the shareId: nothing may change
	req = shares.ShareCrudRequest{
		Operation: "UPDATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("r7-share")
	req.Share.Owner.Set("user-b")
	req.Share.Title.Set("hijacked")
	req.Share.Items.Set([]shares.ShareItem{{
		ProviderId: "bar",
		Path:       "/stolen",
		IsDir:      true,
		Recursive:  true,
	}})

	res = shares.ShareCrudResponse{}
	err = messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	assert.NotEqual(t, "", res.Error, "user-b's update of user-a's share must not match")

	// READ back: the share is untouched and still owned by user-a
	req = shares.ShareCrudRequest{
		Operation: "READ",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("r7-share")

	res = shares.ShareCrudResponse{}
	err = messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, "", res.Error)
	assert.Equal(t, 1, len(res.Share))
	assert.Equal(t, "user-a", res.Share[0].Owner)
	assert.Equal(t, "a's title", res.Share[0].Title)
	assert.Equal(t, []shares.ShareItem{{
		ProviderId: "foo",
		Path:       "/bar/baz",
		IsDir:      false,
		Recursive:  false,
	}}, res.Share[0].Items)

	// the owner's own update works and keeps the owner
	req = shares.ShareCrudRequest{
		Operation: "UPDATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("r7-share")
	req.Share.Owner.Set("user-a")
	req.Share.Title.Set("a's new title")

	res = shares.ShareCrudResponse{}
	err = messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, "", res.Error)
	assert.Equal(t, 1, len(res.Share))
	assert.Equal(t, "user-a", res.Share[0].Owner)
	assert.Equal(t, "a's new title", res.Share[0].Title)

	// an UPDATE without an owner is refused: the service enforces R7 itself
	// rather than trusting the caller
	req = shares.ShareCrudRequest{
		Operation: "UPDATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("r7-share")
	req.Share.Title.Set("no owner")

	res = shares.ShareCrudResponse{}
	err = messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	assert.NotEqual(t, "", res.Error)

	// and so is a DELETE without an owner
	req = shares.ShareCrudRequest{
		Operation: "DELETE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("r7-share")

	res = shares.ShareCrudResponse{}
	err = messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	assert.NotEqual(t, "", res.Error)

	// clean up
	req = shares.ShareCrudRequest{
		Operation: "DELETE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("r7-share")
	req.Share.Owner.Set("user-a")

	res = shares.ShareCrudResponse{}
	err = messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, "", res.Error)
}

// TestShareReadSorted covers that an owner's READ returns the shares newest
// first (sorted by _id descending).
func TestShareReadSorted(t *testing.T) {
	sharesProvider, nc, db := getSharesProvider(t)

	sharesProvider.Start()
	defer sharesProvider.Stop()

	ctx := context.Background()

	now := time.Now()
	ids := []bson.ObjectID{
		objectIDWithTimestamp(t, now.Add(-3*time.Minute)),
		objectIDWithTimestamp(t, now.Add(-2*time.Minute)),
		objectIDWithTimestamp(t, now.Add(-1*time.Minute)),
	}

	docs := make([]any, 0, len(ids))
	for i, id := range ids {
		docs = append(docs, bson.M{
			"_id":      id,
			"shareId":  fmt.Sprintf("sorted-%d", i),
			"owner":    "sort-user",
			"title":    fmt.Sprintf("share %d", i),
			"readOnly": true,
			"items": []bson.M{{
				"providerId": "foo",
				"path":       fmt.Sprintf("/p%d", i),
				"isDir":      false,
				"recursive":  false,
			}},
		})
	}
	_, err := db.Collection("shares").InsertMany(ctx, docs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for i := range ids {
			db.Collection("shares").DeleteOne(ctx, bson.M{"shareId": fmt.Sprintf("sorted-%d", i)})
		}
	})

	// READ by owner: newest first
	req := shares.ShareCrudRequest{
		Operation: "READ",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.Owner.Set("sort-user")

	res := shares.ShareCrudResponse{}
	err = messaging.Request(ctx, nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, 3, len(res.Share))
	assert.Equal(t, "sorted-2", res.Share[0].ShareId)
	assert.Equal(t, "sorted-1", res.Share[1].ShareId)
	assert.Equal(t, "sorted-0", res.Share[2].ShareId)
}

// shareDoc is the stored shape of a share, with pointers for the fields the
// 000002 migration must remove, so the test can assert on their absence.
type shareDoc struct {
	ShareId     string             `bson:"shareId"`
	Owner       string             `bson:"owner"`
	Title       string             `bson:"title"`
	Description string             `bson:"description"`
	ReadOnly    bool               `bson:"readOnly"`
	Items       []shares.ShareItem `bson:"items"`
	ProviderId  *string            `bson:"providerId"`
	Path        *string            `bson:"path"`
	IsDir       *bool              `bson:"isDir"`
	Recursive   *bool              `bson:"recursive"`
}

// TestShareMigration000002 runs the real 000002 up and down migrations against
// a throwaway database: an old-shape document becomes one with a single items
// entry and the top-level target fields are gone; the migration is idempotent;
// the down migration restores the old shape and deletes multi-item shares.
func TestShareMigration000002(t *testing.T) {
	ctx := context.Background()

	const migrationDb = "shares_migration_test"

	client, err := mongo.Connect(options.Client().ApplyURI(mongoUrl))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		client.Database(migrationDb).Drop(context.Background())
		client.Disconnect(context.Background())
	})

	db := client.Database(migrationDb)

	applyMigrations := func() {
		v := viper.New()
		v.Set("mongo.url", mongoUrl)
		v.Set("mongo.db", migrationDb)
		_, err := shares.NewMigrations(v)
		if err != nil {
			t.Fatal(err)
		}
	}

	// a fresh database runs 000001 and 000002
	applyMigrations()

	insertOldShape := func(shareId, providerId, itemPath string, isDir, recursive bool) {
		_, err := db.Collection("shares").InsertOne(ctx, bson.M{
			"shareId":     shareId,
			"owner":       "user",
			"title":       "Legacy",
			"description": "",
			"providerId":  providerId,
			"path":        itemPath,
			"recursive":   recursive,
			"readOnly":    false,
			"isDir":       isDir,
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	// an old-shape document, as written before the items change
	insertOldShape("legacy-1", "foo", "/bar/baz", true, true)

	// rewind the migration version so 000002 runs again on existing data
	rewind := func() {
		_, err := db.Collection("schema_migrations").UpdateOne(ctx, bson.M{},
			bson.M{"$set": bson.M{"version": 1, "dirty": false}})
		if err != nil {
			t.Fatal(err)
		}
	}

	rewind()
	applyMigrations()

	// the old-shape document is migrated
	doc := shareDoc{}
	err = db.Collection("shares").FindOne(ctx, bson.M{"shareId": "legacy-1"}).Decode(&doc)
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, []shares.ShareItem{{
		ProviderId: "foo",
		Path:       "/bar/baz",
		IsDir:      true,
		Recursive:  true,
	}}, doc.Items)
	assert.Nil(t, doc.ProviderId)
	assert.Nil(t, doc.Path)
	assert.Nil(t, doc.IsDir)
	assert.Nil(t, doc.Recursive)

	// idempotence: a second old-shape document is migrated, the first is
	// untouched (the filter skips already-migrated documents)
	insertOldShape("legacy-2", "bar", "/qux", false, false)
	rewind()
	applyMigrations()

	doc = shareDoc{}
	err = db.Collection("shares").FindOne(ctx, bson.M{"shareId": "legacy-1"}).Decode(&doc)
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, []shares.ShareItem{{
		ProviderId: "foo",
		Path:       "/bar/baz",
		IsDir:      true,
		Recursive:  true,
	}}, doc.Items)
	assert.Nil(t, doc.ProviderId)

	doc = shareDoc{}
	err = db.Collection("shares").FindOne(ctx, bson.M{"shareId": "legacy-2"}).Decode(&doc)
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, []shares.ShareItem{{
		ProviderId: "bar",
		Path:       "/qux",
		IsDir:      false,
		Recursive:  false,
	}}, doc.Items)
	assert.Nil(t, doc.ProviderId)
	assert.Nil(t, doc.Path)
	assert.Nil(t, doc.IsDir)
	assert.Nil(t, doc.Recursive)

	// re-applying at the current version is a no-op
	applyMigrations()

	// the down migration: a multi-item share cannot be expressed in the old
	// shape and is deleted; single-item shares are restored
	_, err = db.Collection("shares").InsertOne(ctx, bson.M{
		"shareId":  "legacy-multi",
		"owner":    "user",
		"title":    "Multi",
		"readOnly": false,
		"items": []bson.M{
			{"providerId": "foo", "path": "/a", "isDir": false, "recursive": false},
			{"providerId": "bar", "path": "/b", "isDir": true, "recursive": true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	downData, err := os.ReadFile("migrations/000002_share_items.down.json")
	if err != nil {
		t.Fatal(err)
	}
	var cmds []bson.D
	err = bson.UnmarshalExtJSON(downData, true, &cmds)
	if err != nil {
		t.Fatal(err)
	}
	// run the down migration twice: it is idempotent
	for range 2 {
		for _, cmd := range cmds {
			err = db.RunCommand(ctx, cmd).Err()
			if err != nil {
				t.Fatal(err)
			}
		}
	}

	// the multi-item share is gone
	count, err := db.Collection("shares").CountDocuments(ctx, bson.M{"shareId": "legacy-multi"})
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, int64(0), count)

	// the single-item shares are restored to the old shape
	doc = shareDoc{}
	err = db.Collection("shares").FindOne(ctx, bson.M{"shareId": "legacy-1"}).Decode(&doc)
	if err != nil {
		t.Fatal(err)
	}
	assert.NotNil(t, doc.ProviderId)
	assert.Equal(t, "foo", *doc.ProviderId)
	assert.NotNil(t, doc.Path)
	assert.Equal(t, "/bar/baz", *doc.Path)
	assert.NotNil(t, doc.IsDir)
	assert.True(t, *doc.IsDir)
	assert.NotNil(t, doc.Recursive)
	assert.True(t, *doc.Recursive)
	assert.Nil(t, doc.Items)

	doc = shareDoc{}
	err = db.Collection("shares").FindOne(ctx, bson.M{"shareId": "legacy-2"}).Decode(&doc)
	if err != nil {
		t.Fatal(err)
	}
	assert.NotNil(t, doc.ProviderId)
	assert.Equal(t, "bar", *doc.ProviderId)
	assert.NotNil(t, doc.Path)
	assert.Equal(t, "/qux", *doc.Path)
	assert.NotNil(t, doc.IsDir)
	assert.False(t, *doc.IsDir)
	assert.NotNil(t, doc.Recursive)
	assert.False(t, *doc.Recursive)
	assert.Nil(t, doc.Items)
}

func TestShareResolve(t *testing.T) {
	sharesProvider, nc, _ := getSharesProvider(t)

	sharesProvider.Start()
	defer sharesProvider.Stop()

	spacesProvider, nc, _ := getSpacesProvider(t)

	spacesProvider.Start()
	defer spacesProvider.Stop()

	// CREATE space
	spaceReq := spaces.SpaceCrudRequest{
		Operation: "CREATE",
		Space:     entities.MakePrototype(&spaces.SpacePrototype{}),
	}
	spaceReq.Space.Users.Set([]string{"user"})
	spaceReq.Space.FileProviders.Set([]spaces.SpaceFileProvider{
		{
			SpaceProviderId: "foo",
			ProviderId:      "foo-resolved",
			Path:            "/",
			ReadOnly:        false,
		},
		{
			SpaceProviderId: "foo-with-path",
			ProviderId:      "foo-resolved",
			Path:            "/space/path",
			ReadOnly:        false,
		},
		{
			SpaceProviderId: "foo-read-only",
			ProviderId:      "foo-resolved",
			Path:            "/",
			ReadOnly:        true,
		},
	})
	err := messaging.RequestVoid(context.Background(), nc, string(spaces.SpaceCrudTopic), messaging.Json(&spaceReq))
	if err != nil {
		t.Fatal(err)
	}

	// CREATE

	req := shares.ShareCrudRequest{
		Operation: "CREATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test")
	req.Share.Owner.Set("user")
	req.Share.Items.Set([]shares.ShareItem{{
		ProviderId: "foo",
		Path:       "/bar/baz",
		IsDir:      true,
		Recursive:  false,
	}})
	req.Share.ReadOnly.Set(false)

	err = messaging.RequestVoid(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req))
	if err != nil {
		t.Fatal(err)
	}

	// CREATE - with-space-path

	req = shares.ShareCrudRequest{
		Operation: "CREATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test-space-with-path")
	req.Share.Owner.Set("user")
	req.Share.Items.Set([]shares.ShareItem{{
		ProviderId: "foo-with-path",
		Path:       "/bar/baz",
		IsDir:      true,
		Recursive:  true,
	}})
	req.Share.ReadOnly.Set(false)

	err = messaging.RequestVoid(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req))
	if err != nil {
		t.Fatal(err)
	}

	// CREATE - readonly

	req = shares.ShareCrudRequest{
		Operation: "CREATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test-read-only")
	req.Share.Owner.Set("user")
	req.Share.Items.Set([]shares.ShareItem{{
		ProviderId: "foo",
		Path:       "/bar/baz",
		IsDir:      true,
		Recursive:  true,
	}})
	req.Share.ReadOnly.Set(true)

	err = messaging.RequestVoid(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req))
	if err != nil {
		t.Fatal(err)
	}

	// CREATE - with-readonly-space

	req = shares.ShareCrudRequest{
		Operation: "CREATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test-space-read-only")
	req.Share.Owner.Set("user")
	req.Share.Items.Set([]shares.ShareItem{{
		ProviderId: "foo-read-only",
		Path:       "/bar/baz",
		IsDir:      true,
		Recursive:  true,
	}})
	req.Share.ReadOnly.Set(false)

	err = messaging.RequestVoid(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req))
	if err != nil {
		t.Fatal(err)
	}

	// CREATE - readonly-with-readonly-space

	req = shares.ShareCrudRequest{
		Operation: "CREATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test-readonly-space-readonly")
	req.Share.Owner.Set("user")
	req.Share.Items.Set([]shares.ShareItem{{
		ProviderId: "foo-read-only",
		Path:       "/bar/baz",
		IsDir:      true,
		Recursive:  true,
	}})
	req.Share.ReadOnly.Set(true)

	err = messaging.RequestVoid(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req))
	if err != nil {
		t.Fatal(err)
	}

	// resolve empty path of a one-folder share: one entry, no providerId

	resolveReq := shares.ShareResolveRequest{
		ShareId: "test",
	}

	res := shares.ShareResolveResponse{}
	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "", res.ProviderId)
	assert.Equal(t, "", res.Path)
	assert.Equal(t, []shares.ShareEntry{{Name: "baz", IsDir: true}}, res.Entries)

	// resolve inside the item

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test",
		Path:    "baz/file.txt",
	}

	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "foo-resolved", res.ProviderId)
	assert.Equal(t, "/bar/baz/file.txt", res.Path)
	assert.False(t, res.ReadOnly)

	// resolve subfolder -> share not recursive -> expect not found

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test",
		Path:    "baz/sub/file.txt",
	}

	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "", res.ProviderId)
	assert.Equal(t, "", res.Path)

	// UPDATE make recursive

	req = shares.ShareCrudRequest{
		Operation: "UPDATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}

	req.Share.ShareId.Set("test")
	req.Share.Owner.Set("user")
	req.Share.Items.Set([]shares.ShareItem{{
		ProviderId: "foo",
		Path:       "/bar/baz",
		IsDir:      true,
		Recursive:  true,
	}})

	err = messaging.RequestVoid(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req))
	if err != nil {
		t.Fatal(err)
	}

	// resolve subfolder

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test",
		Path:    "baz/sub/file.txt",
	}

	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "foo-resolved", res.ProviderId)
	assert.Equal(t, "/bar/baz/sub/file.txt", res.Path)
	assert.False(t, res.ReadOnly)

	// resolve subfolder in space subfolder

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test-space-with-path",
		Path:    "baz/sub/file.txt",
	}

	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "foo-resolved", res.ProviderId)
	assert.Equal(t, "/space/path/bar/baz/sub/file.txt", res.Path)
	assert.False(t, res.ReadOnly)

	// resolve read-only share

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test-read-only",
		Path:    "baz/sub/file.txt",
	}

	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "foo-resolved", res.ProviderId)
	assert.Equal(t, "/bar/baz/sub/file.txt", res.Path)
	assert.True(t, res.ReadOnly)

	// resolve read-only space

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test-space-read-only",
		Path:    "baz/sub/file.txt",
	}

	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "foo-resolved", res.ProviderId)
	assert.Equal(t, "/bar/baz/sub/file.txt", res.Path)
	assert.True(t, res.ReadOnly)

	// resolve read-only share and read-only space

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test-readonly-space-readonly",
		Path:    "baz/sub/file.txt",
	}

	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "foo-resolved", res.ProviderId)
	assert.Equal(t, "/bar/baz/sub/file.txt", res.Path)
	assert.True(t, res.ReadOnly)

	// --- root rules (T003) ---

	// CREATE - one file: the root is the file itself

	req = shares.ShareCrudRequest{
		Operation: "CREATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test-one-file")
	req.Share.Owner.Set("user")
	req.Share.Items.Set([]shares.ShareItem{{
		ProviderId: "foo",
		Path:       "/docs/report.pdf",
		IsDir:      false,
		Recursive:  false,
	}})
	req.Share.ReadOnly.Set(false)

	err = messaging.RequestVoid(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req))
	if err != nil {
		t.Fatal(err)
	}

	// a one-file share's empty path gives the file's triple

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test-one-file",
	}

	res = shares.ShareResolveResponse{}
	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "foo-resolved", res.ProviderId)
	assert.Equal(t, "/docs/report.pdf", res.Path)
	assert.False(t, res.ReadOnly)
	assert.Empty(t, res.Entries)

	// any sub-path of a one-file share is not found

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test-one-file",
		Path:    "report.pdf/extra",
	}

	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "", res.ProviderId)
	assert.Equal(t, "", res.Path)
	assert.Empty(t, res.Entries)

	// CREATE - three items, two of them named IMG_1.jpg

	req = shares.ShareCrudRequest{
		Operation: "CREATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test-multi")
	req.Share.Owner.Set("user")
	req.Share.Items.Set([]shares.ShareItem{
		{ProviderId: "foo", Path: "/photos/IMG_1.jpg", IsDir: false, Recursive: false},
		{ProviderId: "foo", Path: "/archive/IMG_1.jpg", IsDir: false, Recursive: false},
		{ProviderId: "foo", Path: "/Docs", IsDir: true, Recursive: true},
	})
	req.Share.ReadOnly.Set(false)

	err = messaging.RequestVoid(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req))
	if err != nil {
		t.Fatal(err)
	}

	// the root lists one entry per item, with deduplicated names

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test-multi",
	}

	res = shares.ShareResolveResponse{}
	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "", res.ProviderId)
	assert.Equal(t, "", res.Path)
	assert.Equal(t, []shares.ShareEntry{
		{Name: "IMG_1.jpg", IsDir: false},
		{Name: "IMG_1 (2).jpg", IsDir: false},
		{Name: "Docs", IsDir: true},
	}, res.Entries)

	// <name>/<rest> resolves inside the item

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test-multi",
		Path:    "Docs/sub/file.txt",
	}

	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "foo-resolved", res.ProviderId)
	assert.Equal(t, "/Docs/sub/file.txt", res.Path)
	assert.False(t, res.ReadOnly)

	// a file item rejects anything below it

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test-multi",
		Path:    "IMG_1.jpg/extra",
	}

	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "", res.ProviderId)
	assert.Equal(t, "", res.Path)

	// an unknown entry name is not found

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test-multi",
		Path:    "Nonexistent/file.txt",
	}

	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "", res.ProviderId)
	assert.Equal(t, "", res.Path)

	// CREATE - a non-recursive folder item

	req = shares.ShareCrudRequest{
		Operation: "CREATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test-nonrecursive-folder")
	req.Share.Owner.Set("user")
	req.Share.Items.Set([]shares.ShareItem{{
		ProviderId: "foo",
		Path:       "/Videos",
		IsDir:      true,
		Recursive:  false,
	}})
	req.Share.ReadOnly.Set(false)

	err = messaging.RequestVoid(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req))
	if err != nil {
		t.Fatal(err)
	}

	// one level below a non-recursive folder item resolves

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test-nonrecursive-folder",
		Path:    "Videos/movie.mp4",
	}

	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "foo-resolved", res.ProviderId)
	assert.Equal(t, "/Videos/movie.mp4", res.Path)

	// a nested path below a non-recursive folder item is not found

	resolveReq = shares.ShareResolveRequest{
		ShareId: "test-nonrecursive-folder",
		Path:    "Videos/sub/movie.mp4",
	}

	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, "", res.Error)
	assert.Equal(t, "", res.ProviderId)
	assert.Equal(t, "", res.Path)
}

// TestShareResolveCollidingEntryNames covers derived entry names colliding
// with an actual base name: items "IMG_1.jpg", "IMG_1 (2).jpg", "IMG_1.jpg".
// Name derivation must terminate and keep the names unique (a review finding:
// the derivation used to spin forever on this input, hanging every resolve).
func TestShareResolveCollidingEntryNames(t *testing.T) {
	sharesProvider, nc, _ := getSharesProvider(t)

	sharesProvider.Start()
	defer sharesProvider.Stop()

	// CREATE - two items with base name IMG_1.jpg and one literally named
	// IMG_1 (2).jpg; the paths are unique, so CREATE accepts the share
	req := shares.ShareCrudRequest{
		Operation: "CREATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test-name-collision")
	req.Share.Owner.Set("user")
	req.Share.Items.Set([]shares.ShareItem{
		{ProviderId: "foo", Path: "/photos/IMG_1.jpg", IsDir: false, Recursive: false},
		{ProviderId: "foo", Path: "/archive/IMG_1 (2).jpg", IsDir: false, Recursive: false},
		{ProviderId: "foo", Path: "/docs/IMG_1.jpg", IsDir: false, Recursive: false},
	})

	res := shares.ShareCrudResponse{}
	err := messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, "", res.Error)

	// The root listing must terminate and derive unique names: the second
	// IMG_1.jpg cannot take "IMG_1 (2).jpg" (already an item's own base
	// name), so it gets " (3)".
	resolveReq := shares.ShareResolveRequest{
		ShareId: "test-name-collision",
	}

	resolveRes := shares.ShareResolveResponse{}
	err = messaging.RequestTimeout(context.Background(), nc, shares.ShareResolveTopic, 5*time.Second, messaging.Json(&resolveReq), messaging.Json(&resolveRes))
	if err != nil {
		t.Fatalf("root resolve did not complete (entry name derivation may not terminate): %v", err)
	}

	assert.Equal(t, "", resolveRes.Error)
	assert.Equal(t, "", resolveRes.ProviderId)
	assert.Equal(t, []shares.ShareEntry{
		{Name: "IMG_1.jpg", IsDir: false},
		{Name: "IMG_1 (2).jpg", IsDir: false},
		{Name: "IMG_1 (3).jpg", IsDir: false},
	}, resolveRes.Entries)

	// The name lookup for <name>/<rest> terminates the same way: the third
	// entry is a file item, so anything below it is not found.
	resolveReq = shares.ShareResolveRequest{
		ShareId: "test-name-collision",
		Path:    "IMG_1 (3).jpg/extra",
	}

	resolveRes = shares.ShareResolveResponse{}
	err = messaging.RequestTimeout(context.Background(), nc, shares.ShareResolveTopic, 5*time.Second, messaging.Json(&resolveReq), messaging.Json(&resolveRes))
	if err != nil {
		t.Fatalf("item resolve did not complete (entry name derivation may not terminate): %v", err)
	}

	assert.Equal(t, "", resolveRes.Error)
	assert.Equal(t, "", resolveRes.ProviderId)
	assert.Equal(t, "", resolveRes.Path)

	// clean up
	req = shares.ShareCrudRequest{
		Operation: "DELETE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test-name-collision")
	req.Share.Owner.Set("user")

	res = shares.ShareCrudResponse{}
	err = messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, "", res.Error)
}

// TestShareResolveItemPathStaysBelowSpace: an item path with ".." is cleaned
// below the owner's space root (here /alice), so it cannot reach /bob.
func TestShareResolveItemPathStaysBelowSpace(t *testing.T) {
	sharesProvider, nc, _ := getSharesProvider(t)

	sharesProvider.Start()
	defer sharesProvider.Stop()

	spacesProvider, nc, _ := getSpacesProvider(t)

	spacesProvider.Start()
	defer spacesProvider.Stop()

	// CREATE space mounted on /alice
	spaceReq := spaces.SpaceCrudRequest{
		Operation: "CREATE",
		Space:     entities.MakePrototype(&spaces.SpacePrototype{}),
	}
	spaceReq.Space.Users.Set([]string{"traversal-user"})
	spaceReq.Space.FileProviders.Set([]spaces.SpaceFileProvider{
		{
			SpaceProviderId: "traversal-foo",
			ProviderId:      "traversal-resolved",
			Path:            "/alice",
			ReadOnly:        false,
		},
	})
	err := messaging.RequestVoid(context.Background(), nc, string(spaces.SpaceCrudTopic), messaging.Json(&spaceReq))
	if err != nil {
		t.Fatal(err)
	}

	// CREATE - a folder item whose path climbs out of the space
	req := shares.ShareCrudRequest{
		Operation: "CREATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test-traversal-dir")
	req.Share.Owner.Set("traversal-user")
	req.Share.Items.Set([]shares.ShareItem{{
		ProviderId: "traversal-foo",
		Path:       "/../bob",
		IsDir:      true,
		Recursive:  true,
	}})
	req.Share.ReadOnly.Set(false)

	err = messaging.RequestVoid(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req))
	if err != nil {
		t.Fatal(err)
	}

	// CREATE - a file item whose path climbs out of the space
	req = shares.ShareCrudRequest{
		Operation: "CREATE",
		Share:     entities.MakePrototype(&shares.SharePrototype{}),
	}
	req.Share.ShareId.Set("test-traversal-file")
	req.Share.Owner.Set("traversal-user")
	req.Share.Items.Set([]shares.ShareItem{{
		ProviderId: "traversal-foo",
		Path:       "/../../bob/secret.txt",
		IsDir:      false,
	}})
	req.Share.ReadOnly.Set(false)

	err = messaging.RequestVoid(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req))
	if err != nil {
		t.Fatal(err)
	}

	// the folder item: a path below it stays below the space
	resolveReq := shares.ShareResolveRequest{
		ShareId: "test-traversal-dir",
		Path:    "bob/secret.txt",
	}
	res := shares.ShareResolveResponse{}
	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, "", res.Error)
	assert.Equal(t, "traversal-resolved", res.ProviderId)
	assert.Equal(t, "/alice/bob/secret.txt", res.Path)

	// the file item: the item path itself stays below the space
	resolveReq = shares.ShareResolveRequest{
		ShareId: "test-traversal-file",
	}
	res = shares.ShareResolveResponse{}
	err = messaging.Request(context.Background(), nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&res))
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, "", res.Error)
	assert.Equal(t, "traversal-resolved", res.ProviderId)
	assert.Equal(t, "/alice/bob/secret.txt", res.Path)

	// clean up
	for _, id := range []string{"test-traversal-dir", "test-traversal-file"} {
		req = shares.ShareCrudRequest{
			Operation: "DELETE",
			Share:     entities.MakePrototype(&shares.SharePrototype{}),
		}
		req.Share.ShareId.Set(id)
		req.Share.Owner.Set("traversal-user")

		cleanup := shares.ShareCrudResponse{}
		err = messaging.Request(context.Background(), nc, shares.ShareCrudTopic, messaging.Json(&req), messaging.Json(&cleanup))
		if err != nil {
			t.Fatal(err)
		}
		assert.Equal(t, "", cleanup.Error)
	}
}
