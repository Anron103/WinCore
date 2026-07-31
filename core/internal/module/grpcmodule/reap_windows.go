//go:build windows

package grpcmodule

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// See reap_unix.go for why this file exists. Windows is the case that makes it
// necessary rather than tidy: there is no SIGTERM, so Core only gets to unwind
// on a console Ctrl+C. Closing the console window, stopping Core from Task
// Manager, and `taskkill /F` are each the `kill -9` case, and each one used to
// leave every spawned module running.
//
// The mechanism is a **job object** with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE.
// Every spawned module is assigned to its own job; when Core's process exits
// for any reason, its handles close, the job closes, and Windows terminates
// everything in it. This is enforced by the kernel, so it holds even when no
// Go code runs on the way out — which is precisely the case the graceful path
// cannot cover.

var (
	jobsMu sync.Mutex
	jobs   = map[*exec.Cmd]windows.Handle{}
)

// superviseProcess creates a kill-on-close job object for this child and
// arranges for it to be assigned once the process exists. The handle is kept
// until releaseSupervision, because closing it early would kill the child
// immediately — that being the whole point of the flag.
//
// CREATE_BREAKAWAY_FROM_JOB is not set: a child that could break out of the
// job is a child that can be orphaned, which is what this exists to stop.
// CREATE_NEW_PROCESS_GROUP is set for the same reason Setpgid is on Unix — so
// a console Ctrl+C reaches Core and lets Core decide when its modules stop,
// rather than racing Core's Stop RPC.
func superviseProcess(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP
}

// attachToJob is called after cmd.Start, because a job needs a live process
// handle to assign. A failure here is not fatal: the module is running and
// usable, and the graceful shutdown path still applies — what is lost is only
// the guarantee that covers an ungraceful exit, so it is worth reporting but
// not worth refusing to start over.
func attachToJob(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}

	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		windows.CloseHandle(job)
		return err
	}

	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		windows.CloseHandle(job)
		return err
	}
	defer windows.CloseHandle(h)

	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		windows.CloseHandle(job)
		return err
	}

	jobsMu.Lock()
	jobs[cmd] = job
	jobsMu.Unlock()
	return nil
}

// signalGroup is the Windows stand-in for a group signal. There is no SIGINT
// to deliver to another process here, so this reports "not supported" and the
// caller falls through to killProcess — which is honest about what Windows
// offers rather than pretending a graceful signal was sent.
func signalGroup(*exec.Cmd, syscall.Signal) error {
	return syscall.EWINDOWS
}

// killProcess terminates the child. Closing the job would also do it, but
// doing it explicitly keeps the ordinary Stop path identical on both platforms.
func killProcess(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// releaseSupervision closes the job handle once the child is known to be gone.
// Closing it kills anything still in the job, which is the desired behaviour
// either way.
func releaseSupervision(cmd *exec.Cmd) {
	jobsMu.Lock()
	job, ok := jobs[cmd]
	delete(jobs, cmd)
	jobsMu.Unlock()
	if ok {
		windows.CloseHandle(job)
	}
}
