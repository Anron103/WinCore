package main

import (
	"encoding/json"
	"errors"
	"fmt"
)

// The two topics this module owns. Both sit in the "module.<module_id>."
// namespace the contract requires (Core rejects anything else on publish —
// see proto/module.proto, Event.topic).
var (
	// topicFileChanged carries one change inside the watched folder, published
	// by this module. Payload is a JSON fileChanged.
	topicFileChanged = "module." + moduleID + ".file_changed"

	// topicWriteRequest is the request to write one file into the watched
	// folder. This module subscribes to it; anything on the bus may publish it.
	// Payload is a JSON writeRequest.
	topicWriteRequest = "module." + moduleID + ".write_request"

	// topicReadRequest asks for the contents of one file in the watched
	// folder. This module subscribes to it; anything on the bus may publish it.
	// Payload is a JSON readRequest.
	//
	// It exists because file_changed announces that a file changed and cannot
	// say what is in it — a size and a hash, deliberately, so that saving a
	// large file does not put its bytes on the bus and into the event store for
	// every subscriber. Something that wants the contents has to ask, and this
	// is the asking. docs/SCENARIO_SPEC.md §5.
	topicReadRequest = "module." + moduleID + ".read_request"

	// topicReadResult answers one read_request. Payload is a JSON readResult.
	topicReadResult = "module." + moduleID + ".read_result"
)

// The four kinds of change this module reports. They are the filesystem's
// vocabulary, not Notepad++'s: this module watches a folder and has no idea
// what Notepad++ is doing with the file, or whether it is even open.
const (
	opCreated  = "created"
	opModified = "modified"
	opDeleted  = "deleted"
	opRenamed  = "renamed"

	// opExisting is not a change. It is how a file that was *already there* at
	// Start is announced, so a consumer whose behaviour comes out of a file
	// knows about it after a restart without somebody re-saving it. See
	// folder.walkExisting.
	opExisting = "existing"
)

// fileChanged is the JSON payload of a topicFileChanged event.
//
//	{"path": "src/main.c", "op": "modified",
//	 "size": 1183, "hash": "9f86d0…"}
//	{"path": "old/scratch.txt", "op": "deleted"}
//
// path is the one field always present and is what a consumer keys on — it is
// also the field Plan H requires. The rest are additive, mirroring the rule the
// proto contract states, so fields can be added later without breaking an
// existing consumer.
type fileChanged struct {
	// Path is the file's location relative to the watched folder, always with
	// forward slashes whatever the host OS. Notepad++ is a Windows program and
	// this module targets Windows, but the spelling on the bus is the one the
	// Obsidian module established, so a consumer written against one works
	// against the other.
	Path string `json:"path"`

	// Op is what happened: created, modified, deleted or renamed. A rename is
	// reported against the path the file left; its arrival at the new path is
	// a separate created event, because that is all the OS tells us.
	Op string `json:"op"`

	// Size is the file's size in bytes. Omitted for a deletion, and for a file
	// that could no longer be read when the event was published.
	Size int64 `json:"size,omitempty"`

	// Hash is the SHA-256 of the file's contents, hex-encoded. It lets a
	// consumer tell a real edit from a save that changed nothing, and it is
	// what this module itself compares against to avoid announcing its own
	// writes. Omitted for a deletion, for an unreadable file, and for a file
	// larger than maxHashBytes.
	Hash string `json:"hash,omitempty"`
}

// writeRequest is the JSON payload of a topicWriteRequest event: the inbound
// half of this module's contract. Publish one of these onto Core's bus and
// this module writes the file.
//
//	{"path": "notes/from-telegram.txt", "content": "line one\nline two\n"}
//
// Both fields are required to be present; content may be the empty string,
// because creating an empty file is a legitimate thing to ask for. Unknown
// fields are ignored, so fields can be added later without breaking an
// existing publisher.
type writeRequest struct {
	// Path is where to write, relative to the watched folder, forward-slash
	// separated — the same form file_changed publishes, so a consumer can feed
	// one straight back. It is validated before anything touches the disk: see
	// cleanRelPath for exactly what is refused and why.
	Path string `json:"path"`

	// Content is the file's complete new contents. This is a whole-file write,
	// not an append or a patch: whatever is at Path is replaced.
	//
	// Note what this cannot express: Notepad++ may have this very file open in
	// a tab with unsaved edits, and nothing here can know that. See README.md,
	// Known limits.
	Content string `json:"content"`
}

// errEmptyWriteRequest reports a payload that carried no JSON at all, which is
// worth distinguishing from a well-formed but invalid one.
var errEmptyWriteRequest = errors.New("write request: payload is empty")

// parseWriteRequest decodes and validates one write request, returning the
// path in its cleaned folder-relative form. It returns a descriptive error
// rather than a partially-filled request, so a malformed event is logged and
// dropped before anything is written — the folder holds user data, and the one
// thing this module must never do is write somewhere it was not asked to.
func parseWriteRequest(payload []byte) (writeRequest, error) {
	if len(payload) == 0 {
		return writeRequest{}, errEmptyWriteRequest
	}
	var req writeRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return writeRequest{}, fmt.Errorf("write request: invalid JSON: %w", err)
	}
	// An *absent* content field is refused; an empty one is honoured. The
	// distinction is the whole point, and it is not pedantry: file_changed
	// carries {path, op, size, hash} and no content, so a rule wired straight
	// from it to this topic used to arrive here, unmarshal cleanly, and write an
	// empty file over the user's data with nothing logged anywhere. An empty
	// file is a legitimate thing to ask for and a missing field is not a way to
	// ask for one. docs/SCENARIO_AUDIT.md §2.1.
	var probe struct {
		Content *string `json:"content"`
	}
	if err := json.Unmarshal(payload, &probe); err != nil || probe.Content == nil {
		return writeRequest{}, errors.New("write request: content is required; a payload " +
			"with no content field would silently write an empty file (did a rule forward a " +
			"file_changed or note_changed event here? those carry a hash, not the contents — " +
			"ask for them with a read_request first)")
	}
	clean, err := cleanRelPath(req.Path)
	if err != nil {
		return writeRequest{}, fmt.Errorf("write request: %w", err)
	}
	req.Path = clean
	return req, nil
}

// readRequest is the JSON payload of a topicReadRequest event: ask for one
// file's contents.
//
//	{"path": "notes/handoff.txt"}
//
// Unknown fields are ignored, which is what lets a file_changed payload be
// forwarded here unchanged — it carries path plus op, size and hash, and this
// needs only the path. That is deliberate: it means the announce-then-read
// chain is two plain republishes and needs nothing that can build a payload.
type readRequest struct {
	Path string `json:"path"`
}

// readResult is the JSON payload of a topicReadResult event.
//
//	{"path": "notes/handoff.txt", "content": "hello\n", "event_id": "9f8…"}
//	{"path": "gone.txt", "event_id": "9f8…", "error": "open …: no such file"}
//
// The field names are writeRequest's on purpose: a read_result forwarded
// unchanged to another module's write_request is the file-copy hop, with no
// payload building anywhere in it. Renaming either half breaks that, which is
// what scenario-test.sh step 9 exists to notice.
type readResult struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	// EventID echoes the id of the read_request this answers, which is the
	// correlation convention proto/README.md states and workflows.Step expects.
	EventID string `json:"event_id,omitempty"`
	// Error is non-empty when the file could not be read; Content is then
	// empty. It is reported rather than swallowed so that a consumer can tell
	// "empty file" from "no file", and it is a field rather than a silence
	// because silence is what made the original defect invisible.
	Error string `json:"error,omitempty"`
}

// parseReadRequest decodes and validates one read request, returning the path
// in its cleaned folder-relative form. It refuses exactly what parseWriteRequest
// refuses — the containment rules are about which files this module may touch,
// and reading the wrong one is a disclosure where writing it is a corruption.
func parseReadRequest(payload []byte) (readRequest, error) {
	if len(payload) == 0 {
		return readRequest{}, errors.New("read request: payload is empty")
	}
	var req readRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return readRequest{}, fmt.Errorf("read request: invalid JSON: %w", err)
	}
	clean, err := cleanRelPath(req.Path)
	if err != nil {
		return readRequest{}, fmt.Errorf("read request: %w", err)
	}
	req.Path = clean
	return req, nil
}

// mergeOp folds a newly-observed op into the one already pending for the same
// path within the debounce window, so that one save reported by the OS as a
// burst of events becomes one event on the bus.
//
// The rule is "what finally happened to this file": a removal or a rename
// wins, because it is the last word on where the file is; a creation survives
// the writes that follow it, because a file written the instant it appears was
// created, not modified.
func mergeOp(prev, next string) string {
	switch {
	case prev == "":
		return next
	case next == opDeleted || next == opRenamed:
		return next
	case prev == opDeleted || prev == opRenamed:
		// The path came back inside the same window — a delete-and-rewrite,
		// which is one of the ways an editor saves a file. It is a creation,
		// not a deletion, and reporting the deletion would be actively
		// misleading.
		return opCreated
	case prev == opCreated:
		return opCreated
	default:
		return next
	}
}
