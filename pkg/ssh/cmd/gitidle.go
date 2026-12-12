package cmd

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/soft-serve/pkg/gitserve"
)

// errGitIdle is what a git service over SSH is ended with when no data
// moved for ssh.git_idle_timeout.
var errGitIdle = errors.New("git operation ended: no data was exchanged for too long")

// idleWatch notes when a git service last moved data. SSH keepalives and the
// connection's own idle timeout cannot do this: a client that answers
// keepalives keeps its connection, and the git process it started, open for
// as long as ssh.max_timeout without ever sending a request.
type idleWatch struct {
	last  atomic.Int64 // unix nanoseconds
	fired atomic.Bool
}

func (w *idleWatch) touch() { w.last.Store(time.Now().UnixNano()) }

type touchReader struct {
	r io.Reader
	w *idleWatch
}

func (t touchReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 {
		t.w.touch()
	}
	return n, err
}

type touchWriter struct {
	w  io.Writer
	iw *idleWatch
}

func (t touchWriter) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	if n > 0 {
		t.iw.touch()
	}
	return n, err
}

// limitIdle ends the request's git service once timeout has passed without a
// byte on its input, output or error stream, by cancelling the request's
// context. Output from git's error stream counts, as progress of a long
// pack build is written there. The returned function stops the watch. A
// zero timeout watches nothing.
func (r *gitRequest) limitIdle(timeout time.Duration) (stop func()) {
	if timeout <= 0 {
		return func() {}
	}
	w := &idleWatch{}
	w.touch()
	r.idle = w
	r.scmd.Stdin = touchReader{r.scmd.Stdin, w}
	r.scmd.Stdout = touchWriter{r.scmd.Stdout, w}
	r.scmd.Stderr = touchWriter{r.scmd.Stderr, w}

	ctx, cancel := context.WithCancel(r.ctx)
	r.ctx = ctx
	done := make(chan struct{})
	go func() {
		tick := time.NewTicker(max(timeout/4, time.Millisecond))
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-tick.C:
				if time.Since(time.Unix(0, w.last.Load())) >= timeout {
					w.fired.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	return func() {
		close(done)
		cancel()
	}
}

// serviceError is gitServiceError for the request, which reports an end by
// the idle watch as such to the client.
func (r *gitRequest) serviceError(service gitserve.Service, err error) error {
	if r.idle != nil && r.idle.fired.Load() {
		r.logger.Debug("git service idle", "service", service, "repo", r.name)
		return errGitIdle
	}
	return gitServiceError(r.ctx, r.logger, service, r.name, err)
}
