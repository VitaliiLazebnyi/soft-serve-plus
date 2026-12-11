package git

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runSlow runs c with files as stdout and stderr. git's child (sleep) outlives
// the killed git and keeps a pipe open, which would make Wait wait for it.
func runSlow(t *testing.T, c *Command) error {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "out")
	require.NoError(t, err)
	defer out.Close()
	return c.RunInDirPipeline(out, out, t.TempDir())
}

func TestCommand_cancellationIsNotTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	err := runSlow(t, NewCommand("-c", "alias.slow=!exec sleep 10", "slow").WithContext(ctx))
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, ErrExecTimeout)
}

func TestCommand_deadlineIsTimeout(t *testing.T) {
	err := runSlow(t, NewCommand("-c", "alias.slow=!exec sleep 10", "slow").
		WithTimeout(100*time.Millisecond))
	assert.ErrorIs(t, err, ErrExecTimeout)
}

func TestCommand_AddOptionsKeepsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCommand("--version").WithContext(ctx).WithTimeout(time.Second)
	c.AddOptions(CommandOptions{})
	assert.Equal(t, ctx, c.ctx)
	assert.Equal(t, time.Second, c.timeout)
}

func TestCatFileCommit_honoursContext(t *testing.T) {
	r, _ := bigMessageRepo(t, 10)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// An unknown revision fails in rev-parse, so only a rev-parse that gets
	// the context reports the cancellation.
	_, err := r.CatFileCommit("no-such-rev", CatFileCommitOptions{CommandOptions: CommandOptions{Context: ctx}})
	assert.ErrorIs(t, err, context.Canceled)
}
