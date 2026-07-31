module nexuscore/core

go 1.22

replace golang.org/x/sys => github.com/golang/sys v0.27.0

// The generated gRPC module contract (proto/module.proto). Its own module so a
// module process can import the stubs without importing core/internal/*. The
// relative replace resolves it in-repo (also covered by the root go.work).
replace nexuscore/proto => ../proto

require (
	github.com/robfig/cron/v3 v3.0.1
	google.golang.org/grpc v1.65.0
	nexuscore/proto v0.0.0
)

require (
	github.com/danieljoos/wincred v1.2.3 // indirect
	github.com/godbus/dbus/v5 v5.2.2 // indirect
	github.com/zalando/go-keyring v0.2.8
	golang.org/x/sys v0.27.0
)

require (
	golang.org/x/net v0.25.0 // indirect
	golang.org/x/text v0.15.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20240528184218-531527333157 // indirect
	google.golang.org/protobuf v1.34.2 // indirect
)
