package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"nexuscore/core/internal/rules"
)

// rules.go is the admin surface for the rule engine: the thing that turns "a
// rule can publish into a module's namespace" into "an operator can make it
// do so". Without these routes the engine works and is unreachable — the only
// way to get a rule in front of a running Core was an INSERT, which also meant
// a memstore deployment could never have one. docs/KNOWN_BUGS.md KB-1.
//
// Every route here is behind the admin bearer token, wrapped in main.go with
// the rest. That is not incidental: a rule is the one piece of configuration
// that can cause Core to publish anything, anywhere, so writing one is at
// least as privileged as starting a module or reading a secret.

// maxRuleBodyBytes caps a rule body. A rule is a handful of short strings;
// this is generous headroom that still refuses a request trying to stream
// something large into the store.
const maxRuleBodyBytes = 64 << 10 // 64 KiB

// ruleRequest is the writable half of rules.Rule. Ids and timestamps are the
// store's to assign, so they are not accepted from a caller — a caller-chosen
// id is how you get two rules that disagree about which one they are.
type ruleRequest struct {
	Name    string       `json:"name"`
	Topic   string       `json:"topic"`
	Field   string       `json:"field"`
	Equals  string       `json:"equals"`
	Action  rules.Action `json:"action"`
	Enabled *bool        `json:"enabled"`
}

// toRule converts a request body into a Rule. Enabled defaults to true: a rule
// someone just created and cannot see working is a worse default than one that
// starts working immediately, and disabling is one PUT away.
func (rr ruleRequest) toRule() rules.Rule {
	enabled := true
	if rr.Enabled != nil {
		enabled = *rr.Enabled
	}
	return rules.Rule{
		Name:    rr.Name,
		Topic:   rr.Topic,
		Field:   rr.Field,
		Equals:  rr.Equals,
		Action:  rr.Action,
		Enabled: enabled,
	}
}

// rulesUnavailable answers every rules route when the engine is off, saying
// how to turn it on. A 503 with an instruction beats a 404 that reads like the
// route was never built.
func (s *Server) rulesUnavailable(w http.ResponseWriter) bool {
	if s.ruleStore != nil {
		return false
	}
	s.writeError(w, http.StatusServiceUnavailable,
		"the rule engine is not enabled: start Core with NEXUSCORE_RULES_ENABLED=true "+
			"(and, with NEXUSCORE_DATABASE_URL set, apply deploy/migrations/0003_rules.sql)")
	return true
}

// handleListRules is GET /api/v1/rules. Disabled rules are included — an admin
// surface that hid them would give you no way to switch one back on.
func (s *Server) handleListRules(w http.ResponseWriter, r *http.Request) {
	if s.rulesUnavailable(w) {
		return
	}
	got, err := s.ruleStore.ListRules(r.Context())
	if err != nil {
		s.logger.Error("api: failed to list rules", "error", err)
		s.writeError(w, http.StatusInternalServerError, "failed to list rules")
		return
	}
	if got == nil {
		got = []rules.Rule{} // serialize as [] rather than null
	}
	s.writeJSON(w, http.StatusOK, got)
}

// handleCreateRule is POST /api/v1/rules.
func (s *Server) handleCreateRule(w http.ResponseWriter, r *http.Request) {
	if s.rulesUnavailable(w) {
		return
	}
	body, ok := s.decodeRule(w, r)
	if !ok {
		return
	}

	created, err := s.ruleStore.CreateRule(r.Context(), body.toRule())
	if err != nil {
		// Validation failures are the caller's fault and are worth quoting
		// verbatim: rules.Rule.Validate's messages name the field and say what
		// is wrong, and restating them here would be a second copy to keep in
		// step with the first.
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.reloadRules(r)
	s.writeJSON(w, http.StatusCreated, created)
}

// handleUpdateRule is PUT /api/v1/rules/{id}.
func (s *Server) handleUpdateRule(w http.ResponseWriter, r *http.Request) {
	if s.rulesUnavailable(w) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		s.writeError(w, http.StatusBadRequest, "missing rule id")
		return
	}
	body, ok := s.decodeRule(w, r)
	if !ok {
		return
	}

	rule := body.toRule()
	rule.ID = id
	updated, err := s.ruleStore.UpdateRule(r.Context(), rule)
	if errors.Is(err, rules.ErrNotFound) {
		s.writeError(w, http.StatusNotFound, "no rule with that id")
		return
	}
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.reloadRules(r)
	s.writeJSON(w, http.StatusOK, updated)
}

// handleDeleteRule is DELETE /api/v1/rules/{id}. Deleting a rule that is not
// there is a success, matching DELETE /api/v1/secrets/{key}.
func (s *Server) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	if s.rulesUnavailable(w) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		s.writeError(w, http.StatusBadRequest, "missing rule id")
		return
	}
	if err := s.ruleStore.DeleteRule(r.Context(), id); err != nil {
		s.logger.Error("api: failed to delete rule", "error", err, "rule", id)
		s.writeError(w, http.StatusInternalServerError, "failed to delete rule")
		return
	}
	s.reloadRules(r)
	w.WriteHeader(http.StatusNoContent)
}

// handleRulesBudget is GET /api/v1/rules/budget — how many actions the engine
// has taken, how many it refused, and the limits in force.
//
// This route exists because a rate limit nobody can see is indistinguishable
// from a broken rule. "My rule stopped firing" should be answerable without
// reading the log.
func (s *Server) handleRulesBudget(w http.ResponseWriter, r *http.Request) {
	if s.rulesUnavailable(w) {
		return
	}
	if s.ruleEngine == nil {
		s.writeError(w, http.StatusServiceUnavailable, "the rule engine is not running")
		return
	}
	s.writeJSON(w, http.StatusOK, s.ruleEngine.Budget())
}

func (s *Server) decodeRule(w http.ResponseWriter, r *http.Request) (ruleRequest, bool) {
	var body ruleRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRuleBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		s.writeError(w, http.StatusBadRequest, decodeErrorMessage(err,
			`expected {"topic":"...","action":{"kind":"publish","topic":"..."}}`))
		return ruleRequest{}, false
	}
	return body, true
}

// reloadRules tells the engine to re-read the rule set after a write. This is
// the mechanism the engine was built around — an explicit call, so a rule
// change takes effect at a known moment rather than within a polling window.
//
// A reload failure is logged, not returned: the write succeeded and is
// durable, so answering with an error would tell the caller their rule was not
// saved when it was. The rule set catches up on the next successful reload,
// the next poll, or restart.
func (s *Server) reloadRules(r *http.Request) {
	if s.ruleEngine == nil {
		return
	}
	if err := s.ruleEngine.Reload(r.Context()); err != nil {
		s.logger.Error("api: rule saved but the engine could not reload; "+
			"it will pick the change up on the next reload or restart", "error", err)
	}
}
