package cmd

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"charm.land/ssh"
	"github.com/charmbracelet/soft-serve/pkg/config"
	"github.com/charmbracelet/soft-serve/pkg/proto"
)

// addrSession is an ssh.Session with the remote address addr.
type addrSession struct {
	ssh.Session
	addr net.Addr
}

func (s addrSession) RemoteAddr() net.Addr { return s.addr }

func sessionFrom(ip string) context.Context {
	addr := &net.TCPAddr{IP: net.ParseIP(ip), Port: 40000}
	return context.WithValue(context.Background(), ContextKeySession, ssh.Session(addrSession{addr: addr}))
}

func TestGitLimiterPerAddress(t *testing.T) {
	t.Parallel()
	l := newGitLimiter(10, 2)
	a, b := sessionFrom("192.0.2.1"), sessionFrom("192.0.2.2")

	r1, err := l.acquire(a, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.acquire(a, false); err != nil {
		t.Fatal(err)
	}
	if _, err := l.acquire(a, false); !errors.Is(err, errTooManyGitProcesses) {
		t.Fatalf("third process of one address: err = %v, want %v", err, errTooManyGitProcesses)
	}
	// Another address is not held back by the first.
	if _, err := l.acquire(b, false); err != nil {
		t.Fatal(err)
	}
	// A release frees a place, once however often it is called.
	r1()
	r1()
	if _, err := l.acquire(a, false); err != nil {
		t.Fatalf("after a release: %v", err)
	}
	if _, err := l.acquire(a, false); !errors.Is(err, errTooManyGitProcesses) {
		t.Fatalf("a repeated release freed two places: err = %v", err)
	}
}

func TestGitLimiterTotal(t *testing.T) {
	t.Parallel()
	l := newGitLimiter(2, 0)
	if _, err := l.acquire(sessionFrom("192.0.2.1"), false); err != nil {
		t.Fatal(err)
	}
	// Without a session only the total counts.
	release, err := l.acquire(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.acquire(sessionFrom("192.0.2.9"), false); !errors.Is(err, errTooManyGitProcesses) {
		t.Fatalf("err = %v, want %v", err, errTooManyGitProcesses)
	}
	release()
	if _, err := l.acquire(sessionFrom("192.0.2.9"), false); err != nil {
		t.Fatal(err)
	}
}

func TestGitLimiterZeroMeansNoLimit(t *testing.T) {
	t.Parallel()
	l := newGitLimiter(0, 0)
	for range 100 {
		if _, err := l.acquire(sessionFrom("192.0.2.1"), false); err != nil {
			t.Fatal(err)
		}
	}
}

// An upload-pack that runs holds its place until it ends; one over the limit
// is refused with the limit's message and runs no git.
func TestUploadPackRefusedOverGitProcessLimit(t *testing.T) {
	t.Parallel()
	ctx, be := newTestCommands(t, func(c *config.Config) { c.SSH.MaxGitProcesses = 1 }, nil, nil)
	adminCtx := withUser(t, ctx, be, "boss", true)
	if _, err := be.CreateRepository(adminCtx, "repo", proto.UserFromContext(adminCtx), proto.RepositoryOptions{}); err != nil {
		t.Fatal(err)
	}

	sessCtx, cancel := context.WithCancel(adminCtx)
	defer cancel()
	// Open and empty: upload-pack advertises, then waits for the client.
	stdin, stdinW := io.Pipe()
	defer stdinW.Close() //nolint: errcheck
	stdout, stdoutW := io.Pipe()
	c := cmdsOf(sessCtx).GitUploadPackCommand()
	c.SilenceUsage, c.SilenceErrors = true, true
	c.SetIn(stdin)
	c.SetOut(stdoutW)
	c.SetErr(io.Discard)
	c.SetArgs([]string{"repo"})
	errc := make(chan error, 1)
	go func() {
		errc <- c.ExecuteContext(sessCtx)
		stdoutW.Close() //nolint: errcheck
	}()
	// The advertisement shows that git runs.
	buf := make([]byte, 1)
	if _, err := io.ReadFull(stdout, buf); err != nil {
		t.Fatal(err)
	}
	go io.Copy(io.Discard, stdout) //nolint: errcheck

	if err := runGit(adminCtx, (*Commands).GitUploadPackCommand, "repo"); !errors.Is(err, errTooManyGitProcesses) {
		t.Fatalf("second upload-pack: err = %v, want %v", err, errTooManyGitProcesses)
	}
	if err := runGit(adminCtx, (*Commands).GitReceivePackCommand, "repo"); !errors.Is(err, errTooManyGitProcesses) {
		t.Fatalf("receive-pack: err = %v, want %v", err, errTooManyGitProcesses)
	}

	cancel()
	select {
	case err := <-errc:
		_ = err
	case <-time.After(gitTestTimeout):
		t.Fatal("timed out waiting for upload-pack to return")
	}
	if err := runGit(adminCtx, (*Commands).GitUploadPackCommand, "repo"); errors.Is(err, errTooManyGitProcesses) {
		t.Fatalf("after the first ended: err = %v, want a place", err)
	}
}

// Anonymous sessions may not take the quarter of each limit kept for
// accounts, so a flood of them cannot lock the accounts out.
func TestGitLimiterKeepsPlacesForAccounts(t *testing.T) {
	t.Parallel()
	l := newGitLimiter(8, 4)
	a := sessionFrom("192.0.2.1")
	// 4 per address, 1 of them kept: 3 anonymous.
	for range 3 {
		if _, err := l.acquire(a, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.acquire(a, true); !errors.Is(err, errTooManyGitProcesses) {
		t.Fatalf("fourth anonymous session of an address: err = %v, want %v", err, errTooManyGitProcesses)
	}
	if _, err := l.acquire(a, false); err != nil {
		t.Fatalf("account after the anonymous ones filled their share: %v", err)
	}

	// 8 in total, 2 of them kept: 6 anonymous at most, 3 of them running.
	for range 2 {
		if _, err := l.acquire(sessionFrom("192.0.2.2"), true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.acquire(sessionFrom("192.0.2.3"), true); !errors.Is(err, errTooManyGitProcesses) {
		t.Fatalf("anonymous session over the total's share: err = %v, want %v", err, errTooManyGitProcesses)
	}
	if _, err := l.acquire(sessionFrom("192.0.2.3"), false); err != nil {
		t.Fatalf("account over the anonymous share of the total: %v", err)
	}
}

// Loopback is where a proxy on the same host connects from; it only counts
// towards the total, as for HTTP and the git daemon.
func TestGitLimiterLoopbackExemptFromPerAddress(t *testing.T) {
	t.Parallel()
	l := newGitLimiter(100, 2)
	for _, ip := range []string{"127.0.0.1", "::1", "::ffff:127.0.0.1"} {
		for range 5 {
			if _, err := l.acquire(sessionFrom(ip), false); err != nil {
				t.Fatalf("%s: %v", ip, err)
			}
		}
	}
	if l.total != 15 {
		t.Fatalf("total = %d, want loopback sessions to count towards it", l.total)
	}
	if len(l.perIP) != 0 {
		t.Fatalf("perIP = %v, want loopback not counted per address", l.perIP)
	}
}

// A git service whose client sends nothing is ended after
// ssh.git_idle_timeout and gives its place back, even though the session
// itself is still open.
func TestUploadPackIdleEnds(t *testing.T) {
	t.Parallel()
	ctx, be := newTestCommands(t, func(c *config.Config) {
		c.SSH.MaxGitProcesses = 1
		c.SSH.GitIdleTimeout = 1
	}, nil, nil)
	adminCtx := withUser(t, ctx, be, "boss", true)
	if _, err := be.CreateRepository(adminCtx, "repo", proto.UserFromContext(adminCtx), proto.RepositoryOptions{}); err != nil {
		t.Fatal(err)
	}

	stdin, stdinW := io.Pipe()
	defer stdinW.Close() //nolint: errcheck
	c := cmdsOf(adminCtx).GitUploadPackCommand()
	c.SilenceUsage, c.SilenceErrors = true, true
	c.SetIn(stdin)
	c.SetOut(io.Discard)
	c.SetErr(io.Discard)
	c.SetArgs([]string{"repo"})
	errc := make(chan error, 1)
	go func() { errc <- c.ExecuteContext(adminCtx) }()
	select {
	case err := <-errc:
		if !errors.Is(err, errGitIdle) {
			t.Fatalf("err = %v, want %v", err, errGitIdle)
		}
	case <-time.After(gitTestTimeout):
		t.Fatal("an idle upload-pack was not ended")
	}
	if err := runGit(adminCtx, (*Commands).GitUploadPackCommand, "repo"); errors.Is(err, errTooManyGitProcesses) {
		t.Fatalf("after the idle one ended: err = %v, want a place", err)
	}
}

// ssh.max_git_processes covers the git transfer services only. The short
// commands that run git to read a repository, and git-lfs-transfer, which
// does not run git, take no place: a full limiter neither refuses nor
// starves them, and they do not use up a place a clone could take.
func TestGitLimiterCoversTransferServicesOnly(t *testing.T) {
	ctx, _ := viewRepo(t)
	cmds := cmdsOf(ctx)
	cmds.gitProcs = newGitLimiter(1, 1)
	release, err := cmds.gitProcs.acquire(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	// The limiter is full: a transfer service is refused.
	if err := runGit(ctx, (*Commands).GitUploadPackCommand, "view"); !errors.Is(err, errTooManyGitProcesses) {
		t.Fatalf("upload-pack: err = %v, want %v", err, errTooManyGitProcesses)
	}
	// The commands that read the repository are not.
	for _, args := range [][]string{
		{"info", "view"},
		{"tree", "view"},
		{"blob", "view", "README.md"},
		{"commit", "list", "view"},
		{"branch", "list", "view"},
		{"tag", "list", "view"},
	} {
		if _, _, err := runRepoOutput(t, ctx, args...); errors.Is(err, errTooManyGitProcesses) {
			t.Errorf("repo %v: refused by the git process limit: %v", args, err)
		}
	}
	if err := runGit(ctx, (*Commands).GitLFSTransferCommand, "view", "download"); errors.Is(err, errTooManyGitProcesses) {
		t.Errorf("git-lfs-transfer: refused by the git process limit: %v", err)
	}
	// None of them is holding a place.
	release()
	if _, err := cmds.gitProcs.acquire(ctx, false); err != nil {
		t.Fatalf("a place is still taken after the commands ran: %v", err)
	}
}
