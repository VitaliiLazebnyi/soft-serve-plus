//go:build windows

package backend

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Stopping a git command also stops the processes it started: Windows leaves
// a killed process's children running, and one working in a directory keeps
// it from being deleted. The fake git here starts a child that works in hold
// and waits there for minutes.
func TestRunRemoteGitTerminatesHelpers(t *testing.T) {
	dir := t.TempDir()
	hold := filepath.Join(dir, "hold")
	if err := os.Mkdir(hold, 0o755); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(dir, "ready")
	bin := t.TempDir()
	script := "@echo off\r\n" +
		`start /b cmd /c "cd /d "%HOLD%" & echo ready> "%READY%" & ping -n 300 127.0.0.1 >NUL"` + "\r\n" +
		"ping -n 300 127.0.0.1 >NUL\r\n"
	if err := os.WriteFile(filepath.Join(bin, "git.bat"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- RunRemoteGit(ctx, dir, []string{"HOLD=" + hold, "READY=" + ready}, "fetch")
	}()
	deadline := time.Now().Add(time.Minute)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the helper did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Error("RunRemoteGit succeeded after its context was cancelled")
		}
	case <-time.After(RemoteGitWaitDelay + time.Minute):
		t.Fatal("RunRemoteGit did not return after its context was cancelled")
	}
	// The helper is gone once RunRemoteGit returns; allow Windows a moment
	// to release the directory.
	deadline = time.Now().Add(5 * time.Second)
	for {
		err := os.Remove(hold)
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the helper still holds its directory: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
