// Package auth provides bearer-token authentication middleware for
// NexusCore's admin HTTP surface — the module start/stop, secrets, and
// config routes, which can control the Core and write credentials and so
// must not be reachable by anyone who can merely reach the port.
//
// It deliberately knows nothing about the api package: it's a plain
// net/http middleware wired on in main.go, the same way the CORS and
// logging wrappers are, so which routes it guards (and which are exempt,
// e.g. /healthz) is a composition decision made there, not baked in here.
package auth

import (
	"crypto/subtle"
	"net/http"
)

// unauthorizedBody is the exact response the contract specifies for a
// missing or wrong token, matching the {"error":"..."} shape the rest of
// the API uses.
const unauthorizedBody = `{"error":"unauthorized"}` + "\n"

// Middleware returns net/http middleware that requires every request to
// carry `Authorization: Bearer <token>` exactly matching token, compared
// in constant time. Anything else — no header, wrong scheme, wrong token —
// gets 401 {"error":"unauthorized"} and never reaches next.
//
// The comparison uses crypto/subtle rather than == for the same reason
// webhooks.go uses hmac.Equal on signatures: a byte-by-byte == leaks,
// through its timing, how much of a guessed token was correct, which is
// enough to recover a secret one byte at a time.
//
// exempt, when non-nil, lets a request skip authentication entirely — it
// returns true for requests that should pass straight through. main.go
// uses it to exempt GET /healthz (an unauthenticated liveness probe) and
// CORS preflight (OPTIONS requests carry no Authorization header, so
// authenticating them would break browsers before the real request is
// ever sent).
func Middleware(token string, exempt func(*http.Request) bool) func(http.Handler) http.Handler {
	want := []byte("Bearer " + token)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if exempt != nil && exempt(r) {
				next.ServeHTTP(w, r)
				return
			}
			got := []byte(r.Header.Get("Authorization"))
			if subtle.ConstantTimeCompare(got, want) != 1 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(unauthorizedBody))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
