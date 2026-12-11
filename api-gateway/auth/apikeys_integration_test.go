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

package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Integration tests for the Subsonic API key store (T065). They were written
// before the store itself (T070): against the compile-only stubs in apikeys.go
// they fail for the behavioural reasons asserted here, and turn green once
// T070 implements the store. Keys are never logged, including on failure:
// assertions never receive raw keys or hashes as arguments.

const subsonicApiKeyCollection = "subsonicApiKeys"

var (
	// setupOnce/setupErr make the integration environment LAZY: setup runs at
	// the first test that actually needs it (requireIntegration), so a machine
	// with no Docker daemon skips with a clear reason instead of the package
	// panicking before any test ran.
	setupOnce sync.Once
	setupErr  error

	apiKeyContainer testcontainers.Container
	apiKeyClient    *mongo.Client
	apiKeyDb        *mongo.Database
)

// TestMain only tears the integration environment down after the tests ran;
// nothing here can fail (or panic) before any test executed.
func TestMain(m *testing.M) {
	code := m.Run()
	shutdownApiKeyEnvironment()
	os.Exit(code)
}

func requireIntegration(t *testing.T) {
	t.Helper()
	setupOnce.Do(func() {
		setupErr = setupApiKeyEnvironment()
	})
	if setupErr != nil {
		t.Skipf("integration environment unavailable: %v", setupErr)
	}
}

func setupApiKeyEnvironment() error {
	ctx := context.Background()

	req := testcontainers.ContainerRequest{
		Image:        "mongo:8",
		ExposedPorts: []string{"27017/tcp"},
	}
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	if err != nil {
		return fmt.Errorf("starting mongo testcontainer (is Docker available?): %w", err)
	}

	endpoint, err := container.Endpoint(ctx, "")
	if err != nil {
		testcontainers.TerminateContainer(container)
		return fmt.Errorf("mongo testcontainer endpoint: %w", err)
	}

	url := fmt.Sprintf("mongodb://%s/", endpoint)

	v := viper.New()
	v.Set("mongo.url", url)
	v.Set("mongo.db", "auth_test")
	if _, err := NewMigrations(v); err != nil {
		testcontainers.TerminateContainer(container)
		return fmt.Errorf("migrations: %w", err)
	}

	client, err := mongo.Connect(options.Client().ApplyURI(url))
	if err != nil {
		testcontainers.TerminateContainer(container)
		return fmt.Errorf("connecting to mongo testcontainer: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx, nil); err != nil {
		client.Disconnect(context.WithoutCancel(ctx))
		testcontainers.TerminateContainer(container)
		return fmt.Errorf("pinging mongo testcontainer: %w", err)
	}

	apiKeyContainer = container
	apiKeyClient = client
	apiKeyDb = client.Database("auth_test")

	return nil
}

func shutdownApiKeyEnvironment() {
	if apiKeyClient != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		apiKeyClient.Disconnect(ctx)
	}
	if apiKeyContainer != nil {
		testcontainers.TerminateContainer(apiKeyContainer)
	}
}

// newApiKeyStore returns a store wired to this run's own Mongo database.
func newApiKeyStore(t *testing.T) ApiKeyStore {
	t.Helper()
	requireIntegration(t)
	return NewApiKeyStore(apiKeyDb)
}

// createApiKeyFor creates a key and requires the basics of a working Create;
// every test builds on it, so an unimplemented store fails them all red.
func createApiKeyFor(t *testing.T, store ApiKeyStore, userId string, name string) ApiKey {
	t.Helper()
	key, err := store.Create(t.Context(), userId, name)
	require.NoErrorf(t, err, "Create must succeed (unimplemented until T070?)")
	assert.NotEqual(t, bson.ObjectID{}, key.Id, "Create must assign an id")
	assert.Truef(t, key.Key != "", "Create must return the raw key exactly once")
	assert.Equal(t, userId, key.UserId)
	assert.Equal(t, name, key.Name)
	assert.Positive(t, key.CreatedAt)
	return key
}

func storedApiKeyDoc(t *testing.T, id bson.ObjectID) bson.M {
	t.Helper()
	res := apiKeyDb.Collection(subsonicApiKeyCollection).FindOne(t.Context(), bson.M{"_id": id})
	require.NoErrorf(t, res.Err(), "the key must have a stored document (unimplemented until T070?)")
	doc := bson.M{}
	require.NoError(t, res.Decode(&doc))
	return doc
}

func storedApiKeyInt64(t *testing.T, id bson.ObjectID, field string) int64 {
	t.Helper()
	doc := storedApiKeyDoc(t, id)
	value, ok := doc[field]
	require.Truef(t, ok, "stored document must have a %s field", field)
	switch v := value.(type) {
	case int64:
		return v
	case int32:
		return int64(v)
	default:
		t.Fatalf("stored field %s is %T, want an integer", field, value)
		return 0
	}
}

// apiKeyStrings collects every string reachable inside a decoded document so
// tests can assert the raw key appears nowhere in it, without printing it.
func apiKeyStrings(value any) []string {
	var out []string
	switch v := value.(type) {
	case string:
		out = append(out, v)
	case bson.M:
		for _, item := range v {
			out = append(out, apiKeyStrings(item)...)
		}
	case bson.D:
		for _, item := range v {
			out = append(out, apiKeyStrings(item.Value)...)
		}
	case bson.A:
		for _, item := range v {
			out = append(out, apiKeyStrings(item)...)
		}
	}
	return out
}

func hexSha256(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// TestApiKeyCreateFormat covers T065 "create returns seraph_ + base64url(32 bytes)":
// two keys of the same user differ and each body decodes to exactly 32 random bytes.
func TestApiKeyCreateFormat(t *testing.T) {
	store := newApiKeyStore(t)

	first := createApiKeyFor(t, store, "user-format", "format one")
	second := createApiKeyFor(t, store, "user-format", "format two")

	assert.Falsef(t, first.Key == second.Key, "generated keys must not repeat")

	body := strings.TrimPrefix(first.Key, SubsonicApiKeyPrefix)
	require.Truef(t, body != first.Key && body != "", "key must start with the %q prefix", SubsonicApiKeyPrefix)
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(body, "="))
	require.NoErrorf(t, err, "key body must be unpadded base64url")
	assert.Len(t, raw, 32, "key body must carry 32 random bytes")

	// The metadata REST clients rely on is available right away.
	assert.Len(t, first.Prefix, 8)
}

// TestApiKeyStoresHashNotRawKey covers T065 "only data-model.md SubsonicApiKey.hash
// is stored, never the key": the stored document holds hash + prefix (+ identity
// fields) and nothing else, and no string inside it is the raw key.
func TestApiKeyStoresHashNotRawKey(t *testing.T) {
	store := newApiKeyStore(t)
	created := createApiKeyFor(t, store, "user-hygiene", "hygiene")

	doc := storedApiKeyDoc(t, created.Id)

	allowedFields := map[string]bool{
		"_id": true, "userId": true, "name": true,
		"hash": true, "prefix": true, "createdAt": true, "lastUsedAt": true,
	}
	for field := range doc {
		assert.Truef(t, allowedFields[field], "unexpected stored field %q", field)
	}

	require.GreaterOrEqual(t, len(created.Key), len(SubsonicApiKeyPrefix)+8)
	assert.Equal(t, hexSha256(created.Key), doc["hash"], "hash must be the hex SHA-256 of the full key")
	assert.Equal(t, created.Key[len(SubsonicApiKeyPrefix):len(SubsonicApiKeyPrefix)+8], doc["prefix"],
		"prefix must be the first 8 characters after the prefix")
	assert.Equal(t, created.UserId, doc["userId"])
	assert.Equal(t, created.Name, doc["name"])

	joined := strings.Join(apiKeyStrings(doc), "\x00")
	assert.Falsef(t, strings.Contains(joined, created.Key),
		"the stored document must never contain the raw API key (R7)")
}

// TestApiKeyListNeverContainsKey covers T065 "the list never contains the key":
// List returns the user's keys with their visible metadata but neither the raw
// key nor its hash, and never another user's keys.
func TestApiKeyListNeverContainsKey(t *testing.T) {
	store := newApiKeyStore(t)
	ctx := t.Context()

	laptop := createApiKeyFor(t, store, "user-list", "laptop")
	phone := createApiKeyFor(t, store, "user-list", "phone")
	foreign := createApiKeyFor(t, store, "user-list-other", "someone else's")

	keys, err := store.List(ctx, "user-list")
	require.NoError(t, err)
	require.Len(t, keys, 2, "List must return only this user's keys")

	byId := map[bson.ObjectID]ApiKey{}
	for _, key := range keys {
		byId[key.Id] = key
		assert.Truef(t, key.Key == "", "listed keys must never carry the raw key")
	}
	for _, expected := range []ApiKey{laptop, phone} {
		listed, ok := byId[expected.Id]
		require.Truef(t, ok, "listed keys must include %d of the user's keys", expected.Id)
		assert.Equal(t, expected.Name, listed.Name)
		assert.Equal(t, expected.Prefix, listed.Prefix)
		assert.Positive(t, listed.CreatedAt)
	}

	marshalled, err := json.Marshal(keys)
	require.NoError(t, err)
	text := string(marshalled)
	assert.Falsef(t, strings.Contains(text, laptop.Key) || strings.Contains(text, phone.Key),
		"the list response must not contain the raw API key")
	assert.Falsef(t, strings.Contains(text, hexSha256(laptop.Key)) || strings.Contains(text, hexSha256(phone.Key)),
		"the list response must not leak the key hash")
	assert.Falsef(t, strings.Contains(text, foreign.Key), "another user's key must not appear")
}

// TestApiKeyCreateNameValidation covers T065 "an empty name or one of 101
// characters is rejected per SubsonicApiKey.name (1-100 chars)".
func TestApiKeyCreateNameValidation(t *testing.T) {
	store := newApiKeyStore(t)
	ctx := t.Context()

	t.Run("empty name rejected", func(t *testing.T) {
		_, err := store.Create(ctx, "user-names", "")
		require.Errorf(t, err, "an empty name must be rejected")
		keys, err := store.List(ctx, "user-names")
		require.NoError(t, err)
		assert.Empty(t, keys, "a rejected create must store nothing")
	})

	t.Run("101 character name rejected", func(t *testing.T) {
		_, err := store.Create(ctx, "user-names-101", strings.Repeat("x", 101))
		require.Errorf(t, err, "a name over 100 characters must be rejected")
		keys, err := store.List(ctx, "user-names-101")
		require.NoError(t, err)
		assert.Empty(t, keys, "a rejected create must store nothing")
	})

	t.Run("100 character name accepted", func(t *testing.T) {
		name := strings.Repeat("x", 100)
		created := createApiKeyFor(t, store, "user-names-100", name)
		doc := storedApiKeyDoc(t, created.Id)
		assert.Equal(t, name, doc["name"])
	})
}

// TestApiKeyDeleteOtherUsersKeyReportsNotFound covers T065 "deleting another
// user's key gives 404": at store level Delete reports not found (false) for
// someone else's key and for unknown ids; the route layer maps that to 404
// (contracts/rest-api.md). The owner keeps working afterwards.
func TestApiKeyDeleteOtherUsersKeyReportsNotFound(t *testing.T) {
	store := newApiKeyStore(t)
	ctx := t.Context()

	owner := createApiKeyFor(t, store, "user-owner", "owner's key")

	deleted, err := store.Delete(ctx, "user-intruder", owner.Id)
	require.NoError(t, err)
	assert.Falsef(t, deleted, "deleting another user's key must report not found")

	deleted, err = store.Delete(ctx, "user-owner", bson.NewObjectID())
	require.NoError(t, err)
	assert.Falsef(t, deleted, "deleting an unknown key id must report not found")

	// The owner's key survives both attempts.
	userId, ok, err := store.Lookup(ctx, owner.Key)
	require.NoError(t, err)
	assert.Truef(t, ok, "the owner's key must still resolve")
	assert.Equal(t, "user-owner", userId)

	keys, err := store.List(ctx, "user-owner")
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.Truef(t, keys[0].Id == owner.Id, "the owner's key id must survive")

	// Deleting one's own key succeeds...
	deleted, err = store.Delete(ctx, "user-owner", owner.Id)
	require.NoError(t, err)
	assert.Truef(t, deleted, "deleting one's own key must succeed")
	// ...and revocation deletes the document outright (FR-013a).
	var count int64
	count, err = apiKeyDb.Collection(subsonicApiKeyCollection).CountDocuments(ctx, bson.M{"_id": owner.Id})
	require.NoError(t, err)
	assert.Zero(t, count, "revoking must delete the document (FR-013a)")
}

// TestApiKeyLookupMissesAfterRevoke covers T065 "lookup after revoke misses"
// (FR-013a: a revoked key stops working on its next use).
func TestApiKeyLookupMissesAfterRevoke(t *testing.T) {
	store := newApiKeyStore(t)
	ctx := t.Context()

	created := createApiKeyFor(t, store, "user-revoke", "revoke me")

	userId, ok, err := store.Lookup(ctx, created.Key)
	require.NoError(t, err)
	require.Truef(t, ok, "a fresh key must resolve")
	assert.Equal(t, "user-revoke", userId)

	deleted, err := store.Delete(ctx, "user-revoke", created.Id)
	require.NoError(t, err)
	require.Truef(t, deleted, "deleting one's own key must succeed")

	userId, ok, err = store.Lookup(ctx, created.Key)
	require.NoError(t, err)
	assert.Falsef(t, ok, "a revoked key must miss on lookup")
	assert.Equal(t, "", userId, "a missed lookup must not resolve an owner")

	unknown, ok, err := store.Lookup(ctx, SubsonicApiKeyPrefix+strings.Repeat("A", 43))
	require.NoError(t, err)
	assert.Falsef(t, ok, "an unknown key must miss")
	assert.Equal(t, "", unknown, "an unknown key must not resolve an owner")
}

// TestApiKeyLastUsedAtUpdatesAtMostOncePerMinute covers T065
// "SubsonicApiKey.lastUsedAt updates at most once a minute": a lookup stamps
// lastUsedAt, an immediate second lookup does not re-stamp it, and once the
// stored stamp is older than a minute the next lookup updates it again.
func TestApiKeyLastUsedAtUpdatesAtMostOncePerMinute(t *testing.T) {
	store := newApiKeyStore(t)
	ctx := t.Context()

	created := createApiKeyFor(t, store, "user-used", "used key")

	before := time.Now().UnixMilli()
	_, ok, err := store.Lookup(ctx, created.Key)
	require.NoError(t, err)
	require.Truef(t, ok, "a fresh key must resolve")
	stamped := storedApiKeyInt64(t, created.Id, "lastUsedAt")
	assert.GreaterOrEqualf(t, stamped, before, "the first lookup must stamp lastUsedAt")
	assert.LessOrEqualf(t, stamped, time.Now().UnixMilli(), "lastUsedAt must not lie in the future")

	// Immediately again: throttled, so the stamp must not move.
	_, ok, err = store.Lookup(ctx, created.Key)
	require.NoError(t, err)
	require.Truef(t, ok, "a fresh key must resolve")
	repeated := storedApiKeyInt64(t, created.Id, "lastUsedAt")
	assert.Equalf(t, stamped, repeated, "lastUsedAt must update at most once a minute")

	// Back-date the stamp beyond the throttle window and look up again: now the
	// stamp must refresh, without needing a clock seam in the store.
	backdated := stamped - 2*60*1000
	_, err = apiKeyDb.Collection(subsonicApiKeyCollection).UpdateByID(ctx, created.Id,
		bson.M{"$set": bson.M{"lastUsedAt": backdated}})
	require.NoError(t, err)

	before = time.Now().UnixMilli()
	_, ok, err = store.Lookup(ctx, created.Key)
	require.NoError(t, err)
	require.Truef(t, ok, "a fresh key must resolve")
	refreshed := storedApiKeyInt64(t, created.Id, "lastUsedAt")
	assert.Greaterf(t, refreshed, backdated, "a stale lastUsedAt must refresh on lookup")
	assert.GreaterOrEqualf(t, refreshed, before, "the refreshed lastUsedAt must be close to now")
}
