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
	// topicNoteChanged carries one change inside the vault, published by this
	// module. Payload is a JSON noteChanged.
	topicNoteChanged = "module." + moduleID + ".note_changed"

	// topicWriteRequest is the request to write one note into the vault. This
	// module subscribes to it; anything on the bus may publish it. Payload is
	// a JSON writeRequest.
	topicWriteRequest = "module." + moduleID + ".write_request"

	// topicReadRequest asks for the contents of one note in the vault. This
	// module subscribes to it; anything on the bus may publish it. Payload is a
	// JSON readRequest.
	//
	// It exists because note_changed announces that a note changed and cannot
	// say what is in it — a size and a hash, deliberately, so that saving a
	// large note does not put its bytes on the bus and into the event store for
	// every subscriber. Something that wants the contents has to ask, and this
	// is the asking. docs/SCENARIO_SPEC.md §5.
	topicReadRequest = "module." + moduleID + ".read_request"

	// topicReadResult answers one read_request. Payload is a JSON readResult.
	topicReadResult = "module." + moduleID + ".read_result"
)

// The four kinds of change this module reports. They are the filesystem's
// vocabulary, not Obsidian's: this module watches a folder and has no idea
// what Obsidian itself is doing.
const (
	opCreated  = "created"
	opModified = "modified"
	opDeleted  = "deleted"
	opRenamed  = "renamed"

	// opExisting is not a change. It is how a note that was *already there* at
	// Start is announced, so a consumer whose behaviour comes out of a note
	// knows about it after a restart without somebody re-saving it. See
	// vault.walkExisting.
	opExisting = "existing"
)

// noteChanged is the JSON payload of a topicNoteChanged event.
//
//	{"path": "daily/2026-07-28.md", "op": "modified",
//	 "size": 1183, "hash": "9f86d0…"}
//	{"path": "archive/old.md", "op": "deleted"}
//
// path is the one field always present and is what a consumer keys on. The
// rest are additive, mirroring the rule the proto contract states, so fields
// can be added later without breaking an existing consumer.
type noteChanged struct {
	// Path is the file's location relative to the vault root, always with
	// forward slashes whatever the host OS — a Windows Core and a Linux Core
	// watching the same vault publish the same string.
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
// this module writes the note.
//
//	{"path": "inbox/from-telegram.md", "content": "# Note\n\nbody\n"}
//
// Both fields are required to be present; content may be the empty string,
// because creating an empty note is a legitimate thing to ask for. Unknown
// fields are ignored, so fields can be added later without breaking an
// existing publisher.
type writeRequest struct {
	// Path is where to write, relative to the vault root, forward-slash
	// separated — the same form note_changed publishes, so a consumer can feed
	// one straight back. It is validated before anything touches the disk: see
	// cleanRelPath for exactly what is refused and why.
	Path string `json:"path"`

	// Content is the note's complete new contents. This is a whole-file write,
	// not an append or a patch: whatever is at Path is replaced.
	Content string `json:"content"`
}

// errEmptyWriteRequest reports a payload that carried no JSON at all, which is
// worth distinguishing from a well-formed but invalid one.
var errEmptyWriteRequest = errors.New("write request: payload is empty")

// parseWriteRequest decodes and validates one write request, returning the
// path in its cleaned vault-relative form. It returns a descriptive error
// rather than a partially-filled request, so a malformed event is logged and
// dropped before anything is written — the vault holds user data, and the one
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
	// distinction is the whole point, and it is not pedantry: note_changed and
	// file_changed carry {path, op, size, hash} and no content, so a rule wired
	// straight from one of them to this topic used to arrive here, unmarshal
	// cleanly, and write an empty note over the user's data with nothing logged
	// anywhere. An empty note is a legitimate thing to ask for and a missing
	// field is not a way to ask for one. docs/SCENARIO_AUDIT.md §2.1.
	var probe struct {
		Content *string `json:"content"`
	}
	if err := json.Unmarshal(payload, &probe); err != nil || probe.Content == nil {
		return writeRequest{}, errors.New("write request: content is required; a payload " +
			"with no content field would silently write an empty note (did a rule forward a " +
			"note_changed or file_changed event here? those carry a hash, not the contents — " +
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
// note's contents.
//
//	{"path": "inbox/handoff.md"}
//
// Unknown fields are ignored, which is what lets a note_changed or file_changed
// payload be forwarded here unchanged — they carry path plus op, size and hash,
// and this needs only the path. That is deliberate: it means the
// announce-then-read chain is two plain republishes and needs nothing that can
// build a payload.
type readRequest struct {
	Path string `json:"path"`
}

// readResult is the JSON payload of a topicReadResult event.
//
//	{"path": "inbox/handoff.md", "content": "# Note\n", "event_id": "9f8…"}
//	{"path": "gone.md", "event_id": "9f8…", "error": "open …: no such file"}
//
// The field names are writeRequest's on purpose: a read_result forwarded
// unchanged to another module's write_request is the note-copy hop, with no
// payload building anywhere in it. Renaming either half breaks that, which is
// what scenario-test.sh step 9 exists to notice.
type readResult struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	// EventID echoes the id of the read_request this answers, which is the
	// correlation convention proto/README.md states and workflows.Step expects.
	EventID string `json:"event_id,omitempty"`
	// Error is non-empty when the note could not be read; Content is then
	// empty. It is reported rather than swallowed so that a consumer can tell
	// "empty note" from "no note", and it is a field rather than a silence
	// because silence is what made the original defect invisible.
	Error string `json:"error,omitempty"`
}

// parseReadRequest decodes and validates one read request, returning the path
// in its cleaned vault-relative form. It refuses exactly what parseWriteRequest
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
		// which several editors do to save a file. It is a creation, not a
		// deletion, and reporting the deletion would be actively misleading.
		return opCreated
	case prev == opCreated:
		return opCreated
	default:
		return next
	}
}
