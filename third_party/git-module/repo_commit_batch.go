package git

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ErrCommitParsePanic is the error CatFileCommits reports for a commit whose
// parser panicked, which it does for a header it cannot take apart.
var ErrCommitParsePanic = fmt.Errorf("commit parser panicked")

// parseCommitSafe is parseCommit, with a panic reported as an error so one
// malformed commit does not stop the others of a batch.
func parseCommitSafe(data []byte) (c *Commit, err error) {
	defer func() {
		if p := recover(); p != nil {
			c, err = nil, fmt.Errorf("%w: %v", ErrCommitParsePanic, p)
		}
	}()
	return parseCommit(data)
}

// CatFileCommits returns the commits for the given commit IDs (or any
// revision git cat-file takes by name, such as an abbreviated ID) with one
// "git cat-file --batch" process, where CatFileCommit runs two for each. The
// results are in the order of ids. A commit that cannot be parsed has its
// error in the same position of the second result, and a nil commit; the
// returned error is for a failure of the whole batch, such as git not
// running or an ID that names no commit.
func (r *Repository) CatFileCommits(ids []string, opts ...CatFileCommitOptions) ([]*Commit, []error, error) {
	var opt CatFileCommitOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	commits := make([]*Commit, len(ids))
	errs := make([]error, len(ids))

	// Take what is cached and ask git only for the rest.
	var missing []int
	var stdin strings.Builder
	for i, id := range ids {
		if c, ok := r.cachedCommits.Get(id); ok {
			commits[i] = c.(*Commit)
			continue
		}
		missing = append(missing, i)
		stdin.WriteString(id)
		stdin.WriteByte('\n')
	}
	if len(missing) == 0 {
		return commits, errs, nil
	}

	var stdout, stderr bytes.Buffer
	err := NewCommand("cat-file", "--batch").
		AddOptions(opt.CommandOptions).
		RunInDirWithOptions(r.path, RunInDirOptions{
			Stdin:   strings.NewReader(stdin.String()),
			Stdout:  &stdout,
			Stderr:  &stderr,
			Timeout: opt.Timeout,
		})
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, nil, fmt.Errorf("%w - %s", err, msg)
		}
		return nil, nil, err
	}

	rd := bufio.NewReader(&stdout)
	for _, i := range missing {
		// "<id> <type> <size>", or "<name> missing".
		header, err := rd.ReadString('\n')
		if err != nil {
			return nil, nil, fmt.Errorf("read cat-file header for %q: %w", ids[i], err)
		}
		fields := strings.Fields(header)
		if len(fields) == 2 && fields[1] == "missing" {
			return nil, nil, ErrRevisionNotExist
		}
		if len(fields) != 3 {
			return nil, nil, fmt.Errorf("unexpected cat-file header %q", strings.TrimSpace(header))
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil || size < 0 {
			return nil, nil, fmt.Errorf("unexpected cat-file header %q", strings.TrimSpace(header))
		}
		data := make([]byte, size+1) // the object and the newline after it
		if _, err := io.ReadFull(rd, data); err != nil {
			return nil, nil, fmt.Errorf("read cat-file object for %q: %w", ids[i], err)
		}
		if fields[1] != "commit" {
			return nil, nil, fmt.Errorf("%s is a %s, not a commit", ids[i], fields[1])
		}
		c, err := parseCommitSafe(data[:size])
		if err != nil {
			errs[i] = err
			continue
		}
		c.repo = r
		c.ID = MustIDFromString(fields[0])
		r.cachedCommits.Set(fields[0], c)
		commits[i] = c
	}
	return commits, errs, nil
}
