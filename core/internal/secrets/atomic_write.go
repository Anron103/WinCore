package secrets

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// tempPrefix names the scratch file an atomic write goes through. It is
// distinctive so that a file left behind by a crash is identifiable as ours
// rather than mistaken for a secrets file.
const tempPrefix = ".nexuscore-secrets-"

// How long a replace may spend waiting out a reader that holds the target
// open. See replaceFile: this bound exists on Windows and is inert elsewhere.
// A quarter of a second is far longer than any read of this file takes and far
// shorter than a person would notice on the one API call that writes it.
const (
	replaceAttempts = 25
	replaceDelay    = 10 * time.Millisecond
)

// writeFileAtomic replaces path with data, or leaves path exactly as it was.
//
// It never writes to path directly. `os.WriteFile` truncates the target and
// then writes into it, and for the window between those two operations the
// file on disk is short. A crash in that window does not lose the value being
// written — it loses **every** value in the file, because they all live in it.
// KB-17 establishes that losing secrets is unrecoverable, so that window is the
// difference between re-entering one credential and being unable to start.
//
// The same reasoning, and very nearly the same code, is in
// modules/notepadpp/folder.go's writeFile: "A direct write would truncate the
// file first, and a crash in that instant would lose it." That was written for
// notes. The secrets file has a stronger claim to it. (Two copies is what
// KB-20 is about; they are not merged here because these two packages share no
// dependency and inventing one to hold six lines would be the worse trade.)
//
// The temp file is created in the target's own directory, because a rename is
// only atomic within a single filesystem — and on Windows, within a single
// volume. It is created 0600 by os.CreateTemp and stays that way: this file
// holds credentials, so unlike the notepad++ case there is no existing mode to
// inherit and nothing to widen it to.
func writeFileAtomic(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, tempPrefix+"*")
	if err != nil {
		return fmt.Errorf("create temp file beside %s: %w", path, err)
	}
	tmpName := tmp.Name()
	// Every failure from here removes the temp file. A failed write must leave
	// the directory as it was, including no half-written credentials on disk.
	defer func() {
		if err != nil {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err = tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", tmpName, err)
	}
	// Flush to the device before the rename, so a power loss cannot leave the
	// file renamed into place but empty — which would look exactly like "no
	// secrets are configured" rather than like damage.
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("flush %s: %w", tmpName, err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmpName, err)
	}
	// os.CreateTemp already made this 0600; set it explicitly so the guarantee
	// does not depend on that staying true.
	if err = os.Chmod(tmpName, 0o600); err != nil {
		return fmt.Errorf("set mode on %s: %w", tmpName, err)
	}
	if err = replaceFile(tmpName, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

// replaceFile renames tmpName over path, waiting out a transient sharing
// conflict.
//
// On Windows the rename is MoveFileEx with MOVEFILE_REPLACE_EXISTING, and it
// fails rather than corrupts if anything holds the target open without
// FILE_SHARE_DELETE — which Go's own os.Open does not request. A concurrent
// reader of the secrets file, including another part of Core, is therefore
// enough to make a write fail with "Access is denied". POSIX has no equivalent:
// there a rename over an open file always succeeds and the reader keeps the
// bytes it had.
//
// Failing outright would be wrong for a conflict that lasts microseconds, and
// retrying forever would be wrong for a file genuinely held open, so this waits
// a bounded time and then reports the real error. The old file stays intact
// either way, which is the property that matters most here.
func replaceFile(tmpName, path string) error {
	var err error
	for attempt := 0; attempt < replaceAttempts; attempt++ {
		if err = os.Rename(tmpName, path); err == nil {
			return nil
		}
		if !isSharingConflict(err) {
			return err
		}
		time.Sleep(replaceDelay)
	}
	return fmt.Errorf("still held open after %s: %w",
		time.Duration(replaceAttempts)*replaceDelay, err)
}
