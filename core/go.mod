module nexuscore/core

go 1.22

replace golang.org/x/sys => github.com/golang/sys v0.27.0

// The generated gRPC module contract (proto/module.proto). Its own module so a
// module process can import the stubs without importing core/internal/*. The
// relative replace resolves it in-repo (also covered by the root go.work).
replace nexuscore/proto => ../proto

// The six modules. Core imports them so that one binary can run any of them as
// `nexuscore module <name>` — they still run as separate processes, and they
// still never import core/internal. docs/ROADMAP.md Part 9.
replace nexuscore/modules/ai => ../modules/ai

replace nexuscore/modules/discord => ../modules/discord

replace nexuscore/modules/notepadpp => ../modules/notepadpp

replace nexuscore/modules/obsidian => ../modules/obsidian

replace nexuscore/modules/ping => ../modules/ping

replace nexuscore/modules/telegram => ../modules/telegram

require (
	github.com/robfig/cron/v3 v3.0.1
	google.golang.org/grpc v1.65.0
	nexuscore/modules/ai v0.0.0-00010101000000-000000000000
	nexuscore/modules/discord v0.0.0-00010101000000-000000000000
	nexuscore/modules/notepadpp v0.0.0-00010101000000-000000000000
	nexuscore/modules/obsidian v0.0.0-00010101000000-000000000000
	nexuscore/modules/ping v0.0.0-00010101000000-000000000000
	nexuscore/modules/telegram v0.0.0-00010101000000-000000000000
	nexuscore/proto v0.0.0
)

require (
	github.com/danieljoos/wincred v1.2.3 // indirect
	github.com/godbus/dbus/v5 v5.2.2 // indirect
	github.com/zalando/go-keyring v0.2.8
	golang.org/x/sys v0.27.0
)

require (
	github.com/bwmarrin/discordgo v0.29.0 // indirect
	github.com/fsnotify/fsnotify v1.9.0 // indirect
	github.com/go-telegram/bot v1.22.0 // indirect
	github.com/gorilla/websocket v1.4.2 // indirect
	golang.org/x/crypto v0.23.0 // indirect
	golang.org/x/net v0.25.0 // indirect
	golang.org/x/text v0.15.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20240528184218-531527333157 // indirect
	google.golang.org/protobuf v1.34.2 // indirect
	nexuscore/deploy v0.0.0
)

replace nexuscore/deploy => ../deploy
