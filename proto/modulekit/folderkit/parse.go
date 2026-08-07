package folderkit

import (
	"encoding/json"
	"errors"
	"fmt"
)

// ParseWriteRequest decodes and validates one write request, returning the path
// in its cleaned folder-relative form.
//
// It returns a descriptive error rather than a partially-filled request, so a
// malformed event is logged and dropped before anything is written — the folder
// holds user data, and the one thing a folder module must never do is write
// somewhere it was not asked to.
func (d *Dir) ParseWriteRequest(payload []byte) (WriteRequest, error) {
	if len(payload) == 0 {
		return WriteRequest{}, fmt.Errorf("write request: %w", ErrEmptyPayload)
	}
	var req WriteRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return WriteRequest{}, fmt.Errorf("write request: invalid JSON: %w", err)
	}
	// An *absent* content field is refused; an empty one is honoured. The
	// distinction is the whole point, and it is not pedantry: file_changed and
	// note_changed carry {path, op, size, hash} and no content, so a rule wired
	// straight from one of them to this topic used to arrive here, unmarshal
	// cleanly, and write an empty file over the user's data with nothing logged
	// anywhere. An empty file is a legitimate thing to ask for and a missing
	// field is not a way to ask for one. docs/SCENARIO_AUDIT.md §2.1.
	var probe struct {
		Content *string `json:"content"`
	}
	if err := json.Unmarshal(payload, &probe); err != nil || probe.Content == nil {
		return WriteRequest{}, fmt.Errorf("write request: content is required; a payload "+
			"with no content field would silently write an empty %s (did a rule forward a "+
			"file_changed or note_changed event here? those carry a hash, not the contents "+
			"— ask for them with a read_request first)", d.nouns.Item)
	}
	clean, err := d.CleanRelPath(req.Path)
	if err != nil {
		return WriteRequest{}, fmt.Errorf("write request: %w", err)
	}
	req.Path = clean
	return req, nil
}

// ParseReadRequest decodes and validates one read request, returning the path
// in its cleaned folder-relative form.
//
// It refuses exactly what ParseWriteRequest refuses — the containment rules are
// about which files a module may touch, and reading the wrong one is a
// disclosure where writing it is a corruption.
func (d *Dir) ParseReadRequest(payload []byte) (ReadRequest, error) {
	if len(payload) == 0 {
		return ReadRequest{}, fmt.Errorf("read request: %w", ErrEmptyPayload)
	}
	var req ReadRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return ReadRequest{}, fmt.Errorf("read request: invalid JSON: %w", err)
	}
	clean, err := d.CleanRelPath(req.Path)
	if err != nil {
		return ReadRequest{}, fmt.Errorf("read request: %w", err)
	}
	req.Path = clean
	return req, nil
}

// Ensure the errors.Is chain works for a caller that wants to tell an empty
// payload from a malformed one.
var _ = errors.Is
