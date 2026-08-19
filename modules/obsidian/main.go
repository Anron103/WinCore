// Package obsidian is NexusCore's Obsidian module: an out-of-process module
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
//
// It is a library, not a command: Core imports it and runs it by spawning
// itself as `nexuscore module obsidian`. `go build -o obsidian nexuscore/modules/obsidian`
// exits 0 and writes a Go archive, which is not something you can run —
// docs/FIXED_BUGS.md KB-63.
package obsidian

import (
	modulev1 "nexuscore/proto/gen/go/modulev1"
	"nexuscore/proto/modulekit"
)

// main is modulekit.Serve: read the two addresses Core supplied, listen, and
// serve ModuleService until the process ends. The mechanics used to be
// twenty lines here and in five other modules. docs/KNOWN_BUGS.md KB-20.
func Serve() {
	modulekit.Serve("obsidian", func(c string) modulev1.ModuleServiceServer { return newServer(c) })
}
