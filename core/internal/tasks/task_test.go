package tasks

import (
	"strings"
	"testing"
)

func TestStatusValidAndTerminal(t *testing.T) {
	for _, s := range Statuses {
		if !s.Valid() {
			t.Fatalf("Statuses contains %q but Valid() says no", s)
		}
	}
	for _, s := range []Status{"", "Pending", "running ", "cancelled", "DONE"} {
		if s.Valid() {
			t.Fatalf("Valid() accepted %q", s)
		}
	}

	terminal := map[Status]bool{
		StatusPending: false, StatusRunning: false,
		StatusDone: true, StatusFailed: true,
	}
	for s, want := range terminal {
		if got := s.Terminal(); got != want {
			t.Fatalf("%q.Terminal() = %v; want %v", s, got, want)
		}
	}
}

func TestValidate(t *testing.T) {
	ok := Task{ModuleID: "ai", Status: StatusRunning}
	if err := ok.Validate(); err != nil {
		t.Fatalf("Validate on a well-formed task: %v", err)
	}

	for name, bad := range map[string]Task{
		"no module":      {Status: StatusRunning},
		"blank module":   {ModuleID: "   ", Status: StatusRunning},
		"no status":      {ModuleID: "ai"},
		"unknown status": {ModuleID: "ai", Status: "cancelled"},
	} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("Validate accepted %s: %+v", name, bad)
		}
	}

	// The unknown-status message has to name the alternatives; a validator that
	// says only "unknown status" leaves the caller guessing at a closed set.
	err := Task{ModuleID: "ai", Status: "cancelled"}.Validate()
	for _, want := range []string{"pending", "running", "done", "failed"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("unknown-status error %q does not mention %q", err, want)
		}
	}
}

func TestNormalizeClearsErrorUnlessFailed(t *testing.T) {
	for _, s := range []Status{StatusPending, StatusRunning, StatusDone} {
		got := Task{ModuleID: "ai", Status: s, Error: "last attempt blew up"}.Normalize()
		if got.Error != "" {
			t.Fatalf("Normalize kept an error on status %q: %q", s, got.Error)
		}
	}

	kept := Task{ModuleID: "ai", Status: StatusFailed, Error: "provider returned 500"}.Normalize()
	if kept.Error != "provider returned 500" {
		t.Fatalf("Normalize dropped a failed task's error: %q", kept.Error)
	}
}

func TestNormalizeTruncatesLongErrors(t *testing.T) {
	long := strings.Repeat("x", maxErrorBytes*3)
	got := Task{ModuleID: "ai", Status: StatusFailed, Error: long}.Normalize()
	if len(got.Error) != maxErrorBytes {
		t.Fatalf("Normalize left a %d-byte error; want it capped at %d", len(got.Error), maxErrorBytes)
	}
}
