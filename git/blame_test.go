package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// setupBlameRepo creates a repository whose file f.txt has lines from three
// commits, and returns it with its HEAD.
func setupBlameRepo(t *testing.T) (*Repository, *Reference) {
	t.Helper()
	repo, _ := setupTestRepo(t)
	content := ""
	for i, add := range []string{"one\ntwo\n", "three\n", "four\nfive\n"} {
		content += add
		if err := os.WriteFile(filepath.Join(repo.Path, "f.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"add", "f.txt"},
			{"-c", "user.email=test@example.com", "-c", "user.name=Test", "commit", "-q", "-m", "blame " + strings.Repeat("x", i+1)},
		} {
			cmd := exec.CommandContext(context.Background(), "git", args...)
			cmd.Dir = repo.Path
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %s failed: %v\n%s", args[0], err, out)
			}
		}
	}
	repo, err := Open(t.Context(), repo.Path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	head, err := repo.HEAD()
	if err != nil {
		t.Fatalf("HEAD: %v", err)
	}
	return repo, head
}

func TestBlameFileMatchesGitModule(t *testing.T) {
	repo, head := setupBlameRepo(t)

	got, err := repo.BlameFile(head.ID(), "f.txt")
	if err != nil {
		t.Fatalf("BlameFile: %v", err)
	}
	want, err := repo.gm.BlameFile(head.ID(), "f.txt")
	if err != nil {
		t.Fatalf("git-module BlameFile: %v", err)
	}
	ids := make(map[string]bool)
	for i := 1; ; i++ {
		g, w := got.Line(i), want.Line(i)
		if g == nil || w == nil {
			if (g == nil) != (w == nil) {
				t.Fatalf("line %d: got %v, git-module %v", i, g, w)
			}
			if i != 6 {
				t.Fatalf("blame has %d lines; want 5", i-1)
			}
			break
		}
		if g.ID.String() != w.ID.String() || g.Message != w.Message || g.Author.Email != w.Author.Email {
			t.Fatalf("line %d = %s %q; git-module %s %q", i, g.ID, g.Message, w.ID, w.Message)
		}
		ids[g.ID.String()] = true
	}
	if len(ids) != 3 {
		t.Fatalf("blame names %d commits; want 3", len(ids))
	}
	if got.Line(0) != nil || (*Blame)(nil).Line(1) != nil {
		t.Fatal("Line out of range returned a commit")
	}
}

// TestBlameFileStopsOnCancel checks that a cancelled context fails the
// blame rather than reading the commits.
func TestBlameFileStopsOnCancel(t *testing.T) {
	repo, head := setupBlameRepo(t)

	ctx, cancel := context.WithCancel(context.Background())
	repo, err := Open(ctx, repo.Path)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if b, err := repo.BlameFile(head.ID(), "f.txt"); err == nil {
		t.Fatalf("BlameFile with a cancelled context returned %v; want an error", b)
	}
}

// commitFile writes content to name in the repository and commits it.
func commitFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", name},
		{"-c", "user.email=test", "-c", "user.name=Test", "commit", "-q", "-m", "add " + name},
	} {
		cmd := exec.CommandContext(context.Background(), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s failed: %v\n%s", args[0], err, out)
		}
	}
}

// TestBlameFileLineCap checks that a file of more than BlameMaxLines lines is
// refused, one of exactly BlameMaxLines is blamed in full, and an empty file
// still has an empty blame.
func TestBlameFileLineCap(t *testing.T) {
	repo, _ := setupBlameRepo(t)
	commitFile(t, repo.Path, "max.txt", strings.Repeat("\n", BlameMaxLines))
	commitFile(t, repo.Path, "over.txt", strings.Repeat("\n", BlameMaxLines+1))
	commitFile(t, repo.Path, "empty.txt", "")
	repo, err := Open(t.Context(), repo.Path)
	if err != nil {
		t.Fatal(err)
	}
	head, err := repo.HEAD()
	if err != nil {
		t.Fatal(err)
	}

	b, err := repo.BlameFile(head.ID(), "max.txt")
	if err != nil {
		t.Fatalf("BlameFile(max.txt): %v", err)
	}
	if b.Line(BlameMaxLines) == nil || b.Line(BlameMaxLines+1) != nil {
		t.Fatalf("max.txt blame does not have exactly %d lines", BlameMaxLines)
	}
	if _, err := repo.BlameFile(head.ID(), "over.txt"); !errors.Is(err, ErrBlameTooLarge) {
		t.Fatalf("BlameFile(over.txt) = %v; want ErrBlameTooLarge", err)
	}
	b, err = repo.BlameFile(head.ID(), "empty.txt")
	if err != nil {
		t.Fatalf("BlameFile(empty.txt): %v", err)
	}
	if b.Line(1) != nil {
		t.Fatal("empty.txt has a blame line")
	}
}
