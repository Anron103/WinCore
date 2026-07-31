package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"nexuscore/core/internal/workflows"
)

// workflows.go is the admin surface for the workflow engine, and it exists for
// the reason rules.go does — stated in docs/KNOWN_BUGS.md KB-1 and proven by
// the fact that the rule engine shipped without one and had to be retrofitted.
// An engine whose configuration can only be written with an INSERT is an engine
// no memstore deployment can ever use and no operator can inspect. Everything
// deploy/migrations/0007_workflows.sql lets you write by hand is writable here,
// so the path is result → database → CRUD rather than result → database → psql.
//
// The runs half is deliberately **read-only**. A run is a record of something
// that happened; a POST that could create one would let a caller assert that a
// workflow ran when it did not, and a PUT that could edit one would let it
// rewrite what happened. The engine is the only writer, which is what makes the
// table worth reading. Deleting is not offered either: memstore's cap and, for
// pgstore, an operator's own retention policy are the answer to growth — the
// same position tasks takes.
//
// Every route here is behind the admin bearer token, wrapped in main.go with
// the rest. A workflow step publishes onto a module's inbound "*_request"
// topic, so writing one is at least as privileged as writing a rule.

// maxWorkflowBodyBytes caps a workflow body. It is larger than
// maxRuleBodyBytes because a workflow carries a list of steps rather than one
// action — 32 steps of short strings, with headroom — and still small enough to
// refuse a request trying to stream something large into the store.
const maxWorkflowBodyBytes = 256 << 10 // 256 KiB

// defaultRunLimit is how many runs GET /api/v1/workflows/runs returns without a
// ?limit=. Runs are history and the recent end is what anybody is asking about;
// an unbounded default would serve a year of them to a dashboard that wanted
// ten. A caller that genuinely wants everything passes ?limit=0.
const defaultRunLimit = 100

// workflowRequest is the writable half of workflows.Workflow. Ids and
// timestamps are the store's to assign, so they are not accepted from a caller
// — a caller-chosen id is how you get two workflows that disagree about which
// one they are, which is rules.go's argument verbatim.
type workflowRequest struct {
	Name          string           `json:"name"`
	Trigger       string           `json:"trigger"`
	TriggerField  string           `json:"trigger_field"`
	TriggerEquals string           `json:"trigger_equals"`
	Steps         []workflows.Step `json:"steps"`
	Enabled       *bool            `json:"enabled"`
}

// toWorkflow converts a request body into a Workflow. Enabled defaults to true,
// matching ruleRequest.toRule: a workflow someone just created and cannot see
// working is a worse default than one that starts working immediately, and
// disabling is one PUT away.
func (wr workflowRequest) toWorkflow() workflows.Workflow {
	enabled := true
	if wr.Enabled != nil {
		enabled = *wr.Enabled
	}
	return workflows.Workflow{
		Name:          wr.Name,
		Trigger:       wr.Trigger,
		TriggerField:  wr.TriggerField,
		TriggerEquals: wr.TriggerEquals,
		Steps:         wr.Steps,
		Enabled:       enabled,
	}
}

// workflowsUnavailable answers every workflow route when the engine is off,
// saying how to turn it on. A 503 with an instruction beats a 404 that reads
// like the route was never built.
func (s *Server) workflowsUnavailable(w http.ResponseWriter) bool {
	if s.workflowStore != nil {
		return false
	}
	s.writeError(w, http.StatusServiceUnavailable,
		"the workflow engine is not enabled: start Core with NEXUSCORE_WORKFLOWS_ENABLED=true "+
			"(and, with NEXUSCORE_DATABASE_URL set, apply deploy/migrations/0007_workflows.sql)")
	return true
}

// handleListWorkflows is GET /api/v1/workflows. Disabled workflows are included
// — an admin surface that hid them would give you no way to switch one back on.
func (s *Server) handleListWorkflows(w http.ResponseWriter, r *http.Request) {
	if s.workflowsUnavailable(w) {
		return
	}
	got, err := s.workflowStore.ListWorkflows(r.Context())
	if err != nil {
		s.logger.Error("api: failed to list workflows", "error", err)
		s.writeError(w, http.StatusInternalServerError, "failed to list workflows")
		return
	}
	if got == nil {
		got = []workflows.Workflow{} // serialize as [] rather than null
	}
	s.writeJSON(w, http.StatusOK, got)
}

// handleGetWorkflow is GET /api/v1/workflows/{id}.
//
// Rules have no single-item route; workflows do, because a workflow is the
// first admin resource big enough that "show me this one" is a different
// request from "show me all of them" — a list of thirty workflows with their
// steps is a lot of JSON to read to find one.
func (s *Server) handleGetWorkflow(w http.ResponseWriter, r *http.Request) {
	if s.workflowsUnavailable(w) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		s.writeError(w, http.StatusBadRequest, "missing workflow id")
		return
	}
	got, err := s.workflowStore.GetWorkflow(r.Context(), id)
	if errors.Is(err, workflows.ErrNotFound) {
		s.writeError(w, http.StatusNotFound, "no workflow with that id")
		return
	}
	if err != nil {
		s.logger.Error("api: failed to get workflow", "error", err, "workflow", id)
		s.writeError(w, http.StatusInternalServerError, "failed to get workflow")
		return
	}
	s.writeJSON(w, http.StatusOK, got)
}

// handleCreateWorkflow is POST /api/v1/workflows.
func (s *Server) handleCreateWorkflow(w http.ResponseWriter, r *http.Request) {
	if s.workflowsUnavailable(w) {
		return
	}
	body, ok := s.decodeWorkflow(w, r)
	if !ok {
		return
	}

	created, err := s.workflowStore.CreateWorkflow(r.Context(), body.toWorkflow())
	if err != nil {
		// Quoted verbatim, as rules.go does: Workflow.Validate's messages name
		// the step, say what is wrong and show the topic the step would have
		// published on. Restating them here would be a second copy to keep in
		// step with the first.
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.reloadWorkflows(r)
	s.writeJSON(w, http.StatusCreated, created)
}

// handleUpdateWorkflow is PUT /api/v1/workflows/{id}.
//
// Editing a workflow does not touch a run already executing: the engine holds
// the definition it started with. That is worth knowing before you fix a broken
// step and wonder why the run in flight still failed.
func (s *Server) handleUpdateWorkflow(w http.ResponseWriter, r *http.Request) {
	if s.workflowsUnavailable(w) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		s.writeError(w, http.StatusBadRequest, "missing workflow id")
		return
	}
	body, ok := s.decodeWorkflow(w, r)
	if !ok {
		return
	}

	wf := body.toWorkflow()
	wf.ID = id
	updated, err := s.workflowStore.UpdateWorkflow(r.Context(), wf)
	if errors.Is(err, workflows.ErrNotFound) {
		s.writeError(w, http.StatusNotFound, "no workflow with that id")
		return
	}
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.reloadWorkflows(r)
	s.writeJSON(w, http.StatusOK, updated)
}

// handleDeleteWorkflow is DELETE /api/v1/workflows/{id}. Deleting one that is
// not there is a success, matching DELETE /api/v1/rules/{id} and DELETE
// /api/v1/secrets/{key}.
//
// The workflow's runs are left in place. A run is a record of something that
// happened, and deleting the configuration does not un-happen it — so the run
// history outlives the workflow, and GET /api/v1/workflows/runs?workflow_id=
// still finds it by id.
func (s *Server) handleDeleteWorkflow(w http.ResponseWriter, r *http.Request) {
	if s.workflowsUnavailable(w) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		s.writeError(w, http.StatusBadRequest, "missing workflow id")
		return
	}
	if err := s.workflowStore.DeleteWorkflow(r.Context(), id); err != nil {
		s.logger.Error("api: failed to delete workflow", "error", err, "workflow", id)
		s.writeError(w, http.StatusInternalServerError, "failed to delete workflow")
		return
	}
	s.reloadWorkflows(r)
	w.WriteHeader(http.StatusNoContent)
}

// handleListRuns is GET /api/v1/workflows/runs, optionally narrowed by
// ?workflow_id=, ?status= and ?limit=.
//
// This is the route that makes plan N step 5 mean something to a person. A run
// abandoned by a restart is a row saying "failed on step 3 of 5, because the
// Core restarted", and without a way to read it the guarantee is that the
// information exists somewhere in a database nobody queries.
func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	if s.workflowsUnavailable(w) {
		return
	}

	f := workflows.RunFilter{
		WorkflowID: r.URL.Query().Get("workflow_id"),
		Limit:      defaultRunLimit,
	}
	if raw := r.URL.Query().Get("status"); raw != "" {
		status := workflows.RunStatus(raw)
		if !status.Valid() {
			s.writeError(w, http.StatusBadRequest,
				"unknown status "+strconv.Quote(raw)+" (want running, done or failed)")
			return
		}
		f.Status = status
	}
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			s.writeError(w, http.StatusBadRequest,
				"limit must be a non-negative integer (0 means no limit)")
			return
		}
		f.Limit = n
	}

	got, err := s.workflowStore.ListRuns(r.Context(), f)
	if err != nil {
		s.logger.Error("api: failed to list workflow runs", "error", err)
		s.writeError(w, http.StatusInternalServerError, "failed to list workflow runs")
		return
	}
	if got == nil {
		got = []workflows.Run{} // serialize as [] rather than null
	}
	s.writeJSON(w, http.StatusOK, got)
}

// handleGetRun is GET /api/v1/workflows/runs/{id}.
func (s *Server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	if s.workflowsUnavailable(w) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		s.writeError(w, http.StatusBadRequest, "missing run id")
		return
	}
	got, err := s.workflowStore.GetRun(r.Context(), id)
	if errors.Is(err, workflows.ErrNotFound) {
		s.writeError(w, http.StatusNotFound, "no run with that id")
		return
	}
	if err != nil {
		s.logger.Error("api: failed to get workflow run", "error", err, "run", id)
		s.writeError(w, http.StatusInternalServerError, "failed to get workflow run")
		return
	}
	s.writeJSON(w, http.StatusOK, got)
}

// handleWorkflowsStats is GET /api/v1/workflows/stats — how many runs the
// engine has started, completed, failed and refused, and the concurrency limit
// in force.
//
// It is /api/v1/rules/budget's counterpart and exists for the same reason: a
// limit nobody can see is indistinguishable from a broken workflow. "Why did my
// workflow not run" should be answerable without reading the log, and Refused
// is the number that answers it.
func (s *Server) handleWorkflowsStats(w http.ResponseWriter, r *http.Request) {
	if s.workflowsUnavailable(w) {
		return
	}
	if s.workflowEngine == nil {
		s.writeError(w, http.StatusServiceUnavailable, "the workflow engine is not running")
		return
	}
	s.writeJSON(w, http.StatusOK, s.workflowEngine.Stats())
}

func (s *Server) decodeWorkflow(w http.ResponseWriter, r *http.Request) (workflowRequest, bool) {
	var body workflowRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxWorkflowBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		s.writeError(w, http.StatusBadRequest, decodeErrorMessage(err,
			`expected {"trigger":"...","steps":[{"module_id":"...","action":"..."}]}`))
		return workflowRequest{}, false
	}
	return body, true
}

// reloadWorkflows tells the engine to re-read the workflow set after a write —
// the mechanism the engine was built around, so a change takes effect at a
// known moment rather than within a polling window.
//
// A reload failure is logged, not returned, for rules.go's reason: the write
// succeeded and is durable, so answering with an error would tell the caller
// their workflow was not saved when it was. The set catches up on the next
// successful reload, the next poll, or a restart.
func (s *Server) reloadWorkflows(r *http.Request) {
	if s.workflowEngine == nil {
		return
	}
	if err := s.workflowEngine.Reload(r.Context()); err != nil {
		s.logger.Error("api: workflow saved but the engine could not reload; "+
			"it will pick the change up on the next reload or restart", "error", err)
	}
}
