//go:build !windows

package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// refHookRepo creates repository "r" with branches main and topic at the same
// commit, and returns its path and that commit.
func refHookRepo(t *testing.T) (ctx context.Context, bare, root string) {
	t.Helper()
	ctx, be := newAuthTestContext(t)
	ctx = withUser(t, ctx, be, "owner", false)
	if _, err := be.CreateRepository(ctx, "r", proto.UserFromContext(ctx), proto.RepositoryOptions{}); err != nil {
		t.Fatal(err)
	}
	bare = filepath.Join(cmdsOf(ctx).cfg.DataPath, "repos", "r.git")
	root = gittest.Commit(t, bare, gittest.Valid, gittest.Tree(t, bare, "f", "root\n"), "root")
	for _, ref := range []string{"refs/heads/main", "refs/heads/topic", "refs/tags/v1"} {
		gittest.Git(t, bare, nil, "update-ref", ref, root)
	}
	gittest.Git(t, bare, nil, "symbolic-ref", "HEAD", "refs/heads/main")
	return ctx, bare, root
}

func writeHookFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestRefDeleteKeepsMovedRef checks that a ref a concurrent push moves while
// the hooks run is not deleted: the hooks approved its old ID.
func TestRefDeleteKeepsMovedRef(t *testing.T) {
	t.Parallel()
	ctx, bare, root := refHookRepo(t)
	next := gittest.Commit(t, bare, gittest.Valid, gittest.Tree(t, bare, "f", "next\n"), "next", root)

	// The hook is the concurrent push: it moves the ref after reading it.
	writeHookFile(t, filepath.Join(bare, "hooks", "update.d", "mover"),
		"git update-ref \"$1\" "+next+" \"$2\"\n")

	for _, tc := range []struct {
		args []string
		ref  string
	}{
		{[]string{"branch", "delete", "r", "topic"}, "refs/heads/topic"},
		{[]string{"tag", "delete", "r", "v1"}, "refs/tags/v1"},
	} {
		err := runRepo(t, ctx, tc.args...)
		if err == nil || !strings.Contains(err.Error(), "changed while it was being deleted") {
			t.Errorf("%v: err = %v, want a changed-while-deleting error", tc.args, err)
		}
		if got := gittest.Git(t, bare, nil, "rev-parse", "--verify", "-q", tc.ref); strings.TrimSpace(got) != next {
			t.Errorf("%v: %s = %q, want the moved tip %s", tc.args, tc.ref, got, next)
		}
	}
}

// TestRefDeleteHookLeavesChild checks that a hook that leaves a background
// process holding its output does not hold the command up.
//
// It changes hookWaitDelay, so it does not run in parallel with other tests.
func TestRefDeleteHookLeavesChild(t *testing.T) {
	old := hookWaitDelay
	hookWaitDelay = 200 * time.Millisecond
	t.Cleanup(func() { hookWaitDelay = old })

	ctx, bare, _ := refHookRepo(t)
	writeHookFile(t, filepath.Join(bare, "hooks", "update.d", "bg"), "sleep 30 &\n")

	done := make(chan error, 1)
	go func() { done <- runRepo(t, ctx, "branch", "delete", "r", "topic") }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("delete: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the command waited for the hook's background process")
	}
	if got := gittest.Git(t, bare, nil, "for-each-ref", "refs/heads/topic"); strings.TrimSpace(got) != "" {
		t.Errorf("topic = %q after the delete, want it gone", got)
	}
}

// TestRefDeleteHookEnvironmentAndPostHooks checks that the hooks get the git
// configuration a push's hooks get, and that post-receive and post-update run
// after a delete, and only after one that happened, without the variable that
// would make the server send a second webhook event.
func TestRefDeleteHookEnvironmentAndPostHooks(t *testing.T) {
	t.Parallel()
	ctx, bare, root := refHookRepo(t)
	out := filepath.Join(t.TempDir(), "out")

	writeHookFile(t, filepath.Join(bare, "hooks", "update.d", "env"),
		"echo \"update $GIT_CONFIG_COUNT $(git config --get gc.autoDetach)\" >>"+out+"\n[ \"$1\" = refs/heads/keep ] && exit 1\nexit 0\n")
	writeHookFile(t, filepath.Join(bare, "hooks", "post-receive.d", "after"),
		"echo \"post-receive ${SOFT_SERVE_PUSH_REFS:-unset} $(cat)\" >>"+out+"\n")
	writeHookFile(t, filepath.Join(bare, "hooks", "post-update.d", "after"),
		"echo \"post-update $*\" >>"+out+"\n")
	gittest.Git(t, bare, nil, "update-ref", "refs/heads/keep", root)

	if err := runRepo(t, ctx, "branch", "delete", "r", "keep"); !errors.Is(err, errRefHookRejected) {
		t.Fatalf("delete of a refused ref: %v", err)
	}
	if b, _ := os.ReadFile(out); strings.Contains(string(b), "post-") {
		t.Fatalf("post hooks ran for a refused delete:\n%s", b)
	}

	if err := runRepo(t, ctx, "branch", "delete", "r", "topic"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	zero := strings.Repeat("0", len(root))
	for _, want := range []string{
		"update 2 false",
		"post-receive unset " + root + " " + zero + " refs/heads/topic",
		"post-update refs/heads/topic",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("hook output lacks %q:\n%s", want, got)
		}
	}
}
