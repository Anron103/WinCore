package dashboard

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// IsStatic is main.go's bearer-token exemption, so a path it calls static is a
// path served without authentication. It used to test the raw r.URL.Path, which
// is whatever the client sent: "//api/v1/secrets" does not start with "/api/",
// and neither does "/x/../api/v1/secrets".
//
// Nothing was disclosed by that, because http.ServeMux answers a 307 to the
// clean path or falls through to the file server. But that makes the guard's
// correctness a property of an unrelated component: a reverse proxy that
// rewrites, a second mux, or a change to the GET / fallback turns it into an
// unauthenticated admin route. A guard that is only correct because of what
// happens after it is not a guard.
func TestIsStaticNormalisesBeforeDeciding(t *testing.T) {
	for _, path := range []string{
		"/api/v1/secrets",
		"//api/v1/secrets",
		"///api/v1/events",
		"/x/../api/v1/secrets",
		"/./api/v1/secrets",
		"/api/../api/v1/secrets",
		"/healthz",
		"//healthz",
		"/x/../healthz",
	} {
		r := httptest.NewRequest(http.MethodGet, "http://example.test/", nil)
		r.URL.Path = path // set directly: the router is not what is under test
		if IsStatic(r) {
			t.Errorf("IsStatic(%q) = true — that path would skip the admin token", path)
		}
	}

	// And the dashboard itself still is static, or the login page is behind
	// the login.
	for _, path := range []string{"/", "/index.html", "/assets/app.js", "/events", "/apiary"} {
		r := httptest.NewRequest(http.MethodGet, "http://example.test/", nil)
		r.URL.Path = path
		if !IsStatic(r) {
			t.Errorf("IsStatic(%q) = false — the dashboard would not load", path)
		}
	}
}
