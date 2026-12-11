//go:build !windows

package gitserve

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestUploadPackChildStoppedOnCancel checks that a process git started, as
// upload-pack starts pack-objects, is gone once the context is cancelled and
// the handler returned. The stand-in for git ignores SIGTERM and its input,
// so only the kill of its group after WaitDelay can stop the child, which
// also ignores SIGTERM.
func TestUploadPackChildStoppedOnCancel(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not found")
	}

	var pid int
	err = runCancelled(t, ServiceCommand{
		CmdFunc: func(c *exec.Cmd) {
			c.Path = sh
			c.Args = []string{"sh", "-c", "trap '' TERM; sh -c 'trap \"\" TERM; exec sleep 60' & echo $!; wait"}
			c.WaitDelay = 100 * time.Millisecond
		},
	}, func(line string) {
		var err error
		if pid, err = strconv.Atoi(strings.TrimSpace(line)); err != nil {
			t.Fatalf("reading the child pid: %v", err)
		}
		t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) }) //nolint: errcheck
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// The child was reparented and is reaped by init or a subreaper, which
	// can take a moment.
	deadline := time.Now().Add(10 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("child %d of the service is still running after cancel", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestSignalGroupSkipsReapedLeader checks that the group is not signalled
// once its leader was waited for: its pid can then belong to an unrelated
// process, so a helper git left behind is not worth the risk.
func TestSignalGroupSkipsReapedLeader(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not found")
	}
	cmd := exec.CommandContext(t.Context(), sh, "-c", "sleep 60 >/dev/null 2>&1 & echo $!")
	ownProcessGroup(cmd)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("reading the helper pid: %v", err)
	}
	t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) }) //nolint: errcheck

	// Output waited for sh, which left sleep in its group.
	if err := signalGroup(cmd, syscall.SIGKILL); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("expected os.ErrProcessDone, got %v", err)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the helper was signalled after its leader was reaped: %v", err)
	}
}

// TestSignalGroupKillsLiveLeader checks that the group of a git that was not
// waited for yet is signalled, helpers included.
func TestSignalGroupKillsLiveLeader(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not found")
	}
	cmd := exec.CommandContext(t.Context(), sh, "-c", "sleep 60 & wait")
	ownProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := terminateGroup(cmd); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("expected the leader to be stopped by the signal")
	}
}
