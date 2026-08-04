// Command ping is a minimal out-of-process NexusCore module. It exists only
// to exercise the module contract: it serves ModuleService, and on Start it
// dials back into CoreService and publishes exactly one event, then returns.
//
// Wiring comes in over the environment at spawn time, never over gRPC — the
// address to serve ModuleService on, and the address to reach CoreService —
// exactly as grpcmodule spawns it. The module imports only the generated
// stubs from nexuscore/proto; it never touches core/internal/*.
package main

import (
	"context"
	"log"
	"net"
	"os"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	modulev1 "nexuscore/proto/gen/go/modulev1"
)

const (
	envCoreAddr   = "NEXUSCORE_CORE_ADDR"
	envModuleAddr = "NEXUSCORE_MODULE_ADDR"
	envModuleID   = "NEXUSCORE_MODULE_ID"
)

// defaultModuleID is the id this binary assumes when Core did not name one.
// It is the historical compile-time constant, kept so a deployment that
// predates NEXUSCORE_MODULE_ID — or a hand-started process — behaves exactly
// as before.
const defaultModuleID = "ping"

// moduleID is the id Core registered *this process* under. Core scopes the
// module's events, records and secrets to it, so it has to be the configured
// name and not a constant: two instances of this binary are two different
// modules, and each must publish into its own namespace. KB-45.
var moduleID = resolveModuleID()

func resolveModuleID() string {
	if id := strings.TrimSpace(os.Getenv(envModuleID)); id != "" {
		return id
	}
	return defaultModuleID
}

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

func main() {
	moduleAddr := os.Getenv(envModuleAddr)
	if moduleAddr == "" {
		log.Fatalf("ping: %s is not set", envModuleAddr)
	}
	coreAddr := os.Getenv(envCoreAddr)
	if coreAddr == "" {
		log.Fatalf("ping: %s is not set", envCoreAddr)
	}

	lis, err := net.Listen("tcp", moduleAddr)
	if err != nil {
		log.Fatalf("ping: listen %s: %v", moduleAddr, err)
	}

	s := grpc.NewServer()
	modulev1.RegisterModuleServiceServer(s, &server{coreAddr: coreAddr})
	log.Printf("ping: ModuleService listening on %s, CoreService at %s", moduleAddr, coreAddr)
	if err := s.Serve(lis); err != nil {
		log.Fatalf("ping: serve: %v", err)
	}
}
