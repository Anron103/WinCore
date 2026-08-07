package api

import (
	"encoding/json"
	"net/http"

	"nexuscore/core/internal/scenario"
)

// scenarios.go is the second door onto the scenario engine. The first is a
// watched folder: save a note, and the read chain compiles it. That works and
// is the design's premise — the note is the source of truth — so this exists
// for the cases the folder cannot serve: a Core whose folder modules are on
// another machine, a dashboard that wants to show what is loaded, and anyone
// who would rather POST than save a file. docs/ORDER_OF_WORK.md B4.
//
// Every route is behind the admin bearer token, wrapped in main.go with the
// rest. A scenario makes Core answer messages and write records, so authoring
// one is at least as privileged as writing a rule.
//
// # Why POST takes note *text* and not a compiled document
//
// The engine's whole contract is "this note means this behaviour". If this
// route accepted an already-compiled document — replies and captures as JSON
// arrays — there would be two ways to produce a scenario and only one of them
// would go through the parser. The two would drift, and the drift would show up
// as a bot behaving differently depending on how its rules got in.
//
// So the body carries the same text a note carries, and the response is the
// compiled result. One parser, one meaning, and "identical to one saved as a
// note" is true by construction rather than by testing.

// maxScenarioBodyBytes caps a posted note. scenario.MaxDirectives already
// bounds what a scenario may *do*; this bounds what may be sent before anything
// is parsed. A note is prose and a handful of directives.
const maxScenarioBodyBytes = 256 << 10 // 256 KiB

// scenarioRequest is a scenario as it arrives: a name and the note's text.
type scenarioRequest struct {
	// Name identifies the scenario and is the default dataset for a capture
	// whose store is empty. Required — unlike a note, which derives it from the
	// file name, there is no file here to derive it from.
	Name string `json:"name"`

	// Text is the note. Everything that is not a directive is prose and is
	// ignored, exactly as in a file.
	Text string `json:"text"`
}

// scenariosUnavailable answers every scenario route when the engine is off,
// saying how to turn it on. A 503 with an instruction beats a 404 that reads
// like the route was never built.
func (s *Server) scenariosUnavailable(w http.ResponseWriter) bool {
	if s.scenarioEngine != nil {
		return false
	}
	s.writeError(w, http.StatusServiceUnavailable,
		"the scenario engine is not enabled: start Core with NEXUSCORE_SCENARIO_ENABLED=true")
	return true
}

// handleListScenarios is GET /api/v1/scenarios. It returns what is loaded right
// now, from both doors — a note-compiled scenario and a posted one are the same
// kind of thing and are listed together, distinguishable by their source.
func (s *Server) handleListScenarios(w http.ResponseWriter, r *http.Request) {
	if s.scenariosUnavailable(w) {
		return
	}
	got := s.scenarioEngine.Scenarios()
	if got == nil {
		got = []scenario.Scenario{} // serialize as [] rather than null
	}
	s.writeJSON(w, http.StatusOK, got)
}

// handleCreateScenario is POST /api/v1/scenarios.
//
// It replaces whatever was posted under the same name before, which is what a
// note does when it is saved again. Posting text with no directives in it
// removes the scenario — the same way emptying a note does.
func (s *Server) handleCreateScenario(w http.ResponseWriter, r *http.Request) {
	if s.scenariosUnavailable(w) {
		return
	}
	var body scenarioRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxScenarioBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		s.writeError(w, http.StatusBadRequest, decodeErrorMessage(err,
			`expected {"name":"bot-rules","text":"input \"foo\"\noutput \"bar\""}`))
		return
	}

	sc, err := scenario.Parse(body.Name, scenario.APISource(body.Name), body.Text)
	if err != nil {
		// Parse's messages name the line and say what is wrong. Quoting them
		// verbatim is the point: restating them here would be a second copy to
		// keep in step with the first.
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.scenarioEngine.Load(sc)
	if sc.Empty() {
		// Honest about what happened: the request was well-formed and the
		// result is that nothing is loaded under that name.
		s.writeJSON(w, http.StatusOK, sc)
		return
	}
	s.writeJSON(w, http.StatusCreated, sc)
}

// handleDeleteScenario is DELETE /api/v1/scenarios/{name}.
//
// It removes every scenario with that name, and says how many that was. Two can
// share a name: the engine keys on *source*, so a note at `notes/a.txt` and one
// at `archive/a.txt` both compile to "a" and both run. Deleting one of them by
// name and guessing which would be worse than deleting what the name means.
//
// Deleting a note-compiled scenario is not permanent. The note is still on
// disk, and the next time it is saved — or the next census after a restart — it
// comes back. That is the folder being the source of truth, working as
// intended; to remove one for good, empty the note.
func (s *Server) handleDeleteScenario(w http.ResponseWriter, r *http.Request) {
	if s.scenariosUnavailable(w) {
		return
	}
	name := r.PathValue("name")
	if name == "" {
		s.writeError(w, http.StatusBadRequest, "missing scenario name")
		return
	}
	removed := s.scenarioEngine.Remove(name)
	if removed == 0 {
		s.writeError(w, http.StatusNotFound, "no scenario with that name is loaded")
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]int{"removed": removed})
}

// handleScenarioStats is GET /api/v1/scenarios/stats: replies sent, captures
// written, and actions the engine refused by its own limit.
//
// It answers "why did my bot stop replying" with something other than "read the
// log", which is the same reason GET /api/v1/rules/budget exists.
func (s *Server) handleScenarioStats(w http.ResponseWriter, r *http.Request) {
	if s.scenariosUnavailable(w) {
		return
	}
	replies, captures, refused := s.scenarioEngine.Stats()
	s.writeJSON(w, http.StatusOK, map[string]uint64{
		"replies":  replies,
		"captures": captures,
		"refused":  refused,
	})
}
