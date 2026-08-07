package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/scenario"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store/memstore"
)

func scenarioServer(t *testing.T) (http.Handler, *scenario.Engine) {
	t.Helper()
	bus := eventbus.New(64)
	st := memstore.New()
	eng, err := scenario.New(scenario.Config{Bus: bus, Records: st, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(eng.Close)

	srv := New(bus, st, module.NewManager(module.Deps{}),
		secrets.Unavailable(errors.New("api test: no secrets")),
		Config{Scenario: eng}, quietLogger())
	return srv.Handler(), eng
}

// The door this route exists to be: post a note's text, get the compiled
// scenario, and have it be live immediately — the same as saving the file.
func TestPostedScenarioIsLiveImmediately(t *testing.T) {
	h, eng := scenarioServer(t)

	body, status := doJSON(h, "POST", "/api/v1/scenarios",
		`{"name":"bot-rules","text":"input \"foo\"\noutput \"bar\"\nrequire \"tag\"\nstore \"quotes\""}`)
	if status != http.StatusCreated {
		t.Fatalf("POST returned %d: %s", status, body)
	}

	var got scenario.Scenario
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Replies) != 1 || got.Replies[0].Output != "bar" {
		t.Errorf("compiled replies = %+v", got.Replies)
	}
	if len(got.Captures) != 1 || got.Captures[0].Store != "quotes" {
		t.Errorf("compiled captures = %+v", got.Captures)
	}
	// The source says which door it came in by, so a listing can tell a posted
	// scenario from a note-compiled one.
	if got.Source != "api:bot-rules" {
		t.Errorf("source = %q, want api:bot-rules", got.Source)
	}
	if loaded := eng.Scenarios(); len(loaded) != 1 {
		t.Fatalf("the engine holds %d scenarios, want 1", len(loaded))
	}
}

// A posted scenario and a note-compiled one must mean the same thing. They go
// through one parser, so this is true by construction — and this is the check
// that notices if a second path is ever added.
func TestAPostedScenarioMatchesTheSameNote(t *testing.T) {
	h, _ := scenarioServer(t)
	const text = "input \"foo\"\noutput \"bar\"\nrequire \"tag\"\nstore \"quotes\""

	body, status := doJSON(h, "POST", "/api/v1/scenarios",
		`{"name":"bot-rules","text":`+jsonQuote(text)+`}`)
	if status != http.StatusCreated {
		t.Fatalf("POST returned %d: %s", status, body)
	}
	var posted scenario.Scenario
	if err := json.Unmarshal([]byte(body), &posted); err != nil {
		t.Fatal(err)
	}

	fromNote, err := scenario.Parse("bot-rules", "notepadpp:bot rules.txt", text)
	if err != nil {
		t.Fatal(err)
	}
	if len(posted.Replies) != len(fromNote.Replies) || posted.Replies[0] != fromNote.Replies[0] {
		t.Errorf("the two doors disagree:\n  posted %+v\n  note   %+v", posted.Replies, fromNote.Replies)
	}
	if len(posted.Captures) != len(fromNote.Captures) || posted.Captures[0] != fromNote.Captures[0] {
		t.Errorf("the two doors disagree:\n  posted %+v\n  note   %+v", posted.Captures, fromNote.Captures)
	}
}

// A malformed note is refused with the parser's own message, which names the
// line. Restating it in the handler would be a second copy to keep in step.
func TestPostingAMalformedNoteIsRefused(t *testing.T) {
	h, eng := scenarioServer(t)
	body, status := doJSON(h, "POST", "/api/v1/scenarios",
		`{"name":"bot-rules","text":"input \"foo\""}`)
	if status != http.StatusBadRequest {
		t.Fatalf("POST returned %d, want 400: %s", status, body)
	}
	if !strings.Contains(body, "no output") {
		t.Errorf("the error does not say what is wrong: %s", body)
	}
	if len(eng.Scenarios()) != 0 {
		t.Error("a scenario that did not compile was loaded anyway")
	}
}

func TestListAndDeleteScenarios(t *testing.T) {
	h, eng := scenarioServer(t)
	if _, status := doJSON(h, "POST", "/api/v1/scenarios",
		`{"name":"bot-rules","text":"input \"foo\"\noutput \"bar\""}`); status != http.StatusCreated {
		t.Fatalf("POST returned %d", status)
	}

	body, status := doJSON(h, "GET", "/api/v1/scenarios", "")
	if status != http.StatusOK || !strings.Contains(body, "bot-rules") {
		t.Fatalf("GET returned %d: %s", status, body)
	}

	body, status = doJSON(h, "DELETE", "/api/v1/scenarios/bot-rules", "")
	if status != http.StatusOK || !strings.Contains(body, `"removed":1`) {
		t.Fatalf("DELETE returned %d: %s", status, body)
	}
	if len(eng.Scenarios()) != 0 {
		t.Error("the scenario is still loaded after DELETE")
	}
	if _, status = doJSON(h, "DELETE", "/api/v1/scenarios/bot-rules", ""); status != http.StatusNotFound {
		t.Errorf("deleting it twice returned %d, want 404", status)
	}
}

// With the engine off, every route says how to turn it on. A 404 would read
// like the route was never built.
func TestScenarioRoutesSayHowToEnableTheEngine(t *testing.T) {
	srv := New(eventbus.New(64), memstore.New(), module.NewManager(module.Deps{}),
		secrets.Unavailable(errors.New("api test: no secrets")), Config{}, quietLogger())
	h := srv.Handler()
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/v1/scenarios", ""},
		{"POST", "/api/v1/scenarios", `{"name":"x","text":""}`},
		{"GET", "/api/v1/scenarios/stats", ""},
		{"DELETE", "/api/v1/scenarios/x", ""},
	} {
		body, status := doJSON(h, tc.method, tc.path, tc.body)
		if status != http.StatusServiceUnavailable {
			t.Errorf("%s %s returned %d, want 503", tc.method, tc.path, status)
		}
		if !strings.Contains(body, "NEXUSCORE_SCENARIO_ENABLED") {
			t.Errorf("%s %s does not say how to enable the engine: %s", tc.method, tc.path, body)
		}
	}
}

// Posting text with no directives removes the scenario, the way emptying a note
// does. It is a 200 and not a 201: nothing is loaded afterwards, and answering
// "created" would be a lie.
func TestPostingProseUnloadsTheScenario(t *testing.T) {
	h, eng := scenarioServer(t)
	if _, status := doJSON(h, "POST", "/api/v1/scenarios",
		`{"name":"bot-rules","text":"input \"foo\"\noutput \"bar\""}`); status != http.StatusCreated {
		t.Fatal("setup POST failed")
	}
	_, status := doJSON(h, "POST", "/api/v1/scenarios",
		`{"name":"bot-rules","text":"just prose now"}`)
	if status != http.StatusOK {
		t.Errorf("POST of prose returned %d, want 200", status)
	}
	if len(eng.Scenarios()) != 0 {
		t.Error("the scenario is still loaded after being emptied")
	}
}

func TestScenarioStats(t *testing.T) {
	h, _ := scenarioServer(t)
	body, status := doJSON(h, "GET", "/api/v1/scenarios/stats", "")
	if status != http.StatusOK {
		t.Fatalf("GET stats returned %d: %s", status, body)
	}
	for _, field := range []string{"replies", "captures", "refused"} {
		if !strings.Contains(body, field) {
			t.Errorf("stats does not report %q: %s", field, body)
		}
	}
}

// jsonQuote quotes a string for embedding in a request body.
func jsonQuote(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// doJSON drives one request against the mux and returns the body and status.
func doJSON(h http.Handler, method, path, body string) (string, int) {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Body.String(), rec.Code
}

// GET /api/v1/bus reports what the bus is doing. KB-8's remaining half: the
// counters existed in-process and nothing exposed them, so "is this Core losing
// events" could only be answered by reading a log on a machine you may not be
// on.
func TestBusStatsAreReadableOverHTTP(t *testing.T) {
	bus := eventbus.New(2) // tiny, so a drop is one publish away
	srv := New(bus, memstore.New(), module.NewManager(module.Deps{}),
		secrets.Unavailable(errors.New("api test: no secrets")), Config{}, quietLogger())
	h := srv.Handler()

	sub := bus.Subscribe("check.*")
	defer bus.Unsubscribe(sub)

	body, status := doJSON(h, "GET", "/api/v1/bus", "")
	if status != http.StatusOK {
		t.Fatalf("GET /api/v1/bus returned %d: %s", status, body)
	}
	var before busResponse
	if err := json.Unmarshal([]byte(body), &before); err != nil {
		t.Fatal(err)
	}
	if len(before.Subscribers) != 1 || before.Subscribers[0].Pattern != "check.*" {
		t.Fatalf("subscribers = %+v, want the one subscription", before.Subscribers)
	}
	if before.Subscribers[0].Capacity != 2 {
		t.Errorf("capacity = %d, want 2", before.Subscribers[0].Capacity)
	}

	// Overfill it. Nobody is draining, so the bus drops — which is the policy,
	// and the whole point is that it is now visible from outside.
	for i := 0; i < 6; i++ {
		bus.Publish(context.Background(), eventbus.Event{ID: "e", Topic: "check.alive", Source: "test"})
	}

	body, _ = doJSON(h, "GET", "/api/v1/bus", "")
	var after busResponse
	if err := json.Unmarshal([]byte(body), &after); err != nil {
		t.Fatal(err)
	}
	if after.Dropped == 0 {
		t.Fatal("the bus dropped deliveries and /api/v1/bus reports none; " +
			"'is this Core losing events' is unanswerable again")
	}
	if after.Subscribers[0].Dropped == 0 {
		t.Error("the per-subscriber count is zero, so nothing says *who* is behind")
	}
}
