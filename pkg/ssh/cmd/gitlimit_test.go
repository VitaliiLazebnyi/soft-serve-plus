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

	r1, err := l.acquire(a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.acquire(a); err != nil {
		t.Fatal(err)
	}
	if _, err := l.acquire(a); !errors.Is(err, errTooManyGitProcesses) {
		t.Fatalf("third process of one address: err = %v, want %v", err, errTooManyGitProcesses)
	}
	// Another address is not held back by the first.
	if _, err := l.acquire(b); err != nil {
		t.Fatal(err)
	}
	// A release frees a place, once however often it is called.
	r1()
	r1()
	if _, err := l.acquire(a); err != nil {
		t.Fatalf("after a release: %v", err)
	}
	if _, err := l.acquire(a); !errors.Is(err, errTooManyGitProcesses) {
		t.Fatalf("a repeated release freed two places: err = %v", err)
	}
}

func TestGitLimiterTotal(t *testing.T) {
	t.Parallel()
	l := newGitLimiter(2, 0)
	if _, err := l.acquire(sessionFrom("192.0.2.1")); err != nil {
		t.Fatal(err)
	}
	// Without a session only the total counts.
	release, err := l.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.acquire(sessionFrom("192.0.2.9")); !errors.Is(err, errTooManyGitProcesses) {
		t.Fatalf("err = %v, want %v", err, errTooManyGitProcesses)
	}
	release()
	if _, err := l.acquire(sessionFrom("192.0.2.9")); err != nil {
		t.Fatal(err)
	}
}

func TestGitLimiterZeroMeansNoLimit(t *testing.T) {
	t.Parallel()
	l := newGitLimiter(0, 0)
	for range 100 {
		if _, err := l.acquire(sessionFrom("192.0.2.1")); err != nil {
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
