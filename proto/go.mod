// Module nexuscore/proto carries the generated gRPC/protobuf stubs for the
// module contract (proto/module.proto). It is deliberately its own module so
// both Core and every out-of-process module can import the generated client
// and server code without a module ever importing core/internal/*.
module nexuscore/proto

go 1.22

require (
	github.com/fsnotify/fsnotify v1.9.0
	golang.org/x/sys v0.27.0
	google.golang.org/grpc v1.65.0
	google.golang.org/protobuf v1.34.2
)

require (
	golang.org/x/net v0.25.0 // indirect
	golang.org/x/text v0.15.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20240528184218-531527333157 // indirect
)
