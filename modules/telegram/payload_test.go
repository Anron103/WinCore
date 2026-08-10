package telegram

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"
)

// Both topics must sit in this module's own namespace, or Core rejects the
// publish outright (proto/module.proto, Event.topic).
func TestTopicsAreInThisModulesNamespace(t *testing.T) {
	for _, topic := range []string{topicMessageReceived, topicSendRequest} {
		if !strings.HasPrefix(topic, "module."+moduleID+".") {
			t.Errorf("topic %q is outside the module.%s. namespace Core enforces", topic, moduleID)
		}
	}
	if topicMessageReceived != "module.telegram.message_received" {
		t.Errorf("inbound topic = %q, want module.telegram.message_received", topicMessageReceived)
	}
	if topicSendRequest != "module.telegram.send_request" {
		t.Errorf("outbound topic = %q, want module.telegram.send_request", topicSendRequest)
	}
}

func TestNewMessageReceivedFlattensAMessage(t *testing.T) {
	sent := time.Date(2026, 7, 26, 12, 0, 0, 0, time.UTC)
	got := newMessageReceived(&models.Message{
		ID:              42,
		Date:            int(sent.Unix()),
		MessageThreadID: 7,
		Chat: models.Chat{
			ID:    -1001234567890,
			Type:  models.ChatTypeSupergroup,
			Title: "NexusCore",
		},
		From: &models.User{ID: 555, Username: "someone", IsBot: false},
		Text: "hello there",
	})

	want := messageReceived{
		MessageID:      42,
		ChatID:         -1001234567890,
		ChatType:       "supergroup",
		ChatTitle:      "NexusCore",
		AuthorID:       555,
		AuthorUsername: "someone",
		Content:        "hello there",
		Timestamp:      "2026-07-26T12:00:00Z",
		ThreadID:       7,
	}
	if got != want {
		t.Errorf("newMessageReceived =\n %+v\nwant\n %+v", got, want)
	}
}

// A channel post has no sending user, and a media message carries its text in
// Caption. Neither may make the payload lie or panic.
func TestNewMessageReceivedHandlesChannelPostAndCaption(t *testing.T) {
	got := newMessageReceived(&models.Message{
		ID:      9,
		Chat:    models.Chat{ID: -100999, Type: models.ChatTypeChannel, Title: "News"},
		Caption: "a photo caption",
	})
	if got.AuthorID != 0 || got.AuthorUsername != "" || got.AuthorBot {
		t.Errorf("author fields = %+v, want zero for a channel post", got)
	}
	if got.Content != "a photo caption" {
		t.Errorf("content = %q, want the caption", got.Content)
	}
}

// guild_id's counterpart: chat_title is omitted for a private chat rather than
// sent empty, so a consumer can tell "no title" from "".
func TestMessageReceivedOmitsEmptyOptionalFields(t *testing.T) {
	b, err := json.Marshal(newMessageReceived(&models.Message{
		ID:   1,
		Chat: models.Chat{ID: 555, Type: models.ChatTypePrivate},
		From: &models.User{ID: 555, Username: "someone"},
		Text: "hi",
	}))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, absent := range []string{"chat_title", "thread_id"} {
		if strings.Contains(string(b), absent) {
			t.Errorf("payload carries an empty %s: %s", absent, b)
		}
	}
	for _, present := range []string{"message_id", "chat_id", "chat_type", "author_id", "content", "timestamp"} {
		if !strings.Contains(string(b), present) {
			t.Errorf("payload is missing %s: %s", present, b)
		}
	}
}

func TestParseSendRequestRejectsBadPayloads(t *testing.T) {
	if _, err := parseSendRequest(nil); !errors.Is(err, errEmptySendRequest) {
		t.Errorf("empty payload: err = %v, want errEmptySendRequest", err)
	}
	for name, payload := range map[string]string{
		"not json":         `not json`,
		"no chat_id":       `{"text":"hello"}`,
		"zero chat_id":     `{"chat_id":0,"text":"hello"}`,
		"no text":          `{"chat_id":123}`,
		"empty text":       `{"chat_id":123,"text":""}`,
		"fractional id":    `{"chat_id":1.5,"text":"hello"}`,
		"unusable chat_id": `{"chat_id":"nexuscore_news","text":"hello"}`,
	} {
		if _, err := parseSendRequest([]byte(payload)); err == nil {
			t.Errorf("%s: parseSendRequest = nil error, want a rejection", name)
		}
	}
}

func TestParseSendRequestAcceptsEveryChatIDForm(t *testing.T) {
	cases := map[string]struct {
		payload string
		want    any
		key     string
	}{
		"numeric":        {`{"chat_id":-1001234567890,"text":"x"}`, int64(-1001234567890), "-1001234567890"},
		"quoted numeric": {`{"chat_id":"-1001234567890","text":"x"}`, int64(-1001234567890), "-1001234567890"},
		"username":       {`{"chat_id":"@nexuscore_news","text":"x"}`, "@nexuscore_news", "@nexuscore_news"},
	}
	for name, tc := range cases {
		req, err := parseSendRequest([]byte(tc.payload))
		if err != nil {
			t.Fatalf("%s: parseSendRequest: %v", name, err)
		}
		if got := req.ChatID.value(); got != tc.want {
			t.Errorf("%s: chat id value = %#v, want %#v", name, got, tc.want)
		}
		if got := req.ChatID.String(); got != tc.key {
			t.Errorf("%s: chat id string = %q, want %q", name, got, tc.key)
		}
	}
}

// A quoted 64-bit id must survive the round trip: the reason strings are
// accepted at all is that a publisher whose JSON numbers are float64 cannot
// send this id unquoted without corrupting it.
func TestChatIDKeepsFullPrecision(t *testing.T) {
	req, err := parseSendRequest([]byte(`{"chat_id":"-1001234567890123456","text":"x"}`))
	if err != nil {
		t.Fatalf("parseSendRequest: %v", err)
	}
	if got := req.ChatID.value(); got != int64(-1001234567890123456) {
		t.Errorf("chat id = %#v, want -1001234567890123456", got)
	}
}

// "content" is the Discord module's name for the same field. Accepting it means
// a publisher bridging the two modules does not have to special-case either.
func TestParseSendRequestAcceptsContentAsAliasForText(t *testing.T) {
	req, err := parseSendRequest([]byte(`{"chat_id":123,"content":"from a discord-shaped publisher"}`))
	if err != nil {
		t.Fatalf("parseSendRequest: %v", err)
	}
	if req.Text != "from a discord-shaped publisher" {
		t.Errorf("text = %q, want the content alias to have filled it", req.Text)
	}
	// With both set, the module's own field wins and the alias is cleared, so
	// nothing downstream can read a stale second copy.
	req, err = parseSendRequest([]byte(`{"chat_id":123,"text":"canonical","content":"alias"}`))
	if err != nil {
		t.Fatalf("parseSendRequest: %v", err)
	}
	if req.Text != "canonical" || req.Content != "" {
		t.Errorf("req = %+v, want text=canonical and no leftover content", req)
	}
}

// Unknown fields are ignored, which is what makes the payload additive-only:
// a publisher written against a later version still works against this one.
func TestParseSendRequestIgnoresUnknownFields(t *testing.T) {
	req, err := parseSendRequest([]byte(`{"chat_id":123,"text":"hi","parse_mode":"MarkdownV2","future":{"x":1}}`))
	if err != nil {
		t.Fatalf("parseSendRequest: %v", err)
	}
	if req.Text != "hi" {
		t.Errorf("text = %q, want hi", req.Text)
	}
}

func TestSendParams(t *testing.T) {
	req, err := parseSendRequest([]byte(`{"chat_id":123,"text":"hi","reply_to_message_id":456,"thread_id":7}`))
	if err != nil {
		t.Fatalf("parseSendRequest: %v", err)
	}
	p := req.sendParams()
	if p.ChatID != int64(123) || p.Text != "hi" || p.MessageThreadID != 7 {
		t.Errorf("sendParams = %+v, want chat 123, text hi, thread 7", p)
	}
	if p.ReplyParameters == nil {
		t.Fatal("ReplyParameters = nil for a request with reply_to_message_id")
	}
	if p.ReplyParameters.MessageID != 456 {
		t.Errorf("reply message id = %d, want 456", p.ReplyParameters.MessageID)
	}
	if !p.ReplyParameters.AllowSendingWithoutReply {
		t.Error("AllowSendingWithoutReply = false; a deleted target should not lose the message")
	}

	// Without a reply, no reply parameters at all — Telegram rejects a
	// reference to message 0.
	req, err = parseSendRequest([]byte(`{"chat_id":123,"text":"hi"}`))
	if err != nil {
		t.Fatalf("parseSendRequest: %v", err)
	}
	if p := req.sendParams(); p.ReplyParameters != nil {
		t.Errorf("ReplyParameters = %+v, want nil for a plain send", p.ReplyParameters)
	}
}
