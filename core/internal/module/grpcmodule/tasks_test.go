package grpcmodule

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/store/memstore"
	"nexuscore/core/internal/tasks"
	modulev1 "nexuscore/proto/gen/go/modulev1"
)

func TestReportTaskStatusOpensAndUpdates(t *testing.T) {
	c, _, st, _ := newTestCore(t)
	ctx := context.Background()

	// An empty task_id opens a task; Core assigns the id and the owner.
	opened, err := c.ReportTaskStatus(ctx, &modulev1.ReportTaskStatusRequest{
		Kind: "completion", Status: modulev1.TaskStatus_TASK_STATUS_PENDING,
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	got := opened.GetTask()
	if got.GetId() == "" {
		t.Fatal("opening a task did not return an id, so the module has nothing to report against")
	}
	if got.GetModuleId() != "ping" {
		t.Fatalf("task owner = %q; want the bound identity %q", got.GetModuleId(), "ping")
	}
	if got.GetKind() != "completion" || got.GetStatus() != modulev1.TaskStatus_TASK_STATUS_PENDING {
		t.Fatalf("opened task did not round-trip: %+v", got)
	}
	if got.GetCreatedAtUnixMs() == 0 || got.GetUpdatedAtUnixMs() == 0 {
		t.Fatalf("opened task has no timestamps: %+v", got)
	}

	// A task_id that is set moves that same task rather than opening another.
	moved, err := c.ReportTaskStatus(ctx, &modulev1.ReportTaskStatusRequest{
		TaskId: got.GetId(), Status: modulev1.TaskStatus_TASK_STATUS_RUNNING,
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if moved.GetTask().GetId() != got.GetId() {
		t.Fatalf("reporting against a task id created a second task: %q then %q",
			got.GetId(), moved.GetTask().GetId())
	}
	if moved.GetTask().GetStatus() != modulev1.TaskStatus_TASK_STATUS_RUNNING {
		t.Fatalf("status did not move: %+v", moved.GetTask())
	}
	// Kind is set once, at open, and a later report does not blank it.
	if moved.GetTask().GetKind() != "completion" {
		t.Fatalf("a later report lost the task's kind: %+v", moved.GetTask())
	}

	all, err := st.ListTasks(ctx, tasks.Filter{})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("store holds %d tasks; want exactly the one that was opened", len(all))
	}
}

func TestReportTaskStatusCarriesFailureReason(t *testing.T) {
	c, _, _, _ := newTestCore(t)
	ctx := context.Background()

	opened, err := c.ReportTaskStatus(ctx, &modulev1.ReportTaskStatusRequest{
		Status: modulev1.TaskStatus_TASK_STATUS_RUNNING,
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	id := opened.GetTask().GetId()

	failed, err := c.ReportTaskStatus(ctx, &modulev1.ReportTaskStatusRequest{
		TaskId: id, Status: modulev1.TaskStatus_TASK_STATUS_FAILED, Error: "provider returned 500",
	})
	if err != nil {
		t.Fatalf("report failed: %v", err)
	}
	if failed.GetTask().GetError() != "provider returned 500" {
		t.Fatalf("a failed task lost its reason: %q", failed.GetTask().GetError())
	}

	// Retrying clears it: a task that reads "running" must not still carry the
	// previous attempt's error.
	retried, err := c.ReportTaskStatus(ctx, &modulev1.ReportTaskStatusRequest{
		TaskId: id, Status: modulev1.TaskStatus_TASK_STATUS_RUNNING,
	})
	if err != nil {
		t.Fatalf("report running: %v", err)
	}
	if retried.GetTask().GetError() != "" {
		t.Fatalf("a retried task kept the previous error: %q", retried.GetTask().GetError())
	}
}

// The unset enum is proto3's zero value, so it is what a caller sends by
// forgetting the field. Defaulting it to "pending" would turn that omission
// into a claim about the job.
func TestReportTaskStatusRefusesUnsetStatus(t *testing.T) {
	c, _, _, _ := newTestCore(t)

	_, err := c.ReportTaskStatus(context.Background(), &modulev1.ReportTaskStatusRequest{Kind: "completion"})
	wantCode(t, err, codes.InvalidArgument)
	if !strings.Contains(err.Error(), "status is required") {
		t.Fatalf("error does not say what is missing: %v", err)
	}
}

// A task belongs to the module that opened it. A module that could march
// another module's task through to "failed" would be telling the same lie
// SaveRecord's module_id check exists to prevent, one call later.
func TestTasksScopedToModule(t *testing.T) {
	bus := eventbus.New(0)
	st := memstore.New()
	sec := newMemSecrets()
	deps := module.Deps{Bus: bus, Store: st, Secrets: sec, Tasks: st}

	ping := newCoreService("ping", deps)
	discord := newCoreService("discord", deps)
	ctx := context.Background()

	opened, err := ping.ReportTaskStatus(ctx, &modulev1.ReportTaskStatusRequest{
		Status: modulev1.TaskStatus_TASK_STATUS_RUNNING,
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	id := opened.GetTask().GetId()

	// NotFound rather than PermissionDenied: a PermissionDenied would confirm
	// the id exists and belongs to someone else, which tells a module about
	// tasks outside its own namespace.
	_, err = discord.ReportTaskStatus(ctx, &modulev1.ReportTaskStatusRequest{
		TaskId: id, Status: modulev1.TaskStatus_TASK_STATUS_FAILED, Error: "not mine to fail",
	})
	wantCode(t, err, codes.NotFound)

	// And it really did not land.
	still, err := st.GetTask(ctx, id)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if still.Status != tasks.StatusRunning {
		t.Fatalf("another module moved the task to %q", still.Status)
	}

	// The owner is set from the bound identity even when the caller opens with
	// a kind that names someone else — there is no module_id on the request to
	// forge in the first place, which is the point.
	own, err := discord.ReportTaskStatus(ctx, &modulev1.ReportTaskStatusRequest{
		Kind: "ping", Status: modulev1.TaskStatus_TASK_STATUS_DONE,
	})
	if err != nil {
		t.Fatalf("discord open: %v", err)
	}
	if own.GetTask().GetModuleId() != "discord" {
		t.Fatalf("task owner = %q; want %q", own.GetTask().GetModuleId(), "discord")
	}
}

func TestReportTaskStatusUnknownTaskIsNotFound(t *testing.T) {
	c, _, _, _ := newTestCore(t)
	_, err := c.ReportTaskStatus(context.Background(), &modulev1.ReportTaskStatusRequest{
		TaskId: "no-such-task", Status: modulev1.TaskStatus_TASK_STATUS_DONE,
	})
	wantCode(t, err, codes.NotFound)
}

// A store that does not persist tasks is not a failure to start — it is one
// clean error on the one call that needs it, for the one module that made it.
func TestReportTaskStatusWithoutATaskStore(t *testing.T) {
	deps := module.Deps{Bus: eventbus.New(0), Store: memstore.New(), Secrets: newMemSecrets()}
	c := newCoreService("ping", deps)

	_, err := c.ReportTaskStatus(context.Background(), &modulev1.ReportTaskStatusRequest{
		Status: modulev1.TaskStatus_TASK_STATUS_RUNNING,
	})
	wantCode(t, err, codes.Unavailable)
}

// Every status crosses the wire and comes back as itself. The two vocabularies
// meet in exactly one table; a missing entry there would be a status that
// reports as "unspecified" without any call failing.
func TestTaskStatusRoundTripsBothWays(t *testing.T) {
	for wire, local := range taskStatuses {
		gotLocal, err := taskStatusFromProto(wire)
		if err != nil {
			t.Fatalf("taskStatusFromProto(%v): %v", wire, err)
		}
		if gotLocal != local {
			t.Fatalf("taskStatusFromProto(%v) = %q; want %q", wire, gotLocal, local)
		}
		if gotWire := taskStatusToProto(local); gotWire != wire {
			t.Fatalf("taskStatusToProto(%q) = %v; want %v", local, gotWire, wire)
		}
	}
	if len(taskStatuses) != len(tasks.Statuses) {
		t.Fatalf("the wire mapping covers %d statuses but tasks defines %d",
			len(taskStatuses), len(tasks.Statuses))
	}
}
