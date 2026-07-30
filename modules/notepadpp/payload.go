package main

import (
	"encoding/json"
	"errors"
	"fmt"
)

// The two topics this module owns. Both sit in the "module.<module_id>."
// namespace the contract requires (Core rejects anything else on publish —
// see proto/module.proto, Event.topic).
const (
	// topicFileChanged carries one change inside the watched folder, published
	// by this module. Payload is a JSON fileChanged.
	topicFileChanged = "module." + moduleID + ".file_changed"

	// topicWriteRequest is the request to write one file into the watched
	// folder. This module subscribes to it; anything on the bus may publish it.
	// Payload is a JSON writeRequest.
	topicWriteRequest = "module." + moduleID + ".write_request"
)

// The four kinds of change this module reports. They are the filesystem's
// vocabulary, not Notepad++'s: this module watches a folder and has no idea
// what Notepad++ is doing with the file, or whether it is even open.
const (
	opCreated  = "created"
	opModified = "modified"
	opDeleted  = "deleted"
	opRenamed  = "renamed"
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
	clean, err := cleanRelPath(req.Path)
	if err != nil {
		return writeRequest{}, fmt.Errorf("write request: %w", err)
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
