//go:build !windows

package jobs

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/soft-serve/pkg/backend"
)

// fakeSlowGit stands in for a git fetch that runs for two minutes unless it
// gets SIGTERM, which it records, as git does when it removes its lock files
// and exits.
const fakeSlowGit = `#!/bin/sh
trap 'echo terminated > "$MARKER"; exit 143' TERM
echo started > "$STARTED"
i=0
while [ $i -lt 1200 ]; do sleep 0.1; i=$((i+1)); done
`

// A shutdown stops a running mirror git command with SIGTERM, which git
// handles by removing its locks, rather than leaving it running past the
// server, or killing it outright.
func TestRunMirrorGitTerminatesOnCancel(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(fakeSlowGit), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	marker := filepath.Join(dir, "terminated")
	env := []string{"STARTED=" + started, "MARKER=" + marker}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- backend.RunRemoteGit(ctx, dir, env, "fetch", "--prune") }()

	// Cancel only once the command is running.
	deadline := time.Now().Add(time.Minute)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the git command did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("RunRemoteGit = %v, want %v", err, context.Canceled)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("RunRemoteGit did not stop after its context was cancelled")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("git was not sent SIGTERM: %v", err)
	}
}

// fakeGrowingGit stands in for a fetch of a remote that never ends: it
// writes a megabyte into the repository every 50 ms.
const fakeGrowingGit = `#!/bin/sh
while true; do
	head -c 1048576 /dev/zero >> pack
	sleep 0.05
done
`

// A mirror fetch is stopped once the repository outgrows max_push_size,
// rather than running until the sync times out.
func TestMirrorFetchStopsAtMaxSize(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(fakeGrowingGit), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, cfg, be := newMirrorJobContext(t)
	cfg.MaxPushSize = 3 << 20
	m := newTestMirrorPull(t, cfg, be, io.Discard)

	done := make(chan error, 1)
	go func() { done <- m.runGit(t.Context(), t.TempDir(), nil, "fetch") }()
	select {
	case err := <-done:
		if !errors.Is(err, backend.ErrRemoteTooLarge) {
			t.Fatalf("runGit = %v, want ErrRemoteTooLarge", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the fetch was not stopped by the size limit")
	}
}
