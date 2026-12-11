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
	"io/fs"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"umbasa.net/seraph/audio-metadata/audiometadata"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/util"
)

// This file implements the durable file-change ingest consumer and the
// Music Folder prefix cache, ported from gallery/gallery/ingest.go with the
// photo-specific machinery left behind: no EXIF/capture-date resolution, no
// geo/place, no delta sequences, no thumbnail warm, no MetadataPending
// placeholders and no PhotoChange dispatches - none of those exist in the
// music domain model. A FileChanged event inside a user's Music Folder
// becomes a Track (tagged through the tags.go seam) or a CoverImage; events
// outside every folder are cheaply rejected against the cached physical
// prefixes; deletions tombstone; failures stay unacked for redelivery.

// isDotfile reports whether the final path segment of filePath begins with
// ".", matching the dotfile convention (a .DS_Store, an editor lock file, an
// interrupted-upload staging file like ".song.mp3.swp"). A directory whose
// name begins with "." is already rejected by the IsDir check that runs
// before this predicate, so this only needs to look at the basename.
func isDotfile(filePath string) bool {
	return strings.HasPrefix(path.Base(filePath), ".")
}

// ingestConsumerName is the durable JetStream consumer name the music
// service uses on events.FileChangedStream. Fixed and well-known, like the
// gallery's ingest consumer, so the delivery position survives restarts: a
// durable that isn't recreated under the same name starts over from the
// beginning of the stream.
const ingestConsumerName = "SERAPH_MUSIC_INGEST"

// ingestParallel bounds how many file-change events are processed
// concurrently. Tag extraction reads the file over NATS request/reply, so
// this is deliberately modest - this is background ingestion, not an
// interactive request (same value as gallery's ingestParallel).
const ingestParallel = 4

// prefixCacheRetryInterval is how long refreshPrefixCache waits before
// retrying after the Music Folder listing or a folder's resolution request
// itself failed. A var so tests can shorten it.
var prefixCacheRetryInterval = 30 * time.Second

// prefixCacheSelfHealInterval bounds how often an event that matches no
// cached folder prefix may trigger an on-the-spot prefix-cache refresh (see
// selfHealPrefixCache). Folders normally enter the cache on ADD, so this is
// only a safety net for folders that appear without it; the rate limit keeps
// a flood of out-of-folder events from turning into a resolve storm.
// A var so tests can shorten it.
var prefixCacheSelfHealInterval = 500 * time.Millisecond

// coverImageNamePattern matches the folder-image file names of the CoverImage
// entity (data-model.md): cover|folder|front with a jpg/jpeg/png/webp
// extension, case-insensitive on the basename.
var coverImageNamePattern = regexp.MustCompile(`(?i)^(cover|folder|front)\.(jpg|jpeg|png|webp)$`)

var audioExtensions = map[string]bool{
	"mp3": true, "flac": true, "ogg": true, "oga": true, "opus": true,
	"m4a": true, "aac": true, "wav": true, "wma": true, "m4b": true,
	"aiff": true, "aif": true, "alac": true, "ape": true,
}

func isAudioFile(ev *events.FileChangedEvent) bool {
	if strings.HasPrefix(ev.Mime, "audio/") {
		return true
	}
	return audioExtensions[strings.TrimPrefix(strings.ToLower(path.Ext(ev.Path)), ".")]
}

// isCoverImageName reports whether the file name is one of the folder-image
// names a CoverImage is upserted from (see coverImageNamePattern).
func isCoverImageName(filePath string) bool {
	return coverImageNamePattern.MatchString(path.Base(filePath))
}

// prefix is a resolved physical location a Music Folder currently points at:
// every event under providerId+path (as a path prefix) belongs to at least
// one configured folder.
type prefix struct {
	providerId string
	path       string // cleaned, no trailing slash except root "/"
}

// contains reports whether p is a prefix of (or equal to) candidatePath on
// the same provider. Comparison is prefix-of-path-segments, not
// string-prefix, so a folder named "/albums2" does not match a configured
// folder "/albums".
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
// against: the resolved physical prefixes of every configured Music Folder,
// across all users. Resolution (a SpaceResolveRequest per configured folder)
// happens when the cache is (re)built, never per event - that is the whole
// point of caching it.
//
// The cache is rebuilt on startup and on folder ADD (see folders.go); the
// spaces.changed consumer will keep it current when a Space's
// resolution changes underneath a folder. refreshPrefixCache below is the
// seam every one of those call sites shares.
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

// refreshPrefixCache re-resolves every configured Music Folder (across all
// users - the cache is not per-user, see the package docs) and replaces the
// cached prefix set. It also persists each successfully resolved prefix back
// onto its folder document (PhysicalProviderId/PhysicalPath - see
// cachePhysicalPrefix): this function is the single seam every resolution
// trigger shares - startup and folder ADD - so an administrator re-pointing
// a Space at a different File Provider updates the persisted prefix here
// too, not just the in-memory ingestion cache.
//
// Access-control semantics are the gallery's: a folder whose Space no longer
// resolves for its owner is dropped from the cache (its events stop
// matching), EXCEPT when the resolution request itself failed (Spaces not
// answering says nothing about the folder): such a folder keeps matching on
// its last persisted physical prefix rather than being excluded, and a
// failed request schedules a retry. A folder that never resolved anything
// and fails to resolve is excluded until it does.
func (m *MusicProvider) refreshPrefixCache(ctx context.Context) error {
	cur, err := m.db.Collection(musicFoldersCollection).Find(ctx, bson.M{})
	if err != nil {
		m.schedulePrefixCacheRetry()
		return fmt.Errorf("while listing music folders: %w", err)
	}

	folders := make([]MusicFolder, 0)
	if err := cur.All(ctx, &folders); err != nil {
		m.schedulePrefixCacheRetry()
		return fmt.Errorf("while listing music folders: %w", err)
	}

	seen := make(map[prefix]bool)
	prefixes := make([]prefix, 0, len(folders))
	unreachable := false
	for _, f := range folders {
		res, err := m.resolveSpace(ctx, spacesResolveRequest(f))
		if err != nil {
			unreachable = true
			// Spaces not answering says nothing about the folder itself, and
			// excluding it would ack-and-drop its events until the retry
			// below succeeds: keep matching on the last persisted prefix
			if f.PhysicalProviderId == "" {
				m.log.Warn("failed to resolve music folder; excluding it from ingestion until it resolves",
					"error", err, "userId", f.UserId, "spaceProviderId", f.SpaceProviderId, "path", f.Path)
				continue
			}
			m.log.Warn("failed to resolve music folder; ingesting on its last known prefix until it resolves",
				"error", err, "userId", f.UserId, "spaceProviderId", f.SpaceProviderId, "path", f.Path)
			p := prefix{providerId: f.PhysicalProviderId, path: f.PhysicalPath}
			if !seen[p] {
				seen[p] = true
				prefixes = append(prefixes, p)
			}
			continue
		}
		if res.Error != "" || res.ProviderId == "" {
			m.log.Warn("music folder does not resolve; excluding it from ingestion",
				"error", res.Error, "userId", f.UserId, "spaceProviderId", f.SpaceProviderId, "path", f.Path)
			continue
		}

		p := prefix{providerId: res.ProviderId, path: joinPhysicalPath(res.Path, f.Path)}

		// keep the folder's persisted physical prefix in step with what it
		// actually resolves to right now - see this function's docs and
		// MusicFolder.PhysicalProviderId/PhysicalPath
		if f.PhysicalProviderId != p.providerId || f.PhysicalPath != p.path {
			if err := m.cachePhysicalPrefix(ctx, f.Id, p); err != nil {
				m.log.Error("failed to update persisted physical prefix for music folder",
					"error", err, "folderId", f.Id.Hex(), "userId", f.UserId, "spaceProviderId", f.SpaceProviderId)
			}
		}

		if !seen[p] {
			seen[p] = true
			prefixes = append(prefixes, p)
		}
	}

	m.prefixCache.set(prefixes)
	m.log.Debug("refreshed music folder prefix cache", "count", len(prefixes))

	// A failed resolve request (as opposed to a resolve that answered "no
	// such space" / "no access") usually means the Spaces service is not up
	// yet - typical right after a deploy. Nothing else would refresh the
	// cache, and until it does every event for the excluded folders is
	// acked and dropped, so retry.
	if unreachable {
		m.schedulePrefixCacheRetry()
	}
	return nil
}

// selfHealPrefixCache refreshes the prefix cache on the spot when an
// ingestible event matches no cached prefix: at most one refresh per
// prefixCacheSelfHealInterval and none while one is already running, so a
// flood of out-of-folder events cannot turn into a resolve storm. It
// reports whether it initiated a refresh; the caller re-checks the match
// afterwards. A refresh that fails simply leaves the cache as it was - the
// event is then cheaply rejected like any other out-of-folder event.
func (m *MusicProvider) selfHealPrefixCache(ctx context.Context) bool {
	now := time.Now().UnixNano()
	last := m.lastPrefixSelfHeal.Load()
	if now-last < int64(prefixCacheSelfHealInterval) {
		return false
	}
	if !m.lastPrefixSelfHeal.CompareAndSwap(last, now) {
		// another worker is refreshing right now
		return false
	}
	if err := m.refreshPrefixCache(ctx); err != nil {
		m.log.Warn("self-healing music folder prefix cache refresh failed",
			"error", err, "interval", prefixCacheSelfHealInterval)
	}
	return true
}

// cachePhysicalPrefix persists a freshly resolved physical prefix onto the
// Music Folder document (MusicFolder.PhysicalProviderId/PhysicalPath), so a
// later REMOVE sweep and the folder LIST projection see the current
// resolution without resolving again.
func (m *MusicProvider) cachePhysicalPrefix(ctx context.Context, id bson.ObjectID, p prefix) error {
	_, err := m.db.Collection(musicFoldersCollection).UpdateOne(ctx, bson.M{"_id": id},
		bson.M{"$set": bson.M{"physicalProviderId": p.providerId, "physicalPath": p.path}})
	return err
}

// schedulePrefixCacheRetry re-runs refreshPrefixCache after
// prefixCacheRetryInterval, at most one pending retry at a time; a retry
// that still cannot reach the Spaces service schedules the next one.
func (m *MusicProvider) schedulePrefixCacheRetry() {
	ctx := m.ctx
	if ctx == nil || !m.prefixRetryPending.CompareAndSwap(false, true) {
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		select {
		case <-time.After(prefixCacheRetryInterval):
		case <-ctx.Done():
			m.prefixRetryPending.Store(false)
			return
		}
		m.prefixRetryPending.Store(false)
		if err := m.refreshPrefixCache(ctx); err != nil {
			m.log.Error("retrying music folder prefix cache refresh failed", "error", err)
		}
	}()
}

// startIngestConsumer creates (or reattaches to) the durable file-change
// consumer and begins ingesting FileChangedEvent messages in the background.
func (m *MusicProvider) startIngestConsumer(ctx context.Context) (*ingestConsumer, error) {
	if m.js == nil {
		return nil, nil
	}

	streamCtx := context.Background()

	stream, err := m.js.CreateOrUpdateStream(streamCtx, jetstream.StreamConfig{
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
		m:       m,
		iter:    iter,
		limiter: util.NewLimiter(ingestParallel),
	}

	m.wg.Add(1)
	go ic.loop(ctx, &m.wg)

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.reportIngestJob(ctx, cons)
	}()

	return ic, nil
}

type ingestConsumer struct {
	m       *MusicProvider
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
			ic.m.log.Error("file-change consumer error", "error", err)
			return
		}

		// The cheap filter pass runs inline, and cover-image candidates are
		// handled here in delivery order rather than in the worker pool:
		// CoverImage is one-per-directory with first-in-name-order
		// semantics, so processing them in order lets concurrently
		// published candidates for the same directory converge on the same
		// minimum without racing each other into the database. Cover files
		// are rare, so the brief inline Mongo work does not meaningfully
		// stall the loop; the (potentially slow) tag fetches stay in the
		// bounded worker pool below.
		ev, state := ic.filter(ctx, msg)
		switch state {
		case filterStateAcked, filterStateHold:
			continue
		case filterStateCoverImage:
			ctx, span := ic.m.tracer.Start(ctx, "handleFileChanged")
			err := ic.m.upsertCoverImage(ctx, ev.ProviderID, ev.Path)
			span.End()
			if err != nil {
				ic.m.log.Error("failed to process cover image file-change event for music", "provider", ev.ProviderID, "path", ev.Path, "change", ev.Change, "error", err)
				// leave unacked so JetStream redelivers; the upsert is
				// idempotent, so redelivery is safe
				continue
			}
			msg.Ack()
			continue
		case filterStateWork:
			if !ic.limiter.Begin(ctx) {
				return
			}

			ic.m.wg.Add(1)
			go func() {
				defer ic.m.wg.Done()
				defer ic.limiter.End()
				ic.handleWork(ctx, ev, msg)
			}()
		}
	}
}

// filterState is what the cheap filter pass decided about one event.
type filterState int

const (
	// filterStateAcked: the event was rejected by a cheap, certain filter
	// (or has nothing to ingest); the message is already acked.
	filterStateAcked filterState = iota
	// filterStateHold: the service cannot decide yet (the prefix cache is
	// not loaded); the message stays unacked for redelivery.
	filterStateHold
	// filterStateCoverImage: a cover-image candidate, to be handled inline
	// in delivery order (see loop).
	filterStateCoverImage
	// filterStateWork: a Track upsert or tombstone, dispatched to the
	// bounded worker pool.
	filterStateWork
)

// filter applies the cheap, certain filters to one message in the order the
// contract defines: malformed payload -> ack; IsDir -> ack; dotfile -> ack;
// prefix cache not ready -> hold unacked; no prefix match -> ack; then
// classify the change into inline cover work, worker-pool work, or an ack.
// The filtering order matters: cheap, certain rejections are acked
// immediately, while anything the service cannot yet decide (the prefix
// cache not being loaded) is left unacked for redelivery.
func (ic *ingestConsumer) filter(ctx context.Context, msg jetstream.Msg) (*events.FileChangedEvent, filterState) {
	m := ic.m

	ev := events.FileChangedEvent{}
	if err := ev.Unmarshal(msg.Data()); err != nil {
		m.log.Error("failed to deserialize FileChangedEvent", "error", err)
		// malformed payload will never parse on redelivery either
		msg.Ack()
		return nil, filterStateAcked
	}

	if ev.IsDir {
		// the music library only ever holds files
		msg.Ack()
		return nil, filterStateAcked
	}

	if isDotfile(ev.Path) {
		// dotfiles never produce a Track or CoverImage on any branch, so
		// reject before the prefix-cache lookup covers both
		msg.Ack()
		return nil, filterStateAcked
	}

	if !m.prefixCache.ready() {
		// the Music Folders could not be loaded yet (MongoDB unavailable):
		// filtering against an empty set would ack and drop every event, so
		// leave it unacked for redelivery until the retry loads them
		return &ev, filterStateHold
	}

	switch ev.Change {
	case events.FileChangedEventDeleted:
		// cheap reject first: no resolve, just a prefix-set lookup
		if !m.prefixCache.matches(ev.ProviderID, ev.Path) {
			msg.Ack()
			return nil, filterStateAcked
		}
		// a deletion tombstones whatever Track exists at the path (a
		// non-audio file simply has none - markDeleted matches nothing)
		return &ev, filterStateWork
	case events.FileChangedEventCreated, events.FileChangedEventChanged:
		var candidate filterState
		switch {
		case isAudioFile(&ev):
			candidate = filterStateWork
		case isCoverImageName(ev.Path):
			candidate = filterStateCoverImage
		default:
			// neither audio nor a cover-image candidate: nothing to ingest
		}
		if candidate != filterStateAcked && !m.prefixCache.matches(ev.ProviderID, ev.Path) {
			// The event is ingestible but matches no cached folder prefix.
			// Folders enter the cache on ADD (see folders.go); a folder that
			// appears without it - a direct database change, or a resolution
			// that was down while it was added - would have its first events
			// cheaply rejected forever, so refresh the cache once (rate
			// limited) and re-check before giving up on the event.
			if m.selfHealPrefixCache(ctx) && m.prefixCache.matches(ev.ProviderID, ev.Path) {
				return &ev, candidate
			}
			msg.Ack()
			return nil, filterStateAcked
		}
		if candidate != filterStateAcked {
			return &ev, candidate
		}
	}

	// unknown change kind: nothing to do, but ack so it doesn't block the
	// stream forever
	msg.Ack()
	return nil, filterStateAcked
}

// handleWork applies one Track-affecting event (already past the cheap
// filters) to the read model and acks on success; failures stay unacked for
// redelivery.
func (ic *ingestConsumer) handleWork(ctx context.Context, ev *events.FileChangedEvent, msg jetstream.Msg) {
	m := ic.m

	ctx, span := m.tracer.Start(ctx, "handleFileChanged")
	defer span.End()

	var err error
	if ev.Change == events.FileChangedEventDeleted {
		err = m.markDeleted(ctx, ev.ProviderID, ev.Path)
	} else {
		err = m.upsertTrack(ctx, ev)
	}

	if err != nil && ev.Change != events.FileChangedEventDeleted && errors.Is(err, fs.ErrNotExist) {
		// The file is gone by the time the event is processed (deleted or
		// moved since, or a replayed event for a long-gone file). That is
		// the current state, not a failure: retrying can never succeed.
		err = m.markDeleted(ctx, ev.ProviderID, ev.Path)
	}

	if err != nil {
		m.log.Error("failed to process file-change event for music", "provider", ev.ProviderID, "path", ev.Path, "change", ev.Change, "error", err)
		// leave unacked so JetStream redelivers; the handler is idempotent
		// (upsert on the physical key), so redelivery is safe. This is also
		// how one corrupt file is prevented from stalling ingestion for the
		// rest of the library: every other event keeps being acked and
		// processed independently.
		return
	}

	msg.Ack()
}

// markDeleted tombstones the live Track at (providerId, filePath) in response
// to a "deleted" file-change event: the document is flagged (deleted,
// deletedAt) rather than physically removed, so a later re-creation can still
// be matched by fingerprint (identity.go). A path with no live Track (e.g. a
// deleted non-audio file, or a path that only holds a tombstone) matches
// nothing, which is not an error.
//
// A move arrives as a delete and a create that the parallel workers may
// handle in either order. When the create came first, the file already lives
// on as a new Track; carryIdentity hands the old Track's stars and playlist
// entries to it before the old one is tombstoned (and again after, for a
// create racing this very call).
func (m *MusicProvider) markDeleted(ctx context.Context, providerId string, filePath string) error {
	coll := m.db.Collection(tracksCollection)
	live := bson.M{"providerId": providerId, "path": filePath, "deleted": false}

	var existing Track
	err := coll.FindOne(ctx, live).Decode(&existing)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := m.carryIdentity(ctx, &existing); err != nil {
		return err
	}

	var before Track
	err = coll.FindOneAndUpdate(ctx, bson.M{"_id": existing.Id, "deleted": false},
		bson.M{"$set": bson.M{"deleted": true, "deletedAt": time.Now().UnixMilli()}},
		options.FindOneAndUpdate().SetReturnDocument(options.Before)).Decode(&before)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil
	}
	if err != nil {
		return err
	}

	if err := m.carryIdentity(ctx, &before); err != nil {
		return err
	}
	return m.refreshViews(ctx, &before, nil)
}

// upsertTrack ingests a created/changed audio file: it fetches the tags
// through the tags.go seam and writes the result into the read model,
// upserted on the physical key (providerId, path) so the same file arriving
// twice - by two live events, or later by backfill - produces exactly one
// document with a stable _id (the Subsonic song id).
func (m *MusicProvider) upsertTrack(ctx context.Context, ev *events.FileChangedEvent) error {
	resp, err := m.fetchTags(ctx, ev.ProviderID, ev.Path)
	if err != nil {
		return err
	}

	track := Track{
		ProviderId: ev.ProviderID,
		Path:       ev.Path,
		Dir:        path.Dir(ev.Path),
		Size:       ev.Size,
		ModTime:    ev.ModTime,
		Mime:       ev.Mime,
		Suffix:     strings.TrimPrefix(strings.ToLower(path.Ext(ev.Path)), "."),
	}

	if resp.ErrorClass == audiometadata.ErrorClassNotFound {
		// The caller's decision for NotFound (applyTags deliberately rejects
		// it - "the file does not exist" is not a tag-reading failure): the
		// event says the file is right here, so record the event facts and
		// flag the track as untagged until a later event or rescan brings the
		// tags. The tagError keeps it out of every listing meanwhile.
		track.TagError = resp.Error
		if track.TagError == "" {
			track.TagError = resp.ErrorClass
		}
		track.Title = path.Base(ev.Path)
	} else if err := applyTags(&track, resp); err != nil {
		return err
	}

	// Write exactly the fields applyTags (or the fallback above) filled:
	// marshal the struct and use it as the $set document, dropping _id (the
	// existing document must keep its id) and createdAt (first-seen time,
	// $setOnInsert only). A re-processing of the same file must never move
	// the createdAt of an already-established track.
	doc, err := bson.Marshal(track)
	if err != nil {
		return fmt.Errorf("while encoding track %s/%s: %w", ev.ProviderID, ev.Path, err)
	}
	set := bson.M{}
	if err := bson.Unmarshal(doc, &set); err != nil {
		return fmt.Errorf("while encoding track %s/%s: %w", ev.ProviderID, ev.Path, err)
	}
	delete(set, "_id")
	delete(set, "createdAt")
	// A created/changed event revives a tombstone at the same path: the file
	// is here again whatever the previous document said about deletion.
	set["deleted"] = false
	set["deletedAt"] = int64(0)

	// R4 move identity (identity.go): when no live track sits at this
	// physical location, a tombstone with the same fingerprint inside the
	// 7-day window is revived in place at the new path (same _id) instead of
	// a second document being inserted; an expired same-fingerprint
	// tombstone is purged first. Errors leave the event unacked like any
	// other ingest failure.
	revived, err := m.reviveOrPurgeTombstone(ctx, ev.ProviderID, ev.Path, track.Fingerprint, set)
	if err != nil {
		return err
	}
	if revived {
		return m.refreshViews(ctx, nil, &track)
	}

	update := bson.M{
		"$set":         set,
		"$setOnInsert": bson.M{"createdAt": time.Now().UnixMilli()},
	}

	// Only a live document at this path is updated: a tombstone left at the
	// same path belongs to the identity window (identity.go) and must stay
	// as it is. Without a live one, the upsert inserts a fresh track.
	var before Track
	err = m.db.Collection(tracksCollection).FindOneAndUpdate(ctx,
		bson.M{"providerId": ev.ProviderID, "path": ev.Path, "deleted": false},
		update, options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.Before)).Decode(&before)
	switch {
	case errors.Is(err, mongo.ErrNoDocuments):
		// Inserted. The file may be the other half of a move whose delete
		// was handled first and found nothing to follow yet.
		err = m.db.Collection(tracksCollection).FindOne(ctx,
			bson.M{"providerId": ev.ProviderID, "path": ev.Path, "deleted": false}).Decode(&track)
		if err != nil {
			return err
		}
		if err := m.adoptIdentity(ctx, &track); err != nil {
			return err
		}
		return m.refreshViews(ctx, nil, &track)
	case err != nil:
		return err
	}
	track.Id = before.Id
	return m.refreshViews(ctx, &before, &track)
}

// upsertCoverImage records a folder-image candidate (cover|folder|front
// .jpg/.jpeg/.png/.webp) for its directory. (providerId, dir) is unique -
// one CoverImage per directory, the first in name order - so an existing
// CoverImage is only ever replaced by a candidate whose name sorts first
// (case-insensitive): a losing candidate never replaces it, while a winning
// candidate in a directory that already holds a larger name does. Two racing
// candidates for an empty directory are settled by the unique index: the
// insert loser gets a duplicate-key error, re-reads and compares, and
// converges on the same minimum.
func (m *MusicProvider) upsertCoverImage(ctx context.Context, providerId string, filePath string) error {
	coll := m.db.Collection(coverImagesCollection)
	filter := bson.M{"providerId": providerId, "dir": path.Dir(filePath)}

	for attempt := 0; attempt < 3; attempt++ {
		var existing CoverImage
		err := coll.FindOne(ctx, filter).Decode(&existing)
		if err == nil {
			// keep the first name in order: only a smaller candidate name
			// replaces the stored image, case-insensitively
			if strings.ToLower(path.Base(filePath)) < strings.ToLower(path.Base(existing.Path)) {
				_, err = coll.UpdateOne(ctx, bson.M{"_id": existing.Id},
					bson.M{"$set": bson.M{"path": filePath}})
			}
			return err
		}
		if !errors.Is(err, mongo.ErrNoDocuments) {
			return err
		}

		// no image for this directory yet: this candidate becomes it; the
		// unique index decides when two candidates race for the same
		// directory
		_, err = coll.UpdateOne(ctx, filter,
			bson.M{"$setOnInsert": bson.M{"providerId": providerId, "dir": path.Dir(filePath), "path": filePath}},
			options.UpdateOne().SetUpsert(true))
		if err == nil {
			return nil
		}
		if mongo.IsDuplicateKeyError(err) {
			// a concurrent candidate won the insert race: loop around to
			// re-read and compare names
			continue
		}
		return err
	}
	return fmt.Errorf("while upserting cover image %s/%s: %w", providerId, filePath, errDuplicateCoverRace)
}

// errDuplicateCoverRace marks the (essentially unreachable) exhaustion of
// the insert-race retries in upsertCoverImage; it leaves the event unacked
// for redelivery like any other failure.
var errDuplicateCoverRace = errors.New("cover image directory kept racing another candidate")

// reportIngestJob reports the ingest queue's backlog as the Queue Job
// music.ingest, polling the consumer every 10 s until ctx is cancelled
// (parity with gallery's reportIngestJob).
func (m *MusicProvider) reportIngestJob(ctx context.Context, cons jetstream.Consumer) {
	job := messaging.NewJob(m.nc, "music.ingest", "Music ingest")
	defer job.Close()

	poll := func() {
		infoCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		info, err := cons.Info(infoCtx)
		if err != nil {
			m.log.Debug("music.ingest job: failed to read consumer info", "error", err)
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

// coverImagesCollection is the Mongo collection holding CoverImage documents.
const coverImagesCollection = "coverImages"
