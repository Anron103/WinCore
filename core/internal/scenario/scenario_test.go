package scenario

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/store"
	"nexuscore/core/internal/store/memstore"
)

// The note from docs/SCENARIO_SPEC.md §3, compiled. If this drifts, the
// document is wrong or this is — either way somebody has to look.
const specNote = `# bot rules

Anything not a directive is just prose. This paragraph is ignored.

input "foo"
output "bar"

input "status"
output "last quote: give"quotes: #1""

require "tag"
store "quotes"
`

func TestParseTheDocumentedNote(t *testing.T) {
	sc, err := Parse("bot-rules", "notepadpp:bot rules.txt", specNote)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(sc.Replies) != 2 {
		t.Fatalf("replies = %d, want 2: %+v", len(sc.Replies), sc.Replies)
	}
	if sc.Replies[0] != (Reply{Input: "foo", Output: "bar"}) {
		t.Errorf("first reply = %+v", sc.Replies[0])
	}
	if sc.Replies[1].Output != `last quote: give"quotes: #1"` {
		t.Errorf("a give inside an output was not kept verbatim: %q", sc.Replies[1].Output)
	}
	if len(sc.Captures) != 1 || sc.Captures[0] != (Capture{Require: "tag", Store: "quotes"}) {
		t.Errorf("captures = %+v", sc.Captures)
	}
}

// Prose is not a directive. A note is a note, and the words "input" and "store"
// turn up in ordinary sentences.
func TestParseIgnoresProse(t *testing.T) {
	for _, text := range []string{
		"the input is whatever you type",
		"inputs are listed below",
		"# store",
		"store your notes here",
		"",
	} {
		sc, err := Parse("notes", "src", text)
		if err != nil {
			t.Errorf("Parse(%q): %v", text, err)
			continue
		}
		if !sc.Empty() {
			t.Errorf("Parse(%q) found directives: %+v", text, sc)
		}
	}
}

// A malformed note is refused with its line named, rather than half-loaded.
// Half a scenario is the failure this system is built not to have.
func TestParseRefusesMalformed(t *testing.T) {
	for _, tc := range []struct{ name, text, wantIn string }{
		{"input with no output", `input "foo"`, "no output"},
		{"output with no input", `output "bar"`, "no input"},
		{"two inputs in a row", "input \"a\"\ninput \"b\"", "no output yet"},
		{"store with no require", `store "quotes"`, "no require"},
		{"empty trigger", `input ""` + "\n" + `output "x"`, "match every message"},
		{"unclosed quote", `input "foo`, "no closing one"},
		{"two directives on one line", `require "tag" store "quotes"`, "own line"},
		{"give as its own directive", `give "quotes: tag"`, "goes inside an output"},
		{"give names nothing usable", "input \"a\"\noutput \"give\"\"\"", "usable dataset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse("notes", "src", tc.text)
			if err == nil {
				t.Fatalf("accepted %q", tc.text)
			}
			if !strings.Contains(err.Error(), tc.wantIn) {
				t.Errorf("error %q does not explain the problem (want %q in it)", err, tc.wantIn)
			}
		})
	}
}

// store "" means this note's own name, and a require with no store at all means
// the same. Both are in the spec and neither is guessable from the code.
func TestParseDefaultsTheDatasetToTheNoteName(t *testing.T) {
	for _, text := range []string{"require \"tag\"\nstore \"\"", `require "tag"`} {
		sc, err := Parse("bot-rules", "src", text)
		if err != nil {
			t.Fatalf("Parse(%q): %v", text, err)
		}
		if len(sc.Captures) != 1 || sc.Captures[0].Store != "bot-rules" {
			t.Errorf("Parse(%q) captures = %+v, want store bot-rules", text, sc.Captures)
		}
	}
}

func TestSlugName(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"bot rules.txt", "bot-rules"},
		{"notes/Bot Rules.md", "bot-rules"},
		{"a__b.txt", "a-b"},
		{"plain", "plain"},
	} {
		got, err := SlugName(tc.in)
		if err != nil {
			t.Errorf("SlugName(%q): %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("SlugName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	// A name that cannot be a record type is reported, not silently repaired.
	for _, bad := range []string{"2026-notes.txt", "....txt", "!.md"} {
		if got, err := SlugName(bad); err == nil {
			t.Errorf("SlugName(%q) = %q, want an error", bad, got)
		}
	}
}

// --- engine ---------------------------------------------------------------

func newTestEngine(t *testing.T) (*Engine, *eventbus.Bus, store.Store) {
	t.Helper()
	bus := eventbus.New(64)
	st := memstore.New()
	e, err := New(Config{Bus: bus, Records: st, Logger: quiet()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(e.Close)
	return e, bus, st
}

// waitFor drains a subscription until a matching event arrives or the
// subscription is closed. The engine acts on its own goroutine, so a test that
// asserts immediately after publishing is a test that passes by luck.
func waitFor(t *testing.T, sub eventbus.Subscription, topic string) (eventbus.Event, bool) {
	t.Helper()
	timeout := time.After(2 * time.Second)
	for {
		select {
		case evt, ok := <-sub.C():
			if !ok {
				return eventbus.Event{}, false
			}
			if evt.Topic == topic {
				return evt, true
			}
		case <-timeout:
			return eventbus.Event{}, false
		}
	}
}

func TestAMessageContainingTheInputIsAnswered(t *testing.T) {
	e, bus, _ := newTestEngine(t)
	sc, err := Parse("bot-rules", "notepadpp:bot rules.txt", "input \"foo\"\noutput \"bar\"")
	if err != nil {
		t.Fatal(err)
	}
	e.Load(sc)

	sub := bus.Subscribe("module.discord.send_request")
	defer bus.Unsubscribe(sub)

	// The spec's own example: the input is a substring, in the middle of a word.
	bus.Publish(context.Background(), eventbus.Event{
		ID: "1", Topic: "module.discord.message_received", Source: "discord",
		Payload: []byte(`{"channel_id":"123","content":"man go to foobir","author_bot":false}`),
	})

	evt, ok := waitFor(t, sub, "module.discord.send_request")
	if !ok {
		t.Fatal("no reply was published")
	}
	var got map[string]any
	if err := json.Unmarshal(evt.Payload, &got); err != nil {
		t.Fatalf("reply payload: %v", err)
	}
	if got["content"] != "bar" {
		t.Errorf("content = %v, want bar", got["content"])
	}
	// The routing field has to survive, or the reply goes nowhere. This is the
	// whole reason the reply is built from the inbound payload.
	if got["channel_id"] != "123" {
		t.Errorf("channel_id = %v, want 123 — the reply would not be addressed", got["channel_id"])
	}
}

// A large Telegram chat id must survive the round trip exactly. Decoding a
// payload through `any` turns it into a float64 and loses the last digits,
// which addresses the reply to a chat that does not exist — and it would look
// like a Telegram problem, not like this.
func TestALargeChatIDSurvivesTheReply(t *testing.T) {
	e, bus, _ := newTestEngine(t)
	sc, _ := Parse("bot-rules", "src", "input \"foo\"\noutput \"bar\"")
	e.Load(sc)

	sub := bus.Subscribe("module.telegram.send_request")
	defer bus.Unsubscribe(sub)

	bus.Publish(context.Background(), eventbus.Event{
		ID: "1", Topic: "module.telegram.message_received", Source: "telegram",
		Payload: []byte(`{"chat_id":-1001234567890123456,"content":"foo","author_bot":false}`),
	})

	evt, ok := waitFor(t, sub, "module.telegram.send_request")
	if !ok {
		t.Fatal("no reply was published")
	}
	if !strings.Contains(string(evt.Payload), `-1001234567890123456`) {
		t.Errorf("chat id did not survive: %s", evt.Payload)
	}
	// Telegram's send_request reads "text"; Discord's reads "content".
	if !strings.Contains(string(evt.Payload), `"text":"bar"`) {
		t.Errorf("no text field for Telegram: %s", evt.Payload)
	}
}

// A bot's own message must never trigger anything, or two Cores in one channel
// talk to each other until the rate limit stops them.
func TestABotsOwnMessageTriggersNothing(t *testing.T) {
	e, bus, _ := newTestEngine(t)
	sc, _ := Parse("bot-rules", "src", "input \"foo\"\noutput \"bar\"")
	e.Load(sc)

	sub := bus.Subscribe("module.discord.send_request")
	defer bus.Unsubscribe(sub)

	bus.Publish(context.Background(), eventbus.Event{
		ID: "1", Topic: "module.discord.message_received", Source: "discord",
		Payload: []byte(`{"channel_id":"1","content":"foo","author_bot":true}`),
	})

	if evt, ok := waitForBriefly(sub, "module.discord.send_request"); ok {
		t.Fatalf("a bot's message was answered: %s", evt.Payload)
	}
}

func TestCaptureAndGiveRoundTrip(t *testing.T) {
	e, bus, st := newTestEngine(t)
	sc, err := Parse("bot-rules", "src",
		"require \"tag\"\nstore \"quotes\"\ninput \"status\"\noutput \"last: give\"quotes: tag\"\"")
	if err != nil {
		t.Fatal(err)
	}
	e.Load(sc)

	sub := bus.Subscribe("module.discord.send_request")
	defer bus.Unsubscribe(sub)

	bus.Publish(context.Background(), eventbus.Event{
		ID: "1", Topic: "module.discord.message_received", Source: "discord",
		Payload: []byte(`{"channel_id":"1","content":"they tagged as pawns","author_bot":false}`),
	})

	// The capture lands in module_records under scenario.quotes and nowhere
	// else. Polled, because the engine stores on its own goroutine.
	var recs []store.Record
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		recs, _ = st.ListRecords(context.Background(), ModuleID, RecordTypePrefix+"quotes", 10)
		if len(recs) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(recs) != 1 {
		t.Fatalf("records = %d, want 1", len(recs))
	}
	var cr capturedRecord
	if err := json.Unmarshal(recs[0].Payload, &cr); err != nil {
		t.Fatal(err)
	}
	if cr.Key != "tag" || cr.Value != "they tagged as pawns" {
		t.Errorf("record = %+v", cr)
	}

	// And a give reads it back.
	bus.Publish(context.Background(), eventbus.Event{
		ID: "2", Topic: "module.discord.message_received", Source: "discord",
		Payload: []byte(`{"channel_id":"1","content":"status?","author_bot":false}`),
	})
	evt, ok := waitFor(t, sub, "module.discord.send_request")
	if !ok {
		t.Fatal("no reply to the give")
	}
	if !strings.Contains(string(evt.Payload), "they tagged as pawns") {
		t.Errorf("give did not resolve: %s", evt.Payload)
	}
}

// B5: a capture appears in the note that asked for it, as an append addressed
// to the module the note lives in — not to the module the message came from.
func TestACaptureIsWrittenBackIntoTheNote(t *testing.T) {
	e, bus, _ := newTestEngine(t)
	sc, err := Parse("bot-rules", "notepadpp:bot rules.txt", "require \"tag\"\nstore \"quotes\"")
	if err != nil {
		t.Fatal(err)
	}
	e.Load(sc)

	sub := bus.Subscribe("module.notepadpp.write_request")
	defer bus.Unsubscribe(sub)

	// The message arrives on discord; the note lives in notepadpp. Getting this
	// wrong sends the append to whichever chat module happened to be talking.
	bus.Publish(context.Background(), eventbus.Event{
		ID: "1", Topic: "module.discord.message_received", Source: "discord",
		Payload: []byte(`{"channel_id":"1","content":"they tagged as pawns","author_bot":false}`),
	})

	evt, ok := waitFor(t, sub, "module.notepadpp.write_request")
	if !ok {
		t.Fatal("no capture was written back to the note")
	}
	var got struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Append  bool   `json:"append"`
	}
	if err := json.Unmarshal(evt.Payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.Path != "bot rules.txt" {
		t.Errorf("path = %q, want %q", got.Path, "bot rules.txt")
	}
	if !got.Append {
		t.Error("the write was not an append; it would replace the note with one line")
	}
	if want := "  { they tagged as pawns }\n"; got.Content != want {
		t.Errorf("content = %q, want %q", got.Content, want)
	}
}

// A scenario posted over HTTP has no file to write into, and must not produce a
// write_request addressed to a module called "api".
func TestAnAPIScenariosCaptureWritesNoNote(t *testing.T) {
	e, bus, st := newTestEngine(t)
	sc, err := Parse("bot-rules", APISource("bot-rules"), "require \"tag\"\nstore \"quotes\"")
	if err != nil {
		t.Fatal(err)
	}
	e.Load(sc)

	sub := bus.Subscribe("module.*")
	defer bus.Unsubscribe(sub)

	bus.Publish(context.Background(), eventbus.Event{
		ID: "1", Topic: "module.discord.message_received", Source: "discord",
		Payload: []byte(`{"channel_id":"1","content":"they tagged as pawns","author_bot":false}`),
	})

	// The capture still lands in the store — it is only the display that has
	// nowhere to go.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if recs, _ := st.ListRecords(context.Background(), ModuleID, RecordTypePrefix+"quotes", 10); len(recs) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for {
		select {
		case evt := <-sub.C():
			if strings.HasSuffix(evt.Topic, suffixWriteRequest) {
				t.Fatalf("a scenario with no file published %s", evt.Topic)
			}
		case <-time.After(200 * time.Millisecond):
			return
		}
	}
}

// The capture line is built from a message a stranger typed. A newline in it
// would append a *second* line to the note, and a parser reading the note next
// time would compile it — so a chat message could add directives to somebody
// else's scenario. Collapsed to one line there is nothing to escape, because
// the line always begins with "{" and no directive can.
func TestACaptureCannotInjectADirectiveIntoTheNote(t *testing.T) {
	const attack = "tag\noutput \"owned by the channel\"\ninput \"hello\""
	line := captureLine(attack)

	if strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") {
		t.Fatalf("the capture line is not one line: %q", line)
	}
	// The real assertion: whatever it looks like, the parser must find no
	// directive in it.
	sc, err := Parse("bot-rules", "notepadpp:n.txt", "require \"tag\"\nstore \"quotes\"\n"+line)
	if err != nil {
		t.Fatalf("a note carrying a capture line no longer compiles: %v", err)
	}
	if len(sc.Replies) != 0 {
		t.Errorf("a chat message added %d reply directive(s) to the note: %+v", len(sc.Replies), sc.Replies)
	}
	if len(sc.Captures) != 1 {
		t.Errorf("captures = %d, want the author's 1", len(sc.Captures))
	}
}

// And it cannot grow the note without bound either: one message is one bounded
// line, whatever was typed.
func TestACaptureLineIsCapped(t *testing.T) {
	line := captureLine(strings.Repeat("a", MaxGiveChars*3))
	if len(line) > MaxGiveChars+16 {
		t.Errorf("a capture line is %d bytes; a long message would bloat the note", len(line))
	}
	if !strings.HasSuffix(line, "}\n") {
		t.Errorf("the capture line lost its shape when truncated: %q", line[len(line)-16:])
	}
}

// The negative case, and the one that matters most: a give can only name a
// dataset a store directive created. There is no note that reads a secret, a
// task, an event or another module's records, because the reader is bound to
// this package's own module id and record-type prefix.
func TestGiveCannotReachAnotherModulesRecords(t *testing.T) {
	e, bus, st := newTestEngine(t)

	// Something else's data, in the same table.
	if _, err := st.SaveRecord(context.Background(), store.Record{
		ModuleID: "telegram", RecordType: "credentials",
		Payload: []byte(`{"key":"tag","value":"SECRET-TELEGRAM-DATA"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveRecord(context.Background(), store.Record{
		ModuleID: ModuleID, RecordType: "credentials", // no scenario. prefix
		Payload: []byte(`{"key":"tag","value":"SECRET-UNPREFIXED"}`),
	}); err != nil {
		t.Fatal(err)
	}

	sc, err := Parse("bot-rules", "src", "input \"go\"\noutput \"got: give\"credentials: tag\"\"")
	if err != nil {
		t.Fatal(err)
	}
	e.Load(sc)

	sub := bus.Subscribe("module.discord.send_request")
	defer bus.Unsubscribe(sub)

	bus.Publish(context.Background(), eventbus.Event{
		ID: "1", Topic: "module.discord.message_received", Source: "discord",
		Payload: []byte(`{"channel_id":"1","content":"go","author_bot":false}`),
	})

	evt, ok := waitFor(t, sub, "module.discord.send_request")
	if !ok {
		t.Fatal("no reply at all — this test needs the reply to happen and be empty of secrets")
	}
	if strings.Contains(string(evt.Payload), "SECRET") {
		t.Fatalf("a give reached data it must not: %s", evt.Payload)
	}
}

// A note that stops compiling keeps the version that worked. A typo must not
// silently switch a bot off.
func TestABrokenNoteDoesNotUnloadTheWorkingOne(t *testing.T) {
	e, bus, _ := newTestEngine(t)
	good, _ := json.Marshal(readResult{Path: "bot rules.txt", Content: "input \"foo\"\noutput \"bar\""})
	bus.Publish(context.Background(), eventbus.Event{
		ID: "1", Topic: "module.notepadpp.read_result", Source: "notepadpp", Payload: good,
	})
	waitUntil(t, func() bool { return len(e.Scenarios()) == 1 }, "the note to load")

	broken, _ := json.Marshal(readResult{Path: "bot rules.txt", Content: `input "foo"`})
	bus.Publish(context.Background(), eventbus.Event{
		ID: "2", Topic: "module.notepadpp.read_result", Source: "notepadpp", Payload: broken,
	})
	time.Sleep(100 * time.Millisecond)
	if got := e.Scenarios(); len(got) != 1 || len(got[0].Replies) != 1 {
		t.Fatalf("a broken save changed what is loaded: %+v", got)
	}
}

// An emptied note removes its scenario — that is how you turn one off.
func TestAnEmptiedNoteRemovesItsScenario(t *testing.T) {
	e, bus, _ := newTestEngine(t)
	good, _ := json.Marshal(readResult{Path: "bot rules.txt", Content: "input \"foo\"\noutput \"bar\""})
	bus.Publish(context.Background(), eventbus.Event{
		ID: "1", Topic: "module.notepadpp.read_result", Source: "notepadpp", Payload: good,
	})
	waitUntil(t, func() bool { return len(e.Scenarios()) == 1 }, "the note to load")

	empty, _ := json.Marshal(readResult{Path: "bot rules.txt", Content: "just prose now"})
	bus.Publish(context.Background(), eventbus.Event{
		ID: "2", Topic: "module.notepadpp.read_result", Source: "notepadpp", Payload: empty,
	})
	waitUntil(t, func() bool { return len(e.Scenarios()) == 0 }, "the scenario to be removed")
}

func TestGiveOutputIsCapped(t *testing.T) {
	long := make([]string, MaxGiveRecords+5)
	for i := range long {
		long[i] = "value"
	}
	got := join(long)
	if !strings.Contains(got, "(5 more)") {
		t.Errorf("record cap not applied: %q", got)
	}
	if n := len(join([]string{strings.Repeat("x", MaxGiveChars*2)})); n > MaxGiveChars+32 {
		t.Errorf("character cap not applied: %d chars", n)
	}
}

// quiet keeps the engine's own warnings out of the test output; every test
// here asserts on behaviour, and two of them provoke a log line on purpose.
// A changed file has to be asked for, because file_changed carries a hash and
// never the bytes. The engine issues that read itself; before it did, the ask
// was an operator-written rule and every way of getting it wrong was silent —
// no rule, a rule matching only `created` against a save that reports
// `modified`, or a rule created after the boot census had already fired.
//
// The op here is `existing`, which is the boot census: the case the rule engine
// served worst, because the rule had to exist before the module started.
func TestAChangedFileIsReadWithoutAnOperatorWritingARule(t *testing.T) {
	_, bus, _ := newTestEngine(t)

	sub := bus.Subscribe("module.notepadpp.read_request")
	defer bus.Unsubscribe(sub)

	bus.Publish(context.Background(), eventbus.Event{
		ID: "1", Topic: "module.notepadpp.file_changed", Source: "notepadpp",
		Payload: []byte(`{"path":"bot rules.txt","op":"existing","size":42,"hash":"abc"}`),
	})

	evt, ok := waitFor(t, sub, "module.notepadpp.read_request")
	if !ok {
		t.Fatal("no read_request was published; a note already on disk can never compile")
	}
	var got map[string]string
	if err := json.Unmarshal(evt.Payload, &got); err != nil {
		t.Fatalf("read_request payload: %v", err)
	}
	if got["path"] != "bot rules.txt" {
		t.Errorf("path = %q, want %q — the module would read the wrong file", got["path"], "bot rules.txt")
	}
	if evt.Source != SourceName {
		t.Errorf("source = %q, want %q", evt.Source, SourceName)
	}
}

// A saved file reports `modified`, not `created`, whenever the editor rewrites
// it — which Notepad++ does. That single fact is what made the old rule
// (`op == created`) fail against a real editor while passing every test, so it
// gets its own assertion rather than being folded into the case above.
func TestASavedFileIsReadWhateverOpItReports(t *testing.T) {
	_, bus, _ := newTestEngine(t)

	sub := bus.Subscribe("module.notepadpp.read_request")
	defer bus.Unsubscribe(sub)

	for _, op := range []string{"created", "modified", "existing"} {
		bus.Publish(context.Background(), eventbus.Event{
			ID: "1", Topic: "module.notepadpp.file_changed", Source: "notepadpp",
			Payload: []byte(`{"path":"note.txt","op":"` + op + `"}`),
		})
		if _, ok := waitFor(t, sub, "module.notepadpp.read_request"); !ok {
			t.Errorf("op %q produced no read_request", op)
		}
	}
}

// A deleted file must not be read: the read fails, the module answers with an
// error, and the round trip bought nothing. Asserting the negative is what
// stops a "read everything" fix from becoming a wasted request per delete.
func TestADeletedFileIsNotRead(t *testing.T) {
	_, bus, _ := newTestEngine(t)

	sub := bus.Subscribe("module.notepadpp.read_request")
	defer bus.Unsubscribe(sub)

	bus.Publish(context.Background(), eventbus.Event{
		ID: "1", Topic: "module.notepadpp.file_changed", Source: "notepadpp",
		Payload: []byte(`{"path":"gone.txt","op":"deleted"}`),
	})

	if _, ok := waitForBriefly(sub, "module.notepadpp.read_request"); ok {
		t.Error("a deleted file was read back")
	}
}

// The vault is the far end of the B1 transfer, so the note arrives there as a
// copy. Reading it too would compile a second scenario with the same name from
// a different source, and one typed message would then be captured twice and
// appended to two files. This is the assertion that keeps that from being
// re-introduced by someone generalising file_changed to "any folder module".
func TestTheVaultCopyIsNotCompiledAsASecondScenario(t *testing.T) {
	_, bus, _ := newTestEngine(t)

	sub := bus.Subscribe("module.obsidian.read_request")
	defer bus.Unsubscribe(sub)

	bus.Publish(context.Background(), eventbus.Event{
		ID: "1", Topic: "module.obsidian.note_changed", Source: "obsidian",
		Payload: []byte(`{"path":"bot rules.txt","op":"created"}`),
	})

	if _, ok := waitForBriefly(sub, "module.obsidian.read_request"); ok {
		t.Error("the vault copy was read back, which compiles the same note twice")
	}
}

func quiet() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// waitForBriefly is waitFor's negative form: it asserts nothing arrives, so it
// waits a short fixed time rather than a long one.
func waitForBriefly(sub eventbus.Subscription, topic string) (eventbus.Event, bool) {
	for {
		select {
		case evt, ok := <-sub.C():
			if !ok {
				return eventbus.Event{}, false
			}
			if evt.Topic == topic {
				return evt, true
			}
		case <-time.After(250 * time.Millisecond):
			return eventbus.Event{}, false
		}
	}
}

func waitUntil(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// ---------------------------------------------------------------- BUG-02

// Scenarios() ranged a map, so what it returned — and with it dispatch order
// and GET /api/v1/scenarios — was a different order on every call. Checked 200
// times because the failure is random: one call proves nothing either way.
func TestScenariosAreReturnedInOneStableOrder(t *testing.T) {
	e, _, _ := newTestEngine(t)
	var want []string
	for _, n := range []string{"h", "c", "a", "g", "b", "f", "d", "e"} {
		sc, err := Parse("note-"+n, "notepadpp:"+n+".txt", "input \"foo\"\noutput \"bar\"")
		if err != nil {
			t.Fatal(err)
		}
		e.Load(sc)
		want = append(want, sc.Source)
	}
	slices.Sort(want)

	for i := range 200 {
		var got []string
		for _, sc := range e.Scenarios() {
			got = append(got, sc.Source)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("call %d returned %v, want %v", i, got, want)
		}
	}
}

// The reply path returned from onMessage rather than from the reply loop, so
// every scenario dispatched after the one that replied lost its captures —
// silently, and only when more than one scenario was loaded. Nothing in this
// file loaded two until now.
//
// Twenty messages rather than one for the reason above: before the fix the
// order was map order, so a single message captured about half the time.
func TestAScenarioSortedAfterTheReplyStillCaptures(t *testing.T) {
	// Unlimited on purpose: this is about dispatch order, and every message
	// here spends two actions — one reply and one capture — so the default
	// budget would answer a different question.
	bus := eventbus.New(64)
	st := memstore.New()
	e, err := New(Config{Bus: bus, Records: st, Logger: quiet(), MaxRepliesPerMinute: -1})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(e.Close)
	for _, sc := range []struct{ name, src, body string }{
		{"a-reply", "notepadpp:a.txt", "input \"foo\"\noutput \"bar\""},
		{"z-capture", "notepadpp:z.txt", "require \"foo\"\nstore \"seen\""},
	} {
		parsed, err := Parse(sc.name, sc.src, sc.body)
		if err != nil {
			t.Fatal(err)
		}
		e.Load(parsed)
	}

	const messages = 20
	for i := range messages {
		bus.Publish(context.Background(), eventbus.Event{
			ID: strconv.Itoa(i), Topic: "module.discord.message_received", Source: "discord",
			Payload: []byte(`{"channel_id":"1","content":"foo","author_bot":false}`),
		})
	}

	var recs []store.Record
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		recs, _ = st.ListRecords(context.Background(), ModuleID, RecordTypePrefix+"seen", messages+1)
		if len(recs) >= messages {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(recs) != messages {
		t.Fatalf("captures = %d, want %d: a scenario sorting after the one that replied lost them",
			len(recs), messages)
	}
}

// The other half of "first match wins": which reply that is must not depend on
// map order either. The earlier source answers, every time.
func TestTheEarlierSourceIsTheOneThatReplies(t *testing.T) {
	for i := range 20 {
		e, bus, _ := newTestEngine(t)
		for _, sc := range []struct{ name, src, out string }{
			{"a-note", "notepadpp:a.txt", "from-a"},
			{"b-note", "notepadpp:b.txt", "from-b"},
		} {
			parsed, err := Parse(sc.name, sc.src, "input \"foo\"\noutput \""+sc.out+"\"")
			if err != nil {
				t.Fatal(err)
			}
			e.Load(parsed)
		}
		sub := bus.Subscribe("module.discord.send_request")
		bus.Publish(context.Background(), eventbus.Event{
			ID: "1", Topic: "module.discord.message_received", Source: "discord",
			Payload: []byte(`{"channel_id":"1","content":"foo","author_bot":false}`),
		})
		evt, ok := waitFor(t, sub, "module.discord.send_request")
		bus.Unsubscribe(sub)
		if !ok {
			t.Fatalf("run %d: no reply was published", i)
		}
		if !strings.Contains(string(evt.Payload), "from-a") {
			t.Fatalf("run %d: %s replied, want the earlier source", i, evt.Payload)
		}
	}
}

// ---------------------------------------------------------------- BUG-10

// allow() was called only on the reply path. A capture wrote a record and
// published a write_request per matching message, checking nothing — so the
// folder restore SCENARIO_SPEC.md §6 names by hand ("a thousand notes must not
// become a thousand Discord messages") was a thousand appends and a thousand
// writes, with only replies bounded.
func TestCapturesSpendTheSameBudgetAsReplies(t *testing.T) {
	bus := eventbus.New(64)
	st := memstore.New()
	e, err := New(Config{Bus: bus, Records: st, Logger: quiet(), MaxRepliesPerMinute: 3})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(e.Close)

	sc, err := Parse("only-captures", "notepadpp:c.txt", "require \"foo\"\nstore \"seen\"")
	if err != nil {
		t.Fatal(err)
	}
	e.Load(sc)

	const messages = 12
	for i := range messages {
		bus.Publish(context.Background(), eventbus.Event{
			ID: strconv.Itoa(i), Topic: "module.discord.message_received", Source: "discord",
			Payload: []byte(`{"channel_id":"1","content":"foo","author_bot":false}`),
		})
	}

	var captures, refused uint64
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, captures, refused = e.Stats()
		if captures+refused >= messages {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if captures != 3 || refused != messages-3 {
		t.Fatalf("captures = %d, refused = %d over %d messages with a budget of 3", captures, refused, messages)
	}
}

// SCENARIO_SPEC.md §7 has always said "Scenarios loaded | 64" and nothing
// enforced it: Load took an unbounded number of sources from a folder anyone
// with the folder can drop files into, and the matcher runs over every one of
// them on every inbound message.
func TestLoadStopsAtTheScenarioCeiling(t *testing.T) {
	e, _, _ := newTestEngine(t)
	for i := range MaxScenarios + 10 {
		sc, err := Parse("note", fmt.Sprintf("notepadpp:%03d.txt", i), "input \"foo\"\noutput \"bar\"")
		if err != nil {
			t.Fatal(err)
		}
		e.Load(sc)
	}
	if n := len(e.Scenarios()); n != MaxScenarios {
		t.Fatalf("loaded %d scenarios, want the ceiling of %d", n, MaxScenarios)
	}

	// Editing a note that is already loaded must still work at the ceiling —
	// otherwise the limit turns into "your scenarios are now frozen".
	sc, err := Parse("note", "notepadpp:000.txt", "input \"foo\"\noutput \"changed\"")
	if err != nil {
		t.Fatal(err)
	}
	e.Load(sc)
	for _, got := range e.Scenarios() {
		if got.Source == "notepadpp:000.txt" && got.Replies[0].Output != "changed" {
			t.Fatal("replacing a loaded scenario at the ceiling was refused")
		}
	}
}

// ---------------------------------------------------------------- BUG-13

// onMessage and onReadResult took topicModuleID(evt.Topic) and used it without
// checking, where onFileChanged already guards. Any event on a topic ending
// ".message_received" that is not under "module." — a rule republish, a webhook
// topic — made the engine publish the malformed "module..send_request", consume
// a reply budget slot and persist a junk event. On the read path the source
// became ":path", which splitFolderSource then rejects with no log line, so
// captures for that note silently stop being written back.
func TestAnEventOutsideTheModuleNamespaceIsIgnored(t *testing.T) {
	e, bus, _ := newTestEngine(t)
	sc, err := Parse("bot-rules", "notepadpp:a.txt", "input \"foo\"\noutput \"bar\"")
	if err != nil {
		t.Fatal(err)
	}
	e.Load(sc)

	sub := bus.Subscribe("*")
	defer bus.Unsubscribe(sub)

	// A message on a topic with no module id, then a read result the same way.
	bus.Publish(context.Background(), eventbus.Event{
		ID: "1", Topic: "webhook.message_received", Source: "webhook",
		Payload: []byte(`{"channel_id":"1","content":"foo","author_bot":false}`),
	})
	bus.Publish(context.Background(), eventbus.Event{
		ID: "2", Topic: "rules.read_result", Source: "rules",
		Payload: []byte(`{"path":"note.txt","content":"input \"zzz\"\noutput \"nope\""}`),
	})
	// Then one that is addressed properly. The engine handles events in order
	// on one goroutine, so this reply arriving means both of the above are done
	// — which is what makes asserting an absence meaningful.
	bus.Publish(context.Background(), eventbus.Event{
		ID: "3", Topic: "module.discord.message_received", Source: "discord",
		Payload: []byte(`{"channel_id":"1","content":"foo","author_bot":false}`),
	})
	if _, ok := waitFor(t, sub, "module.discord.send_request"); !ok {
		t.Fatal("the properly addressed message was not answered")
	}

	replies, _, _ := e.Stats()
	if replies != 1 {
		t.Errorf("replies = %d, want 1: an event with no module id spent a budget slot", replies)
	}
	if n := len(e.Scenarios()); n != 1 {
		t.Errorf("scenarios = %d, want 1: a read result with no module id loaded one under \":path\"", n)
	}
}
