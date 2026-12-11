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

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

// SubsonicApiKeyPrefix prefixes every generated Subsonic API key
// (contracts/rest-api.md: a key is seraph_ + base64url(32 random bytes)).
const SubsonicApiKeyPrefix = "seraph_"

// ApiKey is one entry of the subsonicApiKeys collection, mirroring
// data-model.md SubsonicApiKey. Hash is the hex SHA-256 of the full key;
// the key itself is never stored and never listed.
type ApiKey struct {
	Id         bson.ObjectID `bson:"_id"`
	UserId     string        `bson:"userId"`
	Name       string        `bson:"name"`
	Hash       string        `bson:"hash"`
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

// The implementations below are unimplemented stubs kept so the integration
// tests in apikeys_integration_test.go compile; task T070 turns them green.

func (store *apiKeyStore) Create(ctx context.Context, userId string, name string) (ApiKey, error) {
	// TODO(T070): generate the key from crypto/rand (seraph_ +
	// base64url(32 bytes)), validate the name (1-100 chars), store the SHA-256
	// hex as hash and the first 8 characters after the prefix as prefix, and
	// return the raw key exactly once. Never log the key.
	return ApiKey{}, nil
}

func (store *apiKeyStore) List(ctx context.Context, userId string) ([]ApiKey, error) {
	// TODO(T070): return the user's keys without the raw key. Never log keys.
	return nil, nil
}

func (store *apiKeyStore) Delete(ctx context.Context, userId string, id bson.ObjectID) (bool, error) {
	// TODO(T070): delete the document scoped to userId; report false (not
	// found) when the user owns no such key. Revoking removes the document so
	// the next lookup misses (FR-013a).
	return false, nil
}

func (store *apiKeyStore) Lookup(ctx context.Context, key string) (string, bool, error) {
	// TODO(T070): find the key by hashing it (SHA-256 hex) against the unique
	// hash index, and update lastUsedAt at most once a minute. Never log the
	// key.
	return "", false, nil
}
