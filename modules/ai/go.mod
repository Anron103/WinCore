// Module nexuscore/modules/ai is NexusCore's AI module: an out-of-process
// module that turns a completion request on Core's event bus into a call to an
// external AI API over HTTP, and the answer back into an event.
//
// It is deliberately provider-agnostic — no vendor is named in its interface
// or hardcoded in its code. The one wired-up implementation speaks the
// OpenAI-compatible chat-completions request shape, which many providers serve,
// against a base URL and model name given at spawn time.
//
// It imports only the generated stubs (nexuscore/proto) and the standard
// library — never core/internal/*, and no third-party HTTP or AI SDK.
module nexuscore/modules/ai

go 1.22

// Local module in this repo.
replace nexuscore/proto => ../../proto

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
