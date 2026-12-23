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

package shares

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"

	"github.com/nats-io/nats.go"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/fx"
	"umbasa.net/seraph/entities"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/spaces/spaces"
	"umbasa.net/seraph/tracing"
)

const ShareResolveTopic = "seraph.shares.resolve"
const ShareCrudTopic = "seraph.shares.crud"

// maxShareItems is the upper bound for the items of one share (data-model.md).
const maxShareItems = 1000

// validationErrorPrefix marks error strings the gateway maps to 400.
const validationErrorPrefix = "invalid "

type Params struct {
	fx.In

	Nc      *nats.Conn
	Db      *mongo.Database
	Logger  *logging.Logger
	Tracing *tracing.Tracing
	Mig     Migrations
}

type Result struct {
	fx.Out

	SharesProvider *SharesProvider
}

type SharesProvider struct {
	log        *slog.Logger
	tracer     trace.Tracer
	nc         *nats.Conn
	shares     *mongo.Collection
	resolveSub *nats.Subscription
	crudSub    *nats.Subscription
}

func New(p Params) (Result, error) {
	return Result{
		SharesProvider: &SharesProvider{
			log:    p.Logger.GetLogger("shares"),
			tracer: p.Tracing.TracerProvider.Tracer("shares"),
			nc:     p.Nc,
			shares: p.Db.Collection("shares"),
		},
	}, nil
}

func (s *SharesProvider) Start() error {
	sub, err := s.nc.QueueSubscribe(ShareResolveTopic, ShareResolveTopic, func(msg *nats.Msg) {
		ctx := messaging.ExtractTraceContext(context.Background(), msg)
		ctx, span := s.tracer.Start(ctx, "resolveShare")
		defer span.End()

		req := ShareResolveRequest{}
		json.Unmarshal(msg.Data, &req)

		resp := s.resolveShare(ctx, &req)

		data, _ := json.Marshal(resp)
		msg.Respond(data)
	})
	if err != nil {
		return fmt.Errorf("While starting SharesProvider: %w", err)
	}
	s.resolveSub = sub
	sub, err = s.nc.QueueSubscribe(ShareCrudTopic, ShareCrudTopic, func(msg *nats.Msg) {
		ctx := messaging.ExtractTraceContext(context.Background(), msg)
		ctx, span := s.tracer.Start(ctx, "handleCrud")
		defer span.End()

		req := ShareCrudRequest{
			Share: entities.MakePrototype(&SharePrototype{}),
		}
		json.Unmarshal(msg.Data, &req)

		resp := s.handleCrud(ctx, &req)

		data, _ := json.Marshal(resp)
		msg.Respond(data)
	})
	if err != nil {
		return fmt.Errorf("While starting SharesProvider: %w", err)
	}
	s.crudSub = sub
	return nil
}

func (s *SharesProvider) Stop() error {
	var err error
	if s.crudSub != nil {
		err = s.crudSub.Unsubscribe()
		s.crudSub = nil
	}
	if err != nil {
		return fmt.Errorf("While stopping SharesProvider: %w", err)
	}
	if s.resolveSub != nil {
		err = s.resolveSub.Unsubscribe()
		s.resolveSub = nil
	}
	if err != nil {
		return fmt.Errorf("While stopping SharesProvider: %w", err)
	}
	return nil
}

func (s *SharesProvider) resolveShare(ctx context.Context, req *ShareResolveRequest) *ShareResolveResponse {
	filter := SharePrototype{}
	filter.ShareId.Set(req.ShareId)

	result := s.shares.FindOne(ctx, filter)
	if result.Err() != nil {
		if errors.Is(result.Err(), mongo.ErrNoDocuments) {
			// empty response indicates "not found"
			return &ShareResolveResponse{}
		}
		err := fmt.Errorf("While retrieving share %s from the database for resolve: %w", req.ShareId, result.Err())
		s.log.Error("error while resolving share", "shareId", req.ShareId, "error", err)
		return &ShareResolveResponse{
			Error: err.Error(),
		}
	}
	share := Share{}
	result.Decode(&share)

	if len(share.Items) == 0 {
		// Cannot happen through the API (items are validated on CREATE and
		// UPDATE) nor via the 000002 migration; treat a broken share as gone.
		s.log.Warn("share without items", "shareId", req.ShareId)
		return &ShareResolveResponse{}
	}

	cleanPath := strings.TrimPrefix(path.Clean("/"+req.Path), "/")

	oneFile := len(share.Items) == 1 && !share.Items[0].IsDir

	if cleanPath == "" {
		if oneFile {
			// A one-file share's root is the file itself.
			return s.resolveItem(ctx, &share, &share.Items[0], "")
		}
		// Every other share presents its items as the entries of one folder.
		names := shareEntryNames(share.Items)
		entries := make([]ShareEntry, 0, len(share.Items))
		for i := range share.Items {
			entries = append(entries, ShareEntry{
				Name:  names[i],
				IsDir: share.Items[i].IsDir,
			})
		}
		return &ShareResolveResponse{
			Entries:  entries,
			ReadOnly: share.ReadOnly,
		}
	}

	if oneFile {
		// A one-file share has no sub-paths.
		return &ShareResolveResponse{}
	}

	name, rest, hasRest := strings.Cut(cleanPath, "/")
	item := findItemByEntryName(share.Items, name)
	if item == nil {
		return &ShareResolveResponse{}
	}

	cleanRest := ""
	if hasRest {
		cleanRest = strings.TrimPrefix(path.Clean("/"+rest), "/")
	}
	if !item.IsDir && cleanRest != "" {
		// A file item has nothing below it.
		return &ShareResolveResponse{}
	}
	if item.IsDir && !item.Recursive && strings.Contains(cleanRest, "/") {
		// A non-recursive folder item rejects nested paths, as folder shares
		// have always done.
		return &ShareResolveResponse{}
	}

	return s.resolveItem(ctx, &share, item, cleanRest)
}

// resolveItem resolves one item through the owner's space, the same way a
// single share has always resolved its target.
func (s *SharesProvider) resolveItem(ctx context.Context, share *Share, item *ShareItem, cleanRest string) *ShareResolveResponse {
	space, err := s.resolveSpace(ctx, share.Owner, item.ProviderId)
	if err != nil {
		err = fmt.Errorf("While resolving space for share %s: %w", share.ShareId, err)
		s.log.Error("error while resolving share", "shareId", share.ShareId, "error", err)
		return &ShareResolveResponse{
			Error: err.Error(),
		}
	}

	if space.ProviderId == "" {
		s.log.Warn("space not found for share "+share.ShareId, "shareId", share.ShareId)
		return &ShareResolveResponse{}
	}

	// item.Path and cleanRest are cleaned separately, so neither can climb above
	// the item or the Space root
	resolvedPath := spaces.ResolvePath(spaces.ResolvePath(space.Path, item.Path), cleanRest)

	return &ShareResolveResponse{
		ProviderId: space.ProviderId,
		Path:       resolvedPath,
		ReadOnly:   share.ReadOnly || space.ReadOnly,
	}
}

func (s *SharesProvider) resolveSpace(ctx context.Context, userId string, spaceProviderId string) (*spaces.SpaceResolveResponse, error) {
	req := spaces.SpaceResolveRequest{
		UserId:          userId,
		SpaceProviderId: spaceProviderId,
	}
	res := spaces.SpaceResolveResponse{}
	err := messaging.Request(ctx, s.nc, spaces.SpaceResolveTopic, messaging.Json(&req), messaging.Json(&res))
	if err != nil {
		return nil, fmt.Errorf("unable to resolve space %s for user %s: %w", spaceProviderId, userId, err)
	}
	if res.Error != "" {
		return nil, fmt.Errorf("unable to resolve space %s for user %s: %w", spaceProviderId, userId, errors.New(res.Error))
	}
	return &res, nil
}

// shareEntryNames derives the top-level entry name of every item: the base
// name of its path. When several items share a base name, later ones get
// " (2)", " (3)"... before the extension, in list order. A derived name that
// collides with an existing name (e.g. an item literally named "X (2).jpg")
// takes the next free number, so the derivation always terminates.
func shareEntryNames(items []ShareItem) []string {
	counts := make(map[string]int, len(items))
	used := make(map[string]bool, len(items))
	names := make([]string, len(items))
	for i, item := range items {
		base := entryBaseName(item.Path)
		counts[base]++
		name := base
		if used[name] {
			stem, ext := splitEntryBase(base)
			n := counts[base]
			if n < 2 {
				n = 2
			}
			for used[fmt.Sprintf("%s (%d)%s", stem, n, ext)] {
				n++
			}
			name = fmt.Sprintf("%s (%d)%s", stem, n, ext)
		}
		used[name] = true
		names[i] = name
	}
	return names
}

func entryBaseName(itemPath string) string {
	return path.Base(path.Clean("/" + itemPath))
}

func splitEntryBase(base string) (stem string, ext string) {
	ext = path.Ext(base)
	return strings.TrimSuffix(base, ext), ext
}

// findItemByEntryName returns the item whose derived entry name matches, or nil.
func findItemByEntryName(items []ShareItem, name string) *ShareItem {
	names := shareEntryNames(items)
	for i := range items {
		if names[i] == name {
			return &items[i]
		}
	}
	return nil
}

// validateItems checks the items rules from the data model: 1 to 1000 items,
// each with a non-empty providerId and path, and no duplicate providerId+path.
func validateItems(items []ShareItem) error {
	if len(items) == 0 {
		return errors.New("at least one item is required")
	}
	if len(items) > maxShareItems {
		return fmt.Errorf("at most %d items are allowed, got %d", maxShareItems, len(items))
	}
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if item.ProviderId == "" {
			return errors.New("every item needs a providerId")
		}
		if item.Path == "" {
			return errors.New("every item needs a path")
		}
		key := item.ProviderId + "\x00" + item.Path
		if seen[key] {
			return fmt.Errorf("duplicate item: %s at %s", item.ProviderId, item.Path)
		}
		seen[key] = true
	}
	return nil
}

func (s *SharesProvider) handleCrud(ctx context.Context, req *ShareCrudRequest) *ShareCrudResponse {
	switch req.Operation {

	case "READ":

		if !req.Share.ShareId.IsDefined() && !req.Share.Owner.IsDefined() {
			return &ShareCrudResponse{
				Error: "shareID or owner is required for READ operation",
			}
		}
		result, err := s.shares.Find(ctx, req.Share, options.Find().SetSort(bson.M{"_id": -1}))
		if err != nil {
			return &ShareCrudResponse{
				Error: err.Error(),
			}
		}

		shares := make([]Share, 0)
		for result.Next(ctx) {
			share := Share{}
			result.Decode(&share)
			shares = append(shares, share)
		}
		if result.Err() != nil {
			return &ShareCrudResponse{
				Error: result.Err().Error(),
			}
		}

		return &ShareCrudResponse{
			Share: shares,
		}

	case "CREATE":

		if !req.Share.ShareId.IsDefined() {
			return &ShareCrudResponse{
				Error: validationErrorPrefix + "shareID is required for CREATE operation",
			}
		}
		if !req.Share.Items.IsDefined() {
			return &ShareCrudResponse{
				Error: validationErrorPrefix + "items are required for CREATE operation",
			}
		}
		if err := validateItems(req.Share.Items.Get()); err != nil {
			return &ShareCrudResponse{
				Error: validationErrorPrefix + err.Error(),
			}
		}
		insertRes, err := s.shares.InsertOne(ctx, req.Share)

		if err != nil {
			return &ShareCrudResponse{
				Error: err.Error(),
			}
		}

		findRes := s.shares.FindOne(ctx, bson.M{"_id": insertRes.InsertedID})

		share := Share{}
		findRes.Decode(&share)

		return &ShareCrudResponse{
			Share: []Share{share},
		}

	case "UPDATE":

		if !req.Share.ShareId.IsDefined() {
			return &ShareCrudResponse{
				Error: validationErrorPrefix + "shareID is required for UPDATE operation",
			}
		}
		// R7: the shares service enforces ownership itself rather than trusting
		// the caller, so an UPDATE without an owner is refused.
		if !req.Share.Owner.IsDefined() {
			return &ShareCrudResponse{
				Error: validationErrorPrefix + "owner is required for UPDATE operation",
			}
		}

		// R7: match the share AND its owner, and never $set owner or shareId.
		filter := SharePrototype{}
		filter.ShareId.Set(req.Share.ShareId.Get())
		filter.Owner.Set(req.Share.Owner.Get())

		set := bson.M{}
		if req.Share.Title.IsDefined() {
			set["title"] = req.Share.Title.Get()
		}
		if req.Share.Description.IsDefined() {
			set["description"] = req.Share.Description.Get()
		}
		if req.Share.ReadOnly.IsDefined() {
			set["readOnly"] = req.Share.ReadOnly.Get()
		}
		if req.Share.Items.IsDefined() {
			items := req.Share.Items.Get()
			if err := validateItems(items); err != nil {
				return &ShareCrudResponse{
					Error: validationErrorPrefix + err.Error(),
				}
			}
			set["items"] = items
		}
		if len(set) == 0 {
			return &ShareCrudResponse{
				Error: validationErrorPrefix + "at least one of title, description, readOnly or items must be set for UPDATE operation",
			}
		}

		result := s.shares.FindOneAndUpdate(ctx, filter, bson.M{"$set": set},
			options.FindOneAndUpdate().SetReturnDocument(options.After))
		if result.Err() != nil {
			if errors.Is(result.Err(), mongo.ErrNoDocuments) {
				return &ShareCrudResponse{
					Error: "share not found",
				}
			}
			return &ShareCrudResponse{
				Error: result.Err().Error(),
			}
		}

		share := Share{}
		result.Decode(&share)

		return &ShareCrudResponse{
			Share: []Share{share},
		}

	case "DELETE":

		if !req.Share.ShareId.IsDefined() {
			return &ShareCrudResponse{
				Error: validationErrorPrefix + "shareID is required for DELETE operation",
			}
		}
		// R7 (defence in depth): only the owner may revoke, so a DELETE without
		// an owner is refused and the filter always matches shareId AND owner.
		if !req.Share.Owner.IsDefined() {
			return &ShareCrudResponse{
				Error: validationErrorPrefix + "owner is required for DELETE operation",
			}
		}

		filter := SharePrototype{}
		filter.ShareId.Set(req.Share.ShareId.Get())
		filter.Owner.Set(req.Share.Owner.Get())

		result := s.shares.FindOneAndDelete(ctx, filter)
		if result.Err() != nil {
			if errors.Is(result.Err(), mongo.ErrNoDocuments) {
				return &ShareCrudResponse{
					Error: "share not found",
				}
			}
			return &ShareCrudResponse{
				Error: result.Err().Error(),
			}
		}

		share := Share{}
		result.Decode(&share)

		return &ShareCrudResponse{
			Share: []Share{share},
		}

	default:
		return &ShareCrudResponse{
			Error: "invalid CRUD operation: " + req.Operation,
		}
	}
}
