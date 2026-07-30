// Command obsidian is NexusCore's Obsidian module: an out-of-process module
// that watches an Obsidian vault folder and publishes every change inside it
// onto Core's event bus, and writes notes into that vault in response to
// requests published on the same bus.
//
// It talks to Core only through the gRPC contract in proto/module.proto: it
// serves ModuleService (Start/Stop/HealthCheck) and calls CoreService
// (SubscribeEvents, PublishEvent). It imports only the generated stubs from
// nexuscore/proto — never core/internal/* — plus fsnotify, which is what makes
// it work on Windows and Linux from the same code.
//
// It reads no secret at all: an Obsidian vault is a folder on disk, and its
// path is configuration, not a credential. It is the first NexusCore module
// that never calls CoreService.GetSecret.
//
// Wiring comes in over the environment at spawn time, never over gRPC — the
// address to serve ModuleService on and the address to reach CoreService on,
// exactly as grpcmodule spawns it, plus this module's one setting:
//
//	NEXUSCORE_OBSIDIAN_VAULT_PATH   path to the vault folder to watch (required)
//
// See README.md for the event payload shapes and how to run it.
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
		log.Fatalf("obsidian: %s is not set", envModuleAddr)
	}
	coreAddr := os.Getenv(envCoreAddr)
	if coreAddr == "" {
		log.Fatalf("obsidian: %s is not set", envCoreAddr)
	}

	lis, err := net.Listen("tcp", moduleAddr)
	if err != nil {
		log.Fatalf("obsidian: listen %s: %v", moduleAddr, err)
	}

	s := grpc.NewServer()
	modulev1.RegisterModuleServiceServer(s, newServer(coreAddr))
	log.Printf("obsidian: ModuleService listening on %s, CoreService at %s", moduleAddr, coreAddr)
	if err := s.Serve(lis); err != nil {
		log.Fatalf("obsidian: serve: %v", err)
	}
}
