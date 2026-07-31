package memstore

import (
	"context"
	"errors"
	"testing"
	"time"

	"nexuscore/core/internal/workflows"
)

func wfCtx() context.Context { return context.Background() }

func sampleWorkflow() workflows.Workflow {
	return workflows.Workflow{
		Name:    "notify then note",
		Trigger: "webhook.*",
		Steps: []workflows.Step{
			{ModuleID: "discord", Action: "send"},
			{ModuleID: "obsidian", Action: "write"},
		},
		Enabled: true,
	}
}

func TestCreateWorkflowAssignsIDAndTimestamps(t *testing.T) {
	s := New()
	got, err := s.CreateWorkflow(wfCtx(), sampleWorkflow())
	if err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}
	if got.ID == "" {
		t.Error("CreateWorkflow left the id empty")
	}
	if got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
		t.Error("CreateWorkflow left a timestamp zero")
	}
	// Normalize is applied on write, so a workflow read back says what it will
	// actually do rather than leaving a reader to know the defaults.
	if got.Steps[0].Condition != workflows.OnSuccess {
		t.Errorf("step condition = %q, want it defaulted to %q", got.Steps[0].Condition, workflows.OnSuccess)
	}
	if got.Steps[0].Timeout != workflows.DefaultStepTimeout {
		t.Errorf("step timeout = %s, want it defaulted to %s", got.Steps[0].Timeout, workflows.DefaultStepTimeout)
	}
}

func TestCreateWorkflowRejectsInvalid(t *testing.T) {
	s := New()
	if _, err := s.CreateWorkflow(wfCtx(), workflows.Workflow{Steps: []workflows.Step{{ModuleID: "discord", Action: "send"}}}); err == nil {
		t.Error("a workflow with no trigger was stored")
	}
	if _, err := s.CreateWorkflow(wfCtx(), workflows.Workflow{Trigger: "webhook.*"}); err == nil {
		t.Error("a workflow with no steps was stored")
	}
}

func TestListWorkflowsIsOldestFirstAndCopiesSteps(t *testing.T) {
	s := New()
	first, _ := s.CreateWorkflow(wfCtx(), sampleWorkflow())
	time.Sleep(2 * time.Millisecond)
	second, _ := s.CreateWorkflow(wfCtx(), sampleWorkflow())

	got, err := s.ListWorkflows(wfCtx())
	if err != nil {
		t.Fatalf("ListWorkflows: %v", err)
	}
	if len(got) != 2 || got[0].ID != first.ID || got[1].ID != second.ID {
		t.Fatalf("ListWorkflows returned %d workflows in the wrong order", len(got))
	}

	// The steps slice must not be shared with the stored workflow, or a caller
	// editing what it read would rewrite what the engine runs. Rules and
	// schedules have no slice field and needed no such care; this one does.
	got[0].Steps[0].ModuleID = "hijacked"
	again, _ := s.ListWorkflows(wfCtx())
	if again[0].Steps[0].ModuleID != "discord" {
		t.Error("mutating a listed workflow's steps changed the stored one")
	}
}

func TestGetWorkflow(t *testing.T) {
	s := New()
	created, _ := s.CreateWorkflow(wfCtx(), sampleWorkflow())

	got, err := s.GetWorkflow(wfCtx(), created.ID)
	if err != nil {
		t.Fatalf("GetWorkflow: %v", err)
	}
	if got.ID != created.ID {
		t.Errorf("GetWorkflow returned %q, want %q", got.ID, created.ID)
	}
	if _, err := s.GetWorkflow(wfCtx(), "nope"); !errors.Is(err, workflows.ErrNotFound) {
		t.Errorf("GetWorkflow on a missing id = %v, want ErrNotFound", err)
	}
}

func TestUpdateWorkflowKeepsCreatedAt(t *testing.T) {
	s := New()
	created, _ := s.CreateWorkflow(wfCtx(), sampleWorkflow())
	time.Sleep(2 * time.Millisecond)

	changed := created
	changed.Name = "renamed"
	changed.CreatedAt = time.Time{} // a caller that did not send one back
	updated, err := s.UpdateWorkflow(wfCtx(), changed)
	if err != nil {
		t.Fatalf("UpdateWorkflow: %v", err)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("CreatedAt = %s, want the original %s", updated.CreatedAt, created.CreatedAt)
	}
	if !updated.UpdatedAt.After(created.UpdatedAt) {
		t.Error("UpdatedAt did not move")
	}

	missing := sampleWorkflow()
	missing.ID = "nope"
	if _, err := s.UpdateWorkflow(wfCtx(), missing); !errors.Is(err, workflows.ErrNotFound) {
		t.Errorf("UpdateWorkflow on a missing id = %v, want ErrNotFound", err)
	}
}

func TestDeleteWorkflowKeepsItsRuns(t *testing.T) {
	s := New()
	created, _ := s.CreateWorkflow(wfCtx(), sampleWorkflow())
	run, err := s.CreateRun(wfCtx(), workflows.Run{
		WorkflowID: created.ID, Status: workflows.RunDone, Step: 2, StepCount: 2,
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	if err := s.DeleteWorkflow(wfCtx(), created.ID); err != nil {
		t.Fatalf("DeleteWorkflow: %v", err)
	}
	// Deleting the configuration does not un-happen what it did.
	if _, err := s.GetRun(wfCtx(), run.ID); err != nil {
		t.Errorf("deleting a workflow removed its run: %v", err)
	}
	// And deleting one that is not there is a success.
	if err := s.DeleteWorkflow(wfCtx(), "nope"); err != nil {
		t.Errorf("DeleteWorkflow on a missing id = %v, want nil", err)
	}
}

func TestRunLifecycle(t *testing.T) {
	s := New()
	created, err := s.CreateRun(wfCtx(), workflows.Run{
		WorkflowID: "wf-1", TriggerEventID: "evt-1", Status: workflows.RunRunning, StepCount: 3,
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if created.ID == "" {
		t.Error("CreateRun left the id empty")
	}

	updated, err := s.UpdateRun(wfCtx(), created.ID, workflows.RunFailed, 2, "the module said no")
	if err != nil {
		t.Fatalf("UpdateRun: %v", err)
	}
	if updated.Status != workflows.RunFailed || updated.Step != 2 || updated.Error != "the module said no" {
		t.Errorf("UpdateRun stored %+v", updated)
	}
	// The two fields set at create must survive an update, which is why this is
	// a targeted update rather than a whole-record replace.
	if updated.WorkflowID != "wf-1" || updated.TriggerEventID != "evt-1" {
		t.Errorf("UpdateRun changed workflow_id or trigger_event_id: %+v", updated)
	}

	// Moving off failed clears the reason, so a run can never read "running"
	// while carrying the last failure's message.
	back, err := s.UpdateRun(wfCtx(), created.ID, workflows.RunRunning, 3, "")
	if err != nil {
		t.Fatalf("UpdateRun: %v", err)
	}
	if back.Error != "" {
		t.Errorf("a running run still carries an error: %q", back.Error)
	}

	if _, err := s.UpdateRun(wfCtx(), "nope", workflows.RunDone, 1, ""); !errors.Is(err, workflows.ErrNotFound) {
		t.Errorf("UpdateRun on a missing id = %v, want ErrNotFound", err)
	}
	if _, err := s.UpdateRun(wfCtx(), created.ID, "sideways", 1, ""); err == nil {
		t.Error("UpdateRun accepted an unknown status")
	}
}

func TestListRunsFiltersAndOrders(t *testing.T) {
	s := New()
	a, _ := s.CreateRun(wfCtx(), workflows.Run{WorkflowID: "wf-1", Status: workflows.RunDone})
	time.Sleep(2 * time.Millisecond)
	b, _ := s.CreateRun(wfCtx(), workflows.Run{WorkflowID: "wf-2", Status: workflows.RunFailed})
	time.Sleep(2 * time.Millisecond)
	c, _ := s.CreateRun(wfCtx(), workflows.Run{WorkflowID: "wf-1", Status: workflows.RunRunning})

	// Newest (by UpdatedAt) first — history, so the recent end leads.
	all, err := s.ListRuns(wfCtx(), workflows.RunFilter{})
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(all) != 3 || all[0].ID != c.ID || all[2].ID != a.ID {
		t.Fatalf("ListRuns order is wrong: %+v", all)
	}

	byWorkflow, _ := s.ListRuns(wfCtx(), workflows.RunFilter{WorkflowID: "wf-1"})
	if len(byWorkflow) != 2 {
		t.Errorf("filter by workflow returned %d runs, want 2", len(byWorkflow))
	}
	byStatus, _ := s.ListRuns(wfCtx(), workflows.RunFilter{Status: workflows.RunFailed})
	if len(byStatus) != 1 || byStatus[0].ID != b.ID {
		t.Errorf("filter by status returned %+v", byStatus)
	}
	limited, _ := s.ListRuns(wfCtx(), workflows.RunFilter{Limit: 1})
	if len(limited) != 1 {
		t.Errorf("limit returned %d runs, want 1", len(limited))
	}
}

func TestAbandonRunningRuns(t *testing.T) {
	s := New()
	running, _ := s.CreateRun(wfCtx(), workflows.Run{WorkflowID: "wf-1", Status: workflows.RunRunning, Step: 2, StepCount: 4})
	done, _ := s.CreateRun(wfCtx(), workflows.Run{WorkflowID: "wf-1", Status: workflows.RunDone, Step: 4, StepCount: 4})

	n, err := s.AbandonRunningRuns(wfCtx(), workflows.AbandonedReason)
	if err != nil {
		t.Fatalf("AbandonRunningRuns: %v", err)
	}
	if n != 1 {
		t.Errorf("abandoned %d runs, want 1", n)
	}

	got, _ := s.GetRun(wfCtx(), running.ID)
	if got.Status != workflows.RunFailed || got.Error != workflows.AbandonedReason {
		t.Errorf("the running run is now %+v", got)
	}
	// The step it reached is what makes the row worth reading afterwards.
	if got.Step != 2 || got.StepCount != 4 {
		t.Errorf("run says step %d of %d, want 2 of 4", got.Step, got.StepCount)
	}
	// A finished run is left exactly as it was.
	stillDone, _ := s.GetRun(wfCtx(), done.ID)
	if stillDone.Status != workflows.RunDone || stillDone.Error != "" {
		t.Errorf("a finished run was touched: %+v", stillDone)
	}
}

// The cap evicts finished runs only. A still-running run is the record
// AbandonRunningRuns has to find, so a cap that could evict one would make the
// restart guarantee depend on how busy the Core had been.
func TestRunEvictionKeepsUnfinishedRuns(t *testing.T) {
	s := New()
	live, err := s.CreateRun(wfCtx(), workflows.Run{WorkflowID: "wf-1", Status: workflows.RunRunning})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	for i := 0; i < DefaultMaxRuns+10; i++ {
		if _, err := s.CreateRun(wfCtx(), workflows.Run{WorkflowID: "wf-1", Status: workflows.RunDone}); err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
	}

	if _, err := s.GetRun(wfCtx(), live.ID); err != nil {
		t.Errorf("the unfinished run was evicted: %v", err)
	}
	all, _ := s.ListRuns(wfCtx(), workflows.RunFilter{})
	if len(all) > DefaultMaxRuns+1 {
		t.Errorf("store holds %d runs, want it bounded near %d", len(all), DefaultMaxRuns)
	}
}
