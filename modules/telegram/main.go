// Package telegram is NexusCore's Telegram module: an out-of-process module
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
//
// It is a library, not a command: Core imports it and runs it by spawning
// itself as `nexuscore module telegram`. `go build -o telegram nexuscore/modules/telegram`
// exits 0 and writes a Go archive, which is not something you can run —
// docs/FIXED_BUGS.md KB-63.
package telegram

import (
	modulev1 "nexuscore/proto/gen/go/modulev1"
	"nexuscore/proto/modulekit"
)

// main is modulekit.Serve: read the two addresses Core supplied, listen, and
// serve ModuleService until the process ends. The mechanics used to be
// twenty lines here and in five other modules. docs/KNOWN_BUGS.md KB-20.
func Serve() {
	modulekit.Serve("telegram", func(c string) modulev1.ModuleServiceServer { return newServer(c) })
}
