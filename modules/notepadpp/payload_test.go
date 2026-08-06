package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// Both topics must stay inside this module's own namespace, or Core's scope
// check rejects the publish outright (proto/module.proto, Event.topic).
func TestTopicsAreScopedToThisModule(t *testing.T) {
	for _, topic := range []string{topicFileChanged, topicWriteRequest} {
		if !strings.HasPrefix(topic, "module."+moduleID+".") {
			t.Errorf("topic %q is outside the module.%s. namespace Core enforces", topic, moduleID)
		}
	}
	// Spelled out, because these two strings are the module's public contract:
	// Plan H names them, and a consumer subscribes to them by hand.
	if topicFileChanged != "module.notepadpp.file_changed" {
		t.Errorf("topicFileChanged = %q", topicFileChanged)
	}
	if topicWriteRequest != "module.notepadpp.write_request" {
		t.Errorf("topicWriteRequest = %q", topicWriteRequest)
	}
}

// A well-formed request is accepted with its path in canonical form, so
// everything downstream works on one spelling of a path.
func TestParseWriteRequestAcceptsAndCleans(t *testing.T) {
	for _, tc := range []struct {
		name, payload, wantPath, wantContent string
	}{
		{"plain", `{"path":"notes/todo.txt","content":"body"}`, "notes/todo.txt", "body"},
		{"redundant segments", `{"path":"notes//sub/../todo.txt","content":"x"}`, "notes/todo.txt", "x"},
		{"leading ./", `{"path":"./todo.txt","content":"x"}`, "todo.txt", "x"},
		{"surrounding space", `{"path":"  todo.txt  ","content":"x"}`, "todo.txt", "x"},
		{"empty content is allowed", `{"path":"todo.txt","content":""}`, "todo.txt", ""},
		{"unknown fields ignored", `{"path":"todo.txt","content":"x","future":1}`, "todo.txt", "x"},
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

// A payload with **no** content field is refused, and the file_changed payload
// is the one that matters: a rule forwarding file_changed straight to
// write_request used to unmarshal cleanly here and write an empty file over the
// user's data, silently. docs/SCENARIO_AUDIT.md §2.1.
func TestParseWriteRequestRefusesAbsentContent(t *testing.T) {
	changed, err := json.Marshal(fileChanged{Path: "todo.txt", Op: opModified, Size: 12, Hash: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, payload string }{
		{"a forwarded file_changed", string(changed)},
		{"path only", `{"path":"todo.txt"}`},
		{"content explicitly null", `{"path":"todo.txt","content":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseWriteRequest([]byte(tc.payload)); err == nil {
				t.Fatal("accepted a request with no content; it would have written an empty file")
			}
		})
	}
}

// The copy hop — read one file, write its contents somewhere else — is two
// plain republishes with no payload building anywhere, and that only works
// because readResult spells its fields the way writeRequest reads them. This is
// the check that fails if either side is renamed.
func TestReadResultIsAcceptedAsAWriteRequest(t *testing.T) {
	out, err := json.Marshal(readResult{Path: "notes/handoff.txt", Content: "hello world\n", EventID: "9f8"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := parseWriteRequest(out)
	if err != nil {
		t.Fatalf("a read_result is not usable as a write_request: %v", err)
	}
	if req.Path != "notes/handoff.txt" || req.Content != "hello world\n" {
		t.Errorf("round trip lost data: path=%q content=%q", req.Path, req.Content)
	}
}

// And the first half of that chain: a file_changed payload is a usable
// read_request as it stands, which is what lets "something changed" become
// "fetch it" without anything in between that can build a payload.
func TestFileChangedIsAcceptedAsAReadRequest(t *testing.T) {
	changed, err := json.Marshal(fileChanged{Path: "notes/handoff.txt", Op: opCreated, Size: 12, Hash: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := parseReadRequest(changed)
	if err != nil {
		t.Fatalf("a file_changed is not usable as a read_request: %v", err)
	}
	if req.Path != "notes/handoff.txt" {
		t.Errorf("path = %q", req.Path)
	}
}

// The watched folder holds user data, so a request that could name a file
// outside it — or a file the publisher did not mean — is refused before
// anything is written.
func TestParseWriteRequestRefusesUnsafePaths(t *testing.T) {
	for _, tc := range []struct {
		name, payload, want string
	}{
		{"empty payload", ``, "payload is empty"},
		{"invalid json", `{nope`, "invalid JSON"},
		{"no path", `{"content":"x"}`, "path is required"},
		{"blank path", `{"path":"   ","content":"x"}`, "path is required"},
		{"parent escape", `{"path":"../outside.txt","content":"x"}`, "escapes the watched folder"},
		{"nested escape", `{"path":"notes/../../outside.txt","content":"x"}`, "escapes the watched folder"},
		{"absolute unix", `{"path":"/etc/passwd","content":"x"}`, "is absolute"},
		{"windows drive", `{"path":"C:/Windows/system.ini","content":"x"}`, "is absolute"},
		{"unc share", `{"path":"//host/share/todo.txt","content":"x"}`, "is absolute"},
		// A backslash is the native separator on this module's target
		// platform, and it is still refused: one spelling on the bus.
		{"backslash", `{"path":"notes\\todo.txt","content":"x"}`, "backslash"},
		{"hidden folder", `{"path":".git/config","content":"x"}`, "hidden component"},
		{"hidden file", `{"path":"notes/.secret.txt","content":"x"}`, "hidden component"},
		{"the watched folder itself", `{"path":".","content":"x"}`, "escapes the watched folder"},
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
	payload, err := json.Marshal(writeRequest{Path: "todo.txt\x00.exe", Content: "x"})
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
		// Rename-then-write inside one window is how Notepad++ saves with
		// simple backup enabled: the old file is moved aside and a new one is
		// written in its place. Reporting the rename would be misleading.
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
func TestFileChangedJSON(t *testing.T) {
	raw, err := json.Marshal(fileChanged{Path: "a/b.txt", Op: opDeleted})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(raw); got != `{"path":"a/b.txt","op":"deleted"}` {
		t.Errorf("deletion payload = %s, want no size or hash", got)
	}

	raw, err = json.Marshal(fileChanged{Path: "a/b.txt", Op: opModified, Size: 3, Hash: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	var back fileChanged
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if back.Path != "a/b.txt" || back.Op != opModified || back.Size != 3 || back.Hash != "abc" {
		t.Errorf("round trip = %+v", back)
	}
}
