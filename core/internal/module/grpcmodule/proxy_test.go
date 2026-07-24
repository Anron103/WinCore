package grpcmodule

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store/memstore"
	modulev1 "nexuscore/proto/gen/go/modulev1"
)

// fakeModule is an in-process ModuleService: on Start it dials CoreService and
// publishes one event, exactly like the out-of-process ping module — but with
// no separate process, so the whole Proxy loop runs inside `go test`.
type fakeModule struct {
	modulev1.UnimplementedModuleServiceServer
	coreAddr string
	stopped  chan struct{}
}

func (f *fakeModule) Start(ctx context.Context, _ *modulev1.StartRequest) (*modulev1.StartResponse, error) {
	conn, err := grpc.NewClient(f.coreAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_, err = modulev1.NewCoreServiceClient(conn).PublishEvent(ctx, &modulev1.PublishEventRequest{
		Event: &modulev1.Event{Topic: "module.ping.started", Payload: []byte(`{"ok":true}`)},
	})
	if err != nil {
		return nil, err
	}
	return &modulev1.StartResponse{}, nil
}

func (f *fakeModule) Stop(context.Context, *modulev1.StopRequest) (*modulev1.StopResponse, error) {
	close(f.stopped)
	return &modulev1.StopResponse{}, nil
}

func (f *fakeModule) HealthCheck(context.Context, *modulev1.HealthCheckRequest) (*modulev1.HealthCheckResponse, error) {
	return &modulev1.HealthCheckResponse{Healthy: true}, nil
}

// TestProxyDrivesModuleLoop registers a Proxy through the real module.Manager
// and asserts the module's callback lands in the real bus and store, and that
// Stop reaches the module. This is the pingcheck end-to-end proof, in-process.
func TestProxyDrivesModuleLoop(t *testing.T) {
	coreAddr := freeAddr(t)
	moduleAddr := freeAddr(t)

	// In-process module server.
	fm := &fakeModule{coreAddr: coreAddr, stopped: make(chan struct{})}
	lis, err := net.Listen("tcp", moduleAddr)
	if err != nil {
		t.Fatalf("listen module: %v", err)
	}
	srv := grpc.NewServer()
	modulev1.RegisterModuleServiceServer(srv, fm)
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	// Real Core infrastructure.
	bus := eventbus.New(0)
	st := memstore.New()
	deps := module.Deps{
		Bus:     bus,
		Store:   st,
		Secrets: secrets.Unavailable(errors.New("test: no secrets")),
		Logger:  slog.Default(),
	}
	mgr := module.NewManager(deps)

	sub := bus.Subscribe("module.ping.*")
	defer bus.Unsubscribe(sub)

	proxy := New(Config{Name: "ping", ModuleAddr: moduleAddr, CoreAddr: coreAddr, DialTimeout: 5 * time.Second})
	if err := mgr.Register(proxy); err != nil {
		t.Fatalf("register: %v", err)
	}
	ctx := context.Background()
	if err := mgr.StartAll(ctx); err != nil {
		t.Fatalf("start all: %v (statuses %+v)", err, mgr.List())
	}
	defer mgr.StopAll(context.Background())

	// Live bus delivery.
	select {
	case evt := <-sub.C():
		if evt.Topic != "module.ping.started" || evt.Source != "ping" || evt.ID == "" {
			t.Fatalf("unexpected bus event: %+v", evt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for the module's event on the bus")
	}

	// Persisted copy (what GET /api/v1/events serializes).
	evts, err := st.ListEvents(ctx, 0)
	if err != nil || len(evts) != 1 || evts[0].Topic != "module.ping.started" {
		t.Fatalf("store did not capture the event: err=%v evts=%+v", err, evts)
	}

	// The module is running.
	if info := mgr.List(); len(info) != 1 || info[0].Status != module.StatusRunning {
		t.Fatalf("module status: %+v", info)
	}

	// Stop reaches the module.
	if err := mgr.StopAll(context.Background()); err != nil {
		t.Fatalf("stop all: %v", err)
	}
	select {
	case <-fm.stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("module Stop was never called")
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("freeAddr: %v", err)
	}
	defer l.Close()
	return l.Addr().String()
}
