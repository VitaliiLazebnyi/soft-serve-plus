package git

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRevParse_resolvesRevision(t *testing.T) {
	r, id := bigMessageRepo(t, 10)

	got, err := r.RevParse("HEAD")
	require.NoError(t, err)
	assert.Equal(t, id, got)

	got, err = r.RevParse(id)
	require.NoError(t, err)
	assert.Equal(t, id, got)
}

// A rev that starts with "-" must not reach git as an option. Before the
// fix, git printed its answer to each of these options and RevParse returned
// that output as if it were a commit ID.
func TestRevParse_optionLikeRevNotRead(t *testing.T) {
	r, _ := bigMessageRepo(t, 10)

	for _, rev := range []string{"--git-dir", "--show-toplevel", "--all", "--end-of-options"} {
		t.Run(rev, func(t *testing.T) {
			got, err := r.RevParse(rev)
			assert.ErrorIs(t, err, ErrRevisionNotExist)
			assert.Empty(t, got)
		})
	}
}

func TestRevParse_missingRevision(t *testing.T) {
	r, _ := bigMessageRepo(t, 10)

	_, err := r.RevParse("refs/heads/does-not-exist")
	assert.ErrorIs(t, err, ErrRevisionNotExist)
}
