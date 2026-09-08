package api

import "net/http"

// bus.go is GET /api/v1/bus: what the event bus is doing right now.
//
// The bus drops rather than blocks when a subscriber's buffer is full
// (docs/ARCHITECTURE.md §4), and KB-8 made that countable in-process but not
// readable from anywhere else. This is the same door rules/budget and
// scenarios/stats are: why did something not happen, answerable without
// reading the log of a machine you may not be on. Read-only, admin token.

// busResponse is what GET /api/v1/bus returns.
//
// Dropped is the process total and Subscribers is the per-subscription
// breakdown, because the two answer different questions: "are we losing
// anything" and "who is behind". A subscriber whose Buffered is near Capacity
// is the one about to start dropping, which is the number worth watching before
// Dropped moves at all.
type busResponse struct {
	// Dropped is every delivery this Bus has failed to make, for the life of
	// the process. It is a lower bound on events that did not arrive: a drop
	// that happened before a subscriber existed is nobody's.
	Dropped uint64 `json:"dropped"`

	// Subscribers is one entry per live subscription, sorted by pattern.
	Subscribers []busSubscriber `json:"subscribers"`
}

type busSubscriber struct {
	Pattern  string `json:"pattern"`
	Buffered int    `json:"buffered"`
	Capacity int    `json:"capacity"`
	Dropped  uint64 `json:"dropped"`
}

// handleBusStats is GET /api/v1/bus.
func (s *Server) handleBusStats(w http.ResponseWriter, r *http.Request) {
	stats := s.bus.Stats()
	subs := make([]busSubscriber, 0, len(stats))
	for _, st := range stats {
		subs = append(subs, busSubscriber{
			Pattern:  st.Pattern,
			Buffered: st.Buffered,
			Capacity: st.Capacity,
			Dropped:  st.Dropped,
		})
	}
	s.writeJSON(w, http.StatusOK, busResponse{Dropped: s.bus.Dropped(), Subscribers: subs})
}
