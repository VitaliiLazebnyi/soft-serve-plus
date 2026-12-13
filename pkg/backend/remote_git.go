package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/soft-serve/git"
	"github.com/charmbracelet/soft-serve/pkg/ssrf"
)

// RemoteGitWaitDelay is how long a git command against a remote has to exit
// once it was asked to stop, and then how long RunRemoteGit waits for the
// helpers git started (git-remote-https, ssh) to let go of its output. Past
// the first, git is killed; past the second, the output is closed and
// RunRemoteGit returns.
const RemoteGitWaitDelay = 5 * time.Second

// remoteGitOutputLimit caps how much of git's output RunRemoteGit keeps for
// its error, half from the start and half from the end. The remote writes
// to it ("remote:" lines, relayed even with --quiet), as much as it likes,
// so it is not kept in full.
const remoteGitOutputLimit = 4 << 10

// RunRemoteGit runs a git command that talks to a remote, an import's clone
// or a mirror's fetch, in dir with env applied after the server's
// environment (see RemoteGitEnv), and never prompts for credentials. It
// returns an error that holds at most remoteGitOutputLimit bytes of what git
// printed, the start and the end, with the user info and query of every URL
// in it, and in the command, removed.
//
// Once ctx is done git is asked to stop (see processTree): on Unix it
// and the helpers it started get SIGTERM, on which git removes the ref and
// packed-refs locks it holds and exits. A killed git would leave them, and
// every later fetch into the repository would fail on "File exists" until
// someone deleted them by hand. git is killed if it is still running
// RemoteGitWaitDelay later.
func RunRemoteGit(ctx context.Context, dir string, env []string, args ...string) error {
	return RunRemoteGitLimited(ctx, dir, env, "", 0, args...)
}

type remoteGitActivityKey struct{}

// WithRemoteGitActivity returns a context under which RunRemoteGit and
// RunRemoteGitLimited call active whenever git prints something. A caller
// that wants to tell a git that is working from one that is stuck can count
// that as life: git reports counting, compressing, receiving and resolving
// objects on stderr (with --progress, which a fetch run without a terminal
// leaves off), phases in which it may write nothing to the repository for
// minutes.
func WithRemoteGitActivity(ctx context.Context, active func()) context.Context {
	return context.WithValue(ctx, remoteGitActivityKey{}, active)
}

// NoteRemoteGitActivity calls the function WithRemoteGitActivity put in ctx,
// if any. runRemoteGit calls it for every write of git's output.
func NoteRemoteGitActivity(ctx context.Context) {
	if active, ok := ctx.Value(remoteGitActivityKey{}).(func()); ok && active != nil {
		active()
	}
}

// activityWriter passes writes on to w and notes each as activity of ctx.
// Like headTailBuffer it has no ReadFrom, so os/exec's copy goes through
// Write.
type activityWriter struct {
	ctx context.Context //nolint:containedctx // lives as long as one command
	w   *headTailBuffer
}

// Write implements io.Writer.
func (a activityWriter) Write(p []byte) (int, error) {
	NoteRemoteGitActivity(a.ctx)
	return a.w.Write(p)
}

// ErrRemoteTooLarge is returned by RunRemoteGitLimited when what git
// downloaded outgrew the limit and git was stopped.
var ErrRemoteTooLarge = errors.New("the remote repository is larger than max_push_size")

// remoteSizeCheckInterval is how often RunRemoteGitLimited measures the
// directory it watches.
const remoteSizeCheckInterval = 250 * time.Millisecond

// RunRemoteGitLimited is RunRemoteGit that also stops git, with
// ErrRemoteTooLarge, once the files under watch add up to more than limit
// bytes; 0 means no limit. git has no receive-side cap for a clone or a
// fetch, as receive.maxInputSize is for pushes, so the size of what it has
// written is watched instead: a remote of the user's choosing could
// otherwise fill the disk, held back only by the import timeout. watch is
// the directory git writes the repository to, dir for a fetch, the clone's
// target for a clone. It is measured every remoteSizeCheckInterval, so git
// can write a little past limit before it is stopped.
func RunRemoteGitLimited(ctx context.Context, dir string, env []string, watch string, limit int64, args ...string) error {
	if limit > 0 && watch != "" {
		var cancel context.CancelCauseFunc
		ctx, cancel = context.WithCancelCause(ctx)
		defer cancel(nil)
		go watchSize(ctx, watch, limit, func() { cancel(ErrRemoteTooLarge) })
	}
	var before map[string]struct{}
	if dir != "" {
		before = tempPackEntries(dir)
	}
	err := runRemoteGit(ctx, dir, env, nil, args...)
	if err != nil && dir != "" {
		removeLeftTempPacks(dir, before, time.Now().Add(-staleTempPackAge))
	}
	if err != nil && errors.Is(context.Cause(ctx), ErrRemoteTooLarge) {
		return fmt.Errorf("%w (%d bytes): %w", ErrRemoteTooLarge, limit, err)
	}
	return err
}

// staleTempPackAge is how long a temporary pack file that was already there
// when a git command started must have gone unwritten before the command,
// should it fail, removes it.
//
// A fetch that was stopped, by a timeout, by the size limit or by a kill after
// SIGTERM was ignored, leaves the pack it was receiving behind as
// objects/pack/tmp_pack_*, and nothing else ever removes it. The files the
// failed command itself left are told apart by not having been there before
// it started (see removeLeftTempPacks). Older ones, from a command that was
// stopped in a way that never got here, are taken as left behind once they
// have been quiet this long, since git gives up on a remote that stops
// sending well before then.
const staleTempPackAge = 2 * time.Minute

// tempPackEntries returns the paths of what a git that was stopped leaves in
// the repository at dir: temporary pack files in objects/pack, and
// quarantine directories (objects/incoming-*).
func tempPackEntries(dir string) map[string]struct{} {
	objects := filepath.Join(dir, "objects")
	found := make(map[string]struct{})
	packs, _ := os.ReadDir(filepath.Join(objects, "pack"))
	for _, e := range packs {
		name := e.Name()
		temp := strings.HasPrefix(name, "tmp_pack_") || strings.HasPrefix(name, "tmp_idx_") || strings.HasPrefix(name, "tmp_rev_")
		if !e.IsDir() && temp {
			found[filepath.Join(objects, "pack", name)] = struct{}{}
		}
	}
	incoming, _ := filepath.Glob(filepath.Join(objects, "incoming-*"))
	for _, d := range incoming {
		found[d] = struct{}{}
	}
	return found
}

// removeLeftTempPacks removes the temporary pack files and quarantine
// directories a git that failed in the repository at dir left behind: all
// that is not in before, what was there when it started, and from before
// what has not been modified since cutoff. What was there before and is
// recent may belong to another git writing into the repository, and stays.
// Nothing here is fatal, so errors are ignored.
func removeLeftTempPacks(dir string, before map[string]struct{}, cutoff time.Time) {
	for path := range tempPackEntries(dir) {
		if _, old := before[path]; old && !newestModTime(path).Before(cutoff) {
			continue
		}
		os.RemoveAll(path) //nolint:errcheck
	}
}

// newestModTime returns the latest modification time of the files under dir,
// or of dir itself when it holds none: a directory's own time moves whenever
// something is created in it, which is not a sign that anything is writing.
func newestModTime(dir string) time.Time {
	var newest time.Time
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	if newest.IsZero() {
		if info, err := os.Stat(dir); err == nil {
			return info.ModTime()
		}
	}
	return newest
}

// watchSize calls exceeded once the files under dir add up to more than
// limit bytes, and returns when ctx is done or it has called exceeded.
func watchSize(ctx context.Context, dir string, limit int64, exceeded func()) {
	t := time.NewTicker(remoteSizeCheckInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if dirSize(dir) > limit {
				exceeded()
				return
			}
		}
	}
}

// dirSize returns the size of the files under dir; what can't be read, or
// vanishes while it is walked, counts for nothing.
func dirSize(dir string) int64 {
	var size int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			size += info.Size()
		}
		return nil
	})
	return size
}

// RunRemoteGitOutput is RunRemoteGit that also returns what git wrote to its
// standard output. It is for the commands that only read from a remote and
// print a short answer, such as ls-remote with a pattern; the output is not
// capped, and a transfer must not go through it.
func RunRemoteGitOutput(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	var stdout bytes.Buffer
	if err := runRemoteGit(ctx, dir, env, &stdout, args...); err != nil {
		return "", err
	}
	return stdout.String(), nil
}

// runRemoteGit runs git as RunRemoteGit does. A non-nil stdout receives git's
// standard output, and only its standard error is kept for the error.
func runRemoteGit(ctx context.Context, dir string, env []string, stdout io.Writer, args ...string) error {
	out := headTailBuffer{limit: remoteGitOutputLimit / 2}

	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	// git runs in a process group of its own (see processTree), in
	// the background of any terminal, where a credential prompt would
	// stop it with SIGTTIN rather than fail.
	cmd.Env = append(append(os.Environ(), env...), "GIT_TERMINAL_PROMPT=0")
	isolated, cleanup, err := IsolatedGitEnv()
	if err != nil {
		return err
	}
	defer cleanup()
	cmd.Env = append(cmd.Env, isolated...)
	extra := []git.ConfigEntry{{Key: "credential.helper", Value: ""}}
	if dir != "" {
		// A command in a repository runs that repository's own hooks,
		// never those of an operator's core.hooksPath.
		extra = append(extra, git.HooksPathConfig(dir))
	}
	cmd.Env = git.WithConfig(cmd.Env, extra...)
	// One buffer for both: os/exec then copies them through one pipe, in
	// the order git wrote them.
	w := activityWriter{ctx: ctx, w: &out}
	cmd.Stdout = w
	if stdout != nil {
		cmd.Stdout = stdout
	}
	cmd.Stderr = w
	tree := newProcessTree(cmd)
	defer tree.close()
	cmd.WaitDelay = RemoteGitWaitDelay

	err = cmd.Start()
	if err == nil {
		if err = tree.started(); err != nil {
			cmd.Wait() //nolint:errcheck
		} else {
			err = cmd.Wait()
		}
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = fmt.Errorf("%w: %w", ctxErr, err)
		}
		if msg := remoteGitOutput(&out); msg != "" {
			err = fmt.Errorf("%w: %s", err, msg)
		}
		return fmt.Errorf("git %s: %w", redactURLs(strings.Join(args, " ")), err)
	}
	return nil
}

// IsolatedGitEnv returns the environment that keeps what the server account
// holds for other hosts away from a git command, and the function that
// removes the directory it points HOME at; call it when the command is done.
//
// The remote is the user's to choose, so nothing the server account holds
// must reach it: not its global or system git configuration (credential
// helpers, http.extraHeader, url.*.insteadOf), not its ~/.netrc, which curl
// reads from $HOME, and no askpass program. HOME and the XDG directory point
// at an empty directory of this run's. ssh finds its keys and known_hosts
// through the account's passwd entry, not $HOME, so the ssh policy is
// unaffected. The repository's own configuration still applies.
//
// RunRemoteGit runs under it, and so must every git command that reads or
// resolves a remote to validate it: a url.*.insteadOf rule seen only by the
// validation would check a URL other than the one the fetch then uses.
func IsolatedGitEnv() ([]string, func(), error) {
	home, err := os.MkdirTemp("", "soft-serve-git-home-")
	if err != nil {
		return nil, nil, fmt.Errorf("create git home: %w", err)
	}
	return []string{
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ASKPASS=",
		"HOME=" + home,
		"USERPROFILE=" + home,
		"XDG_CONFIG_HOME=" + home,
	}, func() { os.RemoveAll(home) }, nil //nolint:errcheck
}

// urlPattern matches a URL as git and remotes print it in messages: a scheme
// and everything up to the next space or quote.
var urlPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s'"<>]+`)

// redactURLs strips the user info and query from every URL in msg. git leaves
// out the user info of the remote URLs it prints but keeps their query, which
// can hold a token, and the remote's own lines can hold any URL.
func redactURLs(msg string) string {
	return urlPattern.ReplaceAllStringFunc(msg, ssrf.RedactURL)
}

// remoteGitOutput returns what out kept, redacted. out cuts its text at
// whitespace, so redaction never sees part of a URL: cut just before "@",
// "https://TOKEN@host/" reads as a URL whose host is the token, which
// redaction would keep.
func remoteGitOutput(out *headTailBuffer) string {
	return redactURLs(strings.TrimSpace(out.String()))
}

// headTailBuffer keeps the first and the last bytes written to it, up to
// limit each, and counts what it leaves out between them. It reports every
// write as complete so the writer is not cut off. git prints what went wrong
// last ("fatal: ..."), after whatever the remote wrote, so both ends count.
//
// The buffers are named fields rather than embedded so that headTailBuffer
// has no ReadFrom: os/exec copies a pipe into a non-file writer with
// io.Copy, which would call an embedded bytes.Buffer.ReadFrom and bypass the
// cap.
type headTailBuffer struct {
	head, tail []byte
	limit      int
	dropped    int64
}

// Write implements io.Writer.
func (b *headTailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if room := b.limit - len(b.head); room > 0 {
		take := min(room, len(p))
		b.head = append(b.head, p[:take]...)
		p = p[take:]
	}
	if len(p) == 0 {
		return n, nil
	}
	if len(p) >= b.limit {
		b.dropped += int64(len(b.tail) + len(p) - b.limit)
		b.tail = append(b.tail[:0], p[len(p)-b.limit:]...)
		return n, nil
	}
	if over := len(b.tail) + len(p) - b.limit; over > 0 {
		b.dropped += int64(over)
		b.tail = append(b.tail[:0], b.tail[over:]...)
	}
	b.tail = append(b.tail, p...)
	return n, nil
}

// String returns what was kept. When bytes were left out, the kept head is
// cut back, and the kept tail forward, to whitespace, so neither ends inside
// a word: a URL cut short could otherwise read as one with another host
// ("https://TOKEN" of "https://TOKEN@host/"), which redaction would keep.
func (b *headTailBuffer) String() string {
	if b.dropped == 0 {
		return string(b.head) + string(b.tail)
	}
	head := b.head
	if i := bytes.LastIndexAny(head, " \t\r\n"); i >= 0 {
		head = head[:i+1]
	} else {
		head = nil
	}
	tail := b.tail
	if i := bytes.IndexAny(tail, " \t\r\n"); i >= 0 {
		tail = tail[i:]
	} else {
		tail = nil
	}
	return string(head) + fmt.Sprintf("\n... (%d bytes left out) ...\n", b.dropped) + string(tail)
}
