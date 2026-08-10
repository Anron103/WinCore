package telegram

import (
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/go-telegram/bot"
)

// pollWatcher wraps the HTTP client the bot library polls with, so the module
// can answer HealthCheck from what is actually happening on the wire.
//
// The library exposes no "is polling working" accessor and no per-poll
// callback; what it does expose is the HTTP client it uses. Every getUpdates
// round trip therefore passes through here, and its outcome is the honest
// signal: a transport error or a rejection means polling is not currently
// getting through, and a normal response means it is. Requests for other
// methods (getMe, sendMessage) are passed through untouched — a failed send
// says nothing about whether updates are arriving.
type pollWatcher struct {
	inner     bot.HttpClient
	reachable *atomic.Bool
}

func (w *pollWatcher) Do(req *http.Request) (*http.Response, error) {
	resp, err := w.inner.Do(req)
	if !isGetUpdates(req) {
		return resp, err
	}
	switch {
	case err != nil:
		// A cancelled request is this module stopping, not Telegram failing;
		// Stop reports the state itself.
		if req.Context().Err() == nil {
			w.reachable.Store(false)
		}
	case resp.StatusCode == http.StatusUnauthorized,
		resp.StatusCode == http.StatusForbidden,
		resp.StatusCode >= http.StatusInternalServerError:
		// A revoked token or a Telegram outage. 429 is deliberately not here:
		// being rate-limited means Telegram is answering us.
		w.reachable.Store(false)
	default:
		w.reachable.Store(true)
	}
	return resp, err
}

// isGetUpdates reports whether req is a long poll. The path is
// "/bot<token>/getUpdates", so only its last segment is ever looked at and the
// path itself is never logged.
func isGetUpdates(req *http.Request) bool {
	if req == nil || req.URL == nil {
		return false
	}
	return strings.HasSuffix(req.URL.Path, "/getUpdates")
}
