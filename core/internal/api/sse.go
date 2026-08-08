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

	// Open the stream with a comment frame, before waiting on the bus.
	//
	// Flushing the header alone puts nothing in the response *body*, and a
	// proxy that pipes the upstream response — Vite's dev proxy in
	// web/vite.config.js, and nginx, and every other one — does not forward the
	// header block until a body byte arrives. The dashboard's fetch() then
	// never resolves, so the badge reads "connecting…" against a Core that is
	// connected, until the first real event happens to arrive. On an idle Core
	// that is never. web/mock/server.js has always written this line; the Core
	// did not, which is why §5 Part A passed and Part B did not. KB-54.
	//
	// A comment frame is the SSE-defined way to say "nothing yet": the spec
	// requires clients to ignore it, and createSSEParser in web/src/api/client.js
	// drops it as a frame with no data lines.
	//
	// ponytail: opening frame only, no periodic keep-alive. Add a ticker if a
	// proxy with an idle read timeout is ever put in front of this.
	if _, err := fmt.Fprint(w, ": ok\n\n"); err != nil {
		return // client went away between the header and the first byte
	}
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
