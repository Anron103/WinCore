// Package ai is NexusCore's AI module: an out-of-process module that answers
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
//
// It is a library, not a command: Core imports it and runs it by spawning
// itself as `nexuscore module ai`. `go build -o ai nexuscore/modules/ai`
// exits 0 and writes a Go archive, which is not something you can run —
// docs/FIXED_BUGS.md KB-63.
package ai

import (
	modulev1 "nexuscore/proto/gen/go/modulev1"
	"nexuscore/proto/modulekit"
)

// main is modulekit.Serve: read the two addresses Core supplied, listen, and
// serve ModuleService until the process ends. The mechanics used to be
// twenty lines here and in five other modules. docs/KNOWN_BUGS.md KB-20.
func Serve() {
	modulekit.Serve("ai", func(c string) modulev1.ModuleServiceServer { return newServer(c) })
}
