// Package notepadpp is NexusCore's Notepad++ module: an out-of-process module
// that watches a configured folder of files edited in Notepad++ and publishes
// every change inside it onto Core's event bus, and writes files into that
// folder in response to requests published on the same bus.
//
// It talks to Core only through the gRPC contract in proto/module.proto: it
// serves ModuleService (Start/Stop/HealthCheck) and calls CoreService
// (SubscribeEvents, PublishEvent). It imports only the generated stubs from
// nexuscore/proto — never core/internal/* — plus fsnotify, which is what turns
// ReadDirectoryChangesW into a channel of events.
//
// Windows is the target. Notepad++ only runs natively on Windows, so unlike
// the Obsidian module this one has no Linux counterpart and none is expected:
// build and test it for GOOS=windows. Nothing in the code is Windows-specific
// at this tier — see below — so it compiles and its tests run anywhere, which
// is what keeps it in the ordinary test suite.
//
// It knows nothing about Notepad++. At this tier the module is deliberately a
// plain folder watcher pointed at whatever folder is being edited: Notepad++
// has no inbound network control API, its plugin system is DLLs talking over
// Win32 SendMessage/WM_NOTIFY, and driving that from outside is a separate,
// later effort. So this module sees what Notepad++ saves, not what it has open.
//
// It reads no secret. A folder path is configuration, not a credential, so —
// like the Obsidian module — it never calls CoreService.GetSecret.
//
// Wiring comes in over the environment at spawn time, never over gRPC — the
// address to serve ModuleService on and the address to reach CoreService on,
// exactly as grpcmodule spawns it, plus this module's one setting:
//
//	NEXUSCORE_NOTEPADPP_FOLDER_PATH   path to the folder to watch (required)
//
// See README.md for the event payload shapes and how to run it.
//
// It is a library, not a command: Core imports it and runs it by spawning
// itself as `nexuscore module notepadpp`. `go build -o notepadpp nexuscore/modules/notepadpp`
// exits 0 and writes a Go archive, which is not something you can run —
// docs/FIXED_BUGS.md KB-63.
package notepadpp

import (
	modulev1 "nexuscore/proto/gen/go/modulev1"
	"nexuscore/proto/modulekit"
)

// main is modulekit.Serve: read the two addresses Core supplied, listen, and
// serve ModuleService until the process ends. The mechanics used to be
// twenty lines here and in five other modules. docs/KNOWN_BUGS.md KB-20.
func Serve() {
	modulekit.Serve("notepadpp", func(c string) modulev1.ModuleServiceServer { return newServer(c) })
}
