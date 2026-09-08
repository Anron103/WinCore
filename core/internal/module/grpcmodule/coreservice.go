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
	"nexuscore/core/internal/tasks"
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

// PublishEvent persists via Core's store and then publishes onto Core's event
// bus, in that order, mirroring api/webhooks.go.
//
// The order is the contract, not a detail. Publishing first and saving second
// meant that when the save failed the module got an error and retried — while
// every subscriber, SSE clients and the rule, workflow and scenario engines
// among them, had already acted on the event. The retry then duplicated it.
// Two ingestion paths disagreeing about that invariant is worse than either
// order, and the comment here used to document the one that was not
// implemented.
//
// The event's topic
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

	if c.deps.Store != nil {
		if err := c.deps.Store.SaveEvent(ctx, evt); err != nil {
			return nil, status.Errorf(codes.Internal, "publish event: save: %v", err)
		}
	}
	c.deps.Bus.Publish(ctx, evt)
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

// ReportTaskStatus records the progress of one slow job the calling module is
// doing. An empty task_id opens a task and returns the id Core assigned; a
// task_id that is set moves that task to the reported status.
//
// The scoping is the one this file applies everywhere else: the task's owner
// comes from the bound identity, never from the request, and a task_id naming
// another module's task is refused. That second check is what makes the first
// meaningful — without it a module could not *create* a task under another
// module's id but could still march one through to "failed", which is the same
// lie told one call later.
//
// Reporting is opt-in by construction: a module that never calls this has no
// tasks and is unaffected, which is why nothing in ModuleService requires it
// and why there is no operator switch to turn it on.
func (c *coreService) ReportTaskStatus(ctx context.Context, req *modulev1.ReportTaskStatusRequest) (*modulev1.ReportTaskStatusResponse, error) {
	if c.deps.Tasks == nil {
		return nil, status.Error(codes.Unavailable, "report task status: no task store configured")
	}

	st, err := taskStatusFromProto(req.GetStatus())
	if err != nil {
		return nil, err
	}

	// Opening a task: Core assigns the id and the owner, and the module gets
	// the id back to report against. A caller-chosen id is refused for the
	// reason the rules API refuses one — two callers that both pick "job-1"
	// produce one task that disagrees with itself.
	if req.GetTaskId() == "" {
		opened, err := c.deps.Tasks.CreateTask(ctx, tasks.Task{
			ModuleID: c.moduleID,
			Kind:     req.GetKind(),
			Status:   st,
			Error:    req.GetError(),
		})
		if err != nil {
			return nil, status.Errorf(codes.Internal, "report task status: open: %v", err)
		}
		return &modulev1.ReportTaskStatusResponse{Task: taskToProto(opened)}, nil
	}

	// Updating one: read it first, purely to check the owner. That is a second
	// round trip, and it is the price of the scoping — UpdateTaskStatus takes
	// an id and nothing else, so there is no way to make the write itself
	// owner-scoped without widening the store interface with a parameter only
	// this call site would use.
	existing, err := c.deps.Tasks.GetTask(ctx, req.GetTaskId())
	if errors.Is(err, tasks.ErrNotFound) {
		return nil, status.Errorf(codes.NotFound, "report task status: no task %q", req.GetTaskId())
	}
	if err != nil {
		return nil, status.Errorf(codes.Internal, "report task status: %v", err)
	}
	// Reported as NotFound rather than PermissionDenied on purpose: a
	// PermissionDenied would confirm that the id exists and belongs to someone
	// else, which tells a module about tasks outside its own namespace. From
	// this module's side the two cases are the same — there is no such task of
	// yours.
	if existing.ModuleID != c.moduleID {
		return nil, status.Errorf(codes.NotFound, "report task status: no task %q", req.GetTaskId())
	}

	updated, err := c.deps.Tasks.UpdateTaskStatus(ctx, req.GetTaskId(), st, req.GetError())
	if errors.Is(err, tasks.ErrNotFound) {
		return nil, status.Errorf(codes.NotFound, "report task status: no task %q", req.GetTaskId())
	}
	if err != nil {
		return nil, status.Errorf(codes.Internal, "report task status: %v", err)
	}
	return &modulev1.ReportTaskStatusResponse{Task: taskToProto(updated)}, nil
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

// taskStatuses maps the wire enum to the Go one. Two vocabularies for one set
// is the price of a language-neutral contract: proto3 wants a zero value and a
// prefixed name, Go's store wants the string that goes in the column. This
// table is the single place they meet, so a fifth status is one entry here
// rather than a switch somewhere nobody looks.
var taskStatuses = map[modulev1.TaskStatus]tasks.Status{
	modulev1.TaskStatus_TASK_STATUS_PENDING: tasks.StatusPending,
	modulev1.TaskStatus_TASK_STATUS_RUNNING: tasks.StatusRunning,
	modulev1.TaskStatus_TASK_STATUS_DONE:    tasks.StatusDone,
	modulev1.TaskStatus_TASK_STATUS_FAILED:  tasks.StatusFailed,
}

// taskStatusFromProto converts a reported status, refusing the unset one.
//
// TASK_STATUS_UNSPECIFIED is proto3's zero value, so it is what a caller sends
// by forgetting the field. Defaulting it to "pending" would turn that omission
// into a claim about the job, and the whole point of the record is that its
// status is trustworthy.
func taskStatusFromProto(in modulev1.TaskStatus) (tasks.Status, error) {
	if in == modulev1.TaskStatus_TASK_STATUS_UNSPECIFIED {
		return "", status.Error(codes.InvalidArgument,
			"report task status: status is required (it is the one thing a status report carries)")
	}
	out, ok := taskStatuses[in]
	if !ok {
		return "", status.Errorf(codes.InvalidArgument, "report task status: unknown status %v", in)
	}
	return out, nil
}

func taskStatusToProto(in tasks.Status) modulev1.TaskStatus {
	for wire, local := range taskStatuses {
		if local == in {
			return wire
		}
	}
	return modulev1.TaskStatus_TASK_STATUS_UNSPECIFIED
}

func taskToProto(t tasks.Task) *modulev1.Task {
	return &modulev1.Task{
		Id:              t.ID,
		ModuleId:        t.ModuleID,
		Kind:            t.Kind,
		Status:          taskStatusToProto(t.Status),
		Error:           t.Error,
		CreatedAtUnixMs: t.CreatedAt.UnixMilli(),
		UpdatedAtUnixMs: t.UpdatedAt.UnixMilli(),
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
