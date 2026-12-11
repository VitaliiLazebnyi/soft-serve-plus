//go:build !windows

package gitserve

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// ownProcessGroup starts cmd in a process group of its own, so that git and
// the helpers it starts (pack-objects, for one) can be signalled together.
func ownProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// signalGroup sends sig to the process group ownProcessGroup made for cmd.
// It does nothing for a command that was not started in a group of its own,
// and nothing once git was waited for: the group id is git's pid, which the
// system may then give to an unrelated process that leads a group of its
// own. Signalling through os.Process first reports that, and git's helpers
// that outlive it are left alone rather than risk another group.
func signalGroup(cmd *exec.Cmd, sig syscall.Signal) error {
	if cmd.Process == nil || cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		return nil
	}
	if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
		return os.ErrProcessDone
	}
	err := syscall.Kill(-cmd.Process.Pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

// terminateGroup asks git and its helpers to stop with SIGTERM.
func terminateGroup(cmd *exec.Cmd) error {
	return signalGroup(cmd, syscall.SIGTERM)
}

// killGroup kills git and its helpers, if git was not waited for yet.
func killGroup(cmd *exec.Cmd) {
	signalGroup(cmd, syscall.SIGKILL) //nolint: errcheck
}
