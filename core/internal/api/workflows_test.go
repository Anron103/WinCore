package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store/memstore"
	"nexuscore/core/internal/workflows"
)

// TEST-01. Eight of the 31 registered routes are /api/v1/workflows*, and
// nothing exercised them: grepped repo-wide they were referenced only by
// api/workflows.go itself and by scripts/manual/restart_test.sh, which is a
// manual script. internal/workflows — the engine behind them — is at 89.4%, and
// workflowcheck exercises it hard. The engine is well tested; the only door
// onto it was not, and that asymmetry is what makes this the gap worth closing
// rather than a coverage number worth chasing.
//
// One route per test where the route has its own decision, grouped where the
// decision is shared.

func workflowServer(t *testing.T) (http.Handler, workflows.Store) {
	t.Helper()
	st := memstore.New()
	srv := New(eventbus.New(8), st, module.NewManager(module.Deps{}),
		secrets.Unavailable(errors.New("api test: no secrets")),
		Config{Workflows: st}, quietLogger())
	return srv.Handler(), st
}

// A server with no workflow store is a Core started without
// NEXUSCORE_WORKFLOWS_ENABLED.
func workflowsOffServer(t *testing.T) http.Handler {
	t.Helper()
	srv := New(eventbus.New(8), memstore.New(), module.NewManager(module.Deps{}),
		secrets.Unavailable(errors.New("api test: no secrets")),
		Config{}, quietLogger())
	return srv.Handler()
}

const oneStepWorkflow = `{
  "name": "notify-on-webhook",
  "trigger": "webhook.*",
  "steps": [{"module_id": "discord", "action": "send"}],
  "enabled": true
}`

func createWorkflow(t *testing.T, h http.Handler, body string) map[string]any {
	t.Helper()
	got, code := doJSON(h, http.MethodPost, "/api/v1/workflows", body)
	if code != http.StatusCreated {
		t.Fatalf("POST /api/v1/workflows = %d: %s", code, got)
	}
	var w map[string]any
	if err := json.Unmarshal([]byte(got), &w); err != nil {
		t.Fatalf("decode created workflow: %v — %s", err, got)
	}
	return w
}

// The write half: create, read back, list, update, delete, gone.
func TestWorkflowCRUDOverHTTP(t *testing.T) {
	h, _ := workflowServer(t)

	created := createWorkflow(t, h, oneStepWorkflow)
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("created workflow has no id: %+v", created)
	}

	body, code := doJSON(h, http.MethodGet, "/api/v1/workflows/"+id, "")
	if code != http.StatusOK || !strings.Contains(body, "notify-on-webhook") {
		t.Fatalf("GET one = %d: %s", code, body)
	}

	body, code = doJSON(h, http.MethodGet, "/api/v1/workflows", "")
	if code != http.StatusOK {
		t.Fatalf("GET list = %d: %s", code, body)
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatalf("decode list: %v — %s", err, body)
	}
	if len(list) != 1 {
		t.Fatalf("list returned %d workflows, want 1", len(list))
	}

	// Disabled workflows stay in the listing: an admin surface that hid them
	// would give nobody a way to switch one back on.
	body, code = doJSON(h, http.MethodPut, "/api/v1/workflows/"+id, `{
	  "name": "notify-on-webhook",
	  "trigger": "webhook.*",
	  "steps": [{"module_id": "discord", "action": "send"}],
	  "enabled": false
	}`)
	if code != http.StatusOK {
		t.Fatalf("PUT = %d: %s", code, body)
	}
	if !strings.Contains(body, `"enabled":false`) {
		t.Errorf("PUT did not disable the workflow: %s", body)
	}
	body, code = doJSON(h, http.MethodGet, "/api/v1/workflows", "")
	if code != http.StatusOK || !strings.Contains(body, "notify-on-webhook") {
		t.Fatalf("a disabled workflow left the listing: %d %s", code, body)
	}

	if body, code = doJSON(h, http.MethodDelete, "/api/v1/workflows/"+id, ""); code != http.StatusNoContent {
		t.Fatalf("DELETE = %d: %s", code, body)
	}
	if body, code = doJSON(h, http.MethodGet, "/api/v1/workflows/"+id, ""); code != http.StatusNotFound {
		t.Fatalf("GET after DELETE = %d, want 404: %s", code, body)
	}
}

// A body the engine would refuse must be refused here, with the engine's own
// message: Workflow.Validate names the step, says what is wrong, and shows the
// topic the step would have published on. A route that restated that would be a
// second copy to keep in step.
func TestWorkflowCreateRefusesABodyTheEngineWouldRefuse(t *testing.T) {
	h, _ := workflowServer(t)

	for _, tc := range []struct{ name, body, want string }{
		{"no trigger", `{"steps":[{"module_id":"discord","action":"send"}]}`, "trigger"},
		{"no steps", `{"trigger":"webhook.*","steps":[]}`, "step"},
		{"module id with a dot", `{"trigger":"webhook.*","steps":[{"module_id":"a.b","action":"send"}]}`, "a.b"},
		{"not json", `{`, "JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, code := doJSON(h, http.MethodPost, "/api/v1/workflows", tc.body)
			if code != http.StatusBadRequest {
				t.Fatalf("code = %d, want 400: %s", code, body)
			}
			if !strings.Contains(body, tc.want) {
				t.Errorf("error %q does not mention %q, so it does not say what to fix", body, tc.want)
			}
		})
	}
}

func TestWorkflowRoutesAnswer404ForAnUnknownID(t *testing.T) {
	h, _ := workflowServer(t)
	for _, path := range []string{"/api/v1/workflows/nope", "/api/v1/workflows/runs/nope"} {
		body, code := doJSON(h, http.MethodGet, path, "")
		if code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404: %s", path, code, body)
		}
	}
	// PUT is the one that could create-on-write by accident. It must not.
	body, code := doJSON(h, http.MethodPut, "/api/v1/workflows/nope", oneStepWorkflow)
	if code != http.StatusNotFound {
		t.Errorf("PUT to an unknown id = %d, want 404: %s", code, body)
	}
}

// Runs are read-only over HTTP: the engine is the only thing that may say a run
// happened. These two routes are the read side of that.
func TestRunRoutesAreReadableAndFilterable(t *testing.T) {
	h, st := workflowServer(t)
	created := createWorkflow(t, h, oneStepWorkflow)
	id := created["id"].(string)

	run, err := st.CreateRun(context.Background(), workflows.Run{WorkflowID: id, Status: workflows.RunRunning})
	if err != nil {
		t.Fatalf("seed a run: %v", err)
	}

	body, code := doJSON(h, http.MethodGet, "/api/v1/workflows/runs", "")
	if code != http.StatusOK || !strings.Contains(body, run.ID) {
		t.Fatalf("GET runs = %d: %s", code, body)
	}

	body, code = doJSON(h, http.MethodGet, "/api/v1/workflows/runs/"+run.ID, "")
	if code != http.StatusOK || !strings.Contains(body, id) {
		t.Fatalf("GET one run = %d: %s", code, body)
	}

	// The filters, including the two that are refused rather than ignored — a
	// typo in ?status= that returned "no runs" would read as "nothing ran".
	if body, code = doJSON(h, http.MethodGet, "/api/v1/workflows/runs?status=running", ""); !strings.Contains(body, run.ID) {
		t.Errorf("?status=running dropped the running run: %d %s", code, body)
	}
	if body, code = doJSON(h, http.MethodGet, "/api/v1/workflows/runs?status=done", ""); strings.Contains(body, run.ID) {
		t.Errorf("?status=done returned a running run: %d %s", code, body)
	}
	for _, q := range []string{"?status=nonsense", "?limit=-1", "?limit=abc"} {
		if body, code = doJSON(h, http.MethodGet, "/api/v1/workflows/runs"+q, ""); code != http.StatusBadRequest {
			t.Errorf("GET runs%s = %d, want 400: %s", q, code, body)
		}
	}
	// Runs are history and this route is read-only.
	if _, code = doJSON(h, http.MethodPost, "/api/v1/workflows/runs", `{}`); code == http.StatusCreated {
		t.Error("POST to the runs route created something")
	}
}

// stats answers "why did my workflow not run" without a log — but only with an
// engine, since it reports what the engine has done.
func TestWorkflowStatsNeedsAnEngine(t *testing.T) {
	h, _ := workflowServer(t) // a store but no engine
	body, code := doJSON(h, http.MethodGet, "/api/v1/workflows/stats", "")
	if code != http.StatusServiceUnavailable {
		t.Fatalf("stats without an engine = %d, want 503: %s", code, body)
	}
	if !strings.Contains(body, "not running") {
		t.Errorf("the 503 does not say why: %s", body)
	}
}

// With the engine off entirely, every route says how to turn it on. A 404 would
// read as "this was never built".
func TestEveryWorkflowRouteSaysHowToEnableTheEngine(t *testing.T) {
	h := workflowsOffServer(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/workflows"},
		{http.MethodPost, "/api/v1/workflows"},
		{http.MethodGet, "/api/v1/workflows/stats"},
		{http.MethodGet, "/api/v1/workflows/runs"},
		{http.MethodGet, "/api/v1/workflows/runs/abc"},
		{http.MethodGet, "/api/v1/workflows/abc"},
		{http.MethodPut, "/api/v1/workflows/abc"},
		{http.MethodDelete, "/api/v1/workflows/abc"},
	} {
		body, code := doJSON(h, tc.method, tc.path, "")
		if code != http.StatusServiceUnavailable {
			t.Errorf("%s %s = %d, want 503: %s", tc.method, tc.path, code, body)
			continue
		}
		if !strings.Contains(body, "NEXUSCORE_WORKFLOWS_ENABLED") {
			t.Errorf("%s %s does not name the setting that turns it on: %s", tc.method, tc.path, body)
		}
	}
}
