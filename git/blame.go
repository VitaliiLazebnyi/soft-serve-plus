package git

import (
	"bytes"
	"fmt"
	"strings"
)

// BlameMaxLines is the most lines a file may have to be blamed. git blame
// and the commit table built from it cost per line, not per byte: a 1 MiB
// file of newlines took about 2.8 s of CPU and 779 MiB to blame. It matches
// the line caps of highlighting and of diffs.
const BlameMaxLines = 10_000

// ErrBlameTooLarge is returned when a file has more than BlameMaxLines lines.
var ErrBlameTooLarge = fmt.Errorf("this file has more than %d lines; it is too large to blame", BlameMaxLines)

// Blame is the blame of a file: the commit that last changed each line.
type Blame struct {
	lines []*Commit
}

// Line returns the commit that last changed line i (1-based). It returns nil
// when there is no such line.
func (b *Blame) Line(i int) *Commit {
	if b == nil || i <= 0 || len(b.lines) < i {
		return nil
	}
	return b.lines[i-1]
}

// BlameFile returns the blame of a file at the given revision.
//
// It runs git blame itself rather than calling git-module's BlameFile, which
// puts the command options only on `git blame` and then reads the commit of
// every blamed line without a context. Here a cancelled context also stops
// the commit reads, so a client that disconnects while a large file is
// being blamed does not leave them running. The commits are read with one
// git process for the whole blame, not two for each commit.
//
// Each line is read as a full commit ID, so what changes the start of a
// line is set off whatever the user or system configuration says:
// blame.blankBoundary blanks the ID of a boundary commit, blame.coloring puts
// color codes before it, and blame.markIgnoredLines and
// blame.markUnblamableLines put a mark before it.
//
// Only the first BlameMaxLines+1 lines are blamed, so the cost of a huge file
// is bounded; a file with more lines than BlameMaxLines gets ErrBlameTooLarge.
//
// A revision that starts with "-" is not one. git blame cannot be told to end
// its options before the revision and still take the file after "--"
// (--end-of-options rev -- file is read as the revision "file"), so such a
// revision is refused here instead of being read as an option.
func (r *Repository) BlameFile(rev, file string) (*Blame, error) {
	if strings.HasPrefix(rev, "-") {
		return nil, ErrRevisionNotExist
	}
	run := func(extra ...string) ([]byte, error) {
		args := []string{
			"-c", "blame.blankBoundary=false",
			"-c", "blame.coloring=none",
			"-c", "blame.markIgnoredLines=false",
			"-c", "blame.markUnblamableLines=false",
			"blame", "-l", "-s",
		}
		args = append(args, extra...)
		args = append(args, rev, "--", file)
		return NewCommand(r.ctx, args...).RunInDir(r.Path)
	}
	// -L clamps its end to the file, but git refuses it for an empty file.
	stdout, err := run("-L", fmt.Sprintf("1,%d", BlameMaxLines+1))
	if err != nil {
		if r.ctx.Err() != nil {
			return nil, err
		}
		var retryErr error
		if stdout, retryErr = run(); retryErr != nil {
			return nil, err
		}
	}

	// Collect the commit of each line, then read the distinct commits with
	// one git process. A line holds an index into distinct, not its own copy
	// of the ID.
	var lineIdx []int
	var distinct []string
	index := make(map[string]int)
	for len(stdout) > 0 {
		line := stdout
		if nl := bytes.IndexByte(stdout, '\n'); nl >= 0 {
			line, stdout = stdout[:nl], stdout[nl+1:]
		} else {
			stdout = nil
		}
		// The line starts with the commit ID, 40 or 64 digits, then a space.
		sp := bytes.IndexByte(line, ' ')
		if sp < 40 {
			break
		}
		if len(lineIdx) >= BlameMaxLines {
			return nil, ErrBlameTooLarge
		}
		id := line[:sp]
		// The earliest commit is marked with a leading "^".
		if id[0] == '^' {
			id = id[1:]
		}
		i, ok := index[string(id)]
		if !ok {
			i = int(len(distinct))
			index[string(id)] = i
			distinct = append(distinct, string(id))
		}
		lineIdx = append(lineIdx, i)
	}
	commits, errs, err := r.catFileCommits(distinct)
	if err != nil {
		return nil, err
	}
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	blame := &Blame{lines: make([]*Commit, len(lineIdx))}
	for n, i := range lineIdx {
		blame.lines[n] = commits[i]
	}
	return blame, nil
}
