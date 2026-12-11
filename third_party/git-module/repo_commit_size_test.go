package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bigMessageRepo makes a repository with one commit whose message is size
// bytes and returns it with the ID of the commit.
func bigMessageRepo(t *testing.T, size int) (*Repository, string) {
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
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	msg := filepath.Join(dir, "msg.txt")
	require.NoError(t, os.WriteFile(msg, []byte("subject\n\n"+strings.Repeat("x", size)+"\n"), 0o600))
	run("-c", "core.hooksPath="+os.DevNull, "commit", "-q", "--allow-empty", "--cleanup=verbatim", "-F", msg)
	id := run("rev-parse", "HEAD")
	r, err := Open(dir)
	require.NoError(t, err)
	return r, id
}

func withMaxCommitObjectSize(t *testing.T, n int64) {
	old := MaxCommitObjectSize
	MaxCommitObjectSize = n
	t.Cleanup(func() { MaxCommitObjectSize = old })
}

func TestCatFileCommit_boundsMessage(t *testing.T) {
	withMaxCommitObjectSize(t, 4096)
	r, id := bigMessageRepo(t, 100000)

	c, err := r.CatFileCommit(id)
	require.NoError(t, err)
	assert.Equal(t, "subject", c.Summary())
	assert.LessOrEqual(t, len(c.Message), 4096+len(CommitMessageTruncated))
	assert.True(t, strings.HasSuffix(c.Message, CommitMessageTruncated))
	assert.Equal(t, id, c.ID.String())
}

func TestCatFileCommit_smallMessageIntact(t *testing.T) {
	withMaxCommitObjectSize(t, 4096)
	r, id := bigMessageRepo(t, 100)

	c, err := r.CatFileCommit(id)
	require.NoError(t, err)
	assert.Equal(t, "subject\n\n"+strings.Repeat("x", 100)+"\n", c.Message)
}

func TestCatFileCommit_limitInsideHeaders(t *testing.T) {
	// 100 bytes end inside the committer header, after the tree.
	withMaxCommitObjectSize(t, 100)
	r, id := bigMessageRepo(t, 1000)

	c, err := r.CatFileCommit(id)
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(c.Message, CommitMessageTruncated))
}

func TestCatFileCommits_boundsMessage(t *testing.T) {
	withMaxCommitObjectSize(t, 4096)
	r, id := bigMessageRepo(t, 100000)

	commits, errs, err := r.CatFileCommits([]string{id, id})
	require.NoError(t, err)
	require.NoError(t, errs[0])
	require.NotNil(t, commits[0])
	assert.LessOrEqual(t, len(commits[0].Message), 4096+len(CommitMessageTruncated))
	assert.True(t, strings.HasSuffix(commits[0].Message, CommitMessageTruncated))
	assert.Equal(t, "subject", commits[0].Summary())
}

func TestCatFileCommits_limitInsideHeaders(t *testing.T) {
	// 100 bytes end inside the committer header, after the tree.
	withMaxCommitObjectSize(t, 100)
	r, id := bigMessageRepo(t, 1000)

	commits, errs, err := r.CatFileCommits([]string{id})
	require.NoError(t, err)
	require.NoError(t, errs[0])
	assert.True(t, strings.HasSuffix(commits[0].Message, CommitMessageTruncated))
}

func TestCatFileCommits_missing(t *testing.T) {
	r, _ := bigMessageRepo(t, 10)
	_, _, err := r.CatFileCommits([]string{strings.Repeat("0", 40)})
	assert.ErrorIs(t, err, ErrRevisionNotExist)
}
