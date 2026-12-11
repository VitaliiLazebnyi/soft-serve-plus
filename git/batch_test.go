package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/soft-serve/git/gittest"
)

// countGit puts a git on PATH that records each invocation's subcommand,
// and returns a function that returns what was recorded so far. The tests
// that use it cannot run in parallel.
func countGit(t *testing.T) func() []string {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not found")
	}
	dir := t.TempDir()
	logFile := filepath.Join(dir, "calls")
	script := "#!/bin/sh\n" +
		"for a in \"$@\"; do case \"$a\" in -*) ;; *) echo \"$a\" >> '" + logFile + "'; break;; esac; done\n" +
		"exec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() []string {
		b, _ := os.ReadFile(logFile)
		return strings.Fields(string(b))
	}
}

// commitMany adds n commits, each changing f.txt, to the repository at path.
func commitMany(t *testing.T, path string, n int) {
	t.Helper()
	for i := range n {
		line := strings.Repeat("x", i+1) + "\n"
		f, err := os.OpenFile(filepath.Join(path, "f.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(line); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, path, nil, "add", "f.txt")
		gittest.Git(t, path, nil, "commit", "-q", "-m", "c"+line)
	}
}

func checkBatched(t *testing.T, calls []string) {
	t.Helper()
	count := map[string]int{}
	for _, c := range calls {
		count[c]++
	}
	if count["cat-file"] > 1 || count["rev-parse"] > 0 {
		t.Fatalf("git ran %v; want at most one cat-file and no rev-parse", count)
	}
}

// TestLogAndBlameUseOneProcessForCommits checks that listing and blaming
// many commits does not run git for each of them, in SHA-1 and SHA-256
// repositories.
func TestLogAndBlameUseOneProcessForCommits(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "r")
			if _, err := InitFormat(t.Context(), path, false, format); err != nil {
				t.Fatal(err)
			}
			commitMany(t, path, 12)
			r, err := Open(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			calls := countGit(t)

			commits, err := r.Log("HEAD", LogOptions{})
			if err != nil || len(commits) != 12 {
				t.Fatalf("Log = %d commits, %v; want 12", len(commits), err)
			}
			wantLen := 40
			if format == "sha256" {
				wantLen = 64
			}
			if got := len(commits[0].ID.String()); got != wantLen {
				t.Fatalf("ID length = %d, want %d", got, wantLen)
			}
			if !strings.HasPrefix(commits[0].Message, "c"+strings.Repeat("x", 12)) {
				t.Fatalf("message = %q", commits[0].Message)
			}
			checkBatched(t, calls())

			// A fresh repository, since the commits are cached.
			r, err = Open(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			before := len(calls())
			b, err := r.BlameFile("HEAD", "f.txt")
			if err != nil {
				t.Fatal(err)
			}
			seen := map[string]bool{}
			for i := 1; b.Line(i) != nil; i++ {
				seen[b.Line(i).ID.String()] = true
			}
			if len(seen) != 12 {
				t.Fatalf("blame has %d distinct commits, want 12", len(seen))
			}
			checkBatched(t, calls()[before:])
		})
	}
}
