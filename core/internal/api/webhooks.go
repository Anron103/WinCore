package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"nexuscore/core/internal/enginekit"
	"nexuscore/core/internal/eventbus"
)

const webhookSignatureHeader = "X-NexusCore-Signature"

const maxWebhookBodyBytes = 1 << 20 // 1 MiB

// handleWebhook is POST /api/v1/webhooks/{source}. It verifies the
// inbound request's HMAC-SHA256 signature against the configured webhook
// secret, then persists the body and publishes it as an event on topic
// "webhook.<source>".
//
// The signature scheme matches the project quickstart exactly:
//
//	SIG=$(printf '{}' | openssl dgst -sha256 -hmac dev-secret | cut -d' ' -f2)
//	curl -X POST localhost:8080/api/v1/webhooks/github \
//	  -H "Authorization: Bearer $NEXUSCORE_ADMIN_TOKEN" \
//	  -H "X-NexusCore-Signature: $SIG" -d '{}'
//
// The admin token is there because main.go wraps every route in
// auth.Middleware and exempts only GET /healthz and CORS preflight, so this
// route needs the token *and* the signature. That is KB-12, open by decision
// rather than by oversight, and defectcheck asserts it stays that way — but a
// quickstart that omitted the token sent readers hunting their HMAC over a
// {"error":"unauthorized"} that never came from this function.
//
// i.e. a hex-encoded HMAC-SHA256 digest of the raw request body, keyed
// with NEXUSCORE_WEBHOOK_SECRET. {source} is a path wildcard (Go 1.22
// ServeMux), so this one handler covers every webhook source — github,
// stripe, home-assistant, whatever's configured next — not just the one
// in the quickstart example.
func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	source := r.PathValue("source")
	if source == "" {
		s.writeError(w, http.StatusNotFound, "missing webhook source")
		return
	}

	// MaxBytesReader, not LimitReader: LimitReader truncates silently, so an
	// oversized body was verified against a partial payload, the HMAC did not
	// match, and the caller got 401 "invalid or missing signature" for a
	// request whose signature was fine. Every other route on this server uses
	// MaxBytesReader; this one is the reason to say why.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.writeError(w, http.StatusRequestEntityTooLarge,
				fmt.Sprintf("request body is too large: the limit is %d bytes", tooLarge.Limit))
			return
		}
		s.writeError(w, http.StatusBadRequest, "failed to read request body")
		return
	}

	if !s.verifySignature(body, r.Header.Get(webhookSignatureHeader)) {
		s.writeError(w, http.StatusUnauthorized, "invalid or missing signature")
		return
	}

	evt := eventbus.Event{
		ID:        enginekit.NewEventID(),
		Topic:     "webhook." + source,
		Source:    source,
		Payload:   body,
		CreatedAt: time.Now().UTC(),
	}

	if err := s.st.SaveEvent(r.Context(), evt); err != nil {
		s.logger.Error("api: failed to save webhook event", "error", err, "source", source)
		s.writeError(w, http.StatusInternalServerError, "failed to save event")
		return
	}
	s.bus.Publish(r.Context(), evt)

	s.writeJSON(w, http.StatusAccepted, map[string]string{"id": evt.ID, "topic": evt.Topic})
}

// verifySignature computes the HMAC-SHA256 of body using the server's
// webhook secret and compares it to sig in constant time. A plain ==
// comparison here would leak timing information an attacker could use to
// forge a valid signature one byte at a time — see the security notes in
// docs/ARCHITECTURE.md §10 and
// docs/ARCHITECTURE.md §10.
func (s *Server) verifySignature(body []byte, sig string) bool {
	if sig == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(s.webhookSecret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(sig))
}
