// Module nexuscore/modules/ping is a throwaway, out-of-process module used
// only to prove the gRPC contract end to end: registered through
// grpcmodule.New via module.Manager, it calls back into CoreService on Start
// and the event lands in Core's real event bus and store. It imports only the
// generated stubs (nexuscore/proto) — never core/internal/* — which is the
// rule every real module (Parts D-H) follows too.
module nexuscore/modules/ping

go 1.22

require (
	google.golang.org/grpc v1.65.0
	nexuscore/proto v0.0.0
)

require (
	golang.org/x/net v0.25.0 // indirect
	golang.org/x/sys v0.27.0 // indirect
	golang.org/x/text v0.15.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20240528184218-531527333157 // indirect
	google.golang.org/protobuf v1.34.2 // indirect
)

// Local module in this repo.
replace nexuscore/proto => ../../proto
