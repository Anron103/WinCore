//go:build !windows

package grpcmodule

import (
	"os/exec"
	"syscall"
)

// reap_unix.go and reap_windows.go are the two halves of one guarantee: when
// Core dies, the module processes it spawned die too.
//
// They are needed because a spawned module is an ordinary child process with
// no relationship to its parent that the OS enforces. `kill -9` on Core, Core
// exiting because its HTTP port was taken, Task Manager on Windows — all of
// them left `bin/obsidian` running, still holding its port, still watching a
// folder, and failing every publish, with nothing to warn anyone. The next
// Core then failed to start that module because a stale process was on the
// pinned address. docs/KNOWN_BUGS.md KB-7.
//
// The graceful path (Stop → SIGINT → SIGKILL after 3s) is unchanged and is
// still what runs on an orderly shutdown. This is the floor underneath it, for
// every case where no orderly shutdown happens.

// superviseProcess puts the child in its own process group, so the whole group
// can be signalled at once. Setpgid also means the child does *not* receive
// the terminal's Ctrl+C — which is deliberate: Core should decide when its
// modules stop, and Core's own signal handler already does that. Without it, a
// Ctrl+C is delivered to Core and every module simultaneously, and a module
// can be gone before Core's Stop RPC reaches it.
func superviseProcess(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// signalGroup sends sig to the child's whole process group, so a module that
// spawned helpers of its own does not leave them behind. It falls back to the
// process alone if the group cannot be addressed — which happens when
// superviseProcess did not run, e.g. a module attached by address rather than
// spawned.
func signalGroup(cmd *exec.Cmd, sig syscall.Signal) error {
	if cmd.Process == nil {
		return nil
	}
	if pgid, err := syscall.Getpgid(cmd.Process.Pid); err == nil && pgid == cmd.Process.Pid {
		if err := syscall.Kill(-pgid, sig); err == nil {
			return nil
		}
	}
	return cmd.Process.Signal(sig)
}

// killProcess is the last resort, applied to the group when there is one.
func killProcess(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	if err := signalGroup(cmd, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}

// attachToJob is a no-op on Unix: the process group is established by
// superviseProcess before the fork, with nothing to do afterwards. It exists
// so the Windows half, which can only assign a *running* process to its job,
// has a hook after cmd.Start.
func attachToJob(*exec.Cmd) error { return nil }

// releaseSupervision is a no-op on Unix: the process group needs nothing
// released. It exists so the Windows half, which holds a job-object handle,
// has somewhere to close it.
func releaseSupervision(*exec.Cmd) {}
