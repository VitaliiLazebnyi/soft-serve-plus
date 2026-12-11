package git

import (
	"bufio"
	"bytes"
	"errors"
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

	// Read git's output as it comes, so that what is past
	// MaxCommitObjectSize in a commit can be dropped instead of held.
	var stderr bytes.Buffer
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := NewCommand("cat-file", "--batch").
			AddOptions(opt.CommandOptions).
			RunInDirWithOptions(r.path, RunInDirOptions{
				Stdin:   strings.NewReader(stdin.String()),
				Stdout:  pw,
				Stderr:  &stderr,
				Timeout: opt.Timeout,
			})
		pw.Close()
		done <- err
	}()
	commits, errs, err := r.readCatFileBatch(bufio.NewReader(pr), ids, missing, commits, errs)
	// Stop git if the reading ended early, then wait for it.
	pr.CloseWithError(io.ErrClosedPipe)
	if runErr := <-done; runErr != nil && (err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, nil, fmt.Errorf("%w - %s", runErr, msg)
		}
		return nil, nil, runErr
	}
	if err != nil {
		return nil, nil, err
	}
	return commits, errs, nil
}

// readCatFileBatch reads the output of "git cat-file --batch" for the ids at
// the positions of missing into commits and errs.
func (r *Repository) readCatFileBatch(rd *bufio.Reader, ids []string, missing []int, commits []*Commit, errs []error) ([]*Commit, []error, error) {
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
		if fields[1] != "commit" {
			return nil, nil, fmt.Errorf("%s is a %s, not a commit", ids[i], fields[1])
		}
		// Keep at most MaxCommitObjectSize of the object, and drop the rest
		// and the newline after it.
		keep := int64(size)
		if keep > MaxCommitObjectSize {
			keep = MaxCommitObjectSize
		}
		data := make([]byte, keep)
		if _, err := io.ReadFull(rd, data); err != nil {
			return nil, nil, fmt.Errorf("read cat-file object for %q: %w", ids[i], err)
		}
		if _, err := io.CopyN(io.Discard, rd, int64(size)-keep+1); err != nil {
			return nil, nil, fmt.Errorf("read cat-file object for %q: %w", ids[i], err)
		}
		if int64(size) > keep {
			data = truncateCommitData(data)
		}
		c, err := parseCommitSafe(data)
		if err != nil {
			errs[i] = err
			continue
		}
		c.repo = r
		c.ID, err = NewIDFromString(fields[0])
		if err != nil {
			errs[i] = err
			continue
		}
		r.cachedCommits.Set(fields[0], c)
		commits[i] = c
	}
	return commits, errs, nil
}
