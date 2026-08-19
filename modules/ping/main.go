// Package ping is a minimal out-of-process NexusCore module. It exists only
// to exercise the module contract: it serves ModuleService, and on Start it
// dials back into CoreService and publishes exactly one event, then returns.
//
// Wiring comes in over the environment at spawn time, never over gRPC — the
// address to serve ModuleService on, and the address to reach CoreService —
// exactly as grpcmodule spawns it. The module imports only the generated
// stubs from nexuscore/proto; it never touches core/internal/*.
//
// It is a library, not a command: Core imports it and runs it by spawning
// itself as `nexuscore module ping`. `go build -o ping nexuscore/modules/ping`
// exits 0 and writes a Go archive, which is not something you can run —
// docs/FIXED_BUGS.md KB-63.
package ping

import (
	"context"
	"log"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	modulev1 "nexuscore/proto/gen/go/modulev1"
	"nexuscore/proto/modulekit"
)

// defaultModuleID is the id this binary assumes when Core did not name one.
// It is the historical compile-time constant, kept so a deployment that
// predates NEXUSCORE_MODULE_ID — or a hand-started process — behaves exactly
// as before.
const defaultModuleID = "ping"

// moduleID is the id Core registered *this process* under. Core scopes the
// module's events, records and secrets to it, so it has to be the configured
// name and not a constant: two instances of this binary are two different
// modules, and each must publish into its own namespace. KB-45, and the
// resolution now lives in one place for every module (KB-20).
var moduleID = modulekit.ModuleID(defaultModuleID)

// server implements modulev1.ModuleServiceServer.
type server struct {
	modulev1.UnimplementedModuleServiceServer
	coreAddr string
}

// Start dials CoreService and publishes one event, proving the callback loop,
// then returns promptly per the contract (no long-running work to launch).
func (s *server) Start(ctx context.Context, _ *modulev1.StartRequest) (*modulev1.StartResponse, error) {
	conn, err := grpc.NewClient(s.coreAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	core := modulev1.NewCoreServiceClient(conn)
	_, err = core.PublishEvent(ctx, &modulev1.PublishEventRequest{
		Event: &modulev1.Event{
			// Topic must be in this module's own namespace:
			// "module.<module_id>.<event_kind>".
			Topic:   "module." + moduleID + ".started",
			Payload: []byte(`{"message":"ping module started"}`),
		},
	})
	if err != nil {
		return nil, err
	}
	log.Printf("ping: published module.%s.started", moduleID)
	return &modulev1.StartResponse{}, nil
}

// Stop has nothing to release.
func (s *server) Stop(context.Context, *modulev1.StopRequest) (*modulev1.StopResponse, error) {
	return &modulev1.StopResponse{}, nil
}

// HealthCheck always reports healthy while the process is serving.
func (s *server) HealthCheck(context.Context, *modulev1.HealthCheckRequest) (*modulev1.HealthCheckResponse, error) {
	return &modulev1.HealthCheckResponse{Healthy: true}, nil
}

// main is modulekit.Serve: read the two addresses Core supplied, listen, and
// serve ModuleService until the process ends. The mechanics used to be
// twenty lines here and in five other modules. docs/KNOWN_BUGS.md KB-20.
func Serve() {
	modulekit.Serve("ping", func(c string) modulev1.ModuleServiceServer { return &server{coreAddr: c} })
}
