//go:build !windows

package gitserve

import (
	"context"
	"errors"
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
