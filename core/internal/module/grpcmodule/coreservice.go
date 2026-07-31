package grpcmodule

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store"
	modulev1 "nexuscore/proto/gen/go/modulev1"
)

// coreService is Core's side of the module contract: a modulev1.CoreServiceServer
// backed by the module.Deps the Proxy was started with. Every instance is
// bound to exactly one module's identity (moduleID), which is the trust
// anchor for all scoping — the caller never gets to assert who it is, because
// each module talks to its own coreService instance over its own gRPC server.
// SubscribeReadyHeader is the gRPC response-header key Core sets on a
// SubscribeEvents stream once the bus subscription actually exists. A module
// that wants to know when it is safe to expect events blocks on
// stream.Header() and looks for it; a module that does not is unaffected.
const SubscribeReadyHeader = "nexuscore-subscribe-ready"

type coreService struct {
	modulev1.UnimplementedCoreServiceServer

	moduleID string
	deps     module.Deps
}

func newCoreService(moduleID string, deps module.Deps) *coreService {
	return &coreService{moduleID: moduleID, deps: deps}
}

// PublishEvent publishes onto Core's event bus and persists via Core's store,
// mirroring the in-process HTTP path (publish, then save). The event's topic
// must sit in this module's own "module.<module_id>." namespace — Core sets
// Source from the bound identity and rejects any other topic, so a module can
// neither impersonate another module nor forge a "webhook.*" event.
func (c *coreService) PublishEvent(ctx context.Context, req *modulev1.PublishEventRequest) (*modulev1.PublishEventResponse, error) {
	in := req.GetEvent()
	if in == nil {
		return nil, status.Error(codes.InvalidArgument, "publish event: event is required")
	}

	wantPrefix := "module." + c.moduleID + "."
	if !strings.HasPrefix(in.GetTopic(), wantPrefix) || len(in.GetTopic()) == len(wantPrefix) {
		return nil, status.Errorf(codes.InvalidArgument,
			"publish event: topic %q must be within this module's namespace %q<event_kind>",
			in.GetTopic(), wantPrefix)
	}

	evt := eventbus.Event{
		ID:      in.GetId(),
		Topic:   in.GetTopic(),
		Source:  c.moduleID, // trusted identity, never the caller-supplied source
		Payload: in.GetPayload(),
	}
	if evt.ID == "" {
		id, err := newID("evt")
		if err != nil {
			return nil, status.Errorf(codes.Internal, "publish event: %v", err)
		}
		evt.ID = id
	}
	if ms := in.GetCreatedAtUnixMs(); ms > 0 {
		evt.CreatedAt = time.UnixMilli(ms).UTC()
	} else {
		evt.CreatedAt = time.Now().UTC()
	}

	c.deps.Bus.Publish(ctx, evt)
	if c.deps.Store != nil {
		if err := c.deps.Store.SaveEvent(ctx, evt); err != nil {
			return nil, status.Errorf(codes.Internal, "publish event: save: %v", err)
		}
	}
	return &modulev1.PublishEventResponse{Event: eventToProto(evt)}, nil
}

// SaveRecord persists a typed record for the calling module. module_id on the
// request must match the bound identity — Core rejects a mismatch rather than
// trusting it, so a module can't write under another module's id.
func (c *coreService) SaveRecord(ctx context.Context, req *modulev1.SaveRecordRequest) (*modulev1.SaveRecordResponse, error) {
	if err := c.checkModuleID(req.GetModuleId()); err != nil {
		return nil, err
	}
	if c.deps.Store == nil {
		return nil, status.Error(codes.Unavailable, "save record: no store configured")
	}
	saved, err := c.deps.Store.SaveRecord(ctx, store.Record{
		ModuleID:   c.moduleID,
		RecordType: req.GetRecordType(),
		Payload:    req.GetPayload(),
	})
	if err != nil {
		return nil, status.Errorf(codes.Internal, "save record: %v", err)
	}
	return &modulev1.SaveRecordResponse{Record: recordToProto(saved)}, nil
}

// ListRecords returns the calling module's own records, newest first.
func (c *coreService) ListRecords(ctx context.Context, req *modulev1.ListRecordsRequest) (*modulev1.ListRecordsResponse, error) {
	if err := c.checkModuleID(req.GetModuleId()); err != nil {
		return nil, err
	}
	if c.deps.Store == nil {
		return nil, status.Error(codes.Unavailable, "list records: no store configured")
	}
	recs, err := c.deps.Store.ListRecords(ctx, c.moduleID, req.GetRecordType(), int(req.GetLimit()))
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list records: %v", err)
	}
	out := make([]*modulev1.Record, 0, len(recs))
	for _, r := range recs {
		out = append(out, recordToProto(r))
	}
	return &modulev1.ListRecordsResponse{Records: out}, nil
}

// GetSecret reads one secret from this module's own "<module_id>." namespace.
func (c *coreService) GetSecret(ctx context.Context, req *modulev1.GetSecretRequest) (*modulev1.GetSecretResponse, error) {
	if err := c.checkKeyScope(req.GetKey()); err != nil {
		return nil, err
	}
	v, err := c.deps.Secrets.Get(ctx, req.GetKey())
	if errors.Is(err, secrets.ErrNotFound) {
		return &modulev1.GetSecretResponse{Found: false}, nil
	}
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get secret: %v", err)
	}
	return &modulev1.GetSecretResponse{Value: v, Found: true}, nil
}

// SetSecret writes one secret into this module's own "<module_id>." namespace.
func (c *coreService) SetSecret(ctx context.Context, req *modulev1.SetSecretRequest) (*modulev1.SetSecretResponse, error) {
	if err := c.checkKeyScope(req.GetKey()); err != nil {
		return nil, err
	}
	if err := c.deps.Secrets.Set(ctx, req.GetKey(), req.GetValue()); err != nil {
		return nil, status.Errorf(codes.Internal, "set secret: %v", err)
	}
	return &modulev1.SetSecretResponse{}, nil
}

// SubscribeEvents streams matching events to the module until it disconnects.
// The pattern is Core's own event-bus matching; a module may subscribe beyond
// its own namespace (that's the point of a shared bus — reacting to others),
// so this is not scope-restricted the way publishing and secrets are.
func (c *coreService) SubscribeEvents(req *modulev1.SubscribeEventsRequest, stream modulev1.CoreService_SubscribeEventsServer) error {
	sub := c.deps.Bus.Subscribe(req.GetPattern())
	defer c.deps.Bus.Unsubscribe(sub)

	// Readiness signal. The module's SubscribeEvents call returns a stream as
	// soon as the RPC is *sent* — this handler, which is what actually takes
	// out the bus subscription, may not have run yet — so an event published
	// in that window reached nobody, and three check harnesses independently
	// worked around it by republishing on a timer. Sending headers here, after
	// Subscribe, gives a module something real to wait for: block on
	// stream.Header() and the subscription is guaranteed to exist.
	//
	// It is opt-in by construction: a module that never reads the header is
	// completely unaffected, which is why this was preferred over a sentinel
	// first Event that every module would have to know to skip.
	// docs/KNOWN_BUGS.md KB-11.
	if err := grpc.SendHeader(stream.Context(), metadata.Pairs(SubscribeReadyHeader, "1")); err != nil {
		return err
	}

	ctx := stream.Context()
	for {
		select {
		case evt, ok := <-sub.C():
			if !ok {
				return nil
			}
			if err := stream.Send(eventToProto(evt)); err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// checkModuleID rejects any module_id that isn't the bound identity.
func (c *coreService) checkModuleID(got string) error {
	if got != c.moduleID {
		return status.Errorf(codes.PermissionDenied,
			"module_id %q does not match the calling module %q", got, c.moduleID)
	}
	return nil
}

// checkKeyScope enforces that key names a credential inside this module's own
// "<module_id>." namespace — the secrets scoping the contract requires Core to
// enforce rather than trust from the caller.
func (c *coreService) checkKeyScope(key string) error {
	prefix := c.moduleID + "."
	if !strings.HasPrefix(key, prefix) || len(key) == len(prefix) {
		return status.Errorf(codes.PermissionDenied,
			"secret key %q is outside this module's namespace %q<credential>", key, prefix)
	}
	return nil
}

func eventToProto(e eventbus.Event) *modulev1.Event {
	return &modulev1.Event{
		Id:              e.ID,
		Topic:           e.Topic,
		Source:          e.Source,
		Payload:         e.Payload,
		CreatedAtUnixMs: e.CreatedAt.UnixMilli(),
	}
}

func recordToProto(r store.Record) *modulev1.Record {
	return &modulev1.Record{
		Id:              r.ID,
		ModuleId:        r.ModuleID,
		RecordType:      r.RecordType,
		Payload:         r.Payload,
		CreatedAtUnixMs: r.CreatedAt.UnixMilli(),
	}
}

// newID returns a short random identifier like "evt-1f3a...". Core assigns
// these for events a module publishes without one of its own.
func newID(prefix string) (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate id: %w", err)
	}
	return prefix + "-" + hex.EncodeToString(b[:]), nil
}
