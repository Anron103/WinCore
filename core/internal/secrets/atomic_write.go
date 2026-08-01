package secrets

import (
	"fmt"
	"os"
	"path/filepath"
)

// tempPrefix names the scratch file an atomic write goes through. It is
// distinctive so that a file left behind by a crash is identifiable as ours
// rather than mistaken for a secrets file.
const tempPrefix = ".nexuscore-secrets-"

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
	// On Windows this is MoveFileEx with MOVEFILE_REPLACE_EXISTING: it fails
	// rather than corrupts if another process holds the target open without
	// FILE_SHARE_DELETE, and a failed rename leaves the old file intact, which
	// is the outcome to prefer for this file above all others.
	if err = os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}
