package pgstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"nexuscore/core/internal/workflows"
)

// TestPgstoreWorkflowsRoundTrip exercises workflows and their runs against a
// real PostgreSQL. Skipped unless NEXUSCORE_DATABASE_URL is set, like every
// other test in this file; point it at a database with
// deploy/migrations/0007_workflows.sql applied (the autotest.sh "postgres" path
// does exactly this).
func TestPgstoreWorkflowsRoundTrip(t *testing.T) {
	dsn := os.Getenv("NEXUSCORE_DATABASE_URL")
	if dsn == "" {
		t.Skip("NEXUSCORE_DATABASE_URL not set — skipping pgstore workflows integration test")
	}

	ctx := context.Background()
	s, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	tag := fmt.Sprintf("pgwf-%d", time.Now().UnixNano())

	created, err := s.CreateWorkflow(ctx, workflows.Workflow{
		Name:          tag,
		Trigger:       "webhook.*",
		TriggerField:  "action",
		TriggerEquals: "opened",
		Steps: []workflows.Step{
			{
				Name:               "ask the model",
				ModuleID:           "ai",
				Action:             "completion",
				ResultTopic:        "module.ai.completion_result",
				ResultField:        "ok",
				ResultFailureValue: "false",
				Timeout:            5 * time.Second,
			},
			{Name: "write the note", ModuleID: "obsidian", Action: "write", Condition: workflows.OnSuccess},
		},
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}
	if created.ID == "" || created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("expected DB-assigned id/timestamps, got %+v", created)
	}

	// The steps column is JSONB, so this is the round trip that matters: every
	// field of every step has to survive the encode/decode, including the ones
	// with omitempty tags and the time.Duration, which JSON carries as an
	// integer count of nanoseconds.
	got, err := s.GetWorkflow(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetWorkflow: %v", err)
	}
	if len(got.Steps) != 2 {
		t.Fatalf("workflow came back with %d steps, want 2", len(got.Steps))
	}
	if got.Trigger != "webhook.*" || got.TriggerField != "action" || got.TriggerEquals != "opened" {
		t.Fatalf("the trigger did not round-trip: %+v", got)
	}
	want := created.Steps[0]
	if got.Steps[0] != want {
		t.Fatalf("step 1 did not round-trip:\n got %+v\nwant %+v", got.Steps[0], want)
	}
	// Normalize is applied on write, so step 2 — which arrived with no timeout —
	// comes back with the default filled in rather than leaving a reader to
	// know it. A time.Duration crosses JSONB as an integer count of
	// nanoseconds, so this is also the check that it survives the encoding.
	if got.Steps[1].Condition != workflows.OnSuccess {
		t.Fatalf("step 2 condition = %q, want %q", got.Steps[1].Condition, workflows.OnSuccess)
	}
	if got.Steps[1].Timeout != workflows.DefaultStepTimeout {
		t.Fatalf("step 2 timeout = %s, want the default %s", got.Steps[1].Timeout, workflows.DefaultStepTimeout)
	}

	listed, err := s.ListWorkflows(ctx)
	if err != nil {
		t.Fatalf("ListWorkflows: %v", err)
	}
	if !containsWorkflow(listed, created.ID) {
		t.Fatalf("ListWorkflows did not return %s", created.ID)
	}

	changed := got
	changed.Name = tag + "-renamed"
	changed.Enabled = false
	changed.Steps = append(changed.Steps, workflows.Step{
		ModuleID: "discord", Action: "send", Condition: workflows.OnFailure,
	})
	updated, err := s.UpdateWorkflow(ctx, changed)
	if err != nil {
		t.Fatalf("UpdateWorkflow: %v", err)
	}
	if len(updated.Steps) != 3 || updated.Enabled {
		t.Fatalf("update did not round-trip: %+v", updated)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("UpdateWorkflow changed CreatedAt: %v -> %v", created.CreatedAt, updated.CreatedAt)
	}
	if !updated.UpdatedAt.After(created.UpdatedAt) {
		t.Fatalf("UpdateWorkflow did not move UpdatedAt forward: %v", updated.UpdatedAt)
	}

	// Validation is the Go validator's, on both backends and on both paths.
	if _, err := s.CreateWorkflow(ctx, workflows.Workflow{Trigger: "webhook.*"}); err == nil {
		t.Fatal("CreateWorkflow accepted a workflow with no steps")
	}

	const missing = "00000000-0000-0000-0000-000000000000"
	absent := updated
	absent.ID = missing
	if _, err := s.UpdateWorkflow(ctx, absent); !errors.Is(err, workflows.ErrNotFound) {
		t.Fatalf("UpdateWorkflow on a missing workflow = %v; want workflows.ErrNotFound", err)
	}
	if _, err := s.GetWorkflow(ctx, missing); !errors.Is(err, workflows.ErrNotFound) {
		t.Fatalf("GetWorkflow on a missing workflow = %v; want workflows.ErrNotFound", err)
	}

	// ---- runs ----

	run, err := s.CreateRun(ctx, workflows.Run{
		WorkflowID: created.ID, TriggerEventID: tag + "-evt",
		Status: workflows.RunRunning, StepCount: 3,
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if run.ID == "" || run.CreatedAt.IsZero() {
		t.Fatalf("expected DB-assigned id/timestamps, got %+v", run)
	}

	progressed, err := s.UpdateRun(ctx, run.ID, workflows.RunRunning, 2, "")
	if err != nil {
		t.Fatalf("UpdateRun: %v", err)
	}
	if progressed.Step != 2 || progressed.Status != workflows.RunRunning {
		t.Fatalf("run progress did not round-trip: %+v", progressed)
	}
	// The two fields set at create must survive an update — the reason this is
	// a targeted update rather than a whole-record replace.
	if progressed.WorkflowID != created.ID || progressed.TriggerEventID != tag+"-evt" {
		t.Fatalf("UpdateRun changed workflow_id or trigger_event_id: %+v", progressed)
	}

	failed, err := s.UpdateRun(ctx, run.ID, workflows.RunFailed, 2, "the module said no")
	if err != nil {
		t.Fatalf("UpdateRun(failed): %v", err)
	}
	if failed.Error != "the module said no" {
		t.Fatalf("failed run did not carry its reason: %+v", failed)
	}
	// Moving off failed clears the reason, in Go, on both backends.
	back, err := s.UpdateRun(ctx, run.ID, workflows.RunRunning, 3, "")
	if err != nil {
		t.Fatalf("UpdateRun(running): %v", err)
	}
	if back.Error != "" {
		t.Fatalf("a running run still carries an error: %q", back.Error)
	}

	byWorkflow, err := s.ListRuns(ctx, workflows.RunFilter{WorkflowID: created.ID})
	if err != nil || len(byWorkflow) != 1 {
		t.Fatalf("ListRuns{WorkflowID} = %d runs, %v; want 1", len(byWorkflow), err)
	}
	byStatus, err := s.ListRuns(ctx, workflows.RunFilter{WorkflowID: created.ID, Status: workflows.RunDone})
	if err != nil || len(byStatus) != 0 {
		t.Fatalf("ListRuns{Status: done} = %d runs, %v; want 0", len(byStatus), err)
	}

	// The CHECK constraint and the Go validator agree about the closed set.
	if _, err := s.CreateRun(ctx, workflows.Run{WorkflowID: created.ID, Status: "sideways"}); err == nil {
		t.Fatal("CreateRun accepted an unknown status")
	}

	// AbandonRunningRuns closes out everything still running — including the
	// one left above, which is the whole point of the startup sweep.
	n, err := s.AbandonRunningRuns(ctx, workflows.AbandonedReason)
	if err != nil {
		t.Fatalf("AbandonRunningRuns: %v", err)
	}
	if n < 1 {
		t.Fatalf("AbandonRunningRuns changed %d rows, want at least 1", n)
	}
	abandoned, err := s.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if abandoned.Status != workflows.RunFailed || abandoned.Error != workflows.AbandonedReason {
		t.Fatalf("the run was not abandoned: %+v", abandoned)
	}
	// The step it reached survives, which is what makes the row worth reading.
	if abandoned.Step != 3 || abandoned.StepCount != 3 {
		t.Fatalf("abandoned run says step %d of %d, want 3 of 3", abandoned.Step, abandoned.StepCount)
	}
	// And a second sweep changes nothing, so a restart loop cannot rewrite
	// history it already closed.
	again, err := s.AbandonRunningRuns(ctx, workflows.AbandonedReason)
	if err != nil {
		t.Fatalf("AbandonRunningRuns (repeat): %v", err)
	}
	if again != 0 {
		t.Fatalf("a second sweep changed %d rows, want 0", again)
	}

	if _, err := s.GetRun(ctx, missing); !errors.Is(err, workflows.ErrNotFound) {
		t.Fatalf("GetRun on a missing run = %v; want workflows.ErrNotFound", err)
	}
	if _, err := s.UpdateRun(ctx, missing, workflows.RunDone, 1, ""); !errors.Is(err, workflows.ErrNotFound) {
		t.Fatalf("UpdateRun on a missing run = %v; want workflows.ErrNotFound", err)
	}

	// Deleting the workflow leaves its runs: a run is history, and history does
	// not become untrue when its configuration is removed. There is no foreign
	// key precisely so that this holds.
	if err := s.DeleteWorkflow(ctx, created.ID); err != nil {
		t.Fatalf("DeleteWorkflow: %v", err)
	}
	if _, err := s.GetWorkflow(ctx, created.ID); !errors.Is(err, workflows.ErrNotFound) {
		t.Fatalf("the workflow was not deleted: %v", err)
	}
	if _, err := s.GetRun(ctx, run.ID); err != nil {
		t.Fatalf("deleting the workflow removed its run: %v", err)
	}
	// Deleting one that is not there is a success.
	if err := s.DeleteWorkflow(ctx, missing); err != nil {
		t.Fatalf("DeleteWorkflow on a missing workflow = %v; want nil", err)
	}
}

func containsWorkflow(all []workflows.Workflow, id string) bool {
	for _, w := range all {
		if w.ID == id {
			return true
		}
	}
	return false
}
