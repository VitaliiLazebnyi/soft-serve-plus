package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/charmbracelet/soft-serve/git"
	"github.com/charmbracelet/soft-serve/internal/termtext"
	"github.com/charmbracelet/soft-serve/pkg/gitserve"
	"github.com/charmbracelet/soft-serve/pkg/hooks"
	"github.com/charmbracelet/soft-serve/pkg/proto"
)

// errRefHookRejected is returned, wrapped, when an operator hook refuses
// the deletion of a ref.
var errRefHookRejected = errors.New("rejected by a hook")

// hookWaitDelay is how long a hook's output pipe may stay open after the
// hook has exited or been killed. A hook that starts a background process
// leaves it holding the pipe, and without a bound the command would wait for
// that process to exit. It is a variable for the tests.
var hookWaitDelay = 5 * time.Second

// refHookEnv returns the environment of the operator hooks run for the
// deletion of a ref in rr: that of the hooks of a push, with the git
// configuration the server gives git for a push (see git.ServerConfig).
func (cmds *Commands) refHookEnv(ctx context.Context, name, dir string) []string {
	return git.WithServerConfig(gitserve.ServiceEnv(os.Environ(), append(hooks.Env(cmds.cfg, hooks.Request{
		Transport: hooks.TransportSSH,
		Repo:      name,
		User:      proto.UserFromContext(ctx),
		PublicKey: proto.PublicKeyFromContext(ctx),
	}), "GIT_DIR="+dir)))
}

// runDeleteHooks runs the repository's pre-receive and update hooks for the
// deletion of ref, which holds oldID, as git would for a push that deletes
// it, and returns an error wrapping errRefHookRejected, with the hook's
// output, when one of them exits non-zero.
//
// `repo branch delete` and `repo tag delete` delete the ref themselves, so
// without this the hooks an operator uses to protect refs (hooks/update.d/*
// and the global hooks/update) would apply to a push but not to the
// command. The scripts run are the ones the server generated, so the
// hook directories and the global hooks are consulted as for a push, with
// the same environment. runPostDeleteHooks runs the hooks that follow.
func (cmds *Commands) runDeleteHooks(ctx context.Context, rr proto.Repository, ref, oldID string) error {
	name := proto.SanitizeRepo(rr.Name())
	dir := hooks.RepoPath(cmds.cfg, name)
	env := cmds.refHookEnv(ctx, name, dir)
	newID := git.ZeroIDOf(oldID)

	for _, h := range []struct {
		name  string
		args  []string
		stdin string
	}{
		{hooks.PreReceiveHook, nil, oldID + " " + newID + " " + ref + "\n"},
		{hooks.UpdateHook, []string{ref, oldID, newID}, ""},
	} {
		out, err := cmds.runRefHook(ctx, dir, env, h.name, h.args, h.stdin)
		var exit *exec.ExitError
		switch {
		case err == nil:
		case errors.As(err, &exit):
			msg := termtext.Sanitize(strings.TrimSpace(out))
			cmds.logger.Info("ref deletion rejected by hook", "repo", rr.Name(), "ref", ref, "hook", h.name, "err", err)
			if msg == "" {
				return fmt.Errorf("%s: the %s hook exited with an error: %w", ref, h.name, errRefHookRejected)
			}
			return fmt.Errorf("%s: the %s hook declined: %s: %w", ref, h.name, msg, errRefHookRejected)
		default:
			return cmds.gitFailed(ctx, "run "+h.name+" hook", rr.Name(), err)
		}
	}
	return nil
}

// runPostDeleteHooks runs the repository's post-receive and post-update
// hooks for the deletion of ref, which held oldID, after it is deleted, as
// git does after a push that deletes it. As for a push, their exit status
// changes nothing, so a failure is only logged.
//
// The environment has no SOFT_SERVE_PUSH_REFS, so the generated post-receive
// script only runs the operator's hooks, and does not tell the server that a
// push updated the ref: the command sends the webhook event itself, and the
// push's own would send it twice.
func (cmds *Commands) runPostDeleteHooks(ctx context.Context, rr proto.Repository, ref, oldID string) {
	name := proto.SanitizeRepo(rr.Name())
	dir := hooks.RepoPath(cmds.cfg, name)
	env := cmds.refHookEnv(ctx, name, dir)

	for _, h := range []struct {
		name  string
		args  []string
		stdin string
	}{
		{hooks.PostReceiveHook, nil, oldID + " " + git.ZeroIDOf(oldID) + " " + ref + "\n"},
		{hooks.PostUpdateHook, []string{ref}, ""},
	} {
		if _, err := cmds.runRefHook(ctx, dir, env, h.name, h.args, h.stdin); err != nil {
			cmds.logger.Warn("hook failed after a ref deletion", "repo", rr.Name(), "ref", ref, "hook", h.name, "err", err)
		}
	}
}

// runRefHook runs the generated hook script name of the repository in dir
// with env, and returns what it wrote. A hook that does not exist or is not
// executable is skipped, as git skips it. An *exec.ExitError means the hook
// exited non-zero.
//
// A hook that has exited but left a process holding its output does not hold
// the command up past hookWaitDelay, and counts as having succeeded.
func (cmds *Commands) runRefHook(ctx context.Context, dir string, env []string, name string, args []string, stdin string) (string, error) {
	path := filepath.Join(dir, "hooks", name)
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("stat hook: %w", err)
	}
	// Git skips a hook that is not executable. Windows has no execute
	// bit, so there the script is run with sh, as git for Windows does.
	argv := append([]string{path}, args...)
	if runtime.GOOS == "windows" {
		argv = append([]string{"sh"}, argv...)
	} else if fi.Mode()&0o111 == 0 {
		return "", nil
	}

	var out bytes.Buffer
	c := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // the hook script the server generated
	c.Dir = dir
	c.Env = env
	c.Stdin = strings.NewReader(stdin)
	c.Stdout, c.Stderr = &out, &out
	c.WaitDelay = hookWaitDelay
	err = c.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		cmds.logger.Warn("hook left a process holding its output", "hook", name, "dir", dir)
		err = nil
	}
	return out.String(), err
}
