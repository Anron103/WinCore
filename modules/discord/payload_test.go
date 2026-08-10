package discord

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// The outbound payload shape is this module's published contract (README.md),
// so these cases pin the field names and the required fields.
func TestParseSendRequest(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    sendRequest
		wantErr bool
	}{
		{
			name:    "minimal",
			payload: `{"channel_id":"123","content":"hello"}`,
			want:    sendRequest{ChannelID: "123", Content: "hello"},
		},
		{
			name:    "reply",
			payload: `{"channel_id":"123","content":"hi","reply_to_message_id":"456"}`,
			want:    sendRequest{ChannelID: "123", Content: "hi", ReplyToMessageID: "456"},
		},
		{
			name:    "unknown fields are ignored, so publishers may add them",
			payload: `{"channel_id":"123","content":"hello","future_field":true}`,
			want:    sendRequest{ChannelID: "123", Content: "hello"},
		},
		{name: "missing channel_id", payload: `{"content":"hello"}`, wantErr: true},
		{name: "missing content", payload: `{"channel_id":"123"}`, wantErr: true},
		{name: "empty content", payload: `{"channel_id":"123","content":""}`, wantErr: true},
		{name: "not json", payload: `hello`, wantErr: true},
		{name: "empty payload", payload: ``, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseSendRequest([]byte(tt.payload))
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseSendRequest(%q) = %+v, want error", tt.payload, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseSendRequest(%q): %v", tt.payload, err)
			}
			if got != tt.want {
				t.Errorf("parseSendRequest(%q) = %+v, want %+v", tt.payload, got, tt.want)
			}
		})
	}
}

func TestParseSendRequestEmptyIsDistinguished(t *testing.T) {
	_, err := parseSendRequest(nil)
	if !errors.Is(err, errEmptySendRequest) {
		t.Fatalf("err = %v, want errEmptySendRequest", err)
	}
}

func TestSendRequestMessageSend(t *testing.T) {
	plain := sendRequest{ChannelID: "123", Content: "hello"}.messageSend()
	if plain.Content != "hello" {
		t.Errorf("Content = %q, want hello", plain.Content)
	}
	if plain.Reference != nil {
		t.Errorf("Reference = %+v, want nil without reply_to_message_id", plain.Reference)
	}

	reply := sendRequest{ChannelID: "123", Content: "hi", ReplyToMessageID: "456"}.messageSend()
	if reply.Reference == nil {
		t.Fatal("Reference = nil, want a reference for a reply")
	}
	if reply.Reference.MessageID != "456" || reply.Reference.ChannelID != "123" {
		t.Errorf("Reference = %+v, want message 456 in channel 123", reply.Reference)
	}
}

// The inbound payload is equally part of the contract: a consumer subscribing
// to module.discord.message_received relies on these JSON names.
func TestNewMessageReceived(t *testing.T) {
	ts := time.Date(2026, 7, 25, 12, 0, 0, 0, time.UTC)
	got := newMessageReceived(&discordgo.Message{
		ID:        "m1",
		ChannelID: "c1",
		GuildID:   "g1",
		Content:   "hello there",
		Timestamp: ts,
		Author:    &discordgo.User{ID: "u1", Username: "someone", Bot: false},
	})

	want := messageReceived{
		MessageID:      "m1",
		ChannelID:      "c1",
		GuildID:        "g1",
		AuthorID:       "u1",
		AuthorUsername: "someone",
		Content:        "hello there",
		Timestamp:      "2026-07-25T12:00:00Z",
	}
	if got != want {
		t.Fatalf("newMessageReceived = %+v, want %+v", got, want)
	}

	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{
		"message_id", "channel_id", "guild_id", "author_id",
		"author_username", "author_bot", "content", "timestamp",
	} {
		if _, ok := decoded[key]; !ok {
			t.Errorf("published payload is missing %q: %s", key, raw)
		}
	}
}

// A DM has no guild, and guild_id is omitempty so it simply isn't there.
func TestNewMessageReceivedDirectMessage(t *testing.T) {
	got := newMessageReceived(&discordgo.Message{
		ID: "m2", ChannelID: "dm", Content: "psst",
		Author: &discordgo.User{ID: "u2", Username: "dm-sender"},
	})
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := decoded["guild_id"]; ok {
		t.Errorf("guild_id present for a DM: %s", raw)
	}
}

// A message with no Author must not panic — the module has to stay up.
func TestNewMessageReceivedNoAuthor(t *testing.T) {
	got := newMessageReceived(&discordgo.Message{ID: "m3", ChannelID: "c3"})
	if got.AuthorID != "" || got.AuthorUsername != "" {
		t.Fatalf("got = %+v, want empty author fields", got)
	}
}

// Topics must sit in this module's own namespace or Core rejects the publish.
func TestTopicsAreInModuleNamespace(t *testing.T) {
	if topicMessageReceived != "module.discord.message_received" {
		t.Errorf("topicMessageReceived = %q", topicMessageReceived)
	}
	if topicSendRequest != "module.discord.send_request" {
		t.Errorf("topicSendRequest = %q", topicSendRequest)
	}
}
