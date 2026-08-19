// Tests for the encrypted-file secrets backend.
//
// This package had none, which is a bad place to have none: it is where
// credentials live, and every property that matters here — that a wrong key is
// refused, that a tampered byte is refused, that two writes of the same value
// do not produce the same ciphertext — is invisible to inspection. An
// encryption bug does not fail loudly; it produces a file that still looks
// encrypted.
//
// smoke-test.sh already asserts that no plaintext reaches the disk. That is one
// property. The ones below are the rest of them.
package secrets

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// newTestStore builds a FileStore over a temp directory with a known key,
// bypassing the environment so tests do not fight over a process-global.
func newTestStore(t *testing.T) *FileStore {
	t.Helper()
	fs := &FileStore{path: filepath.Join(t.TempDir(), "secrets.enc")}
	for i := range fs.key {
		fs.key[i] = byte(i) // deterministic, and not a key anyone would ship
	}
	return fs
}

func TestSetGetRoundTrip(t *testing.T) {
	ctx := context.Background()
	fs := newTestStore(t)

	const key, value = "discord.bot_token", "MTIzNDU2Nzg5.GaBcDe.notarealtoken"
	if err := fs.Set(ctx, key, value); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, err := fs.Get(ctx, key)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != value {
		t.Errorf("Get = %q, want %q", got, value)
	}
}

func TestGetMissingKeyIsErrNotFound(t *testing.T) {
	// Callers branch on errors.Is(err, ErrNotFound) — a different error here
	// turns "not configured yet" into "the secrets backend is broken".
	_, err := newTestStore(t).Get(context.Background(), "never.set")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Get on a missing key = %v, want ErrNotFound", err)
	}
}

func TestSetOverwrites(t *testing.T) {
	ctx := context.Background()
	fs := newTestStore(t)
	_ = fs.Set(ctx, "k", "first")
	if err := fs.Set(ctx, "k", "second"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got, _ := fs.Get(ctx, "k"); got != "second" {
		t.Errorf("Get after overwrite = %q, want second", got)
	}
}

func TestDeleteIsIdempotent(t *testing.T) {
	// Documented on the Store interface: deleting a key that does not exist is
	// not an error. The admin API's DELETE returns 204 twice because of this.
	ctx := context.Background()
	fs := newTestStore(t)
	_ = fs.Set(ctx, "k", "v")
	if err := fs.Delete(ctx, "k"); err != nil {
		t.Fatalf("first Delete: %v", err)
	}
	if err := fs.Delete(ctx, "k"); err != nil {
		t.Errorf("second Delete: %v — deleting a missing key must not be an error", err)
	}
	if _, err := fs.Get(ctx, "k"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after Delete = %v, want ErrNotFound", err)
	}
}

func TestListReturnsSortedNamesOnly(t *testing.T) {
	ctx := context.Background()
	fs := newTestStore(t)
	for _, k := range []string{"telegram.bot_token", "ai.api_key", "discord.bot_token"} {
		if err := fs.Set(ctx, k, "sensitive-"+k); err != nil {
			t.Fatalf("Set %s: %v", k, err)
		}
	}
	names, err := fs.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	want := []string{"ai.api_key", "discord.bot_token", "telegram.bot_token"}
	if len(names) != len(want) {
		t.Fatalf("List returned %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("List returned %v, want %v (sorted)", names, want)
		}
	}
	// List is exposed over HTTP in a way Get deliberately is not. A value
	// leaking through it would be a credential disclosure, not a formatting bug.
	for _, n := range names {
		if strings.Contains(n, "sensitive-") {
			t.Errorf("List returned a value, not just a name: %q", n)
		}
	}
}

// ------------------------------------------------------------ encryption

func TestValueIsNotOnDiskInPlaintext(t *testing.T) {
	ctx := context.Background()
	fs := newTestStore(t)
	const secret = "super-secret-canary-value"
	if err := fs.Set(ctx, "canary", secret); err != nil {
		t.Fatalf("Set: %v", err)
	}
	raw, err := os.ReadFile(fs.path)
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatal("the plaintext value is present in the file on disk")
	}
	// The key name is expected to be readable — that is the documented shape,
	// "readable structure, unreadable contents" — so assert it, or a future
	// change that encrypted names would silently break List.
	if !strings.Contains(string(raw), "canary") {
		t.Error("the key name is not in the file; List reads names from it")
	}
}

func TestWrongKeyIsRefused(t *testing.T) {
	ctx := context.Background()
	fs := newTestStore(t)
	if err := fs.Set(ctx, "k", "v"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	other := &FileStore{path: fs.path} // same file, all-zero key
	_, err := other.Get(ctx, "k")
	if err == nil {
		t.Fatal("Get with the wrong key succeeded; GCM authentication is not being checked")
	}
	if errors.Is(err, ErrNotFound) {
		t.Error("a wrong key reported ErrNotFound, which reads as 'not configured' rather than 'wrong key'")
	}
	if !strings.Contains(err.Error(), EnvSecretsKey) {
		t.Errorf("error %q does not name %s — the operator cannot tell what to fix", err, EnvSecretsKey)
	}
}

func TestTamperedCiphertextIsRefused(t *testing.T) {
	// AES-GCM is authenticated. Flipping one byte must fail the tag check
	// rather than decrypt to garbage that a module then uses as a token.
	ctx := context.Background()
	fs := newTestStore(t)
	if err := fs.Set(ctx, "k", "v"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	var ef encryptedFile
	raw, _ := os.ReadFile(fs.path)
	if err := json.Unmarshal(raw, &ef); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	blob, err := base64.StdEncoding.DecodeString(ef.Values["k"])
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	blob[len(blob)-1] ^= 0xFF // last byte is inside the auth tag
	ef.Values["k"] = base64.StdEncoding.EncodeToString(blob)
	out, _ := json.Marshal(ef)
	if err := os.WriteFile(fs.path, out, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	if got, err := fs.Get(ctx, "k"); err == nil {
		t.Fatalf("Get on a tampered entry returned %q with no error", got)
	}
}

func TestTruncatedEntryIsRefusedNotPanicking(t *testing.T) {
	// A blob shorter than the nonce would slice out of range without the
	// length check in Get. Corruption must be an error, not a crash of Core.
	ctx := context.Background()
	fs := newTestStore(t)
	ef := encryptedFile{Values: map[string]string{"k": base64.StdEncoding.EncodeToString([]byte{1, 2, 3})}}
	out, _ := json.Marshal(ef)
	if err := os.MkdirAll(filepath.Dir(fs.path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(fs.path, out, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	if _, err := fs.Get(ctx, "k"); err == nil {
		t.Error("a truncated entry decrypted successfully")
	}
}

func TestEachWriteUsesAFreshNonce(t *testing.T) {
	// Reusing a nonce under one key is the classic catastrophic GCM failure:
	// two ciphertexts under the same nonce leak the XOR of their plaintexts.
	// Identical values must still produce different ciphertext.
	ctx := context.Background()
	fs := newTestStore(t)

	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		if err := fs.Set(ctx, "k", "the same value every time"); err != nil {
			t.Fatalf("Set: %v", err)
		}
		var ef encryptedFile
		raw, _ := os.ReadFile(fs.path)
		if err := json.Unmarshal(raw, &ef); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if seen[ef.Values["k"]] {
			t.Fatal("the same plaintext produced the same ciphertext twice — the nonce is being reused")
		}
		seen[ef.Values["k"]] = true
	}
}

func TestFilePermissionsAreOwnerOnly(t *testing.T) {
	// runtime.GOOS, not os.Getenv("GOOS"): GOOS is a build constant, and the
	// environment variable of that name is unset in a test binary. The guard
	// read the environment and so never fired, which made this assertion run
	// on Windows — where Go reports 0666 for any writable file and this failed
	// for a reason that has nothing to do with the secrets file.
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes do not apply")
	}
	ctx := context.Background()
	fs := newTestStore(t)
	if err := fs.Set(ctx, "k", "v"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	info, err := os.Stat(fs.path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 {
		t.Errorf("secrets file mode is %o; group and other must have no access", mode)
	}
}

// ------------------------------------------------------- durability

// TestSaveIsAtomic is the regression check for the defect this file was
// written to find.
//
// FileStore.save used os.WriteFile, which truncates the target and then writes
// into it. For the window between those two the file on disk is short, and if
// the process dies in that window **every** stored credential is gone — not
// just the one being written. KB-17 already establishes that lost secrets are
// unrecoverable, so this is the difference between losing one value and losing
// the ability to start.
//
// modules/notepadpp/folder.go had already worked this out for notes, with the
// comment "A direct write would truncate the file first, and a crash in that
// instant would lose it". The secrets file deserved it more than a note did.
//
// The test observes the property from outside: readers running concurrently
// with writers must never see the file in a state that will not parse. With a
// truncating write and a payload this size, they do.
//
// The sizes below are not arbitrary. An earlier version used 200 entries, 60
// writes and one reader, and caught the truncating implementation in only 5
// runs out of 8 — a check that misses a regression a third of the time is not
// a regression check. Widening the file (more bytes to write means a longer
// window), raising the write count and running four readers takes it to every
// run. If this ever starts flaking again, raise these rather than deleting it:
// a flaky failure here is still a real one.
func TestSaveIsAtomic(t *testing.T) {
	ctx := context.Background()
	fs := newTestStore(t)

	const (
		seedEntries = 600
		writes      = 200
		readers     = 4
	)

	for i := 0; i < seedEntries; i++ {
		if err := fs.Set(ctx, "key."+strings.Repeat("x", 40)+strconv.Itoa(i), strings.Repeat("v", 400)); err != nil {
			t.Fatalf("seed Set: %v", err)
		}
	}
	if info, err := os.Stat(fs.path); err == nil && info.Size() < 300_000 {
		t.Fatalf("the seeded file is only %d bytes; the write window is too small for this test to mean anything", info.Size())
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	var torn int
	var mu sync.Mutex

	// On Windows a rename cannot replace a file that anything holds open, so
	// four readers looping with no pause keep the target permanently
	// unavailable and no bounded retry in writeFileAtomic can ever win. A
	// short pause makes them a process polling the file rather than one that
	// never lets go — thousands of reads still happen across the run, and
	// every torn state is still visible. On POSIX the pause is zero and this
	// test is exactly what it was.
	var readerPause time.Duration
	if runtime.GOOS == "windows" {
		readerPause = 200 * time.Microsecond
	}

	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() { // an operator running `cat`, or a second process reading it
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if readerPause > 0 {
					time.Sleep(readerPause)
				}
				data, err := os.ReadFile(fs.path)
				if err != nil || len(data) == 0 {
					continue // absent is fine; rename makes that window vanishingly small
				}
				var ef encryptedFile
				if json.Unmarshal(data, &ef) != nil {
					mu.Lock()
					torn++
					mu.Unlock()
				}
			}
		}()
	}

	for i := 0; i < writes; i++ {
		if err := fs.Set(ctx, "rotating.key", strings.Repeat("z", 400)); err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("Set: %v", err)
		}
	}
	close(stop)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if torn > 0 {
		t.Errorf("concurrent readers saw the secrets file in %d unparseable states; "+
			"save must write to a temp file and rename over the target, never truncate in place", torn)
	}
}

func TestSaveLeavesNoTempFiles(t *testing.T) {
	// An atomic write that fails to clean up trades one problem for a
	// directory that fills with half-written credential files.
	ctx := context.Background()
	fs := newTestStore(t)
	for i := 0; i < 10; i++ {
		if err := fs.Set(ctx, "k", "v"); err != nil {
			t.Fatalf("Set: %v", err)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(fs.path))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if e.Name() != filepath.Base(fs.path) {
			t.Errorf("stray file left beside the secrets file: %q", e.Name())
		}
	}
}

// TestMangledKeyNamesTheShellThatMangledIt covers the one invalid key that is
// not the operator's mistake: Git Bash rewrites an environment value beginning
// with "/" into a Windows path before a native binary reads it, and one base64
// key in sixty-four begins with "/". The error used to say only "not valid
// base64" about a key that was generated correctly.
func TestMangledKeyNamesTheShellThatMangledIt(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		wantHint  bool
	}{
		{"converted to a git-root path", `C:/Program Files/Git/YCCYc5quXOVl0cCgVwghge0H2s5C5ISwO5DiH5f4U=`, true},
		{"converted to a drive path", `A:/b/YCCYc5quXOVl0cCgVwghge0H2s5C5ISwO5DiH5f4U=`, true},
		{"converted to a UNC path", `\\host\share\YCCYc5quXOVl0cCgVwghge0H2s5C5ISwO5DiH5f4U=`, true},
		{"ordinary typo, no shell involved", "not base64 at all!", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvSecretsKey, tc.key)
			_, err := newFileStoreFromEnv(filepath.Join(t.TempDir(), "secrets.enc"))
			if err == nil {
				t.Fatal("an unusable key was accepted")
			}
			got := strings.Contains(err.Error(), "MSYS2_ENV_CONV_EXCL")
			if got != tc.wantHint {
				t.Fatalf("hint present = %v, want %v: %v", got, tc.wantHint, err)
			}
		})
	}
}
