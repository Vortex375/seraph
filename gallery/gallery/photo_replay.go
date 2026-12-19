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

package gallery

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/gallery/geo"
	"umbasa.net/seraph/messaging"
)

// photoReplayMarkerId is the _id of the one-off photo replay's marker
// document in the gallerySequenceCounters collection (see
// dotfileSweepMarkerId). Fields: lastId (ObjectID of the last galleryPhotos
// document published, the resume point) and done (bool).
const photoReplayMarkerId = "photoReplay"

// photoMetadataReplayMarkerId is the _id of the one-off METADATA replay's
// marker document - the same shape and the same replay code, publishing
// metadata events instead of upserted ones (research R3).
const photoMetadataReplayMarkerId = "photoMetadataReplay"

// Both replays are one-offs, but re-running one must never re-run the
// other: to re-run them, delete the respective marker document(s) and
// restart gallery with ai.enabled set, e.g.
//
//	// re-run the upserted replay only
//	db.gallerySequenceCounters.deleteOne({_id: "photoReplay"})
//	// re-run the metadata replay only
//	db.gallerySequenceCounters.deleteOne({_id: "photoMetadataReplay"})
//	// or both
//	db.gallerySequenceCounters.deleteMany({_id: {$in: ["photoReplay", "photoMetadataReplay"]}})
//
// Re-running the upserted replay after wiping the gallery_ai database
// re-sends every photo with its analysis; re-running the metadata replay
// re-sends only Capture Date and Place. Both are idempotent: gallery-ai
// drops events whose seq it has already processed.
const photoReplayBatchSize = 500

// replayPhoto is the projection of one galleryPhotos document the replay
// walks: the physical key, the seq to stamp on the event, and the metadata
// fields the event carries (see photoMetaFor).
type replayPhoto struct {
	Id               bson.ObjectID `bson:"_id"`
	ProviderId       string        `bson:"providerId"`
	Path             string        `bson:"path"`
	Seq              int64         `bson:"seq"`
	CapturedAt       int64         `bson:"capturedAt"`
	CapturedAtOffset *int          `bson:"capturedAtOffset"`
	Place            *geo.Place    `bson:"place"`
}

// startPhotoReplay runs both one-off replays - upserted, then metadata -
// sequentially in the background (tracked on g.wg like the dotfile sweep).
// A failure is logged and retried from the persisted lastId on the next
// restart; each replay's marker is independent of the other's. A no-op
// unless ai.enabled is set.
func (g *GalleryProvider) startPhotoReplay(ctx context.Context) {
	if g.js == nil || !g.aiEnabled {
		return
	}
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		if err := g.runPhotoReplay(ctx); err != nil {
			g.log.Error("failed to replay existing gallery photos to gallery-ai; will resume on next restart",
				"error", err)
			return
		}
		if err := g.runPhotoMetadataReplay(ctx); err != nil {
			g.log.Error("failed to replay photo metadata to gallery-ai; will resume on next restart",
				"error", err)
		}
	}()
}

// photoReplaySpec parameterises runPhotoReplay: one replay pass per (change
// kind, marker), everything else shared. buildEvent turns a walked document
// into the event's change kind and meta.
type photoReplaySpec struct {
	// markerId is this replay's marker document _id in
	// gallerySequenceCounters.
	markerId string
	// jobName/jobLabel are the progress-job identity ("gallery.replay",
	// "Replaying gallery photos to gallery-ai" and its metadata sibling).
	jobName  string
	jobLabel string
	// buildEvent produces the event kind and the meta for one document.
	buildEvent func(d replayPhoto) (change string, meta *events.GalleryPhotoMeta)
}

// upsertReplaySpec: the original replay - every non-deleted photo gets an
// upserted event with its current seq, now carrying meta too.
func (g *GalleryProvider) upsertReplaySpec() photoReplaySpec {
	return photoReplaySpec{
		markerId: photoReplayMarkerId,
		jobName:  "gallery.replay",
		jobLabel: "Replaying gallery photos to gallery-ai",
		buildEvent: func(d replayPhoto) (string, *events.GalleryPhotoMeta) {
			return events.GalleryPhotoUpserted, photoMetaFor(d.CapturedAt, d.CapturedAtOffset, d.Place)
		},
	}
}

// runPhotoReplay publishes an upserted GalleryPhotoChangedEvent (with the
// document's current seq and meta) for every non-deleted galleryPhotos
// document, ordered by _id, in batches. After each batch the last published
// _id is persisted in the marker so a restart resumes after it; the marker
// is set done at the end. Republishing is harmless: gallery-ai drops events
// whose seq it has already processed.
func (g *GalleryProvider) runPhotoReplay(ctx context.Context) error {
	return g.runPhotoReplaySpec(ctx, g.upsertReplaySpec())
}

// runPhotoMetadataReplay is the one-off metadata replay (research R3): the
// same batching/resume code under the photoMetadataReplay marker,
// publishing a metadata event with the document's meta and current seq for
// every non-deleted photo, so gallery-ai learns every photo's Capture Date
// and Place without any ML call. Equal-seq metadata is idempotent, so this
// is safe on already-analysed photos and safe to repeat.
func (g *GalleryProvider) runPhotoMetadataReplay(ctx context.Context) error {
	return g.runPhotoReplaySpec(ctx, photoReplaySpec{
		markerId: photoMetadataReplayMarkerId,
		jobName:  "gallery.metadata-replay",
		jobLabel: "Updating photo dates and places in gallery-ai",
		buildEvent: func(d replayPhoto) (string, *events.GalleryPhotoMeta) {
			return events.GalleryPhotoMetadata, photoMetaFor(d.CapturedAt, d.CapturedAtOffset, d.Place)
		},
	})
}

// runPhotoReplaySpec is the replay loop shared by both replays: see
// runPhotoReplay's docs - marker, job and event kind differ, the
// batching/resume mechanics do not.
func (g *GalleryProvider) runPhotoReplaySpec(ctx context.Context, spec photoReplaySpec) (err error) {
	var marker struct {
		LastId bson.ObjectID `bson:"lastId"`
		Done   bool          `bson:"done"`
	}
	err = g.sequences.counters.FindOne(ctx, bson.M{"_id": spec.markerId}).Decode(&marker)
	if err != nil && err != mongo.ErrNoDocuments {
		return fmt.Errorf("reading photo replay marker: %w", err)
	}
	if marker.Done {
		g.log.Debug("photo replay already done; skipping", "marker", spec.markerId)
		return nil
	}

	lastId := marker.LastId
	published := 0

	remaining := bson.M{"deleted": bson.M{"$ne": true}}
	if !lastId.IsZero() {
		remaining["_id"] = bson.M{"$gt": lastId}
	}
	total, countErr := g.photos.CountDocuments(ctx, remaining)
	if countErr != nil {
		return fmt.Errorf("counting gallery photos to replay: %w", countErr)
	}
	job := messaging.NewJob(g.nc, spec.jobName, spec.jobLabel)
	defer job.Close()
	job.Progress(0, total, "")
	defer func() {
		switch {
		case err == nil:
			job.Complete(fmt.Sprintf("%d photos replayed", published))
		case ctx.Err() == nil: // a shutdown is resumed on restart, not a failure
			job.Fail(err)
		}
	}()
	for {
		filter := bson.M{"deleted": bson.M{"$ne": true}}
		if !lastId.IsZero() {
			filter["_id"] = bson.M{"$gt": lastId}
		}
		findOpts := options.Find().
			SetSort(bson.M{"_id": 1}).
			SetLimit(photoReplayBatchSize).
			SetProjection(bson.M{"providerId": 1, "path": 1, "seq": 1,
				"capturedAt": 1, "capturedAtOffset": 1, "place": 1})
		cur, err := g.photos.Find(ctx, filter, findOpts)
		if err != nil {
			return fmt.Errorf("finding gallery photos to replay: %w", err)
		}
		var docs []replayPhoto
		err = cur.All(ctx, &docs)
		if err != nil {
			return fmt.Errorf("finding gallery photos to replay: %w", err)
		}
		if len(docs) == 0 {
			break
		}

		var pubErr error
		for _, d := range docs {
			if pubErr = ctx.Err(); pubErr != nil {
				break
			}
			change, meta := spec.buildEvent(d)
			if pubErr = g.publishPhotoChanged(ctx, d.ProviderId, d.Path, change, d.Seq, meta); pubErr != nil {
				pubErr = fmt.Errorf("replaying %s/%s: %w", d.ProviderId, d.Path, pubErr)
				break
			}
			lastId = d.Id
			published++
			job.Progress(int64(published), total, "")
		}

		// persist progress up to the last photo actually published, so a
		// failed publish is retried on the next restart rather than skipped.
		if !lastId.IsZero() {
			saveCtx := ctx
			if pubErr != nil {
				saveCtx = context.WithoutCancel(ctx)
			}
			_, err = g.sequences.counters.UpdateOne(saveCtx, bson.M{"_id": spec.markerId},
				bson.M{"$set": bson.M{"lastId": lastId}}, options.UpdateOne().SetUpsert(true))
			if err != nil {
				return fmt.Errorf("saving photo replay progress: %w", err)
			}
		}
		if pubErr != nil {
			return pubErr
		}
	}

	_, err = g.sequences.counters.UpdateOne(ctx, bson.M{"_id": spec.markerId},
		bson.M{"$set": bson.M{"done": true}}, options.UpdateOne().SetUpsert(true))
	if err != nil {
		return fmt.Errorf("marking photo replay done: %w", err)
	}
	g.log.Info("photo replay complete", "marker", spec.markerId, "published", published)
	return nil
}
