package api

import (
	"encoding/json"
	"fmt"
	"net/http"

	"nexuscore/core/internal/eventbus"
)

// handleEventStream is GET /api/v1/events/stream — a Server-Sent Events
// stream of every event published on the bus from the moment the client
// connects onward. It does not replay history: pair it with GET
// /api/v1/events (which does have history) the way the web dashboard
// does — fetch once, then stream.
func (s *Server) handleEventStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	// Register before writing the header, so a shutdown that starts right now
	// ends this stream rather than waiting on it.
	shutdown, release := s.registerStream()
	defer release()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	sub := s.bus.Subscribe("*")
	defer s.bus.Unsubscribe(sub)

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-shutdown:
			// Core is shutting down. Returning here lets the connection
			// close, which is what http.Server.Shutdown is waiting for.
			return
		case evt, ok := <-sub.C():
			if !ok {
				return
			}
			if err := writeSSE(w, evt); err != nil {
				return // client almost certainly disconnected
			}
			flusher.Flush()
		}
	}
}

func writeSSE(w http.ResponseWriter, evt eventbus.Event) error {
	data, err := json.Marshal(evt)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "id: %s\ndata: %s\n\n", evt.ID, data)
	return err
}
