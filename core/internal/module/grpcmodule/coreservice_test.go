package grpcmodule

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store/memstore"
	modulev1 "nexuscore/proto/gen/go/modulev1"
)

// memSecrets is a tiny in-memory secrets.Store for exercising scope checks.
type memSecrets struct {
	mu sync.Mutex
	m  map[string]string
}

func newMemSecrets() *memSecrets { return &memSecrets{m: map[string]string{}} }

func (s *memSecrets) Get(_ context.Context, k string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[k]
	if !ok {
		return "", secrets.ErrNotFound
	}
	return v, nil
}
func (s *memSecrets) Set(_ context.Context, k, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[k] = v
	return nil
}
func (s *memSecrets) Delete(_ context.Context, k string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, k)
	return nil
}
func (s *memSecrets) List(context.Context) ([]string, error) { return nil, nil }

func newTestCore(t *testing.T) (*coreService, *eventbus.Bus, *memstore.Store, *memSecrets) {
	t.Helper()
	bus := eventbus.New(0)
	st := memstore.New()
	sec := newMemSecrets()
	// memstore satisfies tasks.Store as well, which is what main.go relies on
	// to wire Deps.Tasks without an operator switch.
	deps := module.Deps{Bus: bus, Store: st, Secrets: sec, Tasks: st}
	return newCoreService("ping", deps), bus, st, sec
}

func wantCode(t *testing.T, err error, want codes.Code) {
	t.Helper()
	if status.Code(err) != want {
		t.Fatalf("got code %v (err=%v), want %v", status.Code(err), err, want)
	}
}

func TestPublishEventEnforcesNamespace(t *testing.T) {
	c, _, _, _ := newTestCore(t)
	ctx := context.Background()

	// Foreign namespaces and the webhook path are rejected.
	for _, topic := range []string{"module.discord.msg", "webhook.github", "module.ping", "random"} {
		_, err := c.PublishEvent(ctx, &modulev1.PublishEventRequest{Event: &modulev1.Event{Topic: topic}})
		wantCode(t, err, codes.InvalidArgument)
	}

	// Own namespace is accepted, and Core assigns id + source.
	resp, err := c.PublishEvent(ctx, &modulev1.PublishEventRequest{
		Event: &modulev1.Event{Topic: "module.ping.started", Source: "spoofed", Payload: []byte("hi")},
	})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if resp.GetEvent().GetSource() != "ping" {
		t.Fatalf("source = %q, want ping", resp.GetEvent().GetSource())
	}
	if resp.GetEvent().GetId() == "" {
		t.Fatal("id not assigned")
	}
}

func TestRecordsScopedToModule(t *testing.T) {
	c, _, st, _ := newTestCore(t)
	ctx := context.Background()

	_, err := c.SaveRecord(ctx, &modulev1.SaveRecordRequest{ModuleId: "discord", RecordType: "x"})
	wantCode(t, err, codes.PermissionDenied)

	if _, err := c.SaveRecord(ctx, &modulev1.SaveRecordRequest{ModuleId: "ping", RecordType: "note", Payload: []byte("n")}); err != nil {
		t.Fatalf("save: %v", err)
	}
	recs, err := st.ListRecords(ctx, "ping", "", 0)
	if err != nil || len(recs) != 1 {
		t.Fatalf("list: %v recs=%d", err, len(recs))
	}
}

func TestSecretsScopedToModule(t *testing.T) {
	c, _, _, _ := newTestCore(t)
	ctx := context.Background()

	// Out-of-namespace and bare-prefix keys are denied.
	_, err := c.GetSecret(ctx, &modulev1.GetSecretRequest{Key: "discord.token"})
	wantCode(t, err, codes.PermissionDenied)
	_, err = c.SetSecret(ctx, &modulev1.SetSecretRequest{Key: "ping.", Value: "x"})
	wantCode(t, err, codes.PermissionDenied)

	// In-namespace round trips, and a missing key reports found=false.
	if _, err := c.SetSecret(ctx, &modulev1.SetSecretRequest{Key: "ping.token", Value: "s3cret"}); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, err := c.GetSecret(ctx, &modulev1.GetSecretRequest{Key: "ping.token"})
	if err != nil || !got.GetFound() || got.GetValue() != "s3cret" {
		t.Fatalf("get: err=%v found=%v val=%q", err, got.GetFound(), got.GetValue())
	}
	miss, err := c.GetSecret(ctx, &modulev1.GetSecretRequest{Key: "ping.absent"})
	if err != nil || miss.GetFound() {
		t.Fatalf("missing key: err=%v found=%v", err, miss.GetFound())
	}
}

// failingSaveStore is a memstore whose SaveEvent always fails, which is what
// makes the order of publish and save observable.
type failingSaveStore struct {
	*memstore.Store
}

func (failingSaveStore) SaveEvent(context.Context, eventbus.Event) error {
	return errors.New("store is down")
}

// BUG-07: the gRPC ingest path published first and saved second, returning
// codes.Internal when the save failed. The module then sees an error and
// retries — while every subscriber (SSE clients, rules, workflows, scenarios)
// has already acted on the event, so the retry duplicates it. api/webhooks.go
// does it the other way round, and coreservice.go's own comment claimed to
// mirror that.
func TestPublishEventSavesBeforeItPublishes(t *testing.T) {
	bus := eventbus.New(8)
	sub := bus.Subscribe("*")
	defer bus.Unsubscribe(sub)

	st := memstore.New()
	c := newCoreService("ping", module.Deps{
		Bus: bus, Store: failingSaveStore{st}, Secrets: newMemSecrets(), Tasks: st,
	})

	_, err := c.PublishEvent(context.Background(), &modulev1.PublishEventRequest{
		Event: &modulev1.Event{Topic: "module.ping.started", Payload: []byte("hi")},
	})
	wantCode(t, err, codes.Internal)

	select {
	case evt := <-sub.C():
		t.Fatalf("the event reached the bus although the save failed, so the module's "+
			"retry will duplicate it for every subscriber: %+v", evt)
	case <-time.After(100 * time.Millisecond):
	}
}
