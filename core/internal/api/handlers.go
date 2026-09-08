package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

func (s *Server) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		s.logger.Error("api: failed to encode response", "error", err)
	}
}

func (s *Server) writeError(w http.ResponseWriter, status int, msg string) {
	s.writeJSON(w, status, map[string]string{"error": msg})
}

// handleHealthz is GET /healthz — a plain liveness check, no
// dependencies queried. Once pgstore is wired in, this is the natural
// place to add a real readiness check (e.g. a DB ping) alongside it.
func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]any{
		"status":     "ok",
		"uptime_sec": int(time.Since(s.startedAt).Seconds()),
	})
}

// handleListModules is GET /api/v1/modules.
func (s *Server) handleListModules(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, s.modules.List())
}

// defaultEventLimit is what GET /api/v1/events answers with when nothing asks
// for a number, and maxEventLimit is the most it will answer with at all.
//
// The ceiling exists because there was none: pgstore applies LIMIT only when
// the value is > 0, so ?limit=1000000000 loaded the entire events table into
// memory and JSON-encoded it. The route is admin-authenticated, so that is
// self-inflicted rather than anonymous — but handleListRuns already bounds
// itself and this bounded nothing, and "an operator can take their own Core
// down with a URL" is not a property worth keeping.
//
// A larger number is clamped rather than refused: the caller asked for "as much
// as you have", and answering with as much as is sane is more useful than a 400
// about a limit they did not know existed.
const (
	defaultEventLimit = 100
	maxEventLimit     = 1000
)

// handleListEvents is GET /api/v1/events?limit=N (default 100, capped at 1000).
func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request) {
	limit := defaultEventLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = min(n, maxEventLimit)
		}
	}

	events, err := s.st.ListEvents(r.Context(), limit)
	if err != nil {
		s.logger.Error("api: failed to list events", "error", err)
		s.writeError(w, http.StatusInternalServerError, "failed to list events")
		return
	}
	s.writeJSON(w, http.StatusOK, events)
}
