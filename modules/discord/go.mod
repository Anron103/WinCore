module nexuscore/modules/discord

go 1.22

// Local module in this repo.
replace nexuscore/proto => ../../proto

require (
	github.com/bwmarrin/discordgo v0.29.0
	google.golang.org/grpc v1.65.0
	nexuscore/proto v0.0.0
)

require (
	github.com/gorilla/websocket v1.4.2 // indirect
	golang.org/x/crypto v0.23.0 // indirect
	golang.org/x/net v0.25.0 // indirect
	golang.org/x/sys v0.27.0 // indirect
	golang.org/x/text v0.15.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20240528184218-531527333157 // indirect
	google.golang.org/protobuf v1.34.2 // indirect
)
