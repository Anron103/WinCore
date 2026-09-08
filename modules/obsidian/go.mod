// Module nexuscore/modules/obsidian is NexusCore's Obsidian module: an
// out-of-process module that watches an Obsidian vault folder and turns every
// change inside it into an event on Core's bus, and turns write requests on
// that bus into notes in the vault.
//
// It imports the generated stubs (nexuscore/proto), gRPC, and fsnotify —
// never core/internal/*. fsnotify is the one third-party dependency and it is
// unavoidable: filesystem change notification is an OS-specific API (inotify
// on Linux, ReadDirectoryChangesW on Windows) with no standard-library
// equivalent, and this module runs under Windows Core and Linux Core alike.
//
// fsnotify is pinned to v1.9.0 rather than the newest release because v1.10
// requires Go 1.23 and this workspace is Go 1.22.
module nexuscore/modules/obsidian

go 1.22

// Local module in this repo.
replace nexuscore/proto => ../../proto

require nexuscore/proto v0.0.0

require (
	github.com/fsnotify/fsnotify v1.9.0 // indirect
	golang.org/x/net v0.25.0 // indirect
	golang.org/x/sys v0.27.0 // indirect
	golang.org/x/text v0.15.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20240528184218-531527333157 // indirect
	google.golang.org/grpc v1.65.0 // indirect
	google.golang.org/protobuf v1.34.2 // indirect
)
