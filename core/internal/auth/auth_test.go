// Tests for the admin bearer-token middleware.
//
// This package had none, which is the wrong place to have none: it is the only
// thing between the open port and the routes that start processes and write
// credentials. smoke-test.sh exercises the happy path over real HTTP, but a
// shell script cannot cheaply enumerate the ways a header can be almost right,
// and "almost right" is the whole job of an authenticator.
//
// The cases below are chosen so that each one fails for a different reason —
// wrong scheme, wrong case, extra whitespace, a correct prefix of the token —
// because an implementation that passes only the obvious ones is usually doing
// something like strings.HasPrefix.
package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const token = "s3cret-admin-token"

// guarded returns the middleware wrapped around a handler that records whether
// it was reached. Reaching it is the only thing that counts as authenticated.
func guarded(t *testing.T, exempt func(*http.Request) bool) (http.Handler, *bool) {
	t.Helper()
	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusNoContent)
	})
	return Middleware(token, exempt)(next), &reached
}

func do(h http.Handler, header string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/api/v1/config", nil)
	if header != "" {
		r.Header.Set("Authorization", header)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestCorrectTokenIsLetThrough(t *testing.T) {
	h, reached := guarded(t, nil)
	w := do(h, "Bearer "+token)

	if !*reached {
		t.Fatal("a request with the correct token never reached the handler")
	}
	if w.Code != http.StatusNoContent {
		t.Errorf("status = %d, want %d", w.Code, http.StatusNoContent)
	}
}

// TestRejected enumerates the near-misses. Each must 401 and, critically, must
// not reach the handler — a middleware that writes 401 and then calls next
// authenticates nobody.
func TestRejected(t *testing.T) {
	cases := []struct{ name, header, why string }{
		{"no header", "", "an unauthenticated request must not pass"},
		{"empty value", "", "an empty Authorization is not a token"},
		{"bare token, no scheme", token, "the scheme is part of the contract"},
		{"wrong scheme", "Basic " + token, "Basic is not Bearer"},
		{"lowercase scheme", "bearer " + token, "the scheme is compared literally, so case matters"},
		{"no space", "Bearer" + token, "the single space is part of the prefix"},
		{"two spaces", "Bearer  " + token, "extra whitespace is not trimmed, and must not be"},
		{"trailing space", "Bearer " + token + " ", "a trailing byte makes it a different token"},
		{"wrong token", "Bearer not-the-token", "a wrong token is wrong"},
		{"prefix of the token", "Bearer " + token[:len(token)-1], "a correct prefix must not pass — this is what guessing looks like"},
		{"token plus suffix", "Bearer " + token + "x", "a longer string containing the token must not pass"},
		{"empty bearer", "Bearer ", "an empty token must not match a configured one"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, reached := guarded(t, nil)
			w := do(h, c.header)

			if *reached {
				t.Errorf("the handler was reached — %s", c.why)
			}
			if w.Code != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401 — %s", w.Code, c.why)
			}
			if ct := w.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", ct)
			}
			if body := w.Body.String(); !strings.Contains(body, `"error"`) {
				t.Errorf("body = %q, want the {\"error\":...} shape the rest of the API uses", body)
			}
		})
	}
}

// TestUnauthorizedBodyIsExact pins the response shape. The dashboard branches
// on it, so a change here is a change to a contract even though it looks like
// a string tweak.
func TestUnauthorizedBodyIsExact(t *testing.T) {
	h, _ := guarded(t, nil)
	w := do(h, "")

	if got, want := w.Body.String(), `{"error":"unauthorized"}`+"\n"; got != want {
		t.Errorf("body = %q, want %q", got, want)
	}
}

// TestExemptSkipsAuthentication covers the composition hook main.go uses for
// /healthz and CORS preflight.
func TestExemptSkipsAuthentication(t *testing.T) {
	exempt := func(r *http.Request) bool { return r.URL.Path == "/healthz" }
	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true })
	h := Middleware(token, exempt)(next)

	r := httptest.NewRequest(http.MethodGet, "/healthz", nil) // no Authorization at all
	h.ServeHTTP(httptest.NewRecorder(), r)

	if !reached {
		t.Error("an exempt route was still challenged; /healthz must answer unauthenticated")
	}
}

// TestExemptDoesNotLeakToOtherRoutes is the other half, and the one that
// matters: an exempt predicate that accidentally matched everything would
// disable authentication silently and every other test here would still pass.
func TestExemptDoesNotLeakToOtherRoutes(t *testing.T) {
	exempt := func(r *http.Request) bool { return r.URL.Path == "/healthz" }
	h, reached := guarded(t, exempt)

	w := do(h, "") // /api/v1/config, no token

	if *reached {
		t.Error("a non-exempt route was let through by the exempt predicate")
	}
	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", w.Code)
	}
}

// TestNilExemptIsSafe — main.go always passes one, but the doc comment says
// nil is allowed, and a nil-check that is documented but not exercised is how
// a panic ships.
func TestNilExemptIsSafe(t *testing.T) {
	h, reached := guarded(t, nil)
	do(h, "Bearer "+token)
	if !*reached {
		t.Error("a nil exempt predicate broke the authenticated path")
	}
}

// TestOtherMethodsAreGuardedToo — the middleware wraps the mux, so a write
// route must be as guarded as a read one. A regression that only guarded GET
// would be invisible to every other test in this file.
func TestOtherMethodsAreGuardedToo(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		t.Run(method, func(t *testing.T) {
			h, reached := guarded(t, nil)
			r := httptest.NewRequest(method, "/api/v1/secrets/discord.bot_token", nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)

			if *reached {
				t.Errorf("%s reached the handler without a token", method)
			}
			if w.Code != http.StatusUnauthorized {
				t.Errorf("%s status = %d, want 401", method, w.Code)
			}
		})
	}
}
