package folderkit

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These tests moved here with the code (KB-20). They used to exist twice, once
// per folder module, which is exactly the drift this package exists to stop —
// and KB-20's own note says the shared helper should carry the best coverage in
// the repo, because one bug in it now reaches every folder module at once.

var testNouns = Nouns{Item: "file", Place: "watched folder"}

func testDir(t *testing.T) *Dir {
	t.Helper()
	d, err := Open(t.TempDir(), "NEXUSCORE_TEST_PATH", testNouns)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestOpenRefusesWhatCannotBeWatched(t *testing.T) {
	file := filepath.Join(t.TempDir(), "notafolder.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, path, want string }{
		{"unset", "", "is not set"},
		{"blank", "   ", "is not set"},
		{"missing", filepath.Join(t.TempDir(), "nope"), "cannot be opened"},
		{"a file, not a folder", file, "not a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Open(tc.path, "NEXUSCORE_TEST_PATH", testNouns)
			if err == nil {
				t.Fatal("accepted it")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to mention %q", err, tc.want)
			}
			// Every one of these names the variable, because "not set" is
			// useless when the reader cannot tell which variable was looked for.
			if !strings.Contains(err.Error(), "NEXUSCORE_TEST_PATH") {
				t.Errorf("error %q does not name the variable it read", err)
			}
		})
	}
}

// A well-formed request is accepted with its path in canonical form, so
// everything downstream works on one spelling of a path.
func TestParseWriteRequestAcceptsAndCleans(t *testing.T) {
	d := testDir(t)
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
			req, err := d.ParseWriteRequest([]byte(tc.payload))
			if err != nil {
				t.Fatalf("ParseWriteRequest: %v", err)
			}
			if req.Path != tc.wantPath || req.Content != tc.wantContent {
				t.Errorf("got path=%q content=%q, want %q/%q",
					req.Path, req.Content, tc.wantPath, tc.wantContent)
			}
		})
	}
}

// A payload with **no** content field is refused. The Changed payload is the
// one that matters: a rule forwarding file_changed straight to write_request
// used to unmarshal cleanly and write an empty file over the user's data,
// silently. docs/SCENARIO_AUDIT.md §2.1.
func TestParseWriteRequestRefusesAbsentContent(t *testing.T) {
	d := testDir(t)
	forwarded, err := json.Marshal(Changed{Path: "todo.txt", Op: OpModified, Size: 12, Hash: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, payload string }{
		{"a forwarded file_changed", string(forwarded)},
		{"path only", `{"path":"todo.txt"}`},
		{"content explicitly null", `{"path":"todo.txt","content":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := d.ParseWriteRequest([]byte(tc.payload)); err == nil {
				t.Fatal("accepted a request with no content; it would have written an empty file")
			}
		})
	}
}

// The copy hop — read here, write there — is two plain republishes with no
// payload building anywhere, and that only works because ReadResult spells its
// fields the way WriteRequest reads them. This is the check that fails if
// either side is renamed, and it is now impossible to rename one without seeing
// the other: they are twenty lines apart in one file.
func TestReadResultIsAcceptedAsAWriteRequest(t *testing.T) {
	d := testDir(t)
	out, err := json.Marshal(ReadResult{Path: "notes/handoff.txt", Content: "hello world\n", EventID: "9f8"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := d.ParseWriteRequest(out)
	if err != nil {
		t.Fatalf("a read_result is not usable as a write_request: %v", err)
	}
	if req.Path != "notes/handoff.txt" || req.Content != "hello world\n" {
		t.Errorf("round trip lost data: path=%q content=%q", req.Path, req.Content)
	}
}

// And the first half of that chain: a Changed payload is a usable read request
// as it stands, which is what lets "something changed" become "fetch it"
// without anything in between that can build a payload.
func TestChangedIsAcceptedAsAReadRequest(t *testing.T) {
	d := testDir(t)
	changed, err := json.Marshal(Changed{Path: "notes/handoff.txt", Op: OpCreated, Size: 12, Hash: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := d.ParseReadRequest(changed)
	if err != nil {
		t.Fatalf("a file_changed is not usable as a read_request: %v", err)
	}
	if req.Path != "notes/handoff.txt" {
		t.Errorf("path = %q", req.Path)
	}
}

// The folder holds user data, so a request that could name something outside it
// — or something the publisher did not mean — is refused before anything is
// written. Reading the wrong file is a disclosure where writing it is a
// corruption, so both parsers refuse the same set.
func TestParsersRefuseUnsafePaths(t *testing.T) {
	d := testDir(t)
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
		// A backslash is the native separator on Notepad++'s platform, and it is
		// still refused: one spelling on the bus for every module.
		{"backslash", `{"path":"notes\\todo.txt","content":"x"}`, "backslash"},
		{"hidden folder", `{"path":".git/config","content":"x"}`, "hidden component"},
		{"hidden file", `{"path":"notes/.secret.txt","content":"x"}`, "hidden component"},
		{"the folder itself", `{"path":".","content":"x"}`, "escapes the watched folder"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if req, err := d.ParseWriteRequest([]byte(tc.payload)); err == nil {
				t.Fatalf("ParseWriteRequest accepted %s as %q", tc.payload, req.Path)
			} else if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("write error = %q, want it to mention %q", err, tc.want)
			}
			// The read side must refuse the same paths. A payload with no
			// content is fine for a read, so the JSON cases that are only about
			// content are skipped.
			if tc.name == "no path" || tc.name == "empty payload" || tc.name == "invalid json" {
				return
			}
			if req, err := d.ParseReadRequest([]byte(tc.payload)); err == nil {
				t.Errorf("ParseReadRequest accepted %s as %q — reading the wrong file is a "+
					"disclosure where writing it is a corruption", tc.payload, req.Path)
			}
		})
	}
}

// A NUL byte truncates a path inside the OS, so it never reaches one.
func TestParseWriteRequestRefusesNulBytes(t *testing.T) {
	d := testDir(t)
	payload, err := json.Marshal(WriteRequest{Path: "todo.txt\x00.exe", Content: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.ParseWriteRequest(payload); err == nil || !strings.Contains(err.Error(), "NUL") {
		t.Fatalf("error = %v, want it to refuse the NUL byte", err)
	}
}

// The errors name the module's own nouns, or a user reads about a "file" when
// they are looking at a vault. That wording is the only difference between the
// two folder modules' filesystem halves, which is why it is a value.
func TestErrorsUseTheModulesNouns(t *testing.T) {
	vault, err := Open(t.TempDir(), "NEXUSCORE_OBSIDIAN_VAULT_PATH", Nouns{Item: "note", Place: "vault"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = vault.ParseWriteRequest([]byte(`{"path":"../outside.md","content":"x"}`))
	if err == nil || !strings.Contains(err.Error(), "escapes the vault") {
		t.Errorf("error = %v, want it to say vault", err)
	}
	_, err = vault.ParseWriteRequest([]byte(`{"path":"note.md"}`))
	if err == nil || !strings.Contains(err.Error(), "empty note") {
		t.Errorf("error = %v, want it to say note", err)
	}
}

// One save is a burst of filesystem events. MergeOp turns that burst into a
// single, truthful statement about what happened.
func TestMergeOp(t *testing.T) {
	for _, tc := range []struct{ prev, next, want string }{
		{"", OpModified, OpModified},
		{"", OpCreated, OpCreated},
		// Something written the instant it appears was created, not modified.
		{OpCreated, OpModified, OpCreated},
		{OpCreated, OpCreated, OpCreated},
		// Whatever came before, going away is the last word.
		{OpModified, OpDeleted, OpDeleted},
		{OpCreated, OpDeleted, OpDeleted},
		{OpModified, OpRenamed, OpRenamed},
		// Delete-then-write inside one window is how several editors save;
		// reporting the deletion would be actively misleading.
		{OpDeleted, OpCreated, OpCreated},
		{OpDeleted, OpModified, OpCreated},
		{OpRenamed, OpCreated, OpCreated},
		{OpModified, OpModified, OpModified},
	} {
		if got := MergeOp(tc.prev, tc.next); got != tc.want {
			t.Errorf("MergeOp(%q, %q) = %q, want %q", tc.prev, tc.next, got, tc.want)
		}
	}
}

// A write is atomic and round-trips through Read, and the guard recognises it
// as ours — the three things a folder module does with a file.
func TestWriteReadAndGuardRoundTrip(t *testing.T) {
	d := testDir(t)
	const rel, body = "notes/handoff.txt", "hello world\n"

	guard := NewWriteGuard(SelfWriteTTL)
	guard.Record(rel, HashBytes([]byte(body)))

	if _, err := d.Write(rel, body, ".nexuscore-test-", ".tmp"); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := d.Read(rel)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got != body {
		t.Errorf("Read = %q, want %q", got, body)
	}

	hash, size, ok := d.Hash(rel)
	if !ok || size != int64(len(body)) {
		t.Errorf("Hash = %q, %d, %v", hash, size, ok)
	}
	if !guard.IsOwnWrite(rel, hash) {
		t.Error("the guard did not recognise our own write; the module would announce it and loop")
	}
	// Somebody else's edit is not ours, and the entry is dropped so the *next*
	// change is not suppressed either.
	if guard.IsOwnWrite(rel, "a-different-hash") {
		t.Error("the guard claimed somebody else's edit as ours; a real edit would go unpublished")
	}
	if guard.IsOwnWrite(rel, hash) {
		t.Error("the guard kept an entry it had already invalidated")
	}

	// No scratch files left behind: they would accumulate in a user's folder.
	entries, err := os.ReadDir(filepath.Join(d.Root(), "notes"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".nexuscore-test-") {
			t.Errorf("a temporary file was left behind: %s", e.Name())
		}
	}
}

// ContentFor is what makes an append an append. docs/ORDER_OF_WORK.md B5.
func TestContentForAppends(t *testing.T) {
	d := testDir(t)
	const rel = "notes/bot rules.txt"

	// No file yet: refused, not created. An append always has something it is
	// adding to, so a missing file means it was deleted while Core was running —
	// and recreating it would restore a file the user removed, holding only the
	// appended lines and none of the directives. The write guard would suppress
	// the change, so nothing would ever notice it growing.
	if _, err := d.ContentFor(WriteRequest{Path: rel, Content: "first\n", Append: true}); err == nil {
		t.Error("appending to a missing file created it; a deleted note comes back and grows")
	}
	if _, err := os.Stat(filepath.Join(d.Root(), rel)); err == nil {
		t.Error("ContentFor created the file itself")
	}

	if _, err := d.Write(rel, "input \"foo\"\n", ".t-", ".tmp"); err != nil {
		t.Fatal(err)
	}
	got, err := d.ContentFor(WriteRequest{Path: rel, Content: "  { one }\n", Append: true})
	if err != nil {
		t.Fatal(err)
	}
	if want := "input \"foo\"\n  { one }\n"; got != want {
		t.Errorf("ContentFor = %q, want %q", got, want)
	}

	// A note that does not end in a newline must not have our line joined onto
	// its last one — that would turn the author's final directive into prose.
	if _, err := d.Write(rel, "input \"foo\"", ".t-", ".tmp"); err != nil {
		t.Fatal(err)
	}
	got, err = d.ContentFor(WriteRequest{Path: rel, Content: "  { one }\n", Append: true})
	if err != nil {
		t.Fatal(err)
	}
	if want := "input \"foo\"\n  { one }\n"; got != want {
		t.Errorf("ContentFor without a trailing newline = %q, want %q", got, want)
	}

	// Without Append the request is untouched: every existing producer replaces.
	got, err = d.ContentFor(WriteRequest{Path: rel, Content: "replaced"})
	if err != nil {
		t.Fatal(err)
	}
	if got != "replaced" {
		t.Errorf("ContentFor without Append = %q, want %q", got, "replaced")
	}
}

// The claim B5 rests on, checked rather than assumed: an append is suppressed by
// the write guard, so the module does not announce its own capture line.
//
// docs/ORDER_OF_WORK.md B5 says to verify this before trusting it, because the
// guard was written for a different caller. The subtlety it was worried about is
// real but points the other way: the guard holds one entry per path, so a second
// append overwrites the first entry — and it still works, because IsOwnWrite
// fingerprints the file as it *is now*, which after two appends is what the
// second Record wrote. Both events are recognised.
func TestAnAppendIsRecognisedAsOurOwnWrite(t *testing.T) {
	d := testDir(t)
	const rel = "bot rules.txt"
	guard := NewWriteGuard(SelfWriteTTL)

	if _, err := d.Write(rel, "require \"tag\"\nstore \"quotes\"\n", ".t-", ".tmp"); err != nil {
		t.Fatal(err)
	}

	// Two captures in quick succession, each the module's writeNote path.
	for _, line := range []string{"  { one }\n", "  { two }\n"} {
		content, err := d.ContentFor(WriteRequest{Path: rel, Content: line, Append: true})
		if err != nil {
			t.Fatal(err)
		}
		guard.Record(rel, HashBytes([]byte(content)))
		if _, err := d.Write(rel, content, ".t-", ".tmp"); err != nil {
			t.Fatal(err)
		}
	}

	// The watcher hashes the file as it stands when it gets round to the event,
	// which is how one entry covers both writes.
	hash, _, ok := d.Hash(rel)
	if !ok {
		t.Fatal("could not fingerprint the note")
	}
	if !guard.IsOwnWrite(rel, hash) {
		t.Error("the guard did not recognise the appended capture as our own write; " +
			"the module would announce it and the note would recompile on every capture")
	}
	if !guard.IsOwnWrite(rel, hash) {
		t.Error("the second event from the same write was not suppressed; " +
			"one write can produce more than one filesystem event")
	}

	// Exactly two capture lines, and the author's directives untouched.
	body, err := d.Read(rel)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(body, "{ "); n != 2 {
		t.Errorf("the note has %d capture lines, want 2:\n%s", n, body)
	}
	if !strings.HasPrefix(body, "require \"tag\"\nstore \"quotes\"\n") {
		t.Errorf("the append did not preserve what the author wrote:\n%s", body)
	}

	// And a real edit after ours is still announced.
	if guard.IsOwnWrite(rel, "somebody-elses-hash") {
		t.Error("a user's edit to the note was claimed as ours and would go unpublished")
	}
}

func TestGuardExpiresAndSweeps(t *testing.T) {
	now := time.Now()
	g := NewWriteGuard(time.Minute)
	g.now = func() time.Time { return now }
	g.Record("a.txt", "hash-a")

	if g.Size() != 1 {
		t.Fatalf("size = %d, want 1", g.Size())
	}
	now = now.Add(2 * time.Minute)
	if g.IsOwnWrite("a.txt", "hash-a") {
		t.Error("an entry past its TTL still claimed a change; a real edit would go unpublished")
	}
	g.Record("b.txt", "hash-b")
	now = now.Add(2 * time.Minute)
	g.Sweep()
	if g.Size() != 0 {
		t.Errorf("size after sweep = %d, want 0 — the map grows without bound", g.Size())
	}
}

// The boot-time census: everything already present, announced as OpExisting and
// not OpCreated, with hidden entries left out. docs/ORDER_OF_WORK.md B3.
func TestWalkExisting(t *testing.T) {
	d := testDir(t)
	for _, rel := range []string{"a.txt", "sub/b.txt"} {
		if _, err := d.Write(rel, "x", ".t-", ".tmp"); err != nil {
			t.Fatal(err)
		}
	}
	// A hidden folder and a hidden file, neither of which is watched, so neither
	// is announced — one rule in both directions.
	if err := os.MkdirAll(filepath.Join(d.Root(), ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.Root(), ".git", "config"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.Root(), ".hidden.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := d.WalkExisting()
	paths := map[string]string{}
	for _, c := range got {
		paths[c.Path] = c.Op
	}
	if len(got) != 2 {
		t.Fatalf("WalkExisting found %d, want 2: %+v", len(got), got)
	}
	for _, want := range []string{"a.txt", "sub/b.txt"} {
		op, ok := paths[want]
		if !ok {
			t.Errorf("%s was not announced", want)
			continue
		}
		if op != OpExisting {
			t.Errorf("%s announced as %q — %q would make every rule for a new file fire "+
				"for the whole folder on every restart", want, op, OpCreated)
		}
	}
	if _, found := paths[".hidden.txt"]; found {
		t.Error("a hidden file was announced; it is not watched, so it must not be announced")
	}
}

// KB-9: two folder watchers on one folder. Every save is published twice, each
// module announces the other's writes, and a rule joining them is an unbounded
// loop the rule engine's chain bound cannot catch.
func TestASecondModuleCannotClaimTheSameFolder(t *testing.T) {
	d := testDir(t)
	if err := d.Claim("notepadpp"); err != nil {
		t.Fatalf("the first claim failed: %v", err)
	}

	// The same folder, opened by the other module — which is what pointing both
	// at one folder looks like from inside.
	other, err := Open(d.Root(), "NEXUSCORE_OBSIDIAN_VAULT_PATH", Nouns{Item: "note", Place: "vault"})
	if err != nil {
		t.Fatal(err)
	}
	err = other.Claim("obsidian")
	if err == nil {
		t.Fatal("a second module claimed a folder that was already being watched")
	}
	var owned *ErrFolderOwned
	if !errors.As(err, &owned) {
		t.Fatalf("error is %T, want *ErrFolderOwned", err)
	}
	// The message has to name the holder, or an operator cannot act on it.
	if !strings.Contains(err.Error(), "notepadpp") {
		t.Errorf("the refusal does not name the holder: %v", err)
	}
}

// A path is not what is compared, so every spelling of one folder sees the same
// claim. That is what makes this reach the cases a path check cannot: symlinks,
// bind mounts, case-insensitive filesystems, and a network path spelled two
// ways. KB-9 named all four as defeating the fix it proposed.
func TestAClaimIsFoundThroughASymlink(t *testing.T) {
	d := testDir(t)
	if err := d.Claim("notepadpp"); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "same-folder")
	if err := os.Symlink(d.Root(), link); err != nil {
		t.Skipf("this platform cannot make a symlink: %v", err)
	}
	viaLink, err := Open(link, "NEXUSCORE_TEST_PATH", testNouns)
	if err != nil {
		t.Fatal(err)
	}
	if err := viaLink.Claim("obsidian"); err == nil {
		t.Fatal("the same folder under another name was claimed a second time; " +
			"comparing paths is exactly what this avoids")
	}
}

// The same module restarting takes its own claim over. A module that could not
// restart after a crash would teach people to delete the marker reflexively,
// and that habit defeats the guard permanently — instance.Acquire's argument.
func TestTheSameModuleReclaimsItsOwnFolder(t *testing.T) {
	d := testDir(t)
	if err := d.Claim("notepadpp"); err != nil {
		t.Fatal(err)
	}
	if err := d.Claim("notepadpp"); err != nil {
		t.Fatalf("a module could not reclaim its own folder: %v", err)
	}
}

// A claim from a *dead* process on this host is reclaimed. A crash must not
// leave a folder unusable.
func TestADeadHoldersClaimIsReclaimed(t *testing.T) {
	d := testDir(t)
	host, _ := os.Hostname()
	// pid 0 is never a live process; the record is otherwise well-formed.
	writeTestClaim(t, d, OwnerRecord{ModuleID: "obsidian", Host: host, PID: 0, ClaimedAt: time.Now()})
	if err := d.Claim("notepadpp"); err != nil {
		t.Fatalf("a claim held by a dead process was not reclaimed: %v", err)
	}
}

// And the case that matters more, because it is the one a reboot produces: a
// claim naming a pid that is alive *now* but belongs to something else.
//
// The marker survives a crash or a power loss. Pids are not unique over time —
// Linux restarts numbering low after a reboot — so the pid a crashed module
// held very likely belongs to something ordinary by the time the machine comes
// back. Believing it refuses the module forever, naming a pid that is not
// NexusCore, with deleting the marker by hand the only way out: the habit
// Claim's own comment says must not be taught.
//
// This is core/internal/instance's TestALockNamingARecycledPIDIsReclaimed
// (docs/KNOWN_BUGS.md KB-51) aimed one layer down. Verified by removing the
// processStartedAt comparison from liveOwner and watching this fail.
func TestARecycledPIDsClaimIsReclaimed(t *testing.T) {
	d := testDir(t)
	host, _ := os.Hostname()
	// Our own pid — certainly alive — recorded as the holder long before this
	// process could have started. It cannot be the writer.
	writeTestClaim(t, d, OwnerRecord{
		ModuleID:  "obsidian",
		Host:      host,
		PID:       os.Getpid(),
		ClaimedAt: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
	})
	if err := d.Claim("notepadpp"); err != nil {
		t.Fatalf("a claim held by a recycled pid was not reclaimed: %v\n"+
			"The module refuses to start until somebody deletes the marker by hand.", err)
	}
}

// A marker with no claim time is left alone. Those were written before the
// field was trusted, and an old claim is not evidence of reuse — treating it as
// stale would reclaim a folder from a module that is still watching it, which
// is worse than the defect the staleness check fixes.
func TestAClaimWithNoTimeIsStillRespected(t *testing.T) {
	d := testDir(t)
	host, _ := os.Hostname()
	writeTestClaim(t, d, OwnerRecord{ModuleID: "obsidian", Host: host, PID: os.Getpid()})
	if err := d.Claim("notepadpp"); err == nil {
		t.Fatal("a live holder's claim was reclaimed because it carried no time; " +
			"two watchers on one folder is the defect this exists to stop")
	}
}

// A claim from another *host* is refused whatever its pid says. This is the
// synced-folder case KB-9 said no per-process check could reach: two Cores, one
// folder, on two machines. A pid from another machine means nothing here, so
// believing it would be worse than respecting the claim.
func TestAClaimFromAnotherHostIsRefused(t *testing.T) {
	d := testDir(t)
	writeTestClaim(t, d, OwnerRecord{
		ModuleID: "notepadpp", Host: "some-other-machine", PID: 1, ClaimedAt: time.Now(),
	})
	if err := d.Claim("obsidian"); err == nil {
		t.Fatal("a folder claimed on another machine was claimed again here; " +
			"two Cores on one synced folder is the defect this exists to stop")
	}
}

// Release gives the folder up, and only ours.
func TestReleaseFreesTheFolderAndOnlyOurs(t *testing.T) {
	d := testDir(t)
	if err := d.Claim("notepadpp"); err != nil {
		t.Fatal(err)
	}
	// Not ours: left alone, or the module exiting would remove the record of
	// the one still running.
	d.Release("obsidian")
	if err := d.Claim("obsidian"); err == nil {
		t.Fatal("releasing under the wrong module id removed somebody else's claim")
	}
	d.Release("notepadpp")
	if err := d.Claim("obsidian"); err != nil {
		t.Fatalf("the folder was not free after Release: %v", err)
	}
}

// The marker is hidden, so claiming a folder produces no event of its own and
// cannot be written or read through a request.
func TestTheClaimMarkerIsInvisibleToTheModule(t *testing.T) {
	d := testDir(t)
	if err := d.Claim("notepadpp"); err != nil {
		t.Fatal(err)
	}
	for _, c := range d.WalkExisting() {
		if strings.Contains(c.Path, "owner") {
			t.Errorf("the claim marker was announced as %q; it would look like a file change", c.Path)
		}
	}
	if _, err := d.ParseReadRequest([]byte(`{"path":".nexuscore-folder-owner"}`)); err == nil {
		t.Error("the claim marker is readable through a read_request")
	}
}

func writeTestClaim(t *testing.T, d *Dir, rec OwnerRecord) {
	t.Helper()
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.Root(), ownerFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
}
