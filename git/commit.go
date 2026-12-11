package git

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"charm.land/log/v2"
	"github.com/aymanbagabas/git-module"
)

// ZeroID is the zero hash of a SHA-1 repository. ZeroIDOf gives the one
// for a repository's own format.
const ZeroID = git.EmptyID

// ZeroIDSHA256 is the zero hash of a SHA-256 repository.
const ZeroIDSHA256 = git.EmptyIDSHA256

// ZeroIDOf returns the zero hash as long as id: the SHA-256 one for a
// 64-digit id, the SHA-1 one otherwise.
func ZeroIDOf(id string) string {
	if len(id) == len(ZeroIDSHA256) {
		return ZeroIDSHA256
	}
	return ZeroID
}

var zeroHashPattern = regexp.MustCompile(`^(0{40}|0{64})$`)

// IsZeroHash returns whether the hash is a zero hash.
func IsZeroHash(h string) bool {
	return zeroHashPattern.MatchString(h)
}

// Commit is a commit read from a repository. It is a struct of its own, not
// an alias of git-module's Commit, because that type carries methods
// (Parent, Ancestors, Entries, Blob, ...) that run git without the
// repository's context or limits and outside the recovery of
// CatFileCommit. Only what callers need is copied out of it.
type Commit struct {
	// ID is the hash of the commit.
	ID *git.SHA1
	// Author and Committer are never nil in a commit read from a
	// repository.
	Author    *git.Signature
	Committer *git.Signature
	// Message is the full commit message.
	Message string

	parents []*git.SHA1
}

// newCommit copies what Commit holds out of a commit git-module parsed.
func newCommit(c *git.Commit) *Commit {
	n := &Commit{ID: c.ID, Author: c.Author, Committer: c.Committer, Message: c.Message}
	for i := 0; ; i++ {
		id, err := c.ParentID(i)
		if err != nil {
			break
		}
		n.parents = append(n.parents, id)
	}
	return n
}

// Summary returns the first line of the commit message.
func (c *Commit) Summary() string {
	s, _, _ := strings.Cut(c.Message, "\n")
	return s
}

// ParentsCount returns the number of parents: 0 for a root commit.
func (c *Commit) ParentsCount() int { return len(c.parents) }

// ParentID returns the hash of the n-th parent (0-based). It returns
// git.ErrParentNotExist if there is no such parent.
func (c *Commit) ParentID(n int) (*git.SHA1, error) {
	if n < 0 || n >= len(c.parents) {
		return nil, git.ErrParentNotExist
	}
	return c.parents[n], nil
}

// Commits is a list of commits.
type Commits []*Commit

// git-module's commit parser (parseCommit, parseSignature) indexes the
// commit object without checking its shape: a header line without a space,
// an author or committer without "<email>" or without a date all panic, and
// a date it cannot read is a *time.ParseError or *strconv.NumError. git
// accepts such commits in a push (the server does not fsck), and old
// imported histories hold some. Every read of a commit therefore goes
// through CatFileCommit below, which turns all of these into
// ErrMalformedCommit, and the git-module methods that read commits with its
// own CatFileCommit (Log, CommitByRevision, BranchCommit, TagCommit) are
// replaced by methods that use this one.

// CatFileCommit returns the commit for the given revision. A commit
// git-module cannot parse, or one without an author or committer, is an
// ErrMalformedCommit. Its message names only the revision, since it reaches
// SSH users; what the parser reported is logged on the default logger.
func (r *Repository) CatFileCommit(rev string) (c *Commit, err error) {
	gc, err := r.catFileCommit(rev)
	if err != nil {
		return nil, err
	}
	return newCommit(gc), nil
}

// catFileCommit is CatFileCommit before the copy into a Commit.
func (r *Repository) catFileCommit(rev string) (c *git.Commit, err error) {
	malformed := func(reason any) error {
		// Debug, not Warn: nothing caches a failed parse, so anyone who
		// can push such a commit could otherwise fill the log.
		log.Debug("cannot parse commit", "path", r.Path, "rev", rev, "reason", reason)
		return fmt.Errorf("%w: %s", ErrMalformedCommit, rev)
	}
	defer func() {
		if p := recover(); p != nil {
			c, err = nil, malformed(p)
		}
	}()
	c, err = r.gm.CatFileCommit(rev, git.CatFileCommitOptions{CommandOptions: git.CommandOptions{Context: r.ctx}})
	if err != nil {
		if isParseError(err) {
			return nil, malformed(err)
		}
		return nil, err
	}
	// parseCommit leaves a signature nil when its line is missing, and
	// callers read c.Author.Name without checking.
	if c.Author == nil || c.Committer == nil {
		return nil, malformed("no author or committer")
	}
	return c, nil
}

// catFileCommits is CatFileCommit for many revisions at once: git-module
// reads them with one git process, instead of the two each CatFileCommit
// runs. The results are in the order of revs; a commit that is malformed
// has an ErrMalformedCommit in the second result and a nil commit, as
// CatFileCommit would return, and the error is for a failure of the whole
// read.
func (r *Repository) catFileCommits(revs []string) ([]*Commit, []error, error) {
	read, errs, err := r.catFileGitCommits(revs)
	if err != nil {
		return nil, nil, err
	}
	commits := make([]*Commit, len(read))
	for i, c := range read {
		if c != nil {
			commits[i] = newCommit(c)
		}
	}
	return commits, errs, nil
}

func (r *Repository) catFileGitCommits(revs []string) ([]*git.Commit, []error, error) {
	if len(revs) == 0 {
		return nil, nil, nil
	}
	commits, errs, err := r.gm.CatFileCommits(revs, git.CatFileCommitOptions{CommandOptions: git.CommandOptions{Context: r.ctx}})
	if err != nil {
		return nil, nil, err
	}
	for i, c := range commits {
		switch {
		case errs[i] != nil:
			log.Debug("cannot parse commit", "path", r.Path, "rev", revs[i], "reason", errs[i])
			commits[i], errs[i] = nil, fmt.Errorf("%w: %s", ErrMalformedCommit, revs[i])
		case c.Author == nil || c.Committer == nil:
			log.Debug("cannot parse commit", "path", r.Path, "rev", revs[i], "reason", "no author or committer")
			commits[i], errs[i] = nil, fmt.Errorf("%w: %s", ErrMalformedCommit, revs[i])
		}
	}
	return commits, errs, nil
}

// BranchCommit returns the commit the branch (a short name such as "main")
// points to. See CatFileCommit.
func (r *Repository) BranchCommit(branch string) (*Commit, error) {
	return r.CatFileCommit(RefsHeads + branch)
}

// TagCommit returns the commit the tag (a short name such as "v1.0.0")
// points to. See CatFileCommit.
func (r *Repository) TagCommit(tag string) (*Commit, error) {
	return r.CatFileCommit(RefsTags + tag)
}

// LogOptions are the options of Log.
type LogOptions struct {
	// MaxCount is the most commits listed; 0 means no limit.
	MaxCount int
	// Skip is how many commits to skip before listing.
	Skip int
	// Args are more git log arguments, placed before the revision, such
	// as "--not" and "--glob=refs/heads".
	Args []string
}

// Log returns the commits reachable from rev, newest first. It reads them
// all with one git process (see catFileCommits), under r's context, and leaves out the
// commits it cannot parse, so one malformed commit does not hide the
// others.
func (r *Repository) Log(rev string, opt LogOptions) ([]*Commit, error) {
	ids, err := r.logIDs(rev, opt)
	if err != nil {
		return nil, err
	}
	read, errs, err := r.catFileCommits(ids)
	if err != nil {
		return nil, err
	}
	commits := make([]*Commit, 0, len(read))
	for i, c := range read {
		if errs[i] == nil {
			commits = append(commits, c)
		}
	}
	return commits, nil
}

// CommitByRevision returns the newest commit reachable from rev. A revision
// git cannot resolve is an ErrRevisionNotExist and a commit it cannot parse
// an ErrMalformedCommit.
func (r *Repository) CommitByRevision(rev string) (*Commit, error) {
	ids, err := r.logIDs(rev, LogOptions{MaxCount: 1})
	if err != nil {
		// git log exits with 128 for a revision it cannot resolve, but
		// also for a repository it cannot read. Only a revision that does
		// not resolve to a commit either is a missing revision.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 128 && r.revisionMissing(rev) {
			return nil, ErrRevisionNotExist
		}
		return nil, err
	}
	if len(ids) == 0 {
		return nil, ErrRevisionNotExist
	}
	return r.CatFileCommit(ids[0])
}

// revisionMissing reports whether git says rev names no commit. "rev-parse
// --verify --quiet" exits with 1 for that, and with 128 for a fatal error
// such as a repository it cannot read, which is not a missing revision; nor
// is an existing ref whose object is gone (see refUnreadable).
func (r *Repository) revisionMissing(rev string) bool {
	cmd := NewCommand(r.ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	err := cmd.RunInDirPipeline(io.Discard, io.Discard, r.Path)
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		return false
	}
	// A ref whose object is gone does not resolve either; that is the
	// repository's fault.
	return !r.refUnreadable(rev)
}

// isParseError reports whether err is one of the errors git-module's commit
// parser returns for a header it cannot read, rather than a failure to run
// git: a date that is not a date (parseSignature), or a tree, object or
// parent ID that is not 40 or 64 hex digits (NewIDFromString). git itself ignores
// tree and parent headers after the first ones, so a push accepts those.
func isParseError(err error) bool {
	var timeErr *time.ParseError
	var numErr *strconv.NumError
	var hexErr hex.InvalidByteError
	return errors.As(err, &timeErr) || errors.As(err, &numErr) ||
		errors.As(err, &hexErr) || errors.Is(err, hex.ErrLength) ||
		errors.Is(err, git.ErrIDLength)
}

// logIDs runs git log for rev with opt, as git-module's Log does, and
// returns the IDs it lists. Its error keeps git's *exec.ExitError.
//
// The output is read as one ID per line, so the options that put anything
// else in it, or recode it, are set off whatever the user or system
// configuration says: log.showSignature prints each signature check before
// its commit, and i18n.logOutputEncoding recodes the whole output.
func (r *Repository) logIDs(rev string, opt LogOptions) ([]string, error) {
	cmd := NewCommand(r.ctx, "log", "--no-show-signature", "--encoding=UTF-8").
		AddArgs(opt.Args...).
		AddArgs("--pretty=" + git.LogFormatHashOnly)
	if opt.MaxCount > 0 {
		cmd.AddArgs("--max-count=" + strconv.Itoa(opt.MaxCount))
	}
	if opt.Skip > 0 {
		cmd.AddArgs("--skip=" + strconv.Itoa(opt.Skip))
	}
	cmd.AddArgs("--end-of-options", rev, "--")
	var stdout, stderr bytes.Buffer
	if err := cmd.RunInDirPipeline(&stdout, &stderr, r.Path); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w - %s", err, msg)
		}
		return nil, err
	}
	out := bytes.TrimSpace(stdout.Bytes())
	if len(out) == 0 {
		return nil, nil
	}
	return strings.Split(string(out), "\n"), nil
}
