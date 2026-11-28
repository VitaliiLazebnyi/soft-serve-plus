//go:build !windows

package repo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/soft-serve/git"
)

// Copying a file name must not put control characters on the clipboard: a
// name with a newline pasted into a shell without bracketed paste runs the
// part after it.
func TestFilesCopyNameEscapesControlCharacters(t *testing.T) {
	t.Parallel()
	const name = "x\n rm -rf ~ #"
	dir := filepath.Join(t.TempDir(), "repo")
	gitRun(t, filepath.Dir(dir), "init", "-q", "-b", "main", dir)
	if err := os.WriteFile(filepath.Join(dir, name), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plain.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "first")
	r, err := git.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := r.HEAD()
	if err != nil {
		t.Fatal(err)
	}

	f := NewFiles(cmdTestCommon(t))
	f.SetSize(80, 40)
	f.Update(OpenedMsg(openRepo{path: dir}))
	items := findMsg[FileItemsMsg](t, runCmd(f.Update(RefMsg{Ref: ref})))
	f.Update(items)

	copyKey := tea.KeyPressMsg{Code: 'c', Text: "c"}
	for i, it := range items.items {
		f.selector.Select(i)
		want := it.(FileItem).Title()
		msgs := copyMsgs(f.Update(copyKey))
		if len(msgs) != 1 {
			t.Fatalf("copy produced %d CopyMsgs, want 1", len(msgs))
		}
		if msgs[0].Text != want || strings.ContainsAny(msgs[0].Text, "\n\x1b") {
			t.Errorf("copied %q, want %q", msgs[0].Text, want)
		}
		if want != "plain.txt" && want != `x\n rm -rf ~ #` {
			t.Errorf("title = %q", want)
		}
	}
}
