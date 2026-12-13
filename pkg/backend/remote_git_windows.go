//go:build windows

package backend

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// processTree runs cmd in a job object of its own, so stopping it stops git
// and every process git started (git-remote-https, ssh, the upload-pack of a
// local remote): on Windows, killing a process leaves its children running,
// holding git's output pipe and keeping files in the repository open, which
// Windows then cannot delete.
//
// git is started suspended and resumed once it is in the job, so nothing it
// starts can escape it. Cancelling ctx terminates the job: Windows has no
// SIGTERM to ask git to stop.
//
// A git killed while it updates refs leaves its *.lock files, packed-refs.lock
// among them, and later fetches into a mirror fail on "File exists" until an
// operator removes them. Removing them automatically is not safe: nothing
// tells a lock a killed git left from one a running git holds, such as a
// push an admin is doing after turning mirroring off. On Windows, stopping
// the server while a mirror fetches, or a fetch running out of time, can
// therefore need that cleanup. An import's clone is removed when it is
// stopped, so it leaves nothing behind.
type processTree struct {
	cmd *exec.Cmd
	job windows.Handle
}

func newProcessTree(cmd *exec.Cmd) *processTree {
	t := &processTree{cmd: cmd}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return t // git alone is killed, as by default
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job) //nolint:errcheck
		return t
	}
	t.job = job
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	cmd.Cancel = func() error {
		if err := windows.TerminateJobObject(t.job, 1); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	return t
}

// started puts the suspended git in the job and lets it run. If it cannot
// go in the job it is still resumed, and only git is killed on cancel.
func (t *processTree) started() error {
	if t.job == 0 {
		return nil
	}
	pid := uint32(t.cmd.Process.Pid) //nolint:gosec
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME, false, pid)
	if err != nil {
		t.cmd.Process.Kill() //nolint:errcheck
		return err
	}
	defer windows.CloseHandle(h) //nolint:errcheck
	if err := windows.AssignProcessToJobObject(t.job, h); err != nil {
		t.cmd.Cancel = func() error { return t.cmd.Process.Kill() }
	}
	if err := ntResumeProcess(h); err != nil {
		t.cmd.Process.Kill() //nolint:errcheck
		return err
	}
	return nil
}

// close ends the job, killing whatever git left running.
func (t *processTree) close() {
	if t.job != 0 {
		windows.CloseHandle(t.job) //nolint:errcheck
		t.job = 0
	}
}

var procNtResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// ntResumeProcess resumes every thread of the process h; os/exec does not
// give the handle of the main thread a suspended process was created with.
func ntResumeProcess(h windows.Handle) error {
	if err := procNtResumeProcess.Find(); err != nil {
		return err
	}
	r, _, _ := procNtResumeProcess.Call(uintptr(h))
	if r != 0 {
		return errors.Join(os.ErrInvalid, windows.NTStatus(uint32(r))) //nolint:gosec // an NTSTATUS is 32 bits
	}
	return nil
}
