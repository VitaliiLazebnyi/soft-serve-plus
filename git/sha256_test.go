package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/soft-serve/git/gittest"
)

// setupSHA256Repo creates a SHA-256 work tree with two commits: the first
// adds a.txt and dir/b.txt, the second changes a.txt. It returns the
// repository and the two commit IDs.
func setupSHA256Repo(t *testing.T) (*Repository, string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "r256")
	if _, err := InitFormat(t.Context(), path, false, "sha256"); err != nil {
		t.Fatalf("InitFormat: %v", err)
	}
	if got := gittest.Git(t, path, nil, "rev-parse", "--show-object-format"); got != "sha256" {
		t.Fatalf("object format = %q, want sha256", got)
	}
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(path, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(msg string) string {
		t.Helper()
		gittest.Git(t, path, nil, "add", "-A")
		gittest.Git(t, path, nil, "commit", "-q", "-m", msg)
		return gittest.Git(t, path, nil, "rev-parse", "HEAD")
	}
	write("a.txt", "one\n")
	write("dir/b.txt", "bee\n")
	first := commit("first")
	write("a.txt", "one\ntwo\n")
	second := commit("second")
	r, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return r, first, second
}

func TestSHA256RepositoryReads(t *testing.T) {
	r, first, second := setupSHA256Repo(t)
	if len(first) != 64 || len(second) != 64 {
		t.Fatalf("commit IDs %q, %q are not 64 digits", first, second)
	}

	head, err := r.HEAD()
	if err != nil {
		t.Fatalf("HEAD: %v", err)
	}
	if head.ID() != second {
		t.Fatalf("HEAD = %s, want %s", head.ID(), second)
	}

	c, err := r.CommitByRevision("HEAD")
	if err != nil {
		t.Fatalf("CommitByRevision: %v", err)
	}
	if c.ID.String() != second || c.Message != "second\n" {
		t.Fatalf("commit = %s %q, want %s \"second\\n\"", c.ID, c.Message, second)
	}
	if c.ParentsCount() != 1 {
		t.Fatalf("parents = %d, want 1", c.ParentsCount())
	}
	parent, err := c.ParentID(0)
	if err != nil || parent.String() != first {
		t.Fatalf("parent = %v, %v; want %s", parent, err, first)
	}

	log, err := r.Log("HEAD", LogOptions{})
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	if len(log) != 2 || log[0].ID.String() != second || log[1].ID.String() != first {
		t.Fatalf("Log = %v, want [%s %s]", log, second, first)
	}

	tree, err := r.Tree(head)
	if err != nil {
		t.Fatalf("Tree: %v", err)
	}
	entries, err := tree.Entries()
	if err != nil {
		t.Fatalf("Entries: %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
		if id := e.ID().String(); len(id) != 64 {
			t.Fatalf("entry %s ID %q is not 64 digits", e.Name(), id)
		}
	}
	if strings.Join(names, ",") != "a.txt,dir" {
		t.Fatalf("entries = %v, want [a.txt dir]", names)
	}
	sub, err := r.TreePath(head, "dir")
	if err != nil {
		t.Fatalf("TreePath: %v", err)
	}
	e, err := sub.TreeEntry("b.txt")
	if err != nil {
		t.Fatalf("TreeEntry: %v", err)
	}
	content, err := e.Contents()
	if err != nil || string(content) != "bee\n" {
		t.Fatalf("Contents = %q, %v; want \"bee\\n\"", content, err)
	}

	d, err := r.Diff(c)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if !strings.Contains(d.Stat, "a.txt") || strings.Contains(d.Stat, "b.txt") || !strings.Contains(d.Patch, "+two") {
		t.Fatalf("Diff = %q\n%s, want a change of a.txt only", d.Stat, d.Patch)
	}

	blame, err := r.BlameFile("HEAD", "a.txt")
	if err != nil {
		t.Fatalf("BlameFile: %v", err)
	}
	if got := blame.Line(1); got == nil || got.ID.String() != first {
		t.Fatalf("blame line 1 = %v, want %s", got, first)
	}
	if got := blame.Line(2); got == nil || got.ID.String() != second {
		t.Fatalf("blame line 2 = %v, want %s", got, second)
	}
}

func TestZeroIDOf(t *testing.T) {
	for _, tc := range []struct{ id, want string }{
		{strings.Repeat("a", 40), ZeroID},
		{strings.Repeat("a", 64), ZeroIDSHA256},
		{"", ZeroID},
	} {
		if got := ZeroIDOf(tc.id); got != tc.want {
			t.Errorf("ZeroIDOf(%q) = %q, want %q", tc.id, got, tc.want)
		}
		if !IsZeroHash(tc.want) {
			t.Errorf("IsZeroHash(%q) = false", tc.want)
		}
	}
	if len(ZeroIDSHA256) != 64 || strings.Trim(ZeroIDSHA256, "0") != "" {
		t.Fatalf("ZeroIDSHA256 = %q", ZeroIDSHA256)
	}
	for _, h := range []string{strings.Repeat("0", 39), strings.Repeat("0", 41), strings.Repeat("0", 63), strings.Repeat("0", 65)} {
		if IsZeroHash(h) {
			t.Errorf("IsZeroHash(%d zeros) = true", len(h))
		}
	}
}

func TestInitFormatSHA1(t *testing.T) {
	for _, format := range []string{"", "sha1"} {
		path := filepath.Join(t.TempDir(), "r")
		if _, err := InitFormat(t.Context(), path, true, format); err != nil {
			t.Fatalf("InitFormat(%q): %v", format, err)
		}
		if got := gittest.Git(t, path+".git", nil, "rev-parse", "--show-object-format"); got != "sha1" {
			t.Fatalf("InitFormat(%q) object format = %q, want sha1", format, got)
		}
	}
}

// fakeGitVersion makes InitFormat see an installed git of version v.
func fakeGitVersion(t *testing.T, v Version) {
	t.Helper()
	saved := binVersion
	binVersion = func(context.Context) (Version, error) { return v, nil }
	t.Cleanup(func() { binVersion = saved })
}

func TestInitFormatOldGit(t *testing.T) {
	fakeGitVersion(t, Version{Major: 2, Minor: 28, Patch: 1})

	path := filepath.Join(t.TempDir(), "r")
	_, err := InitFormat(t.Context(), path, true, "sha256")
	if !errors.Is(err, ErrObjectFormatUnsupported) {
		t.Fatalf("InitFormat(sha256) error = %v, want ErrObjectFormatUnsupported", err)
	}
	if _, statErr := os.Stat(path + ".git"); statErr == nil {
		t.Error("InitFormat(sha256) created a repository on an old git")
	}
}

// TestInitFormatSHA1OnOldGit stands in for git 2.28 with a git that fails on
// --object-format, as that one does.
func TestInitFormatSHA1OnOldGit(t *testing.T) {
	fakeGitVersion(t, Version{Major: 2, Minor: 28})
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	script := filepath.Join(dir, "bin", "git")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "#!/bin/sh\necho \"$@\" >> " + log + "\ncase \"$*\" in *object-format*) echo 'unknown option' >&2; exit 129;; esac\nexec " + realGit(t) + " \"$@\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(script)+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := InitFormat(t.Context(), filepath.Join(dir, "r"), true, "sha1"); err != nil {
		t.Fatalf("InitFormat(sha1) on an old git: %v", err)
	}
}

func realGit(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	return p
}
