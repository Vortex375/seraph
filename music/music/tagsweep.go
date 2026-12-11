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
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// sweepPageSize is how many documents one sweep page pulls. The sweep is
// deliberately unheroic: it competes with live ingestion and query serving
// for the audio-metadata service and Mongo, so it walks the backlog in
// small pages with a pause between them (see sweepPagePause) rather than
// pegging the service for the length of a large library's catch-up.
const sweepPageSize = 50

// sweepPagePause is how long the sweep waits between pages.
const sweepPagePause = 250 * time.Millisecond

// startTagSweep launches the background tag sweep on boot - see
// runTagSweep. Progress lives on the documents themselves (tagVersion),
// so a restart simply resumes; nothing is stored elsewhere and nothing
// has to be marked done.
func (m *MusicProvider) startTagSweep(ctx context.Context) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if err := m.runTagSweep(ctx); err != nil {
			if ctx.Err() != nil {
				// shutdown, not a failure
				return
			}
			m.log.Error("music tag sweep failed", "error", err)
		}
	}()
}

// runTagSweep brings every non-deleted track up to currentTagVersion:
// each stale track is fetched through the audio-metadata service exactly
// as live ingestion does and run through applyTags (tags.go), the single
// tag-derivation point - the sweep never re-derives ids, fingerprint,
// search or tag fields on its own. This is how extraction improvements
// (e.g. the fields added by a tag version bump) reach tracks already in
// the read model without any user action.
//
// Concurrency is 1 (the sweep is one goroutine) and a pause separates
// pages. A track whose tags cannot be fetched (file gone, provider
// unreachable) keeps its old version and is retried on the next boot:
// it is logged and skipped, never allowed to stall the sweep. Music has
// no delta feed, so there is no seq to bump - the sweep writes only the
// re-tagged fields plus tagVersion. A restart mid-sweep resumes for
// free: the next boot finds exactly the documents still stale.
func (m *MusicProvider) runTagSweep(ctx context.Context) error {
	var afterID *bson.ObjectID
	for {
		tracks, err := m.nextTagSweepBatch(ctx, tagSweepStaleFilter(), afterID)
		if err != nil {
			return err
		}
		if len(tracks) == 0 {
			return nil
		}
		afterID = &tracks[len(tracks)-1].Id

		for _, track := range tracks {
			if err := m.sweepRetag(ctx, track); err != nil {
				return err
			}
		}

		if len(tracks) < sweepPageSize {
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(sweepPagePause):
		}
	}
}

// tagSweepStaleFilter is the Mongo filter selecting documents the sweep
// still has to visit: not deleted, and either at a version below the
// current one or predating the version field entirely (pre-feature
// documents have no tagVersion at all, and Mongo range queries do not
// match a missing field).
func tagSweepStaleFilter() bson.M {
	return bson.M{
		"deleted": bson.M{"$ne": true},
		"$or": bson.A{
			bson.M{"tagVersion": bson.M{"$lt": currentTagVersion}},
			bson.M{"tagVersion": bson.M{"$exists": false}},
		},
	}
}

// nextTagSweepBatch returns the oldest (by _id) up to sweepPageSize
// documents matching filter, strictly after afterID when it is non-nil.
//
// The paging is cursor-based (each page starts past the previous page's
// last _id), NOT "re-query the same filter": a track the pass cannot
// process (a file that cannot be fetched, say) keeps its old version and
// would otherwise sit at the head of the same oldest-first sort forever,
// re-fetched and re-failed on every page - the sweep would never reach
// the tracks behind it and never terminate while a whole page's worth of
// files were unreadable (an audio-metadata service offline at boot,
// say). With the cursor, a failing track is skipped exactly once per
// boot - it stays in the stale pool for the next boot to retry - and
// later tracks are still processed, which is the "skipped, never allowed
// to stall the sweep" rule.
func (m *MusicProvider) nextTagSweepBatch(ctx context.Context, filter bson.M, afterID *bson.ObjectID) ([]Track, error) {
	if afterID != nil {
		filter["_id"] = bson.M{"$gt": *afterID}
	}
	findOpts := options.Find().
		SetSort(bson.D{{Key: "_id", Value: 1}}).
		SetLimit(int64(sweepPageSize))

	cur, err := m.db.Collection(tracksCollection).Find(ctx, filter, findOpts)
	if err != nil {
		return nil, fmt.Errorf("finding sweep candidates: %w", err)
	}
	defer cur.Close(ctx)

	var tracks []Track
	if err := cur.All(ctx, &tracks); err != nil {
		return nil, fmt.Errorf("reading sweep candidates: %w", err)
	}
	return tracks, nil
}

// A track whose tags cannot be fetched (the file is gone, its provider
// or the audio-metadata service unreachable, an error class applyTags
// reports as fatal like NotFound) keeps its old version: it is logged
// and skipped, retried on the next boot, never allowed to stall the
// sweep. Error classes applyTags accepts (Unsupported/Unreadable) come
// back as a tagError on the re-tagged document like any other extraction.
func (m *MusicProvider) sweepRetag(ctx context.Context, track Track) error {
	resp, err := m.fetchTags(ctx, track.ProviderId, track.Path)
	if err != nil {
		// The tags could not be fetched. Keep the old version: the
		// document stays in the stale pool and is retried on the next
		// boot. It must not stall the sweep - later tracks are still
		// processed.
		m.log.Warn("music tag sweep: could not fetch tags; keeping old version",
			"error", err, "providerId", track.ProviderId, "path", track.Path)
		return nil
	}

	// Route through applyTags - the single tag-derivation point - on a
	// freshly-built track carrying only what the derivation reads (the
	// physical location and the size the fingerprint is built from);
	// every other field is left for the $set below to write.
	retagged := Track{
		ProviderId: track.ProviderId,
		Path:       track.Path,
		Size:       track.Size,
	}
	if err := applyTags(&retagged, resp); err != nil {
		m.log.Warn("music tag sweep: could not derive tags; keeping old version",
			"error", err, "providerId", track.ProviderId, "path", track.Path)
		return nil
	}

	// The write is guarded on the document still being stale AND still
	// not deleted: a live event for the same path (or a deletion) that
	// commits first makes this write a no-op, rather than a stale
	// re-tag overwriting fresher data or resurrecting a tombstone. Only
	// the fields applyTags derived are written - the sweep owns no other
	// field of the document (no size/modTime/mime refresh: those belong
	// to live events), and music has no seq to bump.
	filter := tagSweepStaleFilter()
	filter["providerId"] = track.ProviderId
	filter["path"] = track.Path

	update := bson.M{"$set": bson.M{
		"title":        retagged.Title,
		"artist":       retagged.Artist,
		"album":        retagged.Album,
		"albumArtist":  retagged.AlbumArtist,
		"genre":        retagged.Genre,
		"year":         retagged.Year,
		"track":        retagged.Track,
		"disc":         retagged.Disc,
		"durationMs":   retagged.DurationMs,
		"bitRateKbps":  retagged.BitRateKbps,
		"sampleRateHz": retagged.SampleRateHz,
		"channels":     retagged.Channels,
		"compilation":  retagged.Compilation,
		"mbTrackId":    retagged.MbTrackId,
		"mbAlbumId":    retagged.MbAlbumId,
		"mbArtistId":   retagged.MbArtistId,
		"hasPicture":   retagged.HasPicture,
		"albumId":      retagged.AlbumId,
		"artistId":     retagged.ArtistId,
		"fingerprint":  retagged.Fingerprint,
		"searchTokens": retagged.SearchTokens,
		"tagError":     retagged.TagError,
		"tagVersion":   currentTagVersion,
	}}

	var before Track
	err = m.db.Collection(tracksCollection).FindOneAndUpdate(ctx, filter, update,
		options.FindOneAndUpdate().SetReturnDocument(options.Before)).Decode(&before)
	if errors.Is(err, mongo.ErrNoDocuments) {
		// a live event got there first and maintained the views itself
		return nil
	}
	if err != nil {
		return fmt.Errorf("sweep re-tag %s/%s: %w", track.ProviderId, track.Path, err)
	}

	// The ids may have changed: the old album and artist lose the track and
	// the new ones gain it.
	retagged.Id = before.Id
	retagged.Dir = before.Dir
	if err := m.refreshViews(ctx, &before, &retagged); err != nil {
		return fmt.Errorf("sweep re-tag %s/%s: %w", track.ProviderId, track.Path, err)
	}
	return nil
}
