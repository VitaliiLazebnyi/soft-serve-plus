package git

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/aymanbagabas/git-module"
)

// Branches returns the names of the repository's branches, none for a
// repository without any.
func (r *Repository) Branches() ([]string, error) {
	heads, err := r.gm.ShowRef(git.ShowRefOptions{Heads: true, CommandOptions: git.CommandOptions{Context: r.ctx}})
	if err != nil {
		// As in References: git show-ref exits with status 1 and prints
		// nothing when nothing matches.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return []string{}, nil
		}
		return nil, err
	}
	branches := make([]string, len(heads))
	for i := range heads {
		branches[i] = strings.TrimPrefix(heads[i].Refspec, RefsHeads)
	}
	return branches, nil
}

// StashList returns the repository's stashes. It must run in a work tree.
func (r *Repository) StashList() ([]*git.Stash, error) {
	return r.gm.StashList(git.StashListOptions{CommandOptions: git.CommandOptions{Context: r.ctx}})
}

// Tags returns the names of the repository's tags, the most recently
// created first.
//
// It runs git tag itself rather than git-module's Tags, which first runs
// `git version` without a context, to choose a sort git has had since 2.5,
// and keeps a failure of it for the life of the process.
//
// The output is read as one name per line, so columns, which column.ui or
// column.tag can turn on, are turned off.
func (r *Repository) Tags() ([]string, error) {
	out, err := NewCommand(r.ctx, "tag", "--list", "--no-column", "--sort=-creatordate").RunInDir(r.Path)
	if err != nil {
		return nil, err
	}
	tags := strings.Split(string(out), "\n")
	return tags[:len(tags)-1], nil
}

// ShowRefVerify returns the object ID the full ref name refspec, such as
// "refs/heads/main", points to.
func (r *Repository) ShowRefVerify(refspec string) (string, error) {
	return r.gm.ShowRefVerify(refspec, git.ShowRefVerifyOptions{CommandOptions: git.CommandOptions{Context: r.ctx}})
}

// RevListCount returns how many commits git rev-list lists for revs, at most
// maxCount of them when maxCount is more than 0.
func (r *Repository) RevListCount(maxCount int, revs ...string) (int64, error) {
	opt := git.RevListCountOptions{CommandOptions: git.CommandOptions{Context: r.ctx}}
	if maxCount > 0 {
		opt.Args = []string{"--max-count=" + strconv.Itoa(maxCount)}
	}
	return r.gm.RevListCount(revs, opt)
}

// DeleteBranch deletes the branch, a short name such as "main", whether or
// not it is merged (git branch -D). It is not bound to r's context: once
// started, a deletion finishes even if the session that asked for it ends,
// so the caller can still report it and send its event.
func (r *Repository) DeleteBranch(branch string) error {
	return r.gm.DeleteBranch(branch, git.DeleteBranchOptions{
		Force:          true,
		CommandOptions: r.writeOptions(context.WithoutCancel(r.ctx)),
	})
}

// DeleteTag deletes the tag, a short name such as "v1.0.0". Like
// DeleteBranch, it finishes once started, whatever happens to r's context.
func (r *Repository) DeleteTag(tag string) error {
	return r.gm.DeleteTag(tag, git.DeleteTagOptions{
		CommandOptions: r.writeOptions(context.WithoutCancel(r.ctx)),
	})
}

// ErrRefChanged is returned by DeleteRef when the ref no longer holds the ID
// the caller expected, or no longer exists.
var ErrRefChanged = errors.New("ref changed")

// DeleteRef deletes the full ref name ref, which must hold oldID, and
// returns ErrRefChanged when it holds another ID or is gone, so a ref
// that moved after the caller read it is not deleted. A symbolic ref is
// deleted itself, not what it points at. Like DeleteBranch, it finishes
// once started.
func (r *Repository) DeleteRef(ref, oldID string) error {
	ctx := context.WithoutCancel(r.ctx)
	_, err := NewCommand(ctx, "update-ref", "-d", "--no-deref", "--end-of-options", ref, oldID).
		AddOptions(r.writeOptions(ctx)).RunInDir(r.Path)
	if err == nil {
		return nil
	}
	// git's message for a mismatch is not stable, so the ref is read again.
	cur, rerr := r.gm.ShowRefVerify(ref, git.ShowRefVerifyOptions{CommandOptions: git.CommandOptions{Context: ctx}})
	if errors.Is(rerr, git.ErrReferenceNotExist) || (rerr == nil && cur != oldID) {
		return ErrRefChanged
	}
	return err
}

// LatestCommitTime returns the committer date of the most recently committed
// ref tip, as git-module's LatestCommitTime does.
func (r *Repository) LatestCommitTime() (time.Time, error) {
	return r.gm.LatestCommitTime(git.LatestCommitTimeOptions{CommandOptions: git.CommandOptions{Context: r.ctx}})
}

// PeelsToCommit reports whether rev names an object that is a commit or
// an annotated tag that ends at one. It returns an error when rev names
// no object at all, so a missing object is not taken for a non-commit.
func (r *Repository) PeelsToCommit(rev string) (bool, error) {
	opt := git.CommandOptions{Context: r.ctx}
	typ, err := r.gm.CatFileType(rev, git.CatFileTypeOptions{CommandOptions: opt})
	if err != nil {
		return false, err
	}
	switch typ {
	case git.ObjectCommit:
		return true, nil
	case git.ObjectTag:
		if _, err := r.gm.RevParse(rev+"^{commit}", git.RevParseOptions{CommandOptions: opt}); err != nil {
			if errors.Is(err, git.ErrRevisionNotExist) {
				return false, nil
			}
			return false, err
		}
		return true, nil
	}
	return false, nil
}
