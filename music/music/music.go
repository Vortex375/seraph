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

package music

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/spf13/viper"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/fx"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/subsonic/spec"
	"umbasa.net/seraph/tracing"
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

	crudSub    *nats.Subscription
	subsub     *nats.Subscription
	resolveSub *nats.Subscription

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New constructs the music provider.
func New(p Params) (Result, error) {
	return Result{
		MusicProvider: &MusicProvider{
			log:    p.Logger.GetLogger("music"),
			tracer: p.Tracing.TracerProvider.Tracer("music"),
			nc:     p.Nc,
			js:     p.Js,
		},
	}, nil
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

	sub, err := m.nc.QueueSubscribe(MusicFolderCrudTopic, MusicFolderCrudTopic, func(msg *nats.Msg) {
		ctx := messaging.ExtractTraceContext(context.Background(), msg)
		ctx, span := m.tracer.Start(ctx, "handleMusicFolderCrud")
		defer span.End()

		req := MusicFolderCrudRequest{}
		json.Unmarshal(msg.Data, &req)

		resp := m.handleFolderCrud(ctx, &req)

		m.respond(msg, resp)
	})
	if err != nil {
		return fmt.Errorf("while starting MusicProvider: %w", err)
	}
	m.crudSub = sub

	subsub, err := m.nc.QueueSubscribe(MusicSubsonicTopic, MusicSubsonicTopic, func(msg *nats.Msg) {
		ctx := messaging.ExtractTraceContext(context.Background(), msg)
		ctx, span := m.tracer.Start(ctx, "handleMusicSubsonic")
		defer span.End()

		req := MusicSubsonicRequest{}
		json.Unmarshal(msg.Data, &req)

		resp := m.handleSubsonic(ctx, &req)

		m.respond(msg, resp)
	})
	if err != nil {
		return fmt.Errorf("while starting MusicProvider: %w", err)
	}
	m.subsub = subsub

	resolveSub, err := m.nc.QueueSubscribe(MusicResolveTopic, MusicResolveTopic, func(msg *nats.Msg) {
		ctx := messaging.ExtractTraceContext(context.Background(), msg)
		ctx, span := m.tracer.Start(ctx, "handleMusicResolve")
		defer span.End()

		req := MusicResolveRequest{}
		json.Unmarshal(msg.Data, &req)

		resp := m.handleResolve(ctx, &req)

		m.respond(msg, resp)
	})
	if err != nil {
		return fmt.Errorf("while starting MusicProvider: %w", err)
	}
	m.resolveSub = resolveSub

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

	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.wg.Wait()
	return firstErr
}

// handleFolderCrud answers MusicFolderCrudRequests. Placeholder until the
// folder management lands (T019): LIST returns an empty set.
func (m *MusicProvider) handleFolderCrud(ctx context.Context, req *MusicFolderCrudRequest) *MusicFolderCrudResponse {
	if req.UserId == "" {
		return &MusicFolderCrudResponse{
			Error: "userId is required",
		}
	}

	switch req.Operation {
	case MusicFolderOperationList:
		return &MusicFolderCrudResponse{
			Folders: []MusicFolderInfo{},
		}
	default:
		return &MusicFolderCrudResponse{
			Error: "invalid operation: " + req.Operation,
		}
	}
}

// handleSubsonic executes one Subsonic API call. Placeholder until the
// Subsonic dispatch lands (T031): every method reports as unsupported.
func (m *MusicProvider) handleSubsonic(ctx context.Context, req *MusicSubsonicRequest) *MusicSubsonicResponse {
	return &MusicSubsonicResponse{
		Error: &spec.Error{
			Code:    0,
			Message: req.Method + " is not supported by Seraph",
		},
		Body: json.RawMessage("{}"),
	}
}

// handleResolve resolves a song, album or artist to the physical file the
// gateway should serve. Placeholder until resolution lands (T031): always
// reports kind "none".
func (m *MusicProvider) handleResolve(ctx context.Context, req *MusicResolveRequest) *MusicResolveResponse {
	return &MusicResolveResponse{
		Kind: MusicResolveKindNone,
	}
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
