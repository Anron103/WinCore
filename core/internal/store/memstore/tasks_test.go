package memstore

import (
	"context"
	"errors"
	"strings"
	"testing"

	"nexuscore/core/internal/tasks"
)

func job(moduleID, kind string, status tasks.Status) tasks.Task {
	return tasks.Task{ModuleID: moduleID, Kind: kind, Status: status}
}

func TestTasksCRUD(t *testing.T) {
	ctx := context.Background()
	s := New()

	if got, err := s.ListTasks(ctx, tasks.Filter{}); err != nil || len(got) != 0 {
		t.Fatalf("ListTasks on an empty store = %v, %v; want empty", got, err)
	}

	first, err := s.CreateTask(ctx, job("ai", "completion", tasks.StatusPending))
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if first.ID == "" || first.CreatedAt.IsZero() || first.UpdatedAt.IsZero() {
		t.Fatalf("CreateTask did not assign id/timestamps: %+v", first)
	}

	second, err := s.CreateTask(ctx, job("obsidian", "index", tasks.StatusRunning))
	if err != nil {
		t.Fatalf("CreateTask 2: %v", err)
	}
	if second.ID == first.ID {
		t.Fatalf("two tasks got the same id %q", first.ID)
	}

	got, err := s.GetTask(ctx, first.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.ModuleID != "ai" || got.Kind != "completion" || got.Status != tasks.StatusPending {
		t.Fatalf("GetTask returned %+v; want the task that was created", got)
	}

	// Update keeps CreatedAt, the owner and the kind, and moves UpdatedAt.
	moved, err := s.UpdateTaskStatus(ctx, first.ID, tasks.StatusRunning, "")
	if err != nil {
		t.Fatalf("UpdateTaskStatus: %v", err)
	}
	if moved.Status != tasks.StatusRunning {
		t.Fatalf("UpdateTaskStatus did not apply the status: %+v", moved)
	}
	if !moved.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("UpdateTaskStatus moved CreatedAt: %v -> %v", first.CreatedAt, moved.CreatedAt)
	}
	if moved.ModuleID != "ai" || moved.Kind != "completion" {
		t.Fatalf("UpdateTaskStatus lost the owner or kind: %+v", moved)
	}
	if moved.UpdatedAt.Before(first.UpdatedAt) {
		t.Fatalf("UpdateTaskStatus did not advance UpdatedAt: %v -> %v", first.UpdatedAt, moved.UpdatedAt)
	}
}

func TestUpdateUnknownTaskIsErrNotFound(t *testing.T) {
	s := New()
	if _, err := s.UpdateTaskStatus(context.Background(), "no-such-task", tasks.StatusDone, ""); !errors.Is(err, tasks.ErrNotFound) {
		t.Fatalf("UpdateTaskStatus on a missing task = %v; want tasks.ErrNotFound", err)
	}
	if _, err := s.GetTask(context.Background(), "no-such-task"); !errors.Is(err, tasks.ErrNotFound) {
		t.Fatalf("GetTask on a missing task = %v; want tasks.ErrNotFound", err)
	}
}

func TestCreateTaskValidates(t *testing.T) {
	s := New()
	if _, err := s.CreateTask(context.Background(), tasks.Task{Status: tasks.StatusRunning}); err == nil {
		t.Fatal("CreateTask accepted a task with no module_id")
	}
	if _, err := s.CreateTask(context.Background(), job("ai", "", "cancelled")); err == nil {
		t.Fatal("CreateTask accepted an unknown status")
	}
	if _, err := s.UpdateTaskStatus(context.Background(), "x", "cancelled", ""); err == nil {
		t.Fatal("UpdateTaskStatus accepted an unknown status")
	}
}

// The error message follows the status, not the other way round: a task that
// reads "running" must not still carry the previous attempt's reason.
func TestTaskErrorIsClearedUnlessFailed(t *testing.T) {
	ctx := context.Background()
	s := New()

	created, err := s.CreateTask(ctx, job("ai", "completion", tasks.StatusRunning))
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	failed, err := s.UpdateTaskStatus(ctx, created.ID, tasks.StatusFailed, "provider returned 500")
	if err != nil {
		t.Fatalf("UpdateTaskStatus(failed): %v", err)
	}
	if failed.Error != "provider returned 500" {
		t.Fatalf("failed task lost its error: %q", failed.Error)
	}

	retried, err := s.UpdateTaskStatus(ctx, created.ID, tasks.StatusRunning, "")
	if err != nil {
		t.Fatalf("UpdateTaskStatus(running): %v", err)
	}
	if retried.Error != "" {
		t.Fatalf("a retried task kept the previous attempt's error: %q", retried.Error)
	}

	// Even a caller that insists gets it cleared, because the invariant is the
	// store's rather than the caller's.
	done, err := s.UpdateTaskStatus(ctx, created.ID, tasks.StatusDone, "ignore me")
	if err != nil {
		t.Fatalf("UpdateTaskStatus(done): %v", err)
	}
	if done.Error != "" {
		t.Fatalf("a done task carried an error: %q", done.Error)
	}
}

func TestListTasksFilters(t *testing.T) {
	ctx := context.Background()
	s := New()

	for _, spec := range []tasks.Task{
		job("ai", "completion", tasks.StatusDone),
		job("ai", "completion", tasks.StatusRunning),
		job("obsidian", "index", tasks.StatusRunning),
	} {
		if _, err := s.CreateTask(ctx, spec); err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
	}

	all, err := s.ListTasks(ctx, tasks.Filter{})
	if err != nil || len(all) != 3 {
		t.Fatalf("ListTasks{} = %d tasks, %v; want 3", len(all), err)
	}
	// Newest first: the last one created was updated most recently.
	if all[0].ModuleID != "obsidian" {
		t.Fatalf("ListTasks is not newest-first: %+v", all)
	}

	byModule, err := s.ListTasks(ctx, tasks.Filter{ModuleID: "ai"})
	if err != nil || len(byModule) != 2 {
		t.Fatalf("ListTasks{ModuleID: ai} = %d tasks, %v; want 2", len(byModule), err)
	}

	byStatus, err := s.ListTasks(ctx, tasks.Filter{Status: tasks.StatusRunning})
	if err != nil || len(byStatus) != 2 {
		t.Fatalf("ListTasks{Status: running} = %d tasks, %v; want 2", len(byStatus), err)
	}

	both, err := s.ListTasks(ctx, tasks.Filter{ModuleID: "ai", Status: tasks.StatusRunning})
	if err != nil || len(both) != 1 {
		t.Fatalf("ListTasks{ai, running} = %d tasks, %v; want 1", len(both), err)
	}

	limited, err := s.ListTasks(ctx, tasks.Filter{Limit: 2})
	if err != nil || len(limited) != 2 {
		t.Fatalf("ListTasks{Limit: 2} = %d tasks, %v; want 2", len(limited), err)
	}
}

// The cap bounds finished work and refuses to bound live work. A store that
// evicted a running task to stay under a limit would drop the one record a
// task list exists to hold.
func TestTaskCapEvictsFinishedAndKeepsRunning(t *testing.T) {
	ctx := context.Background()
	s := New()

	for i := 0; i < DefaultMaxTasks+100; i++ {
		if _, err := s.CreateTask(ctx, job("ai", "completion", tasks.StatusDone)); err != nil {
			t.Fatalf("CreateTask %d: %v", i, err)
		}
	}
	got, err := s.ListTasks(ctx, tasks.Filter{})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(got) != DefaultMaxTasks {
		t.Fatalf("finished tasks were not capped: %d; want %d", len(got), DefaultMaxTasks)
	}

	// A store holding nothing but live work grows rather than forgetting it.
	live := New()
	for i := 0; i < DefaultMaxTasks+100; i++ {
		if _, err := live.CreateTask(ctx, job("ai", "completion", tasks.StatusRunning)); err != nil {
			t.Fatalf("CreateTask %d: %v", i, err)
		}
	}
	running, err := live.ListTasks(ctx, tasks.Filter{})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(running) != DefaultMaxTasks+100 {
		t.Fatalf("the cap evicted a running task: %d tasks left of %d", len(running), DefaultMaxTasks+100)
	}
}

func TestTaskErrorIsTruncated(t *testing.T) {
	ctx := context.Background()
	s := New()

	created, err := s.CreateTask(ctx, job("ai", "completion", tasks.StatusRunning))
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	huge := strings.Repeat("y", 64<<10)
	failed, err := s.UpdateTaskStatus(ctx, created.ID, tasks.StatusFailed, huge)
	if err != nil {
		t.Fatalf("UpdateTaskStatus: %v", err)
	}
	if len(failed.Error) >= len(huge) {
		t.Fatalf("a %d-byte error was stored whole", len(failed.Error))
	}
}
