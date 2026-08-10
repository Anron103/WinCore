package telegram

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// The two topics this module owns. Both sit in the "module.<module_id>."
// namespace the contract requires (Core rejects anything else on publish —
// see proto/module.proto, Event.topic).
var (
	// topicMessageReceived carries one inbound Telegram message, published by
	// this module. Payload is a JSON messageReceived.
	topicMessageReceived = "module." + moduleID + ".message_received"

	// topicSendRequest is the request to send a message out to Telegram. This
	// module subscribes to it; anything on the bus may publish it. Payload is
	// a JSON sendRequest.
	topicSendRequest = "module." + moduleID + ".send_request"
)

// messageReceived is the JSON payload of a topicMessageReceived event: one
// inbound Telegram message, flattened to the fields a consumer needs without
// pulling in the bot library's types. The field names are deliberately the
// same as the Discord module's for everything both platforms have — author_id,
// author_username, author_bot, content, timestamp, message_id — so a consumer
// can treat "a chat message arrived" uniformly; chat_id replaces Discord's
// channel_id because that is what Telegram calls it. Fields are additive-only,
// mirroring the rule the proto contract states.
type messageReceived struct {
	// MessageID is Telegram's per-chat message id. Unlike Discord's snowflake
	// it is an integer and is only unique within its chat.
	MessageID int `json:"message_id"`
	// ChatID identifies the conversation: a user id for a private chat, a
	// negative id for a group, supergroup or channel.
	ChatID int64 `json:"chat_id"`
	// ChatType is Telegram's own "private", "group", "supergroup" or "channel".
	ChatType string `json:"chat_type"`
	// ChatTitle is set for groups, supergroups and channels, empty for a
	// private chat.
	ChatTitle string `json:"chat_title,omitempty"`
	// AuthorID is 0 for a channel post, which has no sending user.
	AuthorID       int64  `json:"author_id"`
	AuthorUsername string `json:"author_username"`
	// AuthorBot reports whether the sender is itself a bot. This module never
	// publishes its own messages, but other bots' messages do come through.
	AuthorBot bool   `json:"author_bot"`
	Content   string `json:"content"`
	// Timestamp is Telegram's own send time, RFC 3339. Distinct from the
	// event's created_at, which Core assigns when it accepts the publish.
	Timestamp string `json:"timestamp"`
	// ThreadID is the forum topic / thread the message belongs to, when the
	// chat is a forum. Zero otherwise. A reply sent back into the same thread
	// must carry it — see sendRequest.ThreadID.
	ThreadID int `json:"thread_id,omitempty"`
}

// newMessageReceived flattens a Telegram message into the published payload.
func newMessageReceived(m *models.Message) messageReceived {
	p := messageReceived{
		MessageID: m.ID,
		ChatID:    m.Chat.ID,
		ChatType:  string(m.Chat.Type),
		ChatTitle: m.Chat.Title,
		Content:   messageText(m),
		Timestamp: time.Unix(int64(m.Date), 0).UTC().Format(time.RFC3339),
		ThreadID:  m.MessageThreadID,
	}
	if m.From != nil {
		p.AuthorID = m.From.ID
		p.AuthorUsername = m.From.Username
		p.AuthorBot = m.From.IsBot
	}
	return p
}

// messageText is the text a consumer means by "content": a plain message's
// Text, or a media message's Caption, whichever the message actually carries.
func messageText(m *models.Message) string {
	if m.Text != "" {
		return m.Text
	}
	return m.Caption
}

// chatID is a Telegram chat reference as it arrives on the bus: either the
// numeric id (`-1001234567890`) or a channel username (`"@nexuscore_news"`).
// Telegram's own API accepts both for chat_id, so this module does too rather
// than forcing a publisher to resolve a username first.
//
// A numeric id sent as a JSON string is also accepted: JSON numbers are
// float64 in many languages, and a 64-bit Telegram id does not survive that
// round trip, so a publisher in one of those languages has to quote it.
type chatID struct {
	id       int64
	username string
}

func (c *chatID) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	if data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return nil
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			c.id = n
			return nil
		}
		if !strings.HasPrefix(s, "@") {
			return fmt.Errorf("chat_id %q is neither a numeric id nor an @username", s)
		}
		c.username = s
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(data, &n); err != nil {
		return err
	}
	id, err := n.Int64()
	if err != nil {
		return fmt.Errorf("chat_id %s is not a whole number", n)
	}
	c.id = id
	return nil
}

func (c chatID) MarshalJSON() ([]byte, error) {
	if c.username != "" {
		return json.Marshal(c.username)
	}
	return json.Marshal(c.id)
}

// empty reports whether no chat was named at all.
func (c chatID) empty() bool { return c.id == 0 && c.username == "" }

// value is the form the bot library wants for SendMessageParams.ChatID, which
// is `any` precisely because Telegram accepts either shape.
func (c chatID) value() any {
	if c.username != "" {
		return c.username
	}
	return c.id
}

// String is the log- and throttle-key form. It is never a credential, so it is
// safe to print.
func (c chatID) String() string {
	if c.username != "" {
		return c.username
	}
	return strconv.FormatInt(c.id, 10)
}

// sendRequest is the JSON payload of a topicSendRequest event: the outbound
// half of this module's contract. Publish one of these onto Core's bus and
// this module sends it to Telegram.
//
//	{"chat_id": -1001234567890, "text": "hello"}
//	{"chat_id": "@nexuscore_news", "text": "hello"}
//	{"chat_id": 12345, "text": "hi", "reply_to_message_id": 456}
//
// chat_id and text are both required; everything else is optional, so later
// fields can be added without breaking an existing publisher.
type sendRequest struct {
	// ChatID is the chat to send into: numeric id, quoted numeric id, or
	// "@username" for a public channel.
	ChatID chatID `json:"chat_id"`
	// Text is the message text. Telegram rejects an empty message, so this
	// module does too, up front, rather than spending a request to find out.
	Text string `json:"text"`
	// Content is accepted as an alias for Text, because that is what the
	// Discord module's send_request calls the same field and a publisher
	// bridging the two should not have to care. Text wins if both are set.
	Content string `json:"content,omitempty"`
	// ReplyToMessageID, when set, sends the message as a reply to that
	// message in the same chat.
	ReplyToMessageID int `json:"reply_to_message_id,omitempty"`
	// ThreadID targets a forum topic / thread within the chat, as published on
	// an inbound message's thread_id.
	ThreadID int `json:"thread_id,omitempty"`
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
	if req.Text == "" {
		req.Text = req.Content
	}
	req.Content = ""
	if req.ChatID.empty() {
		return sendRequest{}, errors.New("send request: chat_id is required")
	}
	if req.Text == "" {
		return sendRequest{}, errors.New("send request: text is required")
	}
	return req, nil
}

// sendParams converts a validated request into the bot library's send payload.
func (r sendRequest) sendParams() *bot.SendMessageParams {
	out := &bot.SendMessageParams{
		ChatID:          r.ChatID.value(),
		Text:            r.Text,
		MessageThreadID: r.ThreadID,
	}
	if r.ReplyToMessageID != 0 {
		out.ReplyParameters = &models.ReplyParameters{
			MessageID: r.ReplyToMessageID,
			ChatID:    r.ChatID.value(),
			// The message being replied to may have been deleted in the
			// meantime; sending anyway is friendlier than dropping the reply.
			AllowSendingWithoutReply: true,
		}
	}
	return out
}
