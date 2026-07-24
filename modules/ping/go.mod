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

// Local module in this repo.
replace nexuscore/proto => ../../proto
