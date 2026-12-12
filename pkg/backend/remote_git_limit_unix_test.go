//go:build !windows

package backend

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeGrowingGit stands in for a git clone or fetch of a remote that never
// ends: it writes a megabyte into the last directory it is given, or into
// the current one, every 50 ms.
const fakeGrowingGit = `#!/bin/sh
for a; do last=$a; done
case "$last" in /*) target=$last ;; *) target=. ;; esac
mkdir -p "$target"
while true; do
	head -c 1048576 /dev/zero >> "$target/pack"
	sleep 0.05
done
`

func useFakeGrowingGit(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(fakeGrowingGit), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// An import whose remote outgrows the size a push may have is stopped, not
// left to fill the disk until the import times out.
func TestCloneImportStopsAtMaxSize(t *testing.T) {
	useFakeGrowingGit(t)
	path := filepath.Join(t.TempDir(), "x.git")

	done := make(chan error, 1)
	go func() {
		done <- cloneImport(t.Context(), importSpec{
			remote:  "https://example.invalid/x.git",
			path:    path,
			maxSize: 3 << 20,
		})
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrRemoteTooLarge) {
			t.Fatalf("cloneImport = %v, want ErrRemoteTooLarge", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("cloneImport was not stopped by the size limit")
	}
}

// A fetch into an existing repository counts what the repository already
// holds, so a mirror cannot grow past the limit one fetch at a time.
func TestRunRemoteGitLimitedCountsExistingSize(t *testing.T) {
	useFakeGrowingGit(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "old"), make([]byte, 2<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	err := RunRemoteGitLimited(t.Context(), dir, nil, dir, 3<<20, "fetch")
	if !errors.Is(err, ErrRemoteTooLarge) {
		t.Fatalf("RunRemoteGitLimited = %v, want ErrRemoteTooLarge", err)
	}
}

// Without a limit nothing is watched.
func TestRunRemoteGitLimitedNoLimit(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nsleep 0.6\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "big"), make([]byte, 2<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RunRemoteGitLimited(t.Context(), dir, nil, dir, 0, "fetch"); err != nil {
		t.Fatal(err)
	}
}
