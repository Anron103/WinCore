package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestCORSAllowsAdminPreflight guards the Plan C integration point: the
// browser dashboard calls PUT/DELETE on the secrets routes and sends an
// Authorization header, so a cross-origin preflight must be told those are
// allowed. See withCORS in server.go and mention.md (Plan C, "CORS").
func TestCORSAllowsAdminPreflight(t *testing.T) {
	s := &Server{allowedOrigins: []string{"*"}}
	handler := s.withCORS(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("preflight should be answered by withCORS, not forwarded to next")
	}))

	const origin = "http://localhost:5173"
	req := httptest.NewRequest(http.MethodOptions, "/api/v1/secrets/discord.bot_token", nil)
	req.Header.Set("Origin", origin)
	req.Header.Set("Access-Control-Request-Method", "PUT")
	req.Header.Set("Access-Control-Request-Headers", "authorization")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want %d", rec.Code, http.StatusNoContent)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != origin {
		t.Errorf("Access-Control-Allow-Origin = %q, want the request origin %q", got, origin)
	}

	methods := rec.Header().Get("Access-Control-Allow-Methods")
	for _, m := range []string{"PUT", "DELETE"} {
		if !strings.Contains(methods, m) {
			t.Errorf("Access-Control-Allow-Methods = %q, missing %s (admin routes unreachable from a browser)", methods, m)
		}
	}

	headers := rec.Header().Get("Access-Control-Allow-Headers")
	if !strings.Contains(headers, "Authorization") {
		t.Errorf("Access-Control-Allow-Headers = %q, missing Authorization (bearer token blocked by preflight)", headers)
	}
}
