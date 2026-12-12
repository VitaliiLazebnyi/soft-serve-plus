package git

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestRepo creates a repository with the given object format and one
// commit per entry of contents, each rewriting file.txt, and returns it.
func newTestRepo(t *testing.T, format string, contents []string) (*Repository, string) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=nobody",
			"GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=nobody")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return string(out)
	}
	run("init", "-q", "--object-format="+format)
	require.NoError(t, os.Mkdir(dir+"/sub", 0o755))
	require.NoError(t, os.WriteFile(dir+"/sub/in.txt", []byte("x\n"), 0o644))
	require.NoError(t, os.WriteFile(dir+"/run.sh", []byte("#!/bin/sh\n"), 0o755))
	require.NoError(t, os.Symlink("run.sh", dir+"/link"))
	for i, c := range contents {
		require.NoError(t, os.WriteFile(dir+"/file.txt", []byte(c), 0o644))
		run("add", "-A")
		// Windows has no executable bit; record it in the index directly.
		run("update-index", "--chmod=+x", "run.sh")
		run("-c", "core.hooksPath="+os.DevNull, "commit", "-q", "-m", fmt.Sprintf("c%d", i))
	}
	r, err := Open(dir)
	require.NoError(t, err)
	return r, dir
}

func TestLsTree_bothFormats(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			r, _ := newTestRepo(t, format, []string{"a\n"})
			tree, err := r.LsTree("HEAD")
			require.NoError(t, err)
			entries, err := tree.Entries()
			require.NoError(t, err)

			got := map[string]EntryMode{}
			for _, e := range entries {
				got[e.Name()] = e.Mode()
				want := 40
				if format == "sha256" {
					want = 64
				}
				assert.Len(t, e.ID().String(), want, e.Name())
			}
			assert.Equal(t, map[string]EntryMode{
				"file.txt": EntryBlob,
				"link":     EntrySymlink,
				"run.sh":   EntryExec,
				"sub":      EntryTree,
			}, got)
		})
	}
}

func TestParseTree(t *testing.T) {
	id40 := strings.Repeat("a", 40)
	id64 := strings.Repeat("b", 64)

	t.Run("valid", func(t *testing.T) {
		data := "100644 blob " + id40 + "\ta.txt\n" +
			"160000 commit " + id64 + "\tmod\n" +
			"040000 tree " + id64 + "\t\"q\\\\x\"\n"
		entries, err := parseTree(&Tree{}, []byte(data))
		require.NoError(t, err)
		require.Len(t, entries, 3)
		assert.Equal(t, "a.txt", entries[0].Name())
		assert.Equal(t, id40, entries[0].ID().String())
		assert.Equal(t, EntryCommit, entries[1].Mode())
		assert.Equal(t, id64, entries[1].ID().String())
	})

	t.Run("lone quote", func(t *testing.T) {
		entries, err := parseTree(&Tree{}, []byte("100644 blob "+id40+"\t\"\n"))
		require.NoError(t, err)
		assert.Equal(t, "\"", entries[0].Name())
	})

	// Malformed output must give an error, never a panic.
	for name, data := range map[string]string{
		"short mode":       "1006",
		"mode only":        "100644",
		"truncated type":   "100644 bl",
		"commit truncated": "160000 comm",
		"no tab":           "100644 blob " + id40,
		"empty after tab":  "100644 blob " + id40 + "\t",
		"no newline":       "100644 blob " + id40 + "\tname",
		"bad id length":    "100644 blob abc\tname\n",
		"unknown mode":     "999999 blob " + id40 + "\tname\n",
		"second entry cut": "100644 blob " + id40 + "\ta\n100644 b",
	} {
		t.Run(name, func(t *testing.T) {
			assert.NotPanics(t, func() {
				_, err := parseTree(&Tree{}, []byte(data))
				assert.Error(t, err)
			})
		})
	}
}

func TestBlameFile_bothFormats(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			r, _ := newTestRepo(t, format, []string{"one\ntwo\n", "one\nTWO\nthree\n"})
			first, err := r.CatFileCommit("HEAD~1")
			require.NoError(t, err)
			head, err := r.CatFileCommit("HEAD")
			require.NoError(t, err)

			b, err := r.BlameFile("HEAD", "file.txt")
			require.NoError(t, err)
			require.NotNil(t, b.Line(3))
			assert.Nil(t, b.Line(4))
			assert.Equal(t, first.ID.String(), b.Line(1).ID.String())
			assert.Equal(t, head.ID.String(), b.Line(2).ID.String())
			assert.Equal(t, head.ID.String(), b.Line(3).ID.String())
			assert.Len(t, b.Line(1).ID.String(), map[string]int{"sha1": 40, "sha256": 64}[format])
		})
	}
}
