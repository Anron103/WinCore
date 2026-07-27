// Command ai is NexusCore's AI module: an out-of-process module that answers
// completion requests published on Core's event bus by calling an external AI
// API over HTTP, and publishes each answer back onto that same bus.
//
// It talks to Core only through the gRPC contract in proto/module.proto: it
// serves ModuleService (Start/Stop/HealthCheck) and calls CoreService
// (GetSecret, SubscribeEvents, PublishEvent). It imports only the generated
// stubs from nexuscore/proto — never core/internal/* — and no third-party
// package at all: the provider call is plain net/http.
//
// Wiring comes in over the environment at spawn time, never over gRPC — the
// address to serve ModuleService on and the address to reach CoreService on,
// exactly as grpcmodule spawns it, plus this module's own two settings:
//
//	NEXUSCORE_AI_BASE_URL   base URL of an OpenAI-compatible API (required)
//	NEXUSCORE_AI_MODEL      model name to send with each request (required)
//
// Neither is a secret. The one credential this module needs, the API key, is
// deliberately not here: it is read at Start from Core's secrets backend under
// "ai.api_key". See README.md for the event payload shapes and how to run it.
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
		log.Fatalf("ai: %s is not set", envModuleAddr)
	}
	coreAddr := os.Getenv(envCoreAddr)
	if coreAddr == "" {
		log.Fatalf("ai: %s is not set", envCoreAddr)
	}

	lis, err := net.Listen("tcp", moduleAddr)
	if err != nil {
		log.Fatalf("ai: listen %s: %v", moduleAddr, err)
	}

	s := grpc.NewServer()
	modulev1.RegisterModuleServiceServer(s, newServer(coreAddr))
	log.Printf("ai: ModuleService listening on %s, CoreService at %s", moduleAddr, coreAddr)
	if err := s.Serve(lis); err != nil {
		log.Fatalf("ai: serve: %v", err)
	}
}
