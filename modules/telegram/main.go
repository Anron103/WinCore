// Command telegram is NexusCore's Telegram module: an out-of-process module
// that connects to Telegram as a bot, publishes inbound messages onto Core's
// event bus, and sends outbound messages when asked to over that same bus.
//
// It talks to Core only through the gRPC contract in proto/module.proto: it
// serves ModuleService (Start/Stop/HealthCheck) and calls CoreService
// (GetSecret, PublishEvent, SubscribeEvents). It imports only the generated
// stubs from nexuscore/proto — never core/internal/*.
//
// Wiring comes in over the environment at spawn time, never over gRPC — the
// address to serve ModuleService on, and the address to reach CoreService —
// exactly as grpcmodule spawns it. The one credential it needs, the bot token,
// is deliberately not here: it is read at Start from Core's secrets backend
// under "telegram.bot_token".
//
// Updates arrive by long polling (getUpdates), not by webhook, so running this
// module needs no public HTTPS endpoint. See README.md for the event payload
// shapes and how to run it.
package main

import (
	"log"
	"net"
	"os"

	"google.golang.org/grpc"

	modulev1 "nexuscore/proto/gen/go/modulev1"
)

const (
	envCoreAddr   = "NEXUSCORE_CORE_ADDR"
	envModuleAddr = "NEXUSCORE_MODULE_ADDR"
)

func main() {
	moduleAddr := os.Getenv(envModuleAddr)
	if moduleAddr == "" {
		log.Fatalf("telegram: %s is not set", envModuleAddr)
	}
	coreAddr := os.Getenv(envCoreAddr)
	if coreAddr == "" {
		log.Fatalf("telegram: %s is not set", envCoreAddr)
	}

	lis, err := net.Listen("tcp", moduleAddr)
	if err != nil {
		log.Fatalf("telegram: listen %s: %v", moduleAddr, err)
	}

	s := grpc.NewServer()
	modulev1.RegisterModuleServiceServer(s, newServer(coreAddr))
	log.Printf("telegram: ModuleService listening on %s, CoreService at %s", moduleAddr, coreAddr)
	if err := s.Serve(lis); err != nil {
		log.Fatalf("telegram: serve: %v", err)
	}
}
