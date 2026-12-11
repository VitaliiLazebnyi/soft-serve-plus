package git

import (
	"bytes"
	"strings"
)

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
// A revision that starts with "-" is not one. git blame cannot be told to end
// its options before the revision and still take the file after "--"
// (--end-of-options rev -- file is read as the revision "file"), so such a
// revision is refused here instead of being read as an option.
func (r *Repository) BlameFile(rev, file string) (*Blame, error) {
	if strings.HasPrefix(rev, "-") {
		return nil, ErrRevisionNotExist
	}
	stdout, err := NewCommand(r.ctx,
		"-c", "blame.blankBoundary=false",
		"-c", "blame.coloring=none",
		"-c", "blame.markIgnoredLines=false",
		"-c", "blame.markUnblamableLines=false",
		"blame", "-l", "-s", rev, "--", file).RunInDir(r.Path)
	if err != nil {
		return nil, err
	}

	// Collect the line IDs, then read the distinct commits with one git
	// process.
	var lineIDs []string
	var distinct []string
	index := make(map[string]int)
	for _, line := range bytes.Split(stdout, []byte{'\n'}) {
		// The line starts with the commit ID, 40 or 64 digits, then a space.
		sp := bytes.IndexByte(line, ' ')
		if sp < 40 {
			break
		}
		id := line[:sp]
		// The earliest commit is marked with a leading "^".
		if id[0] == '^' {
			id = id[1:]
		}
		if _, ok := index[string(id)]; !ok {
			index[string(id)] = len(distinct)
			distinct = append(distinct, string(id))
		}
		lineIDs = append(lineIDs, string(id))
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
	blame := &Blame{lines: make([]*Commit, 0, len(lineIDs))}
	for _, id := range lineIDs {
		blame.lines = append(blame.lines, commits[index[id]])
	}
	return blame, nil
}
