package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"nexuscore/core/internal/enginekit"
	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
)

// decodeErrorMessage turns a json.Decoder failure into something that says
// what actually went wrong.
//
// A body over the MaxBytesReader limit fails Decode like any other malformed
// input, so every oversized request used to come back as "invalid JSON body"
// — sending the caller to check their quoting when the problem was the size.
// The two are different mistakes and deserve different messages.
func decodeErrorMessage(err error, want string) string {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return fmt.Sprintf("request body is too large: the limit is %d bytes", tooLarge.Limit)
	}
	return "invalid JSON body: " + want
}

// admin.go holds the routes that control the Core rather than just
// observe it: starting and stopping modules, reading and writing secrets,
// and reporting effective config. Every route here is registered in
// server.go and served behind the bearer-token middleware wired on in
// main.go (see core/internal/auth) — nothing in this file authenticates
// on its own.

// maxSecretBodyBytes caps a PUT /api/v1/secrets/{key} body. A credential
// is small; this is generous headroom that still refuses a request trying
// to stream something huge into the secrets backend.
const maxSecretBodyBytes = 64 << 10 // 64 KiB

// handleStartModule is POST /api/v1/modules/{name}/start.
//
// It passes the server's process-lifetime context, **not** the request's.
// Module.Start's ctx bounds starting up, and an in-process module that derives
// long-running work from it dies the instant the HTTP response is written —
// which is what echomodule did, reporting "running" and echoing nothing.
// Out-of-process modules were immune because they build their own context;
// that made this look like an echomodule bug rather than a route bug for a
// long time. docs/KNOWN_BUGS.md KB-13.
func (s *Server) handleStartModule(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		s.writeError(w, http.StatusNotFound, "missing module name")
		return
	}
	if err := s.modules.Start(s.baseCtx, name); err != nil {
		// Already running is a refusal, not a breakage: the request was
		// understood and declined, and answering 500 sent operators looking
		// for a fault that was not there.
		if errors.Is(err, module.ErrAlreadyRunning) {
			s.writeError(w, http.StatusConflict, err.Error())
			return
		}
		s.logger.Error("api: failed to start module", "error", err, "module", name)
		s.writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.publishLifecycle(r.Context(), name, module.StatusRunning)
	s.writeJSON(w, http.StatusOK, map[string]string{
		"name":   name,
		"status": string(module.StatusRunning),
	})
}

// handleStopModule is POST /api/v1/modules/{name}/stop.
func (s *Server) handleStopModule(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		s.writeError(w, http.StatusNotFound, "missing module name")
		return
	}
	if err := s.modules.Stop(r.Context(), name); err != nil {
		// Still starting is a refusal, not a breakage — handleStartModule's
		// argument for ErrAlreadyRunning, applied to the other half of the pair.
		if errors.Is(err, module.ErrStillStarting) {
			s.writeError(w, http.StatusConflict, err.Error())
			return
		}
		s.logger.Error("api: failed to stop module", "error", err, "module", name)
		s.writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.publishLifecycle(r.Context(), name, module.StatusStopped)
	s.writeJSON(w, http.StatusOK, map[string]string{
		"name":   name,
		"status": string(module.StatusStopped),
	})
}

// lifecycleTopic names the event a successful start or stop publishes.
//
// The prefix is "core.", not "module.". A module id becomes the topic prefix
// "module.<id>." (see module.ValidName), and that namespace belongs to the
// module: modules/ping publishes its own "module.ping.started" over
// CoreService.PublishEvent, with a comment saying the topic must be in its own
// namespace. If Core published there too, one start of ping would produce two
// events on the same topic from different sources, and no subscriber could tell
// "the operator started this" from "the module says it is up". They are
// different facts and they get different topics.
//
// Module ids cannot contain a dot, so no module can ever own "core.*".
// docs/KNOWN_BUGS.md KB-43.
func lifecycleTopic(status module.Status) string {
	if status == module.StatusRunning {
		return "core.module.started"
	}
	return "core.module.stopped"
}

// publishLifecycle records an operator's start or stop on the bus and in the
// store.
//
// It runs only after the action succeeded, so the event is a record of
// something that happened rather than of something that was attempted, and a
// refused start (KB-4) publishes nothing.
//
// A failure to record is logged and not returned: the module really did start
// or stop, and answering 500 to a request that succeeded would be a worse lie
// than a missing audit row. This is the same trade webhooks.go declines to
// make, and for the opposite reason — there the event *is* the request.
func (s *Server) publishLifecycle(ctx context.Context, name string, status module.Status) {
	evt := eventbus.Event{
		ID:        enginekit.NewEventID(),
		Topic:     lifecycleTopic(status),
		Source:    "core",
		Payload:   []byte(fmt.Sprintf(`{"module":%q,"status":%q}`, name, status)),
		CreatedAt: time.Now().UTC(),
	}
	if err := s.st.SaveEvent(ctx, evt); err != nil {
		s.logger.Error("api: failed to record module lifecycle event",
			"error", err, "module", name, "topic", evt.Topic)
	}
	s.bus.Publish(ctx, evt)
}

// handleListSecrets is GET /api/v1/secrets. It returns key *names* only —
// never a stored value, under any field name, under any condition — so
// the response is safe to hand to an admin UI that lists which
// credentials are set without revealing them.
func (s *Server) handleListSecrets(w http.ResponseWriter, r *http.Request) {
	names, err := s.secrets.List(r.Context())
	if err != nil {
		s.logger.Error("api: failed to list secrets", "error", err)
		s.writeError(w, http.StatusInternalServerError, "failed to list secrets")
		return
	}
	if names == nil {
		names = []string{} // serialize as [] rather than null
	}
	s.writeJSON(w, http.StatusOK, names)
}

// handlePutSecret is PUT /api/v1/secrets/{key} with body {"value":"..."}.
func (s *Server) handlePutSecret(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if key == "" {
		s.writeError(w, http.StatusBadRequest, "missing secret key")
		return
	}

	var body struct {
		Value string `json:"value"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSecretBodyBytes))
	if err := dec.Decode(&body); err != nil {
		s.writeError(w, http.StatusBadRequest, decodeErrorMessage(err, `expected {"value":"..."}`))
		return
	}
	if body.Value == "" {
		s.writeError(w, http.StatusBadRequest, "value is required and must be non-empty")
		return
	}

	// Note the deliberate absence of the value from every log line below:
	// the key name is safe to log, the value never is.
	if err := s.secrets.Set(r.Context(), key, body.Value); err != nil {
		s.logger.Error("api: failed to store secret", "error", err, "key", key)
		s.writeError(w, http.StatusInternalServerError, "failed to store secret")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleDeleteSecret is DELETE /api/v1/secrets/{key}. Deleting a key that
// isn't set is not an error (see secrets.Store.Delete), so this returns
// 204 whether or not the key existed.
func (s *Server) handleDeleteSecret(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if key == "" {
		s.writeError(w, http.StatusBadRequest, "missing secret key")
		return
	}
	if err := s.secrets.Delete(r.Context(), key); err != nil {
		s.logger.Error("api: failed to delete secret", "error", err, "key", key)
		s.writeError(w, http.StatusInternalServerError, "failed to delete secret")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleGetConfig is GET /api/v1/config. It reports how the running Core
// is configured — never a secret value — so an admin client can show the
// operator what's active without them having to read the process
// environment.
func (s *Server) handleGetConfig(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]string{
		"listen_addr":     s.listenAddr,
		"cors_origins":    s.corsOrigins,
		"database":        s.database,
		"secrets_backend": s.secretsBackend,
	})
}
