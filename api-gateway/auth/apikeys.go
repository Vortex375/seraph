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
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	// apiKeyRandomBytes is the entropy of a generated key body: the key is
	// seraph_ + base64url(32 random bytes) (contracts/rest-api.md).
	apiKeyRandomBytes = 32
	// apiKeyPrefixChars is how many characters after the prefix are stored in
	// ApiKey.Prefix, to tell keys apart in the list.
	apiKeyPrefixChars = 8
	// apiKeyNameMaxChars bounds ApiKey.Name (data-model.md SubsonicApiKey.name:
	// 1-100 chars, counted in runes after trimming).
	apiKeyNameMaxChars = 100
	// lastUsedThrottle bounds how often ApiKey.LastUsedAt is bumped; enforced
	// with a conditional update so it holds across gateway instances.
	lastUsedThrottle = time.Minute
)

// SubsonicApiKeyPrefix prefixes every generated Subsonic API key
// (contracts/rest-api.md: a key is seraph_ + base64url(32 random bytes)).
const SubsonicApiKeyPrefix = "seraph_"

// ApiKey is one entry of the subsonicApiKeys collection, mirroring
// data-model.md SubsonicApiKey. Hash is the hex SHA-256 of the full key;
// the key itself is never stored and never listed.
type ApiKey struct {
	Id         bson.ObjectID `bson:"_id,omitempty"`
	UserId     string        `bson:"userId"`
	Name       string        `bson:"name"`
	Hash       string        `bson:"hash" json:"-"`
	Prefix     string        `bson:"prefix"`
	CreatedAt  int64         `bson:"createdAt"`
	LastUsedAt int64         `bson:"lastUsedAt"`

	// Key is the raw API key. It is returned from Create only (the sole place
	// the REST contract lets it appear), is never stored and never logged.
	Key string `bson:"-" json:"-"`
}

// ApiKeyStore manages the Subsonic API keys of users (data-model.md
// SubsonicApiKey, FR-013a). Keys are never logged.
type ApiKeyStore interface {
	// Create generates a new key for the user and stores only its hash and
	// prefix. The raw key is returned exactly once, in the result. Names must
	// be 1-100 characters long (SubsonicApiKey.name).
	Create(ctx context.Context, userId string, name string) (ApiKey, error)

	// List returns all keys of the user, newest metadata first; entries never
	// carry the raw key.
	List(ctx context.Context, userId string) ([]ApiKey, error)

	// Delete revokes the user's own key. It reports not found (deleted = false)
	// for an unknown id or another user's key, which the route layer maps to
	// 404 (contracts/rest-api.md).
	Delete(ctx context.Context, userId string, id bson.ObjectID) (deleted bool, err error)

	// Lookup resolves a raw key to its owning user. ok is false for unknown and
	// revoked keys (FR-013a). Each successful lookup updates lastUsedAt, but at
	// most once a minute.
	Lookup(ctx context.Context, key string) (userId string, ok bool, err error)
}

type apiKeyStore struct {
	keys *mongo.Collection
}

// NewApiKeyStore builds the API key store over the gateway auth database.
func NewApiKeyStore(db *mongo.Database) ApiKeyStore {
	return &apiKeyStore{
		db.Collection("subsonicApiKeys"),
	}
}

// hashApiKey returns the hex SHA-256 of a full key, the only form of a key
// that is ever stored.
func hashApiKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func (store *apiKeyStore) Create(ctx context.Context, userId string, name string) (ApiKey, error) {
	name = strings.TrimSpace(name)
	if nameLen := utf8.RuneCountInString(name); nameLen < 1 || nameLen > apiKeyNameMaxChars {
		return ApiKey{}, fmt.Errorf("invalid api key name: must be 1-%d characters long, got %d",
			apiKeyNameMaxChars, nameLen)
	}

	buf := make([]byte, apiKeyRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return ApiKey{}, fmt.Errorf("generate api key: %w", err)
	}
	key := SubsonicApiKeyPrefix + base64.RawURLEncoding.EncodeToString(buf)

	doc := ApiKey{
		UserId:    userId,
		Name:      name,
		Hash:      hashApiKey(key),
		Prefix:    key[len(SubsonicApiKeyPrefix) : len(SubsonicApiKeyPrefix)+apiKeyPrefixChars],
		CreatedAt: time.Now().UnixMilli(),
		Key:       key,
	}

	res, err := store.keys.InsertOne(ctx, doc)
	if err != nil {
		return ApiKey{}, fmt.Errorf("insert api key: %w", err)
	}
	doc.Id, _ = res.InsertedID.(bson.ObjectID)

	// The raw key is returned exactly once, here, and never stored (Key has
	// bson:"-") or logged.
	return doc, nil
}

func (store *apiKeyStore) List(ctx context.Context, userId string) ([]ApiKey, error) {
	cursor, err := store.keys.Find(ctx,
		bson.M{"userId": userId},
		options.Find().SetSort(bson.D{{Key: "createdAt", Value: -1}}))
	if err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	defer cursor.Close(ctx)

	var keys []ApiKey
	if err := cursor.All(ctx, &keys); err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	for i := range keys {
		// Defense in depth: the raw key is never stored, so it can never be
		// read back; make sure it stays empty even if a stray field appears.
		keys[i].Key = ""
	}
	return keys, nil
}

func (store *apiKeyStore) Delete(ctx context.Context, userId string, id bson.ObjectID) (bool, error) {
	res, err := store.keys.DeleteOne(ctx, bson.M{"_id": id, "userId": userId})
	if err != nil {
		return false, fmt.Errorf("delete api key: %w", err)
	}
	// An unknown id and another user's key are indistinguishable: the filter
	// simply matches nothing, and the route layer maps false to 404.
	return res.DeletedCount > 0, nil
}

func (store *apiKeyStore) Lookup(ctx context.Context, key string) (string, bool, error) {
	var doc ApiKey
	err := store.keys.FindOne(ctx, bson.M{"hash": hashApiKey(key)}).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("lookup api key: %w", err)
	}

	// Bump lastUsedAt at most once a minute. The conditional filter makes the
	// throttle hold across gateway instances: the update only matches while the
	// stored lastUsedAt is older than the window (or still 0/unset).
	now := time.Now()
	_, err = store.keys.UpdateOne(ctx,
		bson.M{"_id": doc.Id, "lastUsedAt": bson.M{"$lte": now.Add(-lastUsedThrottle).UnixMilli()}},
		bson.M{"$set": bson.M{"lastUsedAt": now.UnixMilli()}})
	if err != nil {
		return "", false, fmt.Errorf("touch api key: %w", err)
	}

	return doc.UserId, true, nil
}
