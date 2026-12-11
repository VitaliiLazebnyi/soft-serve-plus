//go:build !windows

package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/soft-serve/git/gittest"
	"github.com/charmbracelet/soft-serve/pkg/proto"
)

// TestRefDeleteRunsHooks checks that `repo branch delete` and `repo tag
// delete` consult the operator's update hooks, per-repository and global, as
// a push that deletes the ref would, and leave the ref alone when one
// refuses.
func TestRefDeleteRunsHooks(t *testing.T) {
	t.Parallel()
	ctx, be := newAuthTestContext(t)
	ownerCtx := withUser(t, ctx, be, "owner", false)
	if _, err := be.CreateRepository(ownerCtx, "r", proto.UserFromContext(ownerCtx), proto.RepositoryOptions{}); err != nil {
		t.Fatal(err)
	}
	cfg := cmdsOf(ctx).cfg
	bare := filepath.Join(cfg.DataPath, "repos", "r.git")
	root := gittest.Commit(t, bare, gittest.Valid, gittest.Tree(t, bare, "f", "root\n"), "root")
	for _, ref := range []string{"refs/heads/main", "refs/heads/keep", "refs/heads/drop", "refs/tags/keep", "refs/tags/drop"} {
		gittest.Git(t, bare, nil, "update-ref", ref, root)
	}
	gittest.Git(t, bare, nil, "symbolic-ref", "HEAD", "refs/heads/main")

	// A per-repository hook protects "keep", the global one "drop".
	local := filepath.Join(bare, "hooks", "update.d", "protect")
	if err := os.WriteFile(local, []byte("#!/bin/sh\ncase \"$1\" in *keep) echo \"$1 is protected by $SOFT_SERVE_USERNAME\" >&2; exit 1;; esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg.DataPath, "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(cfg.DataPath, "hooks", "update")
	if err := os.WriteFile(global, []byte("#!/bin/sh\ncase \"$1\" in *drop) echo \"no deletes\"; exit 1;; esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		args []string
		ref  string
		msg  string
	}{
		{[]string{"branch", "delete", "r", "keep"}, "refs/heads/keep", "refs/heads/keep is protected by owner"},
		{[]string{"tag", "delete", "r", "keep"}, "refs/tags/keep", "refs/tags/keep is protected by owner"},
		{[]string{"branch", "delete", "r", "drop"}, "refs/heads/drop", "no deletes"},
		{[]string{"tag", "delete", "r", "drop"}, "refs/tags/drop", "no deletes"},
	} {
		err := runRepo(t, ownerCtx, tc.args...)
		if !errors.Is(err, errRefHookRejected) || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%v: err = %v, want a hook rejection containing %q", tc.args, err, tc.msg)
		}
		if got := gittest.Git(t, bare, nil, "rev-parse", "--verify", "-q", tc.ref); strings.TrimSpace(got) != root {
			t.Errorf("%v: %s = %q after a refused delete, want %s", tc.args, tc.ref, got, root)
		}
	}

	// Without the hooks refusing, the deletes go through.
	for _, p := range []string{local, global} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"branch", "delete", "r", "keep"}, {"tag", "delete", "r", "keep"}} {
		if err := runRepo(t, ownerCtx, args...); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
}
