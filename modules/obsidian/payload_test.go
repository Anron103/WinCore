package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// Both topics must stay inside this module's own namespace, or Core's scope
// check rejects the publish outright (proto/module.proto, Event.topic).
func TestTopicsAreScopedToThisModule(t *testing.T) {
	for _, topic := range []string{topicNoteChanged, topicWriteRequest} {
		if !strings.HasPrefix(topic, "module."+moduleID+".") {
			t.Errorf("topic %q is outside the module.%s. namespace Core enforces", topic, moduleID)
		}
	}
	if topicNoteChanged != "module.obsidian.note_changed" {
		t.Errorf("topicNoteChanged = %q", topicNoteChanged)
	}
	if topicWriteRequest != "module.obsidian.write_request" {
		t.Errorf("topicWriteRequest = %q", topicWriteRequest)
	}
}

// A well-formed request is accepted with its path in canonical form, so
// everything downstream works on one spelling of a path.
func TestParseWriteRequestAcceptsAndCleans(t *testing.T) {
	for _, tc := range []struct {
		name, payload, wantPath, wantContent string
	}{
		{"plain", `{"path":"inbox/note.md","content":"body"}`, "inbox/note.md", "body"},
		{"redundant segments", `{"path":"inbox//sub/../note.md","content":"x"}`, "inbox/note.md", "x"},
		{"leading ./", `{"path":"./note.md","content":"x"}`, "note.md", "x"},
		{"surrounding space", `{"path":"  note.md  ","content":"x"}`, "note.md", "x"},
		{"empty content is allowed", `{"path":"note.md","content":""}`, "note.md", ""},
		{"unknown fields ignored", `{"path":"note.md","content":"x","future":1}`, "note.md", "x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := parseWriteRequest([]byte(tc.payload))
			if err != nil {
				t.Fatalf("parseWriteRequest: %v", err)
			}
			if req.Path != tc.wantPath {
				t.Errorf("path = %q, want %q", req.Path, tc.wantPath)
			}
			if req.Content != tc.wantContent {
				t.Errorf("content = %q, want %q", req.Content, tc.wantContent)
			}
		})
	}
}

// The vault holds user data, so a request that could name a file outside it —
// or a file the publisher did not mean — is refused before anything is written.
func TestParseWriteRequestRefusesUnsafePaths(t *testing.T) {
	for _, tc := range []struct {
		name, payload, want string
	}{
		{"empty payload", ``, "payload is empty"},
		{"invalid json", `{nope`, "invalid JSON"},
		{"no path", `{"content":"x"}`, "path is required"},
		{"blank path", `{"path":"   ","content":"x"}`, "path is required"},
		{"parent escape", `{"path":"../outside.md","content":"x"}`, "escapes the vault"},
		{"nested escape", `{"path":"notes/../../outside.md","content":"x"}`, "escapes the vault"},
		{"absolute unix", `{"path":"/etc/passwd","content":"x"}`, "is absolute"},
		{"windows drive", `{"path":"C:/Windows/system.ini","content":"x"}`, "is absolute"},
		{"unc share", `{"path":"//host/share/note.md","content":"x"}`, "is absolute"},
		{"backslash", `{"path":"notes\\note.md","content":"x"}`, "backslash"},
		{"hidden folder", `{"path":".obsidian/app.json","content":"x"}`, "hidden component"},
		{"hidden file", `{"path":"notes/.secret.md","content":"x"}`, "hidden component"},
		{"the vault root itself", `{"path":".","content":"x"}`, "escapes the vault"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := parseWriteRequest([]byte(tc.payload))
			if err == nil {
				t.Fatalf("parseWriteRequest accepted %s as %q", tc.payload, req.Path)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to mention %q", err, tc.want)
			}
		})
	}
}

// A NUL byte truncates a path inside the OS, so it never reaches one.
func TestParseWriteRequestRefusesNulBytes(t *testing.T) {
	payload, err := json.Marshal(writeRequest{Path: "note.md\x00.txt", Content: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseWriteRequest(payload); err == nil || !strings.Contains(err.Error(), "NUL") {
		t.Fatalf("error = %v, want it to refuse the NUL byte", err)
	}
}

// One save is a burst of filesystem events. mergeOp is what turns that burst
// into a single, truthful statement about what happened to the file.
func TestMergeOp(t *testing.T) {
	for _, tc := range []struct {
		prev, next, want string
	}{
		{"", opModified, opModified},
		{"", opCreated, opCreated},
		// A file written the instant it appears was created, not modified.
		{opCreated, opModified, opCreated},
		{opCreated, opCreated, opCreated},
		// Whatever came before, going away is the last word.
		{opModified, opDeleted, opDeleted},
		{opCreated, opDeleted, opDeleted},
		{opModified, opRenamed, opRenamed},
		// Delete-then-write inside one window is how several editors save:
		// reporting the deletion would be actively misleading.
		{opDeleted, opCreated, opCreated},
		{opDeleted, opModified, opCreated},
		{opRenamed, opCreated, opCreated},
		{opModified, opModified, opModified},
	} {
		if got := mergeOp(tc.prev, tc.next); got != tc.want {
			t.Errorf("mergeOp(%q, %q) = %q, want %q", tc.prev, tc.next, got, tc.want)
		}
	}
}

// The published payload carries the path always and the rest only when it
// means something, so a deletion does not claim a size of zero bytes.
func TestNoteChangedJSON(t *testing.T) {
	raw, err := json.Marshal(noteChanged{Path: "a/b.md", Op: opDeleted})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(raw); got != `{"path":"a/b.md","op":"deleted"}` {
		t.Errorf("deletion payload = %s, want no size or hash", got)
	}

	raw, err = json.Marshal(noteChanged{Path: "a/b.md", Op: opModified, Size: 3, Hash: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	var back noteChanged
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if back.Path != "a/b.md" || back.Op != opModified || back.Size != 3 || back.Hash != "abc" {
		t.Errorf("round trip = %+v", back)
	}
}
