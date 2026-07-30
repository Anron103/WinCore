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
	// topicNoteChanged carries one change inside the vault, published by this
	// module. Payload is a JSON noteChanged.
	topicNoteChanged = "module." + moduleID + ".note_changed"

	// topicWriteRequest is the request to write one note into the vault. This
	// module subscribes to it; anything on the bus may publish it. Payload is
	// a JSON writeRequest.
	topicWriteRequest = "module." + moduleID + ".write_request"
)

// The four kinds of change this module reports. They are the filesystem's
// vocabulary, not Obsidian's: this module watches a folder and has no idea
// what Obsidian itself is doing.
const (
	opCreated  = "created"
	opModified = "modified"
	opDeleted  = "deleted"
	opRenamed  = "renamed"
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
		// which several editors do to save a file. It is a creation, not a
		// deletion, and reporting the deletion would be actively misleading.
		return opCreated
	case prev == opCreated:
		return opCreated
	default:
		return next
	}
}
