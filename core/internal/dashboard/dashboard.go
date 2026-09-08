// Package dashboard serves the browser dashboard (web/) out of the Core binary.
//
// The built assets are committed, for the reason proto/gen is: a fresh checkout
// has to produce a working binary without npm. `npm run build` in web/ writes
// straight into dist/ here — vite's outDir points at it — so there is one copy
// and no step that copies it anywhere.
package dashboard

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// dist is the built dashboard. Rebuild with `npm run build` in web/.
//
//go:embed all:dist
var dist embed.FS

// Handler serves the dashboard, with an index.html fallback for any path that
// is not a file.
//
// The fallback is what makes a client-side route survive a refresh: the browser
// asks Core for /events, which is not a file, and gets the app rather than a
// 404. It deliberately does not apply to /api/ or /healthz — those are
// registered as their own patterns, and ServeMux prefers the more specific one.
func Handler() http.Handler {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		// Only reachable if the embed directive above stops matching, which is a
		// build-time fact, not a runtime one.
		panic("dashboard: embedded dist is unreadable: " + err.Error())
	}
	files := http.FileServer(http.FS(sub))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := fs.Stat(sub, strings.TrimPrefix(r.URL.Path, "/")); err != nil {
			r = r.Clone(r.Context())
			r.URL.Path = "/"
		}
		files.ServeHTTP(w, r)
	})
}

// IsStatic reports whether a request is for the dashboard rather than the API.
//
// It exists so main.go can exempt exactly these paths from the admin token, and
// it is phrased as "not the API" rather than as a list of asset paths because
// that is the same question Handler answers: everything the mux does not route
// to an /api/ or /healthz pattern falls through to the file server. Two
// different answers to one question is how a route ends up unauthenticated by
// accident.
//
// The assets carry no secret — the dashboard asks the operator for the token
// and holds it in memory — and a login page behind a login is not a login page.
//
// The path is cleaned first, and that is not tidiness. r.URL.Path is whatever
// the client sent: "//api/v1/secrets" does not start with "/api/", and neither
// does "/x/../api/v1/secrets", so both used to answer "static" — exempt from
// the admin token. Nothing is disclosed today only because http.ServeMux
// answers a 307 to the clean path or falls through to the file server, which
// makes this guard's correctness a property of a component it does not own. A
// reverse proxy that rewrites, a second mux, or a change to the GET / fallback
// would turn it into an unauthenticated admin route.
func IsStatic(r *http.Request) bool {
	p := path.Clean("/" + strings.TrimLeft(r.URL.Path, "/"))
	return !strings.HasPrefix(p, "/api/") && p != "/healthz"
}
