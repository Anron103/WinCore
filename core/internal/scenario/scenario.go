// Package scenario is NexusCore's fourth orchestration component, and the only
// one that builds a payload.
//
// The other three deliberately do not. The bus routes by topic; the rule engine
// republishes a matched payload unchanged; the workflow engine sequences steps
// that each carry the triggering payload through; the scheduler emits an event
// with no payload at all. That refusal is why they are small and why none of
// them is a programming language. It is also why none of them can express
// "when a message contains 'foo', reply 'bar'" — the reply text exists nowhere
// in the triggering event.
//
// This package is that one missing transformation, and it is Core code for the
// same reason the rule engine is (docs/ARCHITECTURE.md §4a): a module may
// publish only into its own "module.<its id>." namespace, so nothing that runs
// as a module can answer one module's output into another module's inbound
// topic.
//
// # Why this does not reopen the door the others closed
//
// The grammar is fixed and five directives wide. There are no expressions, no
// arithmetic, no conditionals, no user-supplied field paths and no way to name
// a topic. A scenario is data — a note someone typed — and the set of things it
// can cause is enumerated in this file rather than assembled at runtime. The
// rule engine stays dumb; this is the one place a payload is constructed, and
// what it can construct is bounded by the language rather than by a sandbox.
//
// docs/SCENARIO_SPEC.md is the contract this implements.
package scenario

import (
	"fmt"
	"regexp"
	"strings"
)

// The five directives. They are the whole language.
const (
	dirInput   = "input"
	dirOutput  = "output"
	dirRequire = "require"
	dirStore   = "store"
	dirGive    = "give"
)

// Limits. Every one of these bounds work done per inbound message, on a
// document a user typed into a note — which is an input nobody reviews.
const (
	// MaxDirectives caps one scenario. The matcher runs every reply and every
	// capture against every inbound message, so this is the multiplier on the
	// hot path.
	MaxDirectives = 64

	// MaxArgument caps one directive's argument. An empty one would match
	// every message; a very long one is a substring scan nobody meant.
	MaxArgument = 200

	// MaxGiveRecords and MaxGiveChars cap what a give may put in one reply.
	// Discord refuses a message over 2000 characters, so an uncapped give on a
	// busy dataset is a reply that always fails to send.
	MaxGiveRecords = 16
	MaxGiveChars   = 1500
)

// nameRE is the shape a scenario name and a dataset name must have. It is
// module.ValidName's expression, for a related reason: a dataset name becomes
// part of a record_type ("scenario.<dataset>"), so a dot in it would redraw
// that namespace, and a scenario name is what an operator types to find one.
var nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// Give is a lookup into what a Capture stored: "give"<dataset>: <selector>"".
//
// Selector is a key (every value filed under it), "#N" (the Nth record, newest
// first, 1-based), or empty (the whole dataset).
type Give struct {
	Dataset  string `json:"dataset"`
	Selector string `json:"selector,omitempty"`
}

// Reply is one input/output pair: when an inbound message contains Input,
// answer with Output.
//
// Output holds any give tokens **verbatim**. They are resolved when the reply
// is built, not when the note is compiled, so a give reflects what is in the
// store now rather than what was there when the note was saved.
type Reply struct {
	Input  string `json:"input"`
	Output string `json:"output"`
}

// Capture is one require/store pair: when an inbound message contains Require,
// file the whole message under key Require in dataset Store.
type Capture struct {
	Require string `json:"require"`
	Store   string `json:"store"`
}

// Scenario is one compiled note.
type Scenario struct {
	// Name identifies the scenario and is the default dataset name for a
	// capture whose store is empty. Derived from the source file's name.
	Name string `json:"name"`

	// Source is where this came from — "notepadpp:bot rules.txt". One source
	// is one scenario: saving the note again replaces it whole.
	Source string `json:"source"`

	Replies  []Reply   `json:"replies,omitempty"`
	Captures []Capture `json:"captures,omitempty"`
}

// Empty reports whether this scenario would do nothing. A note with no
// directives in it is an ordinary note, and the engine ignores it rather than
// holding a scenario that can never fire.
func (s Scenario) Empty() bool { return len(s.Replies) == 0 && len(s.Captures) == 0 }

// Parse compiles the text of one note into a Scenario.
//
// Everything that is not a directive is prose and is ignored, so a scenario
// note is still a note. A note with no directives at all parses cleanly into an
// empty Scenario — that is not an error, it is the ordinary case for every
// other file in the folder.
//
// An error means the note has a directive that could not be understood, and it
// names the line. That is deliberate: the alternative is skipping the line, and
// a note whose rule silently did not load is the failure mode this whole
// system is trying not to have.
func Parse(name, source, text string) (Scenario, error) {
	sc := Scenario{Name: name, Source: source}
	if !nameRE.MatchString(name) {
		return Scenario{}, fmt.Errorf("scenario: name %q is not usable: it must be 1-64 "+
			"characters of lowercase letters, digits and hyphens, starting with a letter", name)
	}

	var (
		directives  int
		pendingIn   string // an input waiting for its output
		pendingReq  string // a require waiting for its store
		pendingLine int
	)

	for i, line := range strings.Split(text, "\n") {
		lineNo := i + 1
		kw, arg, ok, err := directiveOn(line)
		if err != nil {
			return Scenario{}, fmt.Errorf("scenario %s, line %d: %w", name, lineNo, err)
		}
		if !ok {
			continue
		}
		directives++
		if directives > MaxDirectives {
			return Scenario{}, fmt.Errorf("scenario %s: more than %d directives; "+
				"the whole set is matched against every inbound message", name, MaxDirectives)
		}

		switch kw {
		case dirInput:
			if pendingIn != "" {
				return Scenario{}, fmt.Errorf(
					"scenario %s, line %d: input %q follows the input %q on line %d, which has no "+
						"output yet — every input needs the output that answers it",
					name, lineNo, arg, pendingIn, pendingLine)
			}
			if err := checkArg(dirInput, arg); err != nil {
				return Scenario{}, fmt.Errorf("scenario %s, line %d: %w", name, lineNo, err)
			}
			pendingIn, pendingLine = arg, lineNo

		case dirOutput:
			if pendingIn == "" {
				return Scenario{}, fmt.Errorf(
					"scenario %s, line %d: output %q has no input above it to answer",
					name, lineNo, arg)
			}
			// An output may be empty text that is entirely a give, so it is
			// length-capped but not emptiness-checked.
			if len(arg) > MaxArgument {
				return Scenario{}, fmt.Errorf("scenario %s, line %d: output is %d characters, "+
					"over the %d a directive may carry", name, lineNo, len(arg), MaxArgument)
			}
			if _, err := splitGives(arg); err != nil {
				return Scenario{}, fmt.Errorf("scenario %s, line %d: %w", name, lineNo, err)
			}
			sc.Replies = append(sc.Replies, Reply{Input: pendingIn, Output: arg})
			pendingIn = ""

		case dirRequire:
			if pendingReq != "" {
				// A require with no store of its own files into the scenario's
				// own dataset. Two requires in a row is therefore legal and
				// means two captures, not a mistake.
				sc.Captures = append(sc.Captures, Capture{Require: pendingReq, Store: name})
			}
			if err := checkArg(dirRequire, arg); err != nil {
				return Scenario{}, fmt.Errorf("scenario %s, line %d: %w", name, lineNo, err)
			}
			pendingReq, pendingLine = arg, lineNo

		case dirStore:
			if pendingReq == "" {
				return Scenario{}, fmt.Errorf(
					"scenario %s, line %d: store %q has no require above it to say what to capture",
					name, lineNo, arg)
			}
			dataset := strings.TrimSpace(arg)
			if dataset == "" {
				// The documented meaning of store "": this note's own name.
				dataset = name
			}
			if !nameRE.MatchString(dataset) {
				return Scenario{}, fmt.Errorf("scenario %s, line %d: store %q is not usable as a "+
					"dataset name: it must be 1-64 characters of lowercase letters, digits and "+
					"hyphens, starting with a letter (it becomes part of a record type)",
					name, lineNo, dataset)
			}
			sc.Captures = append(sc.Captures, Capture{Require: pendingReq, Store: dataset})
			pendingReq = ""

		case dirGive:
			return Scenario{}, fmt.Errorf(
				"scenario %s, line %d: give is not a directive of its own — it goes inside an "+
					"output, as output \"...give\"<dataset>: <selector>\"\"", name, lineNo)
		}
	}

	if pendingIn != "" {
		return Scenario{}, fmt.Errorf(
			"scenario %s: the input %q on line %d has no output to answer it",
			name, pendingIn, pendingLine)
	}
	if pendingReq != "" {
		sc.Captures = append(sc.Captures, Capture{Require: pendingReq, Store: name})
	}
	return sc, nil
}

// checkArg rejects the two arguments that would misbehave rather than fail: an
// empty trigger matches every message, and an over-long one is a substring scan
// on every message forever.
func checkArg(kw, arg string) error {
	if strings.TrimSpace(arg) == "" {
		return fmt.Errorf("%s has an empty argument, which would match every message", kw)
	}
	if len(arg) > MaxArgument {
		return fmt.Errorf("%s is %d characters, over the %d a directive may carry",
			kw, len(arg), MaxArgument)
	}
	return nil
}

// directiveOn extracts one directive from one line.
//
// The argument is everything between the **first** quote on the line and the
// **last** one, which is what lets a give sit inside another directive's quotes
// the way the notation reads:
//
//	output "last quote: give"quotes: #1""
//
// A line with a directive keyword and no quotes at all is prose (someone
// writing "the input is whatever you type"), not an error — the keyword alone
// is too common a word to treat as a syntax mistake.
func directiveOn(line string) (kw, arg string, ok bool, err error) {
	trimmed := strings.TrimSpace(line)
	for _, k := range []string{dirInput, dirOutput, dirRequire, dirStore, dirGive} {
		rest, found := strings.CutPrefix(trimmed, k)
		if !found {
			continue
		}
		// "inputs" and "requirement" are words, not directives: the keyword has
		// to end here, not run on into a longer word.
		if rest != "" && (isWordByte(rest[0])) {
			continue
		}
		rest = strings.TrimLeft(rest, " \t")
		if !strings.HasPrefix(rest, `"`) {
			return "", "", false, nil // prose that happens to start with the word
		}
		end := strings.LastIndex(rest, `"`)
		if end == 0 {
			return "", "", false, fmt.Errorf("%s has an opening quote and no closing one", k)
		}
		arg = rest[1:end]
		// Two directives on one line ("require \"tag\" store \"quotes\"")
		// would otherwise be swallowed into one argument. Detecting it is one
		// check, because the only legal quote left inside an argument belongs
		// to a give.
		if strings.Contains(withoutGives(arg), `"`) {
			return "", "", false, fmt.Errorf(
				"this line has more than one directive on it; put each on its own line")
		}
		if after := strings.TrimSpace(rest[end+1:]); after != "" {
			return "", "", false, fmt.Errorf("%q follows the closing quote; a directive is the "+
				"whole line", after)
		}
		return k, arg, true, nil
	}
	return "", "", false, nil
}

// isWordByte reports whether b could continue a word, so that "inputs" is not
// read as the directive "input".
func isWordByte(b byte) bool {
	return b == '_' || b == '-' ||
		(b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// giveToken is how a give appears inside another directive's argument.
const giveToken = dirGive + `"`

// splitGives finds every give in one output argument and returns them in the
// order they appear. It is the parser's validation pass; resolveGives does the
// same walk at reply time.
func splitGives(arg string) ([]Give, error) {
	var out []Give
	rest := arg
	for {
		i := strings.Index(rest, giveToken)
		if i < 0 {
			return out, nil
		}
		rest = rest[i+len(giveToken):]
		j := strings.Index(rest, `"`)
		if j < 0 {
			return nil, fmt.Errorf("a give inside this output has no closing quote")
		}
		g, err := parseGive(rest[:j])
		if err != nil {
			return nil, err
		}
		out = append(out, g)
		rest = rest[j+1:]
	}
}

// withoutGives removes every well-formed give token from an argument, so what
// is left can be checked for stray quotes.
func withoutGives(arg string) string {
	var b strings.Builder
	rest := arg
	for {
		i := strings.Index(rest, giveToken)
		if i < 0 {
			b.WriteString(rest)
			return b.String()
		}
		b.WriteString(rest[:i])
		rest = rest[i+len(giveToken):]
		j := strings.Index(rest, `"`)
		if j < 0 {
			b.WriteString(rest)
			return b.String()
		}
		rest = rest[j+1:]
	}
}

// parseGive reads the inside of a give token: "<dataset>: <selector>".
func parseGive(body string) (Give, error) {
	dataset, selector, _ := strings.Cut(body, ":")
	g := Give{Dataset: strings.TrimSpace(dataset), Selector: strings.TrimSpace(selector)}
	if !nameRE.MatchString(g.Dataset) {
		return Give{}, fmt.Errorf("give %q does not name a usable dataset: it must be 1-64 "+
			"characters of lowercase letters, digits and hyphens, starting with a letter — and it "+
			"can only name a dataset some store directive created", body)
	}
	if len(g.Selector) > MaxArgument {
		return Give{}, fmt.Errorf("give %q has a selector of %d characters, over the %d allowed",
			body, len(g.Selector), MaxArgument)
	}
	return g, nil
}

// APISource is the Source for a scenario posted over HTTP rather than compiled
// from a note.
//
// It is prefixed so that a listing says where each scenario came from, and so
// that a posted scenario and a note-compiled one with the same name are
// separate entries rather than one silently replacing the other. A note is
// "<module id>:<path>"; this is "api:<name>".
//
// The prefix is a constant because splitFolderSource compares against it to
// decide whether a scenario has a file to write a capture back into. Two
// spellings of "api" would mean the engine trying to write into a module of
// that name.
func APISource(name string) string { return apiSourcePrefix + ":" + name }

// apiSourcePrefix is the module-id slot of a Source that came from HTTP. No
// module may be called this: module.ValidName permits it, so the collision is
// prevented by it being reserved here and checked in splitFolderSource.
const apiSourcePrefix = "api"

// SlugName turns a file name into a scenario name: the stem, lowercased, with
// every run of unusable characters becoming a single hyphen.
//
// It exists because the name is derived from a file someone saved, and file
// names contain spaces, capitals and punctuation that a record type may not.
// An empty or unusable result is reported rather than substituted, because a
// scenario nobody can name is one nobody can find.
func SlugName(fileName string) (string, error) {
	base := fileName
	if i := strings.LastIndexAny(base, "/\\"); i >= 0 {
		base = base[i+1:]
	}
	if i := strings.LastIndex(base, "."); i > 0 {
		base = base[:i]
	}
	var b strings.Builder
	lastHyphen := false
	for _, r := range strings.ToLower(base) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastHyphen = false
		default:
			if !lastHyphen && b.Len() > 0 {
				b.WriteByte('-')
				lastHyphen = true
			}
		}
	}
	name := strings.Trim(b.String(), "-")
	// A name has to start with a letter: "2026-notes" would be refused by the
	// same rule that protects a record type, and trimming the digits off is
	// worse than saying so.
	if !nameRE.MatchString(name) {
		return "", fmt.Errorf("scenario: %q does not give a usable scenario name (%q); "+
			"name the file with letters, digits and hyphens, starting with a letter",
			fileName, name)
	}
	return name, nil
}
