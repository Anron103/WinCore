package api

import "net/http"

// bus.go is GET /api/v1/bus: what the event bus is doing right now.
//
// It exists because the bus's central trade-off is invisible from outside the
// process. The bus **drops rather than blocks** when a subscriber's buffer is
// full — deliberately, so one slow subscriber cannot stall a webhook handler
// (docs/ARCHITECTURE.md §4) — and until KB-8 that drop was silent. KB-8 made it
// observable *in-process*: a counter per subscription, a total, and a log line
// on the first drop. What it left was that nothing exposed any of it over HTTP,
// so "is this Core losing events" could only be answered by reading the log of
// a machine you might not be on.
//
// It is the same question `GET /api/v1/rules/budget` answers for the rule
// engine, and `GET /api/v1/scenarios/stats` for the scenario engine: why did
// something not happen, answerable without a log.
//
// Read-only, and behind the admin token like everything else — a subscription
// pattern says which topics a deployment cares about, which is more than a
// stranger needs to know.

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
