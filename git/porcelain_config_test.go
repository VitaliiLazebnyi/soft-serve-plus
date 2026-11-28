package git

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// setGitConfig sets the given key, value pairs through GIT_CONFIG_COUNT for
// every git process the test starts afterwards, as a setting in the server
// user's global configuration would be. It uses t.Setenv, so the calling
// test must not be parallel.
func setGitConfig(t *testing.T, kv ...string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_COUNT", fmt.Sprint(len(kv)/2))
	for i := 0; i < len(kv); i += 2 {
		t.Setenv(fmt.Sprintf("GIT_CONFIG_KEY_%d", i/2), kv[i])
		t.Setenv(fmt.Sprintf("GIT_CONFIG_VALUE_%d", i/2), kv[i+1])
	}
}

// Log reads one ID per line whatever the user's configuration prints for a
// signed commit or how it recodes git's output.
func TestLogUnderUserConfig(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen is not available to sign a commit")
	}
	repo, _ := setupTestRepo(t)
	key := filepath.Join(t.TempDir(), "key")
	if out, err := exec.CommandContext(t.Context(), "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); err != nil {
		t.Skipf("ssh-keygen: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(repo.Path, "signed"), []byte("signed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "signed"},
		{"-c", "user.email=test@example.com", "-c", "user.name=Test", "-c", "gpg.format=ssh", "-c", "user.signingkey=" + key + ".pub", "commit", "-q", "-S", "-m", "signed"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo.Path
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("git %s: %v\n%s", args[0], err, out)
		}
	}
	want, err := repo.Log("HEAD", LogOptions{})
	if err != nil || len(want) != 2 {
		t.Fatalf("Log = %v, %v; want the 2 commits", want, err)
	}

	for name, kv := range map[string][]string{
		"log.showSignature":      {"log.showSignature", "true"},
		"i18n.logOutputEncoding": {"i18n.logOutputEncoding", "UTF-16"},
	} {
		t.Run(name, func(t *testing.T) {
			setGitConfig(t, kv...)
			got, err := repo.Log("HEAD", LogOptions{})
			if err != nil {
				t.Fatalf("Log: %v", err)
			}
			if len(got) != len(want) {
				t.Fatalf("Log listed %d commits; want %d", len(got), len(want))
			}
			for i := range got {
				if got[i].ID.String() != want[i].ID.String() {
					t.Errorf("commit %d = %s; want %s", i, got[i].ID, want[i].ID)
				}
			}
		})
	}
}

// Tags reads one name per line whatever the user's configuration says about
// columns.
func TestTagsUnderUserConfig(t *testing.T) {
	repo, _ := setupTestRepo(t)
	runDatedGit(t, repo.Path, "2020-01-02T00:00:00Z", "tag", "-a", "-m", "old", "v1")
	runDatedGit(t, repo.Path, "2021-01-02T00:00:00Z", "tag", "-a", "-m", "new", "v2")
	for _, key := range []string{"column.ui", "column.tag"} {
		t.Run(key, func(t *testing.T) {
			setGitConfig(t, key, "always")
			tags, err := repo.Tags()
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{"v2", "v1"}; !slices.Equal(tags, want) {
				t.Fatalf("Tags = %q; want %q", tags, want)
			}
		})
	}
}

// BlameFile reads the commit ID at the start of each line whatever the
// user's configuration does to it.
func TestBlameFileUnderUserConfig(t *testing.T) {
	// f.txt starts in the root commit, whose lines git marks as a boundary,
	// and line two is changed by the commit that blame.ignoreRevsFile names.
	dir := filepath.Join(t.TempDir(), "repo")
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-c", "user.email=test@example.com", "-c", "user.name=Test",
		}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run("init", "-q")
	var root, changed string
	for i, content := range []string{"one\ntwo\n", "one\nTWO\n", "one\nTWO\nthree\n"} {
		if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		run("add", "f.txt")
		run("commit", "-q", "-m", fmt.Sprint("commit ", i))
		switch i {
		case 0:
			root = run("rev-parse", "HEAD")
		case 1:
			changed = run("rev-parse", "HEAD")
		}
	}
	ignore := filepath.Join(t.TempDir(), "ignore")
	if err := os.WriteFile(ignore, []byte(changed+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repo, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	head, err := repo.HEAD()
	if err != nil {
		t.Fatal(err)
	}
	want, err := repo.BlameFile(head.ID(), "f.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got := want.Line(2).ID.String(); got != changed {
		t.Fatalf("line 2 = %s; want the commit that changed it, %s", got, changed)
	}

	// Under blame.ignoreRevsFile, git blames line two on the root commit.
	for name, c := range map[string]struct {
		kv    []string
		line2 string
	}{
		"blankBoundary": {[]string{"blame.blankBoundary", "true"}, changed},
		"coloring":      {[]string{"blame.coloring", "highlightRecent"}, changed},
		"markIgnored":   {[]string{"blame.ignoreRevsFile", ignore, "blame.markIgnoredLines", "true"}, root},
	} {
		t.Run(name, func(t *testing.T) {
			setGitConfig(t, c.kv...)
			got, err := repo.BlameFile(head.ID(), "f.txt")
			if err != nil {
				t.Fatalf("BlameFile: %v", err)
			}
			for i := 1; i <= 3; i++ {
				w := want.Line(i).ID.String()
				if i == 2 {
					w = c.line2
				}
				if g := got.Line(i); g == nil || g.ID.String() != w {
					t.Fatalf("line %d = %v; want %s", i, g, w)
				}
			}
		})
	}
}

// A revision that is an option is not read as one.
func TestBlameFileRevisionIsNotAnOption(t *testing.T) {
	repo, _ := setupBlameRepo(t)
	// Read as an option, --incremental changes the output git prints.
	if _, err := repo.BlameFile("--incremental", "f.txt"); !errors.Is(err, ErrRevisionNotExist) {
		t.Fatalf("BlameFile(--incremental) = %v; want ErrRevisionNotExist", err)
	}
}

// rejectingHooks returns a hooks directory whose reference-transaction hook
// aborts every ref update, and makes it the core.hooksPath of every git
// process the test starts afterwards, as an operator's global configuration
// would. The calling test must not be parallel.
func rejectingHooks(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "reference-transaction"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	setGitConfig(t, "core.hooksPath", dir)
}

// The commands that update a ref run the repository's own hooks, not the
// operator's core.hooksPath, so a hook there cannot abort them.
func TestRefWritesIgnoreOperatorHooks(t *testing.T) {
	repo, _ := setupTestRepo(t)
	runDatedGit(t, repo.Path, "2020-01-02T00:00:00Z", "branch", "doomed")
	runDatedGit(t, repo.Path, "2020-01-02T00:00:00Z", "tag", "doomed")
	bare := filepath.Join(t.TempDir(), "bare.git")
	if out, err := exec.CommandContext(t.Context(), "git", "init", "--bare", "-q", bare).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	bareRepo, err := Open(t.Context(), bare)
	if err != nil {
		t.Fatal(err)
	}
	rejectingHooks(t)

	t.Run("Init", func(t *testing.T) {
		if _, err := Init(t.Context(), filepath.Join(t.TempDir(), "new"), true); err != nil {
			t.Error(err)
		}
	})
	t.Run("SymbolicRef", func(t *testing.T) {
		if _, err := bareRepo.SymbolicRef(HEAD, RefsHeads+"other"); err != nil {
			t.Error(err)
		}
	})
	t.Run("DeleteBranch", func(t *testing.T) {
		if err := repo.DeleteBranch("doomed"); err != nil {
			t.Error(err)
		}
	})
	t.Run("DeleteTag", func(t *testing.T) {
		if err := repo.DeleteTag("doomed"); err != nil {
			t.Error(err)
		}
	})
}
