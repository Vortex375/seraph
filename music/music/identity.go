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
	"context"
	"errors"
	"fmt"
	"path"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// This file implements R4 (research.md) track identity across moves, on top
// of the ingest consumer's upsert path (ingest.go): a Track's _id is the
// stable Subsonic song id, so a file that reappears with the same
// Fingerprint must revive the tombstone of its old location instead of
// becoming a second track - stars, ratings, playcounts, bookmarks and
// playlist entries reference the id and follow the move. The Fingerprint
// itself is computed by the tags.go seam (applyTags/fingerprintFor); this
// file only consumes it and never re-derives ids.
//
// State machine (data-model.md): (none) -> live (created event) ->
// tombstone (deleted event) -> purged (7 days) or -> live at the new path
// (created event with the same fingerprint within 7 days). Identity is
// document-level only: it never writes, moves or deletes any user file.

// identityTTL is R4's revive window and purge age: a tombstone whose
// deletedAt is within this window of now may be revived by a create event
// with the same fingerprint; older tombstones are never revived and are
// purged from Mongo.
const identityTTL = 7 * 24 * time.Hour

// identityMoveWindow is how long after a file appeared (or disappeared) a
// matching fingerprint still counts as the other half of the same move. The
// two halves of a move are separate events handled by parallel workers, so
// either may be processed first; the window only has to span the delivery
// delay between them.
const identityMoveWindow = 10 * time.Minute

// tombstonePurgeInterval is how often the background purge sweeps expired
// tombstones. The revive-miss path in reviveOrPurgeTombstone also sweeps
// lazily, so the ticker only bounds how long an unrelated expired
// tombstone can linger; an hourly sweep is ample for that.
const tombstonePurgeInterval = time.Hour

// reviveOrPurgeTombstone is the R4 identity step of the ingest upsert path,
// consulted before a new Track document would be inserted at
// (providerId, filePath):
//
//   - a fresh tombstone (deletedAt within identityTTL) with the same
//     fingerprint is revived IN PLACE at the new path: the existing document
//     is updated to the new location and freshly read tags, keeping its _id
//     and clearing deleted/deletedAt. Returns true so the caller skips the
//     insert - revival must never create a second document.
//   - an expired same-fingerprint tombstone is purged (document deleted) and
//     false is returned: the caller inserts a fresh track with a new _id.
//   - no matching tombstone: expired tombstones are swept lazily and false
//     is returned.
//
// set is the $set document the caller would have used for the insert (the
// fields applyTags/fallback filled, minus _id and createdAt, with
// deleted=false and deletedAt=0 already applied); on revival the location
// fields are added to it. createdAt is deliberately not touched: the
// document already exists, so it keeps the first-seen time of the ordinary
// upsert convention ($setOnInsert only).
func (m *MusicProvider) reviveOrPurgeTombstone(ctx context.Context, providerId, filePath, fingerprint string, set bson.M) (bool, error) {
	coll := m.db.Collection(tracksCollection)

	// An untagged file carries no fingerprint (the tags.go seam rejects
	// NotFound and applyTags leaves it empty): matching on "" would let any
	// untagged file revive any other untagged tombstone.
	if fingerprint == "" {
		return false, nil
	}

	// A live track already sits at the target location: the ordinary upsert
	// updates it, and reviving a tombstone elsewhere onto this path would
	// collide with the unique live (providerId, path) index.
	liveCount, err := coll.CountDocuments(ctx, bson.M{
		"providerId": providerId,
		"path":       filePath,
		"deleted":    false,
	})
	if err != nil {
		return false, fmt.Errorf("while checking for a live track at %s/%s: %w", providerId, filePath, err)
	}
	if liveCount > 0 {
		return false, nil
	}

	// The most recently deleted tombstone carrying this fingerprint
	// (tracks_fingerprint_deleted_idx).
	var tombstone Track
	err = coll.FindOne(ctx, bson.M{"fingerprint": fingerprint, "deleted": true},
		options.FindOne().SetSort(bson.M{"deletedAt": -1})).Decode(&tombstone)
	if errors.Is(err, mongo.ErrNoDocuments) {
		// Revive miss: sweep expired tombstones lazily so they cannot
		// accumulate between the background purges.
		if err := m.purgeExpiredTombstones(ctx); err != nil {
			return false, err
		}
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("while looking up a tombstone for fingerprint %s: %w", fingerprint, err)
	}

	if time.Since(time.UnixMilli(tombstone.DeletedAt)) > identityTTL {
		// Expired: R4 revives nothing older than 7 days, and the purge
		// removes the document so it neither revives nor lingers.
		if _, err := coll.DeleteOne(ctx, bson.M{"_id": tombstone.Id}); err != nil {
			return false, fmt.Errorf("while purging expired tombstone %s: %w", tombstone.Id.Hex(), err)
		}
		m.log.Debug("purged expired track tombstone", "id", tombstone.Id.Hex(), "fingerprint", fingerprint)
		return false, nil
	}

	// Revive in place: same _id (the Subsonic song id), new physical
	// location, freshly read tags. createdAt keeps its original value -
	// revival updates an existing document, and createdAt follows the
	// ordinary upsert convention of being set only when a document is
	// created. The deleted:true filter makes the update a no-op when
	// another worker revived or purged the tombstone concurrently; the
	// caller then falls back to the ordinary upsert.
	set["providerId"] = providerId
	set["path"] = filePath
	set["dir"] = path.Dir(filePath)
	res, err := coll.UpdateOne(ctx, bson.M{"_id": tombstone.Id, "deleted": true}, bson.M{"$set": set})
	if err != nil {
		return false, fmt.Errorf("while reviving tombstone %s: %w", tombstone.Id.Hex(), err)
	}
	if res.ModifiedCount == 0 {
		// lost the race against another revival or the purge
		return false, nil
	}

	m.log.Debug("revived track tombstone at new path",
		"id", tombstone.Id.Hex(), "from", tombstone.ProviderId+"/"+tombstone.Path, "to", providerId+"/"+filePath)
	return true, nil
}

// purgeExpiredTombstones deletes every tombstone whose deletedAt is older
// than identityTTL (tracks_deleted_deletedAt_idx). It runs lazily on revive
// misses and on the background ticker started with the provider; it never
// touches live tracks and never touches user files.
func (m *MusicProvider) purgeExpiredTombstones(ctx context.Context) error {
	cutoff := time.Now().Add(-identityTTL).UnixMilli()
	res, err := m.db.Collection(tracksCollection).DeleteMany(ctx, bson.M{
		"deleted":   true,
		"deletedAt": bson.M{"$lt": cutoff},
	})
	if err != nil {
		return fmt.Errorf("while purging expired track tombstones: %w", err)
	}
	if res.DeletedCount > 0 {
		m.log.Debug("purged expired track tombstones", "count", res.DeletedCount)
	}
	return nil
}

// startTombstonePurge runs purgeExpiredTombstones on a periodic ticker
// until ctx is cancelled (the provider's lifecycle context, cancelled in
// Stop before the wait group is awaited).
func (m *MusicProvider) startTombstonePurge(ctx context.Context) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()

		ticker := time.NewTicker(tombstonePurgeInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := m.purgeExpiredTombstones(ctx); err != nil {
					m.log.Error("failed to purge expired track tombstones", "error", err)
				}
			}
		}
	}()
}

// carryIdentity is the delete-time half of move identity: when old is about
// to be tombstoned and the same file (same fingerprint) was already created
// somewhere else within identityMoveWindow, the create was handled first and
// found no tombstone to revive, so the new Track got a new id. Everything
// that references old's id (stars, ratings, play counts, playlist entries,
// bookmarks, the play queue) moves to the new Track. Idempotent: running it
// again finds nothing left to move.
func (m *MusicProvider) carryIdentity(ctx context.Context, old *Track) error {
	if old.Fingerprint == "" {
		return nil
	}
	var successor Track
	err := m.db.Collection(tracksCollection).FindOne(ctx, bson.M{
		"fingerprint": old.Fingerprint,
		"deleted":     false,
		"_id":         bson.M{"$ne": old.Id},
		"createdAt":   bson.M{"$gte": time.Now().Add(-identityMoveWindow).UnixMilli()},
	}, options.FindOne().SetSort(bson.M{"createdAt": -1})).Decode(&successor)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("while looking for the successor of %s: %w", old.Id.Hex(), err)
	}
	return m.moveReferences(ctx, old.Id.Hex(), successor.Id.Hex())
}

// adoptIdentity is the create-time counterpart of carryIdentity: a Track that
// was just inserted takes over the references of a tombstone with the same
// fingerprint from within identityMoveWindow. It covers the create racing a
// delete that tombstoned the old file after the in-place revive looked.
func (m *MusicProvider) adoptIdentity(ctx context.Context, created *Track) error {
	if created.Fingerprint == "" {
		return nil
	}
	var predecessor Track
	err := m.db.Collection(tracksCollection).FindOne(ctx, bson.M{
		"fingerprint": created.Fingerprint,
		"deleted":     true,
		"_id":         bson.M{"$ne": created.Id},
		"deletedAt":   bson.M{"$gte": time.Now().Add(-identityMoveWindow).UnixMilli()},
	}, options.FindOne().SetSort(bson.M{"deletedAt": -1})).Decode(&predecessor)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("while looking for the predecessor of %s: %w", created.Id.Hex(), err)
	}
	return m.moveReferences(ctx, predecessor.Id.Hex(), created.Id.Hex())
}

// moveReferences re-points every per-user record that names the track id
// from at the track id to. Annotations and bookmarks are unique per user and
// track: where the user already has one for the target, the two are merged
// (the stronger signal of each wins) and the old one is dropped.
func (m *MusicProvider) moveReferences(ctx context.Context, from, to string) error {
	cur, err := m.db.Collection(annotationsCollection).Find(ctx, bson.M{"itemId": from})
	if err != nil {
		return fmt.Errorf("while moving annotations: %w", err)
	}
	var annotations []Annotation
	if err := cur.All(ctx, &annotations); err != nil {
		return fmt.Errorf("while moving annotations: %w", err)
	}
	for _, ann := range annotations {
		coll := m.db.Collection(annotationsCollection)
		_, err := coll.UpdateOne(ctx, bson.M{"_id": ann.Id}, bson.M{"$set": bson.M{"itemId": to}})
		if err == nil {
			continue
		}
		if !mongo.IsDuplicateKeyError(err) {
			return fmt.Errorf("while moving annotation %s: %w", ann.Id.Hex(), err)
		}
		var target Annotation
		if err := coll.FindOne(ctx, bson.M{"userId": ann.UserId, "itemId": to}).Decode(&target); err != nil {
			return fmt.Errorf("while merging annotation %s: %w", ann.Id.Hex(), err)
		}
		merged := bson.M{
			"playCount":    target.PlayCount + ann.PlayCount,
			"lastPlayedAt": max(target.LastPlayedAt, ann.LastPlayedAt),
		}
		if target.StarredAt == nil && ann.StarredAt != nil {
			merged["starredAt"] = *ann.StarredAt
		}
		if target.Rating == 0 {
			merged["rating"] = ann.Rating
		}
		if _, err := coll.UpdateOne(ctx, bson.M{"_id": target.Id}, bson.M{"$set": merged}); err != nil {
			return fmt.Errorf("while merging annotation %s: %w", ann.Id.Hex(), err)
		}
		if _, err := coll.DeleteOne(ctx, bson.M{"_id": ann.Id}); err != nil {
			return fmt.Errorf("while merging annotation %s: %w", ann.Id.Hex(), err)
		}
	}

	arrayFilter := options.UpdateMany().SetArrayFilters([]any{bson.M{"e": from}})
	for _, coll := range []string{playlistsCollection, playQueuesCollection} {
		if _, err := m.db.Collection(coll).UpdateMany(ctx, bson.M{"trackIds": from},
			bson.M{"$set": bson.M{"trackIds.$[e]": to}}, arrayFilter); err != nil {
			return fmt.Errorf("while moving %s entries: %w", coll, err)
		}
	}
	if _, err := m.db.Collection(playQueuesCollection).UpdateMany(ctx, bson.M{"currentId": from},
		bson.M{"$set": bson.M{"currentId": to}}); err != nil {
		return fmt.Errorf("while moving play queue positions: %w", err)
	}

	bookmarks := m.db.Collection(bookmarksCollection)
	bcur, err := bookmarks.Find(ctx, bson.M{"trackId": from})
	if err != nil {
		return fmt.Errorf("while moving bookmarks: %w", err)
	}
	var moved []Bookmark
	if err := bcur.All(ctx, &moved); err != nil {
		return fmt.Errorf("while moving bookmarks: %w", err)
	}
	for _, bm := range moved {
		_, err := bookmarks.UpdateOne(ctx, bson.M{"_id": bm.Id}, bson.M{"$set": bson.M{"trackId": to}})
		if mongo.IsDuplicateKeyError(err) {
			_, err = bookmarks.DeleteOne(ctx, bson.M{"_id": bm.Id})
		}
		if err != nil {
			return fmt.Errorf("while moving bookmark %s: %w", bm.Id.Hex(), err)
		}
	}
	return nil
}
