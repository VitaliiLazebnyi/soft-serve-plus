//go:build !windows

package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/soft-serve/pkg/proto"
)

// Git runs under the request's context, so a client that goes
// away ends it. The wrapper named git first on PATH holds upload-pack on a
// fifo nobody writes, so only the end of the request can end it: the
// handler then stops git (see pkg/gitserve's gitServiceHandler). Unbound, git
// and the handler would wait on the fifo for good.
func TestInfoRefsGitEndsWithRequest(t *testing.T) { // serial: t.Setenv
	f := newOracleFixture(t)
	const name = "held"
	if _, err := f.be.CreateRepository(f.ctx, name, f.owner, proto.RepositoryOptions{}); err != nil {
		t.Fatal(err)
	}

	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	held := filepath.Join(dir, "held")
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	script := "#!/bin/sh\n" +
		"case \" $* \" in\n" +
		"*' upload-pack '*) : > " + quote(held) + "; read -r _ < " + quote(fifo) + ";;\n" +
		"esac\n" +
		"exec " + quote(gitPath) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	// If the test fails with git still held, as when git is not bound to
	// the request, let it go rather than leave the shell on the fifo. A
	// non-blocking open fails when nothing waits on the fifo.
	t.Cleanup(func() {
		f, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return
		}
		_, _ = f.WriteString("go\n")
		_ = f.Close()
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/"+name+".git/info/refs?service=git-upload-pack", nil)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, req)
		done <- w
	}()
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(held); err == nil {
			break
		}
		select {
		case w := <-done:
			t.Fatalf("the request ended with %d before git upload-pack started", w.Code)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("git upload-pack never started")
		}
	}
	cancel()
	select {
	case w := <-done:
		if strings.Contains(w.Body.String(), "refs/heads") {
			t.Errorf("git advertised refs after the client went away: %q", w.Body.String())
		}
	case <-time.After(2 * time.Minute):
		t.Fatal("git and the handler still running after the client went away")
	}
}

// The client gets git's first output while git is still running. The
// wrapper named git first on PATH writes a pkt-line and then holds upload-pack
// on a fifo the test writes to, so the client can only read the line early if
// serviceRPC flushes it as git writes it, not once git has exited.
func TestServiceRPCFlushesWhileGitRuns(t *testing.T) { // serial: t.Setenv
	srv, _, results := newServiceRPCServer(t)

	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	script := "#!/bin/sh\n" +
		"case \" $* \" in\n" +
		"*' upload-pack '*) printf '0008NAK\\n'; read -r _ < " + quote(fifo) + "; exit 0;;\n" +
		"esac\n" +
		"exec " + quote(gitPath) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	// The write end stays open until the test ends: the wrapper may not have
	// opened the fifo yet when the client has read its line, and Linux drops
	// what a fifo holds once its last descriptor is closed, which would
	// leave the wrapper waiting forever.
	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() {
			f, err := os.OpenFile(fifo, os.O_RDWR, 0)
			if err != nil {
				return
			}
			_, _ = f.WriteString("go\n")
			t.Cleanup(func() { _ = f.Close() })
		})
	}
	t.Cleanup(release)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/repo.git/git-upload-pack", strings.NewReader("0000"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	type result struct {
		got string
		err error
	}
	early := make(chan result, 1)
	go func() {
		resp, err := srv.Client().Do(req)
		if err != nil {
			early <- result{err: err}
			return
		}
		defer resp.Body.Close() //nolint: errcheck
		buf := make([]byte, 8)
		_, err = io.ReadFull(resp.Body, buf)
		early <- result{got: string(buf), err: err}
		_, _ = io.Copy(io.Discard, resp.Body)
	}()

	select {
	case r := <-early:
		if r.err != nil || r.got != "0008NAK\n" {
			t.Fatalf("early output = %q, error %v; want the first pkt-line", r.got, r.err)
		}
	case h := <-results:
		t.Fatalf("the handler returned before the client saw git's output: %+v", h)
	case <-time.After(10 * time.Second):
		t.Fatal("the client got no output while git was still running")
	}
	release()
	waitHandled(t, results)
}
