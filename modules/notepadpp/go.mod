// Module nexuscore/modules/notepadpp is NexusCore's Notepad++ module: an
// out-of-process module that watches a configured folder of files edited in
// Notepad++ and turns every change inside it into an event on Core's bus, and
// turns write requests on that bus into files in that folder.
//
// It imports the generated stubs (nexuscore/proto), gRPC, and fsnotify —
// never core/internal/*. fsnotify is the one third-party dependency and it is
// unavoidable: filesystem change notification is an OS-specific API
// (ReadDirectoryChangesW on Windows) with no standard-library equivalent.
//
// Windows is the target — Notepad++ only runs natively there — and this module
// is built and tested for GOOS=windows. Nothing in it is Windows-specific at
// this tier, so it compiles and its tests run on any host, which is what keeps
// it inside the ordinary test suite rather than beside it.
//
// fsnotify is pinned to v1.9.0 rather than the newest release because v1.10
// requires Go 1.23 and this workspace is Go 1.22.
module nexuscore/modules/notepadpp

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
