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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/file-provider/fileprovider"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/util"
)

// isDotfile reports whether the final path segment of filePath begins with
// ".", matching the dotfile convention (a .DS_Store, an editor lock file, an
// interrupted-upload staging file like ".foo.jpg.part"). A directory whose
// name begins with "." is already rejected by the IsDir check that runs
// before this predicate on both the live and backfill paths, so this only
// needs to look at the basename.
func isDotfile(filePath string) bool {
	return strings.HasPrefix(path.Base(filePath), ".")
}

// ingestConsumerName is the durable JetStream consumer name the gallery
// service uses on events.FileChangedStream. Fixed and well-known, like the
// thumbnailer's invalidation consumer, so the delivery position survives
// restarts: a durable that isn't recreated under the same name starts over
// from the beginning of the stream.
const ingestConsumerName = "SERAPH_GALLERY_INGEST"

// ingestParallel bounds how many file-change events are processed
// concurrently. Metadata extraction reads the full file over NATS
// request/reply and decodes it, so this is deliberately modest - this is
// background ingestion, not an interactive request.
const ingestParallel = 4

// prefixCacheRetryInterval is how long refreshPrefixCache waits before
// retrying after the source folder listing or a folder's resolution request
// itself failed. A var so tests can shorten it.
var prefixCacheRetryInterval = 30 * time.Second

// prefix is a resolved physical location a Gallery Source Folder currently
// points at: every event under providerId+path (as a path prefix) belongs to
// at least one configured folder.
type prefix struct {
	providerId string
	path       string // cleaned, no trailing slash except root "/"
}

// contains reports whether p is a prefix of (or equal to) candidatePath on
// the same provider. Comparison is prefix-of-path-segments, not
// string-prefix, so a folder named "/Photos2" does not match a configured
// folder "/Photos".
func (p prefix) contains(providerId string, candidatePath string) bool {
	if p.providerId != providerId {
		return false
	}
	if p.path == "/" {
		return true
	}
	if candidatePath == p.path {
		return true
	}
	return strings.HasPrefix(candidatePath, p.path+"/")
}

// prefixCache is the cheap-matching structure event ingestion filters
// against: the resolved physical prefixes of every configured Gallery Source
// Folder, across all users. Resolution (a SpaceResolveRequest per configured
// folder) happens when the cache is (re)built, never per event - that is the
// whole point of caching it.
//
// The cache is rebuilt on startup, on ADD (see handleSourceFolderCrud), and
// on a relevant spaces.changed event (see spaceschanged.go) - so a Space
// re-pointed at a different File Provider, one that becomes inaccessible, or
// one that is deleted is all picked up without a restart. refresh() (see
// refreshPrefixCache below) is the seam every one of those call sites shares.
type prefixCache struct {
	mu       sync.RWMutex
	prefixes []prefix
	// loaded is false until the first successful refresh: before that an
	// empty prefix set means "unknown", not "no folders"
	loaded bool
}

func newPrefixCache() *prefixCache {
	return &prefixCache{}
}

func (c *prefixCache) set(prefixes []prefix) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prefixes = prefixes
	c.loaded = true
}

func (c *prefixCache) ready() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.loaded
}

// matches reports whether the given physical (providerId, path) falls under
// any cached prefix. O(number of configured folders), with no network call -
// this is what keeps per-event filtering cheap.
func (c *prefixCache) matches(providerId string, filePath string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, p := range c.prefixes {
		if p.contains(providerId, filePath) {
			return true
		}
	}
	return false
}

// refresh re-resolves every configured Gallery Source Folder (across all
// users - the cache is not per-user, see package docs) and replaces the
// cached prefix set. A folder whose Space no longer resolves for its owner
// (access revoked, Space deleted) is simply dropped from the cache: its
// events stop matching, which is exactly the access-control behaviour the
// query path also relies on.
//
// It also persists each successfully resolved prefix back onto its folder
// document (PhysicalProviderId/PhysicalPath - see cachePhysicalPrefix). That
// matters because this function is the single seam every resolution trigger
// shares - startup, ADD, and a relevant spaces.changed event (see
// reactToSpaceChanged) - so an administrator re-pointing a Space at a
// different File Provider updates the persisted prefix here too, not just
// the in-memory ingestion cache. Without that, a folder REMOVEd after a
// re-point would sweep tombstones against the OLD physical prefix and a
// mirror would keep showing photos that had actually gone away.
//
// A folder that fails to resolve keeps its last persisted prefix rather than
// having it cleared: an unresolvable folder is usually a transient or
// access-related condition, and the stale-but-real prefix is strictly better
// than nothing for a later REMOVE sweep, which is the only thing that reads
// it.
func (g *GalleryProvider) refreshPrefixCache(ctx context.Context) error {
	cur, err := g.sourceFolders.Find(ctx, bson.M{})
	if err != nil {
		g.schedulePrefixCacheRetry()
		return fmt.Errorf("while listing gallery source folders: %w", err)
	}

	folders := make([]GallerySourceFolder, 0)
	if err := cur.All(ctx, &folders); err != nil {
		g.schedulePrefixCacheRetry()
		return fmt.Errorf("while listing gallery source folders: %w", err)
	}

	seen := make(map[prefix]bool)
	prefixes := make([]prefix, 0, len(folders))
	unreachable := false
	for _, f := range folders {
		res, err := g.resolveSpace(ctx, spacesResolveRequest(f))
		if err != nil {
			unreachable = true
			// Spaces not answering says nothing about the folder itself, and
			// excluding it would ack-and-drop its events until the retry
			// below succeeds: keep matching on the last persisted prefix
			if f.PhysicalProviderId == "" {
				g.log.Warn("failed to resolve gallery source folder; excluding it from ingestion until it resolves",
					"error", err, "userId", f.UserId, "spaceProviderId", f.SpaceProviderId, "path", f.Path)
				continue
			}
			g.log.Warn("failed to resolve gallery source folder; ingesting on its last known prefix until it resolves",
				"error", err, "userId", f.UserId, "spaceProviderId", f.SpaceProviderId, "path", f.Path)
			p := prefix{providerId: f.PhysicalProviderId, path: f.PhysicalPath}
			if !seen[p] {
				seen[p] = true
				prefixes = append(prefixes, p)
			}
			continue
		}
		if res.Error != "" || res.ProviderId == "" {
			g.log.Warn("gallery source folder does not resolve; excluding it from ingestion",
				"error", res.Error, "userId", f.UserId, "spaceProviderId", f.SpaceProviderId, "path", f.Path)
			continue
		}

		p := prefix{providerId: res.ProviderId, path: joinPhysicalPath(res.Path, f.Path)}

		// keep the folder's persisted physical prefix in step with what it
		// actually resolves to right now - see this function's docs and
		// GallerySourceFolder.PhysicalProviderId/PhysicalPath
		if f.PhysicalProviderId != p.providerId || f.PhysicalPath != p.path {
			if err := g.cachePhysicalPrefix(ctx, f.Id, p); err != nil {
				g.log.Error("failed to update persisted physical prefix for gallery source folder",
					"error", err, "folderId", f.Id.Hex(), "userId", f.UserId, "spaceProviderId", f.SpaceProviderId)
			}
		}

		if !seen[p] {
			seen[p] = true
			prefixes = append(prefixes, p)
		}
	}

	g.prefixCache.set(prefixes)
	g.log.Debug("refreshed gallery source folder prefix cache", "count", len(prefixes))

	// A failed resolve request (as opposed to a resolve that answered "no
	// such space" / "no access") usually means the Spaces service is not up
	// yet - typical right after a deploy. Nothing else would refresh the
	// cache, and until it does every event for the excluded folders is
	// acked and dropped, so retry.
	if unreachable {
		g.schedulePrefixCacheRetry()
	}
	return nil
}

// schedulePrefixCacheRetry re-runs refreshPrefixCache after
// prefixCacheRetryInterval, at most one pending retry at a time; a retry
// that still cannot reach the Spaces service schedules the next one.
func (g *GalleryProvider) schedulePrefixCacheRetry() {
	ctx := g.backfillCtx
	if ctx == nil || !g.prefixRetryPending.CompareAndSwap(false, true) {
		return
	}
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		select {
		case <-time.After(prefixCacheRetryInterval):
		case <-ctx.Done():
			g.prefixRetryPending.Store(false)
			return
		}
		g.prefixRetryPending.Store(false)
		if err := g.refreshPrefixCache(ctx); err != nil {
			g.log.Error("retrying gallery source folder prefix cache refresh failed", "error", err)
		}
	}()
}

// startIngestConsumer creates (or reattaches to) the durable file-change
// consumer and begins ingesting FileChangedEvent messages in the background.
func (g *GalleryProvider) startIngestConsumer(ctx context.Context) (*ingestConsumer, error) {
	if g.js == nil {
		return nil, nil
	}

	streamCtx := context.Background()

	stream, err := g.js.CreateOrUpdateStream(streamCtx, jetstream.StreamConfig{
		Name:     events.FileChangedStream,
		Subjects: []string{events.FileChangedTopic},
	})
	if err != nil {
		return nil, fmt.Errorf("create/update %s stream: %w", events.FileChangedStream, err)
	}

	cons, err := stream.CreateOrUpdateConsumer(streamCtx, jetstream.ConsumerConfig{
		Durable:   ingestConsumerName,
		AckPolicy: jetstream.AckExplicitPolicy,
	})
	if err != nil {
		return nil, fmt.Errorf("create/update %s consumer: %w", ingestConsumerName, err)
	}

	iter, err := cons.Messages()
	if err != nil {
		return nil, fmt.Errorf("start consuming %s: %w", ingestConsumerName, err)
	}

	ic := &ingestConsumer{
		g:       g,
		iter:    iter,
		limiter: util.NewLimiter(ingestParallel),
	}

	g.wg.Add(1)
	go ic.loop(ctx, &g.wg)

	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		g.reportIngestJob(ctx, cons)
	}()

	return ic, nil
}

type ingestConsumer struct {
	g       *GalleryProvider
	iter    jetstream.MessagesContext
	limiter util.Limiter
}

func (ic *ingestConsumer) stop() {
	if ic == nil {
		return
	}
	ic.iter.Stop()
}

func (ic *ingestConsumer) loop(ctx context.Context, wg *sync.WaitGroup) {
	defer wg.Done()

	for {
		msg, err := ic.iter.Next()
		if errors.Is(err, jetstream.ErrMsgIteratorClosed) {
			return
		}
		if err != nil {
			ic.g.log.Error("file-change consumer error", "error", err)
			return
		}

		if !ic.limiter.Begin(ctx) {
			return
		}

		ic.g.wg.Add(1)
		go func() {
			defer ic.g.wg.Done()
			defer ic.limiter.End()
			ic.handleMessage(ctx, msg)
		}()
	}
}

func (ic *ingestConsumer) handleMessage(ctx context.Context, msg jetstream.Msg) {
	g := ic.g

	ev := events.FileChangedEvent{}
	if err := ev.Unmarshal(msg.Data()); err != nil {
		g.log.Error("failed to deserialize FileChangedEvent", "error", err)
		// malformed payload will never parse on redelivery either
		msg.Ack()
		return
	}

	if ev.IsDir {
		// the gallery only ever holds files
		msg.Ack()
		return
	}

	if isDotfile(ev.Path) {
		// dotfiles never produce a galleryPhotos document on either the
		// Created/Changed or the Deleted branch, so reject before the
		// prefix-cache lookup covers both
		msg.Ack()
		return
	}

	if !g.prefixCache.ready() {
		// the source folders could not be loaded yet (MongoDB unavailable):
		// filtering against an empty set would ack and drop every event, so
		// leave it unacked for redelivery until the retry loads them
		return
	}

	// cheap reject: no resolve, just a prefix-set lookup
	if !g.prefixCache.matches(ev.ProviderID, ev.Path) {
		msg.Ack()
		return
	}

	ctx, span := g.tracer.Start(ctx, "handleFileChanged")
	defer span.End()

	var err error
	switch ev.Change {
	case events.FileChangedEventDeleted:
		err = g.markDeleted(ctx, ev.ProviderID, ev.Path)
	case events.FileChangedEventCreated, events.FileChangedEventChanged:
		err = g.upsertPhoto(ctx, &ev)
	default:
		// unknown change kind: nothing to do, but ack so it doesn't block
		// the stream forever
	}

	if err != nil && ev.Change != events.FileChangedEventDeleted && errors.Is(err, fs.ErrNotExist) {
		// The file is gone by the time the event is processed (deleted or
		// moved since, or a replayed event for a long-gone file). That is
		// the current state, not a failure: retrying can never succeed.
		err = g.markDeleted(ctx, ev.ProviderID, ev.Path)
	}

	if err != nil {
		g.log.Error("failed to process file-change event for gallery", "provider", ev.ProviderID, "path", ev.Path, "change", ev.Change, "error", err)
		// leave unacked so JetStream redelivers; the handler is idempotent
		// (upsert on the physical key), so redelivery is safe. This is also
		// how a corrupt/truncated file for ONE item is prevented from
		// stalling ingestion for the rest of the folder: every other event
		// keeps being acked and processed independently.
		return
	}

	msg.Ack()
}

// markDeleted removes a photo from the listing in response to a "deleted"
// file-change event. The document is flagged rather than physically removed:
// a later re-creation at the same path is then an ordinary upsert.
//
// This is also the delta feed's tombstone write: bumping Seq on the same
// update that sets Deleted is what makes the deletion show up as a changed
// row the next time a client polls past this point (see delta.go) - a mirror
// sees a tombstone for the item and removes it locally, rather than the
// document silently vanishing from a query it can no longer distinguish from
// "never existed".
func (g *GalleryProvider) markDeleted(ctx context.Context, providerId string, filePath string) error {
	var stampedSeq int64
	var matched bool
	err := g.withSequence(ctx, func(seq int64) error {
		filter := bson.M{"providerId": providerId, "path": filePath}
		update := bson.M{"$set": bson.M{"deleted": true, "seq": seq}}
		res, err := g.photos.UpdateOne(ctx, filter, update)
		if err != nil {
			return err
		}
		stampedSeq = seq
		matched = res.MatchedCount > 0
		return nil
	})
	if err != nil {
		return err
	}

	// nothing to tell consumers about a photo that was never in the read model
	if matched {
		// deleted events never carry meta
		g.dispatchPhotoChanged(ctx, providerId, filePath, events.GalleryPhotoDeleted, stampedSeq, nil)
	}
	return nil
}

// upsertPhoto extracts metadata for a created/changed file and writes it
// into the read model, upserted on the physical key (providerId, path) so
// the same file arriving twice - by two live events, or later by backfill -
// produces exactly one document.
//
// This is the live-event path, so it always performs full byte-level
// extraction and always writes metadataPending: false - even if a prior
// backfill page had already written a MetadataPending placeholder for this
// same physical key. A live event carries strictly better information than
// backfill ever can (see backfill.go's package docs on the metadata
// tension), so it unconditionally wins and heals the placeholder, regardless
// of which of the two arrived first.
func (g *GalleryProvider) upsertPhoto(ctx context.Context, ev *events.FileChangedEvent) error {
	meta, capturedAt, capturedAtOffset, capturedAtSource, err := g.extractForEvent(ctx, ev)
	if err != nil {
		return err
	}

	now := time.Now().Unix()

	lat, lon, place := resolvePhotoPlace(meta)

	var stampedSeq int64
	err = g.withSequence(ctx, func(seq int64) error {
		stampedSeq = seq
		filter := bson.M{"providerId": ev.ProviderID, "path": ev.Path}
		update := bson.M{
			"$set": bson.M{
				"providerId":       ev.ProviderID,
				"path":             ev.Path,
				"capturedAt":       capturedAt,
				"capturedAtOffset": capturedAtOffset,
				"capturedAtSource": capturedAtSource,
				"width":            meta.Width,
				"height":           meta.Height,
				"orientation":      meta.Orientation,
				"size":             ev.Size,
				"mime":             ev.Mime,
				"unsupported":      meta.Unsupported,
				"deleted":          false,
				"metadataPending":  false,
				"metadataVersion":  currentMetadataVersion,
				"lat":              lat,
				"lon":              lon,
				"place":            place,
				"geoVersion":       geoVersionFor(place),
				"seq":              seq,
			},
			// IndexedAt/CapturedAt-when-falling-back-to-indexed must only be
			// set on first insert: a later re-processing of the same file (a
			// "changed" event, or backfill racing a live event) must not move
			// an already-established "first seen" time.
			"$setOnInsert": bson.M{
				"indexedAt": now,
			},
		}

		_, err := g.photos.UpdateOne(ctx, filter, update, options.UpdateOne().SetUpsert(true))
		return err
	})
	if err != nil {
		return err
	}

	// the event carries the metadata just written, so gallery-ai stores it
	// with the analysis instead of waiting for the next metadata event
	g.dispatchPhotoChanged(ctx, ev.ProviderID, ev.Path, events.GalleryPhotoUpserted, stampedSeq, photoMetaFor(capturedAt, capturedAtOffset, place))

	// dispatch background Thumbnail pre-generation now that this photo is in
	// the read model - fire-and-forget onto the durable warm work queue, not
	// the thumbnailer's interactive path (see dispatchThumbnailWarm's docs).
	// Skipped for a file already known undecodable: the thumbnailer would
	// only fail identically and there is nothing to warm.
	if meta.Unsupported == "" {
		g.dispatchThumbnailWarm(ctx, ev.ProviderID, ev.Path)
	}

	return nil
}

// extractForEvent fetches the file through the File Provider, extracts
// pixel/orientation metadata, and resolves Capture Date via the fallback
// chain EXIF DateTimeOriginal -> file modification time -> time first
// indexed.
//
// A file that cannot be opened at all (provider error, not a decode
// failure) is reported as an error so the caller leaves the event unacked
// for redelivery - that is a transient/infra failure, not "this file is not
// a supported photo".
func (g *GalleryProvider) extractForEvent(ctx context.Context, ev *events.FileChangedEvent) (photoMetadata, int64, *int, string, error) {
	client := fileprovider.NewFileProviderClient(ev.ProviderID, g.nc, g.logging)
	defer client.Close()

	f, err := client.OpenFile(ctx, ev.Path, os.O_RDONLY, 0)
	if err != nil {
		return photoMetadata{}, 0, nil, "", fmt.Errorf("opening %s/%s: %w", ev.ProviderID, ev.Path, err)
	}
	defer f.Close()

	buf, err := bufferAll(f)
	if err != nil {
		return photoMetadata{}, 0, nil, "", fmt.Errorf("reading %s/%s: %w", ev.ProviderID, ev.Path, err)
	}

	meta := extractMetadata(buf)

	capturedAt, capturedAtOffset, capturedAtSource, exifReason := resolveCaptureDate(buf, ev)

	// Log the outcome of every extraction so a missing EXIF capture date is
	// distinguishable from "extraction never ran": the rung that won is
	// recorded, and when EXIF did not win the reason it did not is recorded
	// too. This is the only signal that lets an operator tell a file that
	// genuinely lacks DateTimeOriginal from a pipeline that never read the
	// file.
	if capturedAtSource == CaptureDateSourceExif {
		g.log.Debug("gallery: extracted capture date from EXIF",
			"providerId", ev.ProviderID, "path", ev.Path,
			"capturedAt", capturedAt, "capturedAtOffset", capturedAtOffset,
			"width", meta.Width, "height", meta.Height,
			"orientation", meta.Orientation, "unsupported", meta.Unsupported)
	} else {
		g.log.Info("gallery: EXIF capture date unavailable; falling back",
			"providerId", ev.ProviderID, "path", ev.Path,
			"capturedAtSource", capturedAtSource,
			"exifReason", exifReason,
			"unsupported", meta.Unsupported)
	}

	return meta, capturedAt, capturedAtOffset, capturedAtSource, nil
}

// resolveCaptureDate implements the Capture Date fallback chain: EXIF
// DateTimeOriginal, then the file's modification time as carried by the
// file-change event, then the current time (this item's "first indexed"
// moment) if even that is unusable.
//
// Modification time is deliberately never treated as authoritative: it is
// only rung two of the chain, because cloud-side modification time is
// effectively upload time and cannot be used as an ordering key on its own
// (see FileChangedEvent.ModTime and the package docs).
//
// A photo whose EXIF date is nonsensical (implausible year, far future) is
// still accepted as-is at rung one - it is not rejected and does not fall
// through to a later rung. Only an absent or unparseable tag falls through.
// r is tried for EXIF regardless of meta.Unsupported: a file image/Decode
// cannot handle (e.g. a RAW format Go's stdlib doesn't register) may still
// carry a perfectly good EXIF header.
//
// exifReason is non-empty whenever the EXIF rung is tried but does not win,
// so the caller (extractForEvent) can log it for diagnosis. It is empty when
// EXIF succeeds and when EXIF is not tried at all (Seek failed).
func resolveCaptureDate(r *bytes.Reader, ev *events.FileChangedEvent) (capturedAt int64, capturedAtOffset *int, capturedAtSource, exifReason string) {
	if _, err := r.Seek(0, io.SeekStart); err == nil {
		t, offset, ok, reason := exifCaptureDate(r)
		if ok {
			captured := t.Unix()
			if offset != nil {
				// Capture Date is stored as a TRUE INSTANT whenever the
				// photo allowed the offset at its place of capture to be
				// determined: the EXIF wall clock (parsed above as UTC)
				// moved back by the offset. The app reconstructs the wall
				// clock with capturedAt + capturedAtOffset - see ADR 0003.
				captured -= int64(*offset)
			}
			return captured, offset, CaptureDateSourceExif, ""
		}
		exifReason = reason
	}

	if ev.ModTime != 0 {
		// a true instant as reported by the File Provider: no offset to
		// apply, none known
		return ev.ModTime, nil, CaptureDateSourceModTime, exifReason
	}

	return time.Now().Unix(), nil, CaptureDateSourceIndexed, exifReason
}

// reportIngestJob reports the ingest queue's backlog as the Queue Job
// gallery.ingest, polling the consumer every 10 s until ctx is cancelled.
func (g *GalleryProvider) reportIngestJob(ctx context.Context, cons jetstream.Consumer) {
	job := messaging.NewJob(g.nc, "gallery.ingest", "Gallery ingest")
	defer job.Close()

	poll := func() {
		infoCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		info, err := cons.Info(infoCtx)
		if err != nil {
			g.log.Debug("gallery.ingest job: failed to read consumer info", "error", err)
			return
		}
		n := int64(info.NumPending) + int64(info.NumAckPending)
		msg := "Up to date"
		if n > 0 {
			msg = fmt.Sprintf("%d files waiting", n)
		}
		job.Pending(n, msg)
	}

	poll()
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			poll()
		}
	}
}
