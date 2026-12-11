package git

import (
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTagCommit_annotatedTagHasCommitID(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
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
			run("-c", "core.hooksPath="+os.DevNull, "commit", "-q", "--allow-empty", "-m", "c")
			run("tag", "-a", "v1", "-m", "annotated")
			commitID := trim(run("rev-parse", "HEAD"))
			tagID := trim(run("rev-parse", "v1"))
			require.NotEqual(t, commitID, tagID)

			r, err := Open(dir)
			require.NoError(t, err)
			c, err := r.TagCommit("v1")
			require.NoError(t, err)
			assert.Equal(t, commitID, c.ID.String())
		})
	}
}

func trim(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == ' ') {
		s = s[:len(s)-1]
	}
	return s
}
