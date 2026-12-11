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
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
	"umbasa.net/seraph/music/musicapi"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/spf13/viper"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/fx"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/tracing"
	"umbasa.net/seraph/util"
)

// Params are the dependencies the music provider is constructed from.
type Params struct {
	fx.In

	Nc      *nats.Conn
	Js      jetstream.JetStream `optional:"true"`
	Db      *mongo.Database
	Logger  *logging.Logger
	Tracing *tracing.Tracing
	Mig     Migrations
	Viper   *viper.Viper `optional:"true"`
}

// Result carries the music provider out of New.
type Result struct {
	fx.Out

	MusicProvider *MusicProvider
}

// MusicProvider is the music service: it owns the music folder records and
// answers Subsonic calls forwarded by the gateway over core NATS. Modelled
// on gallery's GalleryProvider (see gallery/gallery/gallery.go).
type MusicProvider struct {
	log    *slog.Logger
	tracer trace.Tracer
	nc     *nats.Conn
	js     jetstream.JetStream
	db     *mongo.Database

	// logging is the *logging.Logger the File Provider client is built with
	// (rescan.go's walkRescan); log is this module's own slog logger.
	logging *logging.Logger

	crudSub    *nats.Subscription
	subsub     *nats.Subscription
	resolveSub *nats.Subscription

	// subsonicHandlers is this provider's Subsonic dispatch table: the
	// static system methods plus the browse handlers bound to m (see
	// buildSubsonicHandlers in subsonic.go). Built once in New.
	subsonicHandlers map[string]subsonicHandler

	// prefixCache and the durable file-change consumer implement event
	// ingestion; see ingest.go. lastPrefixSelfHeal is the nano timestamp of
	// the last on-the-spot self-heal refresh (see selfHealPrefixCache).
	prefixCache        *prefixCache
	prefixRetryPending atomic.Bool
	lastPrefixSelfHeal atomic.Int64
	ingest             *ingestConsumer
	ingestCancel       context.CancelFunc

	// spacesChanged is the durable spaces.changed consumer that keeps the
	// ingestion prefix cache current when a Space's resolution changes
	// underneath a folder rather than the folder set itself changing; see
	// spaceschanged.go.
	spacesChanged       *spacesChangedConsumer
	spacesChangedCancel context.CancelFunc

	// nowPlaying is the process-local store behind getNowPlaying (see
	// annotations.go): scrobble submission=false records into it, entries
	// expire after the track duration + 1 minute, and it is never persisted -
	// losing it on restart matches what every other Subsonic server does.
	// nowFunc is the injectable clock the expiry is computed against (see
	// SetNowFunc); nil means the real clock.
	nowPlaying nowPlayingStore
	nowFunc    func() time.Time

	// viewLocks serializes the recomputation of one album or artist view
	// (views.go).
	viewLocks viewLocks

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// backfillLimiter/backfillCtx bound and cancel the folder backfill; see
	// backfill.go. backfillLimiter caps how many Music Folders are backfilled
	// concurrently (backfillParallel) so a burst of ADDs cannot turn into an
	// unbounded pile of goroutines competing with query serving and live
	// ingestion. backfillCtx is cancelled on Stop so an in-flight backfill
	// unblocks promptly instead of leaking past shutdown; wg (shared with
	// everything else background) is what Stop waits on to know every
	// backfill goroutine has exited.
	backfillLimiter util.Limiter
	backfillCtx     context.Context
	backfillCancel  context.CancelFunc

	// backfillRetryPending guards scheduleBackfillRetry (backfill.go): the
	// set of Music Folder ids with a delayed backfill retry already
	// scheduled, so a transient Space-resolution failure stacks at most one
	// retry timer per folder.
	backfillRetryPending sync.Map

	// rescanLimiter/rescanCtx bound and cancel the folder rescans
	// (rescan.go), mirroring backfillLimiter/backfillCtx: rescanLimiter caps
	// how many Music Folders are rescanned concurrently (rescanParallel) so
	// a burst of RESCANs cannot fan out unbounded walks against the same
	// NATS connection and File Provider servers live ingestion and query
	// serving use. rescanCtx is cancelled on Stop so an in-flight walk
	// unblocks promptly instead of leaking past shutdown.
	rescanLimiter util.Limiter
	rescanCtx     context.Context
	rescanCancel  context.CancelFunc

	// rescanRetryPending guards scheduleRescanRetry (rescan.go): the set of
	// Music Folder ids with a delayed rescan retry already scheduled, so a
	// transient Space-resolution failure stacks at most one retry timer per
	// folder.
	rescanRetryPending sync.Map
}

// New constructs the music provider.
func New(p Params) (Result, error) {
	provider := &MusicProvider{
		log:             p.Logger.GetLogger("music"),
		tracer:          p.Tracing.TracerProvider.Tracer("music"),
		nc:              p.Nc,
		js:              p.Js,
		db:              p.Db,
		prefixCache:     newPrefixCache(),
		backfillLimiter: util.NewLimiter(backfillParallel),
		logging:         p.Logger,
		rescanLimiter:   util.NewLimiter(rescanParallel),
	}
	provider.subsonicHandlers = buildSubsonicHandlers(provider)

	return Result{MusicProvider: provider}, nil
}

// Start queue-subscribes the topics the gateway sends requests on. Like the
// gallery, JetStream is not strictly needed for these core NATS request/reply
// subscriptions, but the service depends on JetStream-backed consumers for
// its background work, so fail fast here rather than degrade silently when
// it is misconfigured - see gallery's equivalent check.
func (m *MusicProvider) Start() error {
	if m.js == nil {
		return errors.New("music: JetStream is required but not configured (the music service cannot function without it)")
	}

	m.ctx, m.cancel = context.WithCancel(context.Background())

	sub, err := m.nc.QueueSubscribe(musicapi.MusicFolderCrudTopic, musicapi.MusicFolderCrudTopic, func(msg *nats.Msg) {
		ctx := messaging.ExtractTraceContext(context.Background(), msg)
		ctx, span := m.tracer.Start(ctx, "handleMusicFolderCrud")
		defer span.End()

		req := musicapi.MusicFolderCrudRequest{}
		json.Unmarshal(msg.Data, &req)

		resp := m.handleFolderCrud(ctx, &req)

		m.respond(msg, resp)
	})
	if err != nil {
		return fmt.Errorf("while starting MusicProvider: %w", err)
	}
	m.crudSub = sub

	subsub, err := m.nc.QueueSubscribe(musicapi.MusicSubsonicTopic, musicapi.MusicSubsonicTopic, func(msg *nats.Msg) {
		ctx := messaging.ExtractTraceContext(context.Background(), msg)
		ctx, span := m.tracer.Start(ctx, "handleMusicSubsonic")
		defer span.End()

		req := musicapi.MusicSubsonicRequest{}
		json.Unmarshal(msg.Data, &req)

		resp := m.handleSubsonic(ctx, &req)

		m.respond(msg, resp)
	})
	if err != nil {
		return fmt.Errorf("while starting MusicProvider: %w", err)
	}
	m.subsub = subsub

	resolveSub, err := m.nc.QueueSubscribe(musicapi.MusicResolveTopic, musicapi.MusicResolveTopic, func(msg *nats.Msg) {
		ctx := messaging.ExtractTraceContext(context.Background(), msg)
		ctx, span := m.tracer.Start(ctx, "handleMusicResolve")
		defer span.End()

		req := musicapi.MusicResolveRequest{}
		json.Unmarshal(msg.Data, &req)

		resp := m.handleResolve(ctx, &req)

		m.respond(msg, resp)
	})
	if err != nil {
		return fmt.Errorf("while starting MusicProvider: %w", err)
	}
	m.resolveSub = resolveSub

	// build the prefix cache once at startup so ingestion can match events
	// cheaply from the first message; folder ADD keeps it current afterwards
	// (see folders.go). A refresh that cannot reach the Spaces service
	// schedules its retry on m.ctx.
	if err := m.refreshPrefixCache(m.ctx); err != nil {
		m.log.Error("failed to build initial music folder prefix cache; file-change events are held unacked until a retry succeeds", "error", err)
	}

	ingestCtx, cancel := context.WithCancel(context.Background())
	m.ingestCancel = cancel
	ingest, err := m.startIngestConsumer(ingestCtx)
	if err != nil {
		m.log.Error("failed to start file-change ingestion; the music read model will not stay up to date", "error", err)
	} else {
		m.ingest = ingest
	}

	spacesChangedCtx, spacesChangedCancel := context.WithCancel(context.Background())
	m.spacesChangedCancel = spacesChangedCancel
	spacesChanged, err := m.startSpacesChangedConsumer(spacesChangedCtx)
	if err != nil {
		m.log.Error("failed to start spaces.changed consumer; the ingestion prefix cache will not invalidate on Space changes until restart", "error", err)
	} else {
		m.spacesChanged = spacesChanged
	}

	// created before the first resume: an interrupted backfill that is
	// resumed below runs on this context, cancelled on Stop
	backfillCtx, backfillCancel := context.WithCancel(context.Background())
	m.backfillCtx = backfillCtx
	m.backfillCancel = backfillCancel

	// same for the rescans: a rescan left running when the service last
	// stopped is resumed below on this context (rescan.go's
	// resumeIncompleteRescans)
	rescanCtx, rescanCancel := context.WithCancel(context.Background())
	m.rescanCtx = rescanCtx
	m.rescanCancel = rescanCancel

	// resume any Music Folder rescan that was still running when the service
	// last stopped (FR-005): the walk is re-run from scratch - a walk causes
	// no duplicates (see rescan.go's package docs) - and the flag clears
	// when it finishes. A failed resume is logged rather than fatal: the
	// service is otherwise up, and the user can trigger RESCAN again.
	if err := m.resumeIncompleteRescans(rescanCtx); err != nil {
		m.log.Error("failed to resume incomplete music folder rescans", "error", err)
	}

	// resume/restart any Music Folder backfill that had not finished when
	// the service last stopped. Runs in the background like every other
	// backfill (see startBackfill/runBackfill) so Start returns promptly
	// regardless of how many folders are still pending.
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if err := m.resumeIncompleteBackfills(backfillCtx); err != nil {
			m.log.Error("failed to resume incomplete music folder backfills", "error", err)
		}
	}()

	// background tag sweep (tagsweep.go): re-tags every non-deleted track
	// whose tagVersion is below currentTagVersion (e.g. tracks indexed
	// before the newer audio-metadata fields), so extraction
	// improvements reach tracks already in the read model without user
	// action. Runs on backfillCtx, tracked by m.wg, like the backfills.
	m.startTagSweep(backfillCtx)

	// background tombstone purge (identity.go): expired tombstones are
	// deleted so they neither revive nor accumulate; the revive-miss path
	// sweeps lazily as well. Runs on m.ctx, which Stop cancels before
	// awaiting the wait group.
	m.startTombstonePurge(m.ctx)

	// a library indexed before the album and artist views existed gets them
	// built once (views.go)
	m.rebuildViewsIfEmpty(m.ctx)

	return nil
}

// Stop unsubscribes every subscription and waits for in-flight handlers.
func (m *MusicProvider) Stop() error {
	var firstErr error
	for _, sub := range []*nats.Subscription{m.crudSub, m.subsub, m.resolveSub} {
		if sub == nil {
			continue
		}
		if err := sub.Unsubscribe(); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("while stopping MusicProvider: %w", err)
		}
	}
	m.crudSub = nil
	m.subsub = nil
	m.resolveSub = nil

	if m.ingest != nil {
		m.ingest.stop()
		m.ingest = nil
	}
	if m.ingestCancel != nil {
		m.ingestCancel()
		m.ingestCancel = nil
	}
	if m.spacesChanged != nil {
		m.spacesChanged.stop()
		m.spacesChanged = nil
	}
	if m.spacesChangedCancel != nil {
		m.spacesChangedCancel()
		m.spacesChangedCancel = nil
	}

	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	if m.backfillCancel != nil {
		m.backfillCancel()
		m.backfillCancel = nil
	}
	if m.rescanCancel != nil {
		m.rescanCancel()
		m.rescanCancel = nil
	}
	m.wg.Wait()
	return firstErr
}

// handleSubsonic executes one Subsonic API call by dispatching to the
// registered handlers (see subsonic.go). Unregistered and unknown methods
// report as unsupported.
func (m *MusicProvider) handleSubsonic(ctx context.Context, req *musicapi.MusicSubsonicRequest) *musicapi.MusicSubsonicResponse {
	return m.dispatchSubsonic(ctx, req.UserId, req.Client, req.Method, toParams(req.Params))
}

// handleResolve resolves a song, album or artist to the physical file the
// gateway should serve: purpose "audio" the track's own file,
// purpose "cover" the CoverImage-rule file or kind "none". Every miss is a
// plain Subsonic error 70 - see resolve.go.
func (m *MusicProvider) handleResolve(ctx context.Context, req *musicapi.MusicResolveRequest) *musicapi.MusicResolveResponse {
	return m.resolveMusic(ctx, req)
}

// respond marshals resp and replies on msg, falling back to an error field
// when the response cannot be encoded.
func (m *MusicProvider) respond(msg *nats.Msg, resp any) {
	data, err := json.Marshal(resp)
	if err != nil {
		m.log.Error("failed to encode music response", "subject", msg.Subject, "error", err)
		data, _ = json.Marshal(map[string]string{"error": err.Error()})
	}
	msg.Respond(data)
}
