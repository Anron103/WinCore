package scenario

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"nexuscore/core/internal/enginekit"
	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/store"
)

// SourceName is the Source stamped on every event this engine publishes, so a
// subscriber can say "this came from a scenario" with one comparison. Which
// scenario is in the log line.
const SourceName = "scenario"

// ModuleID is the module_id every captured record is filed under.
//
// It is a constant and not a name from the note, and that is the whole security
// model of give: the reader below is bound to this id and to the
// RecordTypePrefix, so there is no string a note author can type that reaches
// secrets, tasks, events or another module's records. Those are not denied —
// they are unnameable. docs/SCENARIO_AUDIT.md §3.5.
const ModuleID = "scenario"

// RecordTypePrefix namespaces a scenario's datasets inside module_records, so
// "quotes" is stored and read as "scenario.quotes".
const RecordTypePrefix = "scenario."

// Topic suffixes this engine reacts to. They are suffixes rather than full
// topics because the module id in the middle is whatever an operator named the
// instance — the point of KB-45 being fixed is that there can be two of them.
const (
	suffixMessageReceived = ".message_received"
	suffixFileChanged     = ".file_changed"
	suffixReadResult      = ".read_result"
	suffixReadRequest     = ".read_request"
	suffixSendRequest     = ".send_request"
	suffixWriteRequest    = ".write_request"
)

// DefaultMaxRepliesPerMinute bounds how many replies the engine will send
// across all scenarios, per rolling minute.
//
// The rule engine's argument, and it applies harder here: this engine answers
// messages from a channel anyone can type in, and a scenario is a note anyone
// with the folder can write. 30/minute is generous for a bot answering people
// and small enough that a loop — two Cores in one channel, a scenario that
// answers its own bot — is a log line rather than a rate-limit ban.
const DefaultMaxRepliesPerMinute = 30

// MaxScenarios bounds how many scenarios may be loaded at once.
//
// docs/SCENARIO_SPEC.md §7 has stated the number since it was written —
// "Scenarios loaded | 64" — for the reason it states the per-scenario directive
// limit: the matcher runs over every loaded scenario on every inbound message,
// so the cost is the product of the two. Nothing enforced it, and the sources
// come from a folder anybody with the folder can drop files into.
const MaxScenarios = 64

// Config configures New.
type Config struct {
	// Bus is the event bus to subscribe to and publish on. Required.
	Bus *eventbus.Bus

	// Records is where captures are written and where a give reads. Required:
	// a scenario with a store directive and nowhere to put it would fail one
	// message at a time, invisibly.
	Records store.RecordStore

	// Events, when non-nil, persists the reply events this engine publishes,
	// exactly as the HTTP, gRPC, rule and workflow publish paths do.
	Events EventSaver

	// MaxRepliesPerMinute overrides DefaultMaxRepliesPerMinute. A negative
	// value means unlimited, which has to be asked for explicitly.
	//
	// It bounds *actions*, not only replies: a capture spends the same budget,
	// which is what SCENARIO_SPEC.md §6 asks for and what the name predates.
	MaxRepliesPerMinute int

	// MaxActionsTotal bounds how many actions this engine takes for the life of
	// the process. Zero means unlimited. It is the half a per-minute window
	// cannot provide — the control that survives a burst the window merely
	// spreads out — and it is rules.Config.MaxActionsTotal's, deliberately.
	MaxActionsTotal uint64

	// Logger defaults to slog.Default().
	Logger *slog.Logger
}

// EventSaver is enginekit's, named here because it is part of Config's shape.
type EventSaver = enginekit.EventSaver

// Engine holds the compiled scenarios and answers inbound messages with them.
//
// It is an ordinary bus subscriber, so Publish drops for it rather than waiting
// on it (docs/ARCHITECTURE.md §4) — a slow scenario cannot stall a webhook
// handler. Everything it does happens on its own subscription goroutine, which
// is also why a store write inline is safe here.
type Engine struct {
	bus     *eventbus.Bus
	records store.RecordStore
	events  EventSaver
	logger  *slog.Logger

	sub eventbus.Subscription

	limiter *enginekit.Limiter

	mu        sync.RWMutex
	scenarios map[string]Scenario // keyed by Source
	replies   uint64
	captures  uint64

	stopOnce sync.Once
	done     chan struct{}
}

// New builds an Engine and starts it. Call Close to stop it.
func New(cfg Config) (*Engine, error) {
	if cfg.Bus == nil {
		return nil, fmt.Errorf("scenario: Config.Bus is required")
	}
	if cfg.Records == nil {
		return nil, fmt.Errorf("scenario: Config.Records is required")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	limiter := enginekit.NewLimiter(cfg.MaxRepliesPerMinute, DefaultMaxRepliesPerMinute, cfg.MaxActionsTotal)
	perMin, maxTotal := limiter.Limits()

	e := &Engine{
		bus:       cfg.Bus,
		records:   cfg.Records,
		events:    cfg.Events,
		logger:    logger,
		scenarios: map[string]Scenario{},
		limiter:   limiter,
		done:      make(chan struct{}),
	}
	// "*" for the rule engine's reason: the topics this cares about have a
	// module id in the middle, and the set of module ids is configuration.
	e.sub = cfg.Bus.Subscribe("*")
	go e.run()

	logger.Info("scenario: engine started",
		"max_replies_per_minute", perMin, "max_actions_total", maxTotal)
	return e, nil
}

// Close unsubscribes and stops the engine. Safe to call more than once; it
// returns once the goroutine has exited, so nothing can still be in flight.
func (e *Engine) Close() {
	e.stopOnce.Do(func() { e.bus.Unsubscribe(e.sub) })
	<-e.done
}

// Load compiles one note and installs it, replacing whatever that source had
// before. An empty scenario removes the source instead — emptying a note is how
// you turn one off.
//
// Exported so an HTTP route can inject a scenario without a file. The folder
// path and the API are the same door.
func (e *Engine) Load(sc Scenario) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if sc.Empty() {
		if _, had := e.scenarios[sc.Source]; had {
			delete(e.scenarios, sc.Source)
			e.logger.Info("scenario: removed", "source", sc.Source)
		}
		return
	}
	// Replacing a source is always allowed — editing a note at the ceiling must
	// not be the thing that breaks. Adding one past it is not.
	if _, replacing := e.scenarios[sc.Source]; !replacing && len(e.scenarios) >= MaxScenarios {
		e.logger.Warn("scenario: not loaded; the loaded-scenario ceiling is reached",
			"name", sc.Name, "source", sc.Source, "loaded", len(e.scenarios), "max", MaxScenarios)
		return
	}
	e.scenarios[sc.Source] = sc
	e.logger.Info("scenario: loaded", "name", sc.Name, "source", sc.Source,
		"replies", len(sc.Replies), "captures", len(sc.Captures))
}

// Remove unloads every scenario with this name and reports how many that was.
//
// By *name* and not by source, because a name is what an operator has: it is
// what the admin surface lists and what a give's dataset defaults to. Two
// scenarios can share one — the engine keys on source, so notes at
// "notes/a.txt" and "archive/a.txt" both compile to "a" and both run — and
// removing "what the name means" is more honest than picking one of them.
//
// A note-compiled scenario removed this way is not gone for good: the note is
// still on disk and comes back on the next save or the next boot census. That
// is the folder being the source of truth, working as designed.
func (e *Engine) Remove(name string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	removed := 0
	for source, sc := range e.scenarios {
		if sc.Name == name {
			delete(e.scenarios, source)
			removed++
			e.logger.Info("scenario: removed", "name", name, "source", source)
		}
	}
	return removed
}

// Scenarios returns what is loaded, in source order, for an admin surface and
// for tests.
//
// The sort is not cosmetic. This is also dispatch order in onMessage, and
// ranging the map gave a different one on every message: SCENARIO_SPEC.md §2.1
// promises "first match wins", which needs an order the note author can see.
// Source is that order — it is the note's path, which is what they wrote.
func (e *Engine) Scenarios() []Scenario {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]Scenario, 0, len(e.scenarios))
	for _, sc := range e.scenarios {
		out = append(out, sc)
	}
	slices.SortFunc(out, func(a, b Scenario) int { return strings.Compare(a.Source, b.Source) })
	return out
}

// Stats reports replies sent, captures written and actions refused by the
// engine's own limit.
func (e *Engine) Stats() (replies, captures, refused uint64) {
	_, refused, _ = e.limiter.Counts()
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.replies, e.captures, refused
}

func (e *Engine) run() {
	defer close(e.done)
	for evt := range e.sub.C() {
		e.dispatch(context.Background(), evt)
	}
}

func (e *Engine) dispatch(ctx context.Context, evt eventbus.Event) {
	switch {
	case strings.HasSuffix(evt.Topic, suffixFileChanged):
		e.onFileChanged(ctx, evt)
	case strings.HasSuffix(evt.Topic, suffixReadResult):
		e.onReadResult(evt)
	case strings.HasSuffix(evt.Topic, suffixMessageReceived):
		e.onMessage(ctx, evt)
	}
}

// fileChanged is the half of a folder module's file_changed this engine reads.
// It carries a hash and a size and deliberately not the file's content, which
// is why a read has to follow it at all.
type fileChanged struct {
	Path string `json:"path"`
	Op   string `json:"op"`
}

// opDeleted is the one op that must not be answered with a read: the file is
// gone, so the read fails and the module publishes a read_result carrying an
// error, which onReadResult drops. Asking is a wasted round trip per delete.
//
// A scenario whose note is deleted goes on running — that is KB-53, and it is
// unchanged here. Unloading it is a decision about what a deleted note means,
// not a consequence of who issues the read.
const opDeleted = "deleted"

// onFileChanged asks the module that announced a change to read the file back.
//
// A file_changed carries a hash, never content, so something has to ask for the
// bytes before a note can compile. That ask used to be an operator-written rule,
// and every way of getting it wrong was silent: no rule at all; a rule matching
// `created` against a Notepad++ save that reports `modified`; a note already on
// disk, announced as `existing`, needing a second rule; and that second rule
// being uncreatable in time, because rules load from PostgreSQL before modules
// start. The engine wants the bytes, is in-process, and is subscribed before any
// module starts — so it asks. MANUAL_TESTS.md §9.3 was three screens about one
// of those four.
//
// Only file_changed, not note_changed: the vault is the far end of the B1
// transfer, so the same note arrives there as a copy, and reading it too would
// compile a second scenario with the same name from a different source — one
// message captured twice, appended to two files.
//
// This cannot storm. A folder module announces a change once, its own writes
// are suppressed by the write guard, and a read_result produces no file_changed.
//
// ponytail: no de-duplication by hash. A boot census over N files is N reads,
// which is the cost NEXUSCORE_<ID>_ANNOUNCE_EXISTING already carries and why it
// is off by default. If a folder gets big enough to hurt, remember the last hash
// compiled per source and skip the read when it has not moved.
func (e *Engine) onFileChanged(ctx context.Context, evt eventbus.Event) {
	var fc fileChanged
	if err := json.Unmarshal(evt.Payload, &fc); err != nil {
		return // not a file_changed shape; not ours to complain about
	}
	if fc.Path == "" || fc.Op == opDeleted {
		return
	}
	moduleID := topicModuleID(evt.Topic)
	if moduleID == "" {
		return
	}
	payload, err := json.Marshal(map[string]string{"path": fc.Path})
	if err != nil {
		return
	}
	out := eventbus.Event{
		ID:        enginekit.NewEventID(),
		Topic:     "module." + moduleID + suffixReadRequest,
		Source:    SourceName,
		Payload:   payload,
		CreatedAt: time.Now().UTC(),
	}
	e.bus.Publish(ctx, out)
	if e.events != nil {
		if err := e.events.SaveEvent(ctx, out); err != nil {
			e.logger.Error("scenario: asked for a file but failed to persist the request",
				"module", moduleID, "path", fc.Path, "event", out.ID, "error", err)
		}
	}
	e.logger.Debug("scenario: asked to read a changed file",
		"module", moduleID, "path", fc.Path, "op", fc.Op)
}

// readResult is the half of a folder module's read_result this engine reads.
// It is declared here rather than imported because a module's payload types
// live in the module's own package, which Core may not import — the same
// boundary that keeps a module out of core/internal.
type readResult struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Error   string `json:"error,omitempty"`
}

// onReadResult compiles a note that has just been read.
//
// **Every** read_result is a candidate, and a file with no directives in it
// compiles to an empty scenario and is ignored. That is what makes the folder
// the injection path the plan asks for: saving a note is how a scenario gets
// in, with no separate registration step and nothing to keep in sync with the
// file.
func (e *Engine) onReadResult(evt eventbus.Event) {
	var res readResult
	if err := json.Unmarshal(evt.Payload, &res); err != nil {
		return // not a read result shape; not ours to complain about
	}
	if res.Error != "" || res.Path == "" {
		return
	}
	moduleID := topicModuleID(evt.Topic)
	if moduleID == "" {
		// Not a "module.<id>.read_result", so there is no folder module to
		// address. Without this the source became ":path", which
		// splitFolderSource then rejects when a capture tries to write back —
		// with no log line, so the note simply stopped receiving its captures.
		e.logger.Debug("scenario: read result on a topic with no module id; ignored",
			"topic", evt.Topic, "path", res.Path)
		return
	}
	source := moduleID + ":" + res.Path

	name, err := SlugName(res.Path)
	if err != nil {
		// Only worth a line if the file actually holds directives — otherwise
		// every oddly-named file in the folder logs on every save.
		if probe, _ := Parse("probe", source, res.Content); !probe.Empty() {
			e.logger.Warn("scenario: a note with directives could not be named", "error", err)
		}
		return
	}
	sc, err := Parse(name, source, res.Content)
	if err != nil {
		// A note that was a working scenario and is now broken keeps running
		// the old one. Replacing it with nothing would mean a typo silently
		// switches a bot off, and the log line is the only thing anyone gets.
		e.logger.Warn("scenario: note did not compile; keeping the previous version if there was one",
			"source", source, "error", err)
		return
	}
	e.Load(sc)
}

// onMessage is the whole runtime: one inbound message against every loaded
// scenario.
func (e *Engine) onMessage(ctx context.Context, evt eventbus.Event) {
	fields, err := decodeObject(evt.Payload)
	if err != nil {
		return
	}
	// A bot's own message must never trigger anything. Two Cores in one
	// channel, or a scenario whose output contains its own input, is otherwise
	// an unbounded conversation between machines — and the per-minute limit
	// would only slow it down.
	if asBool(fields["author_bot"]) {
		return
	}
	content, ok := asString(fields["content"])
	if !ok || content == "" {
		return
	}
	haystack := strings.ToLower(content)
	moduleID := topicModuleID(evt.Topic)
	if moduleID == "" {
		// A rule republish or a webhook topic can end ".message_received"
		// without being under "module.". Answering it published the malformed
		// "module..send_request", spent a reply budget slot and persisted a
		// junk event. onFileChanged has guarded this since it was written.
		e.logger.Debug("scenario: message on a topic with no module id; ignored",
			"topic", evt.Topic)
		return
	}

	replied := false
	for _, sc := range e.Scenarios() {
		// Captures first and all of them: a message can be filed under several
		// keys, and storing is not exclusive with replying.
		for _, c := range sc.Captures {
			if !strings.Contains(haystack, strings.ToLower(c.Require)) {
				continue
			}
			e.capture(ctx, sc, c, moduleID, content, fields)
		}
		// First reply wins. Answering one message twice is never what anyone
		// meant, and "every match" makes note order significant in a way the
		// author cannot see.
		//
		// A flag, not a return: returning here left the whole handler, so every
		// scenario after the one that replied lost its captures — and which
		// scenarios those were changed on every message, because dispatch order
		// was map order. Replying is exclusive; capturing was never meant to be.
		if replied {
			continue
		}
		for _, r := range sc.Replies {
			if !strings.Contains(haystack, strings.ToLower(r.Input)) {
				continue
			}
			e.reply(ctx, sc, r, moduleID, evt)
			replied = true
			break
		}
	}
}

// capturedRecord is what a store directive files. The key is the require word,
// which is what a give selects on.
type capturedRecord struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Source string `json:"source"`
	Author string `json:"author,omitempty"`
	At     string `json:"at"`
}

func (e *Engine) capture(ctx context.Context, sc Scenario, c Capture, moduleID, content string, fields map[string]json.RawMessage) {
	// A capture spends the same budget a reply does. It used to spend none: it
	// wrote a record and published a write_request per matching message, checking
	// nothing, so the restore SCENARIO_SPEC.md §6 names by hand — "a folder
	// restore replaying a thousand notes must not become a thousand Discord
	// messages" — was a thousand appends with only the reply half bounded.
	if ok, reason := e.limiter.Allow(); !ok {
		_, n, _ := e.limiter.Counts()
		if n == 1 || n%100 == 0 {
			e.logger.Warn("scenario: capture refused by the engine's own limit; nothing was stored",
				"reason", reason, "scenario", sc.Name, "dataset", c.Store, "refused_so_far", n)
		}
		return
	}

	author, _ := asString(fields["author_username"])
	payload, err := json.Marshal(capturedRecord{
		Key:    c.Require,
		Value:  content,
		Source: moduleID,
		Author: author,
		At:     time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		e.logger.Error("scenario: encode capture", "scenario", sc.Name, "error", err)
		return
	}
	if _, err := e.records.SaveRecord(ctx, store.Record{
		ModuleID:   ModuleID,
		RecordType: RecordTypePrefix + c.Store,
		Payload:    payload,
	}); err != nil {
		e.logger.Error("scenario: capture was not stored", "scenario", sc.Name,
			"dataset", c.Store, "key", c.Require, "error", err)
		return
	}
	e.mu.Lock()
	e.captures++
	e.mu.Unlock()
	e.logger.Debug("scenario: captured", "scenario", sc.Name, "dataset", c.Store, "key", c.Require)

	// The record is the data; this is the display. Only after the store
	// succeeded, so the note never shows a capture the database does not have.
	e.noteCapture(ctx, sc, content)
}

// noteCapture writes the capture back into the note that asked for it, as the
// line docs/SCENARIO_SPEC.md draws:
//
//	require "tag"
//	store "quotes"
//	  { they tagged as pawns }
//
// # Why an append and not a write
//
// This engine does not keep the note's text. It could — onReadResult has it —
// but a copy held in Core goes stale the moment somebody types in the editor
// that is sitting open on that file, and replaying it would erase their edit.
// Appending asks the module that owns the folder to read what is actually there
// one instant before it writes, so the only thing this package has to know is
// the line it wants added. It also keeps the note's text out of
// GET /api/v1/scenarios, which would otherwise start returning whole documents.
//
// # Why this cannot loop
//
// The write produces a file change, and the folder module's own write guard
// suppresses it (fingerprint plus a 5s window, verified in folderkit's tests and
// by step 15 of scenario-test.sh). But suppression is not what bounds this:
// a capture fires on an inbound *message*, never on a file change, so even a
// guard that missed entirely would recompile the note once and stop. The
// appended line is prose to the parser — it starts with "{", which is not a
// directive — so recompiling changes nothing.
func (e *Engine) noteCapture(ctx context.Context, sc Scenario, content string) {
	moduleID, path, ok := splitFolderSource(sc.Source)
	if !ok {
		// A scenario posted over HTTP has no file to write into. The capture is
		// in the database either way; there is simply nothing to display it in.
		return
	}
	payload, err := json.Marshal(map[string]any{
		"path":    path,
		"content": captureLine(content),
		"append":  true,
	})
	if err != nil {
		e.logger.Error("scenario: encode capture line", "scenario", sc.Name, "error", err)
		return
	}
	out := eventbus.Event{
		ID:        enginekit.NewEventID(),
		Topic:     "module." + moduleID + suffixWriteRequest,
		Source:    SourceName,
		Payload:   payload,
		CreatedAt: time.Now().UTC(),
	}
	e.bus.Publish(ctx, out)
	if e.events != nil {
		if err := e.events.SaveEvent(ctx, out); err != nil {
			e.logger.Error("scenario: wrote a capture back but failed to persist the event",
				"scenario", sc.Name, "event", out.ID, "error", err)
		}
	}
	e.logger.Debug("scenario: capture appended to the note", "scenario", sc.Name,
		"module", moduleID, "path", path)
}

// captureLine renders one captured message as the single note line it becomes.
//
// **Every newline is collapsed to a space, and that is a security property, not
// tidiness.** The captured text is a message a stranger typed into a chat
// channel. A message containing a newline followed by `output "…"` would append
// a line that the parser reads as a directive on the next compile — an author
// who wrote `require "tag"` would find their bot answering words they never
// wrote. Collapsed to one line, the text always sits behind the leading "{",
// which no directive can start with, so there is nothing to escape.
//
// The length cap is MaxGiveChars for the reason it already exists: it is this
// package's standing answer to "how much user text may we put somewhere", and a
// second number would be a second thing to keep in step.
func captureLine(content string) string {
	one := strings.Join(strings.Fields(content), " ")
	if len(one) > MaxGiveChars {
		cut := MaxGiveChars
		for cut > 0 && !isRuneStart(one[cut]) {
			cut--
		}
		one = one[:cut] + "…"
	}
	return "  { " + one + " }\n"
}

// splitFolderSource pulls the module id and path out of a folder-compiled
// scenario's Source ("notepadpp:bot rules.txt").
//
// A source from the HTTP door is "api:<name>" (APISource), which names no file
// and is reported as not a folder source rather than being written to a module
// called "api".
func splitFolderSource(source string) (moduleID, path string, ok bool) {
	moduleID, path, ok = strings.Cut(source, ":")
	if !ok || moduleID == "" || moduleID == apiSourcePrefix || path == "" {
		return "", "", false
	}
	return moduleID, path, true
}

// reply builds and publishes the answer.
//
// The reply payload is **the inbound payload with its content replaced**. That
// is the one decision that keeps module-specific knowledge out of Core: Discord
// routes on channel_id and Telegram on chat_id, and both are already in the
// message this is answering, so carrying the object through and swapping one
// field addresses the reply correctly without this package knowing either name.
// Fields a module does not recognise are ignored on its side, which is the
// additive-only rule the proto contract already states.
func (e *Engine) reply(ctx context.Context, sc Scenario, r Reply, moduleID string, evt eventbus.Event) {
	if ok, reason := e.limiter.Allow(); !ok {
		_, n, _ := e.limiter.Counts()
		if n == 1 || n%100 == 0 {
			e.logger.Warn("scenario: reply refused by the engine's own limit; nothing was sent",
				"reason", reason, "scenario", sc.Name, "refused_so_far", n)
		}
		return
	}

	text := e.resolveGives(ctx, sc, r.Output)
	if strings.TrimSpace(text) == "" {
		// A reply that is only a give over an empty dataset. Sending nothing is
		// right: Discord refuses an empty message, and an "I have nothing"
		// filler is this package inventing words nobody wrote.
		e.logger.Debug("scenario: reply resolved to empty; nothing sent",
			"scenario", sc.Name, "input", r.Input)
		return
	}

	fields, err := decodeObject(evt.Payload)
	if err != nil {
		return
	}
	encoded, err := json.Marshal(text)
	if err != nil {
		return
	}
	fields["content"] = encoded
	// Telegram's send_request reads "text"; Discord's reads "content". The
	// inbound message carries "content" on both, so setting both is what makes
	// one scenario drive both without naming either module here.
	fields["text"] = encoded
	payload, err := json.Marshal(fields)
	if err != nil {
		e.logger.Error("scenario: encode reply", "scenario", sc.Name, "error", err)
		return
	}

	out := eventbus.Event{
		ID:        enginekit.NewEventID(),
		Topic:     "module." + moduleID + suffixSendRequest,
		Source:    SourceName,
		Payload:   payload,
		CreatedAt: time.Now().UTC(),
	}
	e.bus.Publish(ctx, out)
	if e.events != nil {
		if err := e.events.SaveEvent(ctx, out); err != nil {
			e.logger.Error("scenario: replied but failed to persist",
				"scenario", sc.Name, "event", out.ID, "error", err)
		}
	}
	e.mu.Lock()
	e.replies++
	e.mu.Unlock()
	e.logger.Debug("scenario: replied", "scenario", sc.Name, "input", r.Input, "topic", out.Topic)
}

// resolveGives replaces every give token in an output with what the store has
// now. A give naming a dataset that does not exist resolves to empty and is
// logged — a bot that says "ERROR: dataset not found" in a channel is worse
// than one that says less than it meant to.
func (e *Engine) resolveGives(ctx context.Context, sc Scenario, out string) string {
	var b strings.Builder
	rest := out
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
			b.WriteString(rest) // unreachable: Parse rejected it
			return b.String()
		}
		g, err := parseGive(rest[:j])
		if err == nil {
			b.WriteString(e.lookup(ctx, sc, g))
		}
		rest = rest[j+1:]
	}
}

// lookup answers one give from module_records.
//
// It reads only ModuleID and only record types under RecordTypePrefix, both
// of which are constants here. A note cannot widen that.
func (e *Engine) lookup(ctx context.Context, sc Scenario, g Give) string {
	// Read more than MaxGiveRecords so that selecting by key still has
	// something to filter; the cap below is on what is *said*, not on what is
	// looked at.
	//
	// ponytail: filtering by key in Go rather than in the query. RecordStore
	// has no predicate and adding one is a Store-interface change for both
	// backends; revisit if a dataset ever holds enough rows for this to matter.
	recs, err := e.records.ListRecords(ctx, ModuleID, RecordTypePrefix+g.Dataset, 200)
	if err != nil {
		e.logger.Warn("scenario: give could not be answered", "scenario", sc.Name,
			"dataset", g.Dataset, "error", err)
		return ""
	}

	byIndex := strings.HasPrefix(g.Selector, "#")
	var values []string
	for _, rec := range recs {
		var cr capturedRecord
		if err := json.Unmarshal(rec.Payload, &cr); err != nil {
			continue
		}
		// An empty selector and an index selector both take the whole dataset;
		// anything else is a key.
		if g.Selector != "" && !byIndex && !strings.EqualFold(cr.Key, g.Selector) {
			continue
		}
		values = append(values, cr.Value)
	}
	if byIndex {
		i, err := strconv.Atoi(strings.TrimPrefix(g.Selector, "#"))
		if err != nil || i < 1 || i > len(values) {
			return ""
		}
		values = values[i-1 : i]
	}
	return join(values)
}

// join caps what a give may put in one message. Discord refuses a message over
// 2000 characters, so an uncapped give is a reply that always fails to send.
func join(values []string) string {
	if len(values) == 0 {
		return ""
	}
	extra := 0
	if len(values) > MaxGiveRecords {
		extra = len(values) - MaxGiveRecords
		values = values[:MaxGiveRecords]
	}
	out := strings.Join(values, "\n")
	if len(out) > MaxGiveChars {
		// Cut on a rune boundary: a message truncated mid-rune is invalid
		// UTF-8, which Discord and Telegram both reject.
		cut := MaxGiveChars
		for cut > 0 && !isRuneStart(out[cut]) {
			cut--
		}
		out = out[:cut]
		extra++
	}
	if extra > 0 {
		out += fmt.Sprintf("\n…(%d more)", extra)
	}
	return out
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// topicModuleID pulls the module id out of "module.<id>.<verb>". It returns ""
// for anything else, and every caller has already matched a suffix that only
// module topics carry.
func topicModuleID(topic string) string {
	rest, ok := strings.CutPrefix(topic, "module.")
	if !ok {
		return ""
	}
	id, _, ok := strings.Cut(rest, ".")
	if !ok {
		return ""
	}
	return id
}

// decodeObject keeps every value as raw JSON. That is deliberate and not
// laziness: a Telegram chat id is an int64 and a Discord snowflake is a string
// of digits, and round-tripping either through a Go any turns it into a float64
// and loses the last digits. Raw bytes in, raw bytes out, one field replaced.
func decodeObject(payload []byte) (map[string]json.RawMessage, error) {
	if len(payload) == 0 {
		return nil, fmt.Errorf("scenario: empty payload")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, fmt.Errorf("scenario: payload is not a JSON object")
	}
	return fields, nil
}

func asString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func asBool(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var b bool
	return json.Unmarshal(raw, &b) == nil && b
}
