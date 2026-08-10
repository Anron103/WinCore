package discord

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bwmarrin/discordgo"
)

// The two topics this module owns. Both sit in the "module.<module_id>."
// namespace the contract requires (Core rejects anything else on publish —
// see proto/module.proto, Event.topic).
var (
	// topicMessageReceived carries one inbound Discord message, published by
	// this module. Payload is a JSON messageReceived.
	topicMessageReceived = "module." + moduleID + ".message_received"

	// topicSendRequest is the request to send a message out to Discord. This
	// module subscribes to it; anything on the bus may publish it. Payload is
	// a JSON sendRequest.
	topicSendRequest = "module." + moduleID + ".send_request"
)

// messageReceived is the JSON payload of a topicMessageReceived event: one
// inbound Discord message, flattened to the fields a consumer needs without
// pulling in DiscordGo's types. Fields are additive-only, mirroring the rule
// the proto contract states — a consumer may rely on these names.
type messageReceived struct {
	MessageID string `json:"message_id"`
	ChannelID string `json:"channel_id"`
	// GuildID is empty for a direct message.
	GuildID        string `json:"guild_id,omitempty"`
	AuthorID       string `json:"author_id"`
	AuthorUsername string `json:"author_username"`
	// AuthorBot reports whether the sender is itself a bot. This module never
	// publishes its own messages, but other bots' messages do come through.
	AuthorBot bool   `json:"author_bot"`
	Content   string `json:"content"`
	// Timestamp is Discord's own send time, RFC 3339. Distinct from the
	// event's created_at, which Core assigns when it accepts the publish.
	Timestamp string `json:"timestamp"`
}

// newMessageReceived flattens a Discord message into the published payload.
func newMessageReceived(m *discordgo.Message) messageReceived {
	p := messageReceived{
		MessageID: m.ID,
		ChannelID: m.ChannelID,
		GuildID:   m.GuildID,
		Content:   m.Content,
		Timestamp: m.Timestamp.UTC().Format(time.RFC3339),
	}
	if m.Author != nil {
		p.AuthorID = m.Author.ID
		p.AuthorUsername = m.Author.Username
		p.AuthorBot = m.Author.Bot
	}
	return p
}

// sendRequest is the JSON payload of a topicSendRequest event: the outbound
// half of this module's contract. Publish one of these onto Core's bus and
// this module posts it to Discord.
//
//	{"channel_id": "123", "content": "hello"}
//	{"channel_id": "123", "content": "hi", "reply_to_message_id": "456"}
//
// channel_id and content are both required; everything else is optional, so
// later fields can be added without breaking an existing publisher.
type sendRequest struct {
	// ChannelID is the Discord channel (or DM channel) to post into.
	ChannelID string `json:"channel_id"`
	// Content is the message text. Discord rejects an empty message, so this
	// module does too, up front, rather than spending a request to find out.
	Content string `json:"content"`
	// ReplyToMessageID, when set, posts the message as a reply to that
	// message in the same channel.
	ReplyToMessageID string `json:"reply_to_message_id,omitempty"`
}

// errEmptySendRequest reports a payload that carried no JSON object at all,
// which is worth distinguishing from a well-formed but invalid one.
var errEmptySendRequest = errors.New("send request: payload is empty")

// parseSendRequest decodes and validates one outbound request. It returns a
// descriptive error rather than a partially-filled request, so the caller can
// log and drop a malformed event without ever reaching the network.
func parseSendRequest(payload []byte) (sendRequest, error) {
	if len(payload) == 0 {
		return sendRequest{}, errEmptySendRequest
	}
	var req sendRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return sendRequest{}, fmt.Errorf("send request: invalid JSON: %w", err)
	}
	if req.ChannelID == "" {
		return sendRequest{}, errors.New("send request: channel_id is required")
	}
	if req.Content == "" {
		return sendRequest{}, errors.New("send request: content is required")
	}
	return req, nil
}

// messageSend converts a validated request into DiscordGo's send payload.
func (r sendRequest) messageSend() *discordgo.MessageSend {
	out := &discordgo.MessageSend{Content: r.Content}
	if r.ReplyToMessageID != "" {
		out.Reference = &discordgo.MessageReference{
			MessageID: r.ReplyToMessageID,
			ChannelID: r.ChannelID,
		}
	}
	return out
}
