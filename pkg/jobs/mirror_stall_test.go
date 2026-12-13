package jobs

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// slowGitRemote serves the repository at src over git:// through a proxy that
// hands the pack to the client in pieces of piece bytes, one every delay, as a
// remote on a slow link would. The pack arrives in sideband packets of up to
// 64 KB, which git waits for whole, so the proxy cuts them into small ones;
// everything else passes at once. It returns the URL and a stop function
// that closes the proxy and every connection through it, so a git still
// reading from it sees the end at once; it also runs when the test ends.
func slowGitRemote(t *testing.T, src string, piece int, delay time.Duration) (string, func()) {
	t.Helper()
	// git daemon wants a port; take a free one.
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	daemonAddr := ln.Addr().String()
	ln.Close() //nolint:errcheck
	_, port, _ := net.SplitHostPort(daemonAddr)

	daemon := exec.CommandContext(t.Context(), "git", "daemon", "--reuseaddr", "--listen=127.0.0.1", "--port="+port,
		"--export-all", "--base-path="+filepath.Dir(src))
	daemon.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	if err := daemon.Start(); err != nil {
		t.Skipf("git daemon is not available: %v", err)
	}
	t.Cleanup(func() { _ = daemon.Wait() })

	proxy, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	stop := func() {
		proxy.Close() //nolint:errcheck
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			c.Close() //nolint:errcheck
		}
		conns = nil
	}
	t.Cleanup(stop)
	go func() {
		for {
			c, err := proxy.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
			go func() {
				defer c.Close() //nolint:errcheck
				var up net.Conn
				for range 100 { // the daemon may still be starting
					if up, err = (&net.Dialer{}).DialContext(t.Context(), "tcp", daemonAddr); err == nil {
						break
					}
					time.Sleep(50 * time.Millisecond)
				}
				if err != nil {
					return
				}
				mu.Lock()
				conns = append(conns, up)
				mu.Unlock()
				defer up.Close()  //nolint:errcheck
				go io.Copy(up, c) //nolint:errcheck
				relayPackets(c, bufio.NewReader(up), piece, delay)
			}()
		}
	}()
	return "git://" + proxy.Addr().String() + "/" + filepath.Base(src), stop
}

// newSlowSource makes a repository holding about size bytes that do not
// compress.
func newSlowSource(t *testing.T, size int) string {
	t.Helper()
	// On Windows the upload-pack that git daemon starts can outlive the
	// daemon for a moment and keep the repository open, and Windows cannot
	// delete open files; t.TempDir's cleanup would fail the test, so this
	// directory is removed on a best-effort basis.
	parent, err := os.MkdirTemp("", "slowsrc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(parent) })
	src := filepath.Join(parent, "src")
	runGit(t, "", "init", "-q", "-b", "main", src)
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "blob"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "add", "blob")
	runGit(t, src, "commit", "-q", "-m", "x")
	return src
}

// realGitStallTimeout is the stall timeout of the tests that fetch with a
// real git. Nothing is printed or written until the pack starts to arrive,
// which takes git fetch, upload-pack, pack-objects and index-pack starting
// one after another: on a loaded Windows runner that has taken over a
// second, and the fetch was stopped for silence before the rate could stop
// it.
const realGitStallTimeout = 3 * time.Second

// The stall watcher is driven by a real git here, not by a fake that writes
// files: a remote that sends a few bytes a second leaves the pack growing at
// every sample, so only the rate stops it, long before the sync's timeout.
// The repository keeps git's default unpackLimit and the fetch is one blob,
// which git would unpack into loose objects if the fetch did not ask for a
// pack.
func TestFetchMirrorRealGitTrickle(t *testing.T) {
	t.Parallel()
	_, cfg, be := newMirrorJobContext(t)
	m := newTestMirrorPull(t, cfg, be, io.Discard)
	m.stallTimeout = realGitStallTimeout

	src := newSlowSource(t, 1<<20)
	url, stopRemote := slowGitRemote(t, src, 8, 20*time.Millisecond)
	r := newRepoWithRemotes(t, map[string]string{"origin": url})
	removeWhenFreed(t, r.Path)

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	start := time.Now()
	err := m.fetchMirror(ctx, "m", r.Path, []string{"origin"}, nil)
	// On Windows the stopped git's children keep reading from the remote,
	// and keep files in r.Path open, until the connection ends.
	stopRemote()
	if !errors.Is(err, errFetchStalled) {
		t.Fatalf("fetch from a trickling remote: err = %v, want errFetchStalled", err)
	}
	if !strings.Contains(err.Error(), "below") {
		t.Errorf("err = %v, want the rate to be what stopped it", err)
	}
	if time.Since(start) > 30*time.Second {
		t.Errorf("stopped after %v", time.Since(start))
	}
}

// A real git that receives a pack at a fair rate, slower than it could and
// for longer than the stall timeout, is left to finish.
func TestFetchMirrorRealGitSlow(t *testing.T) {
	t.Parallel()
	_, cfg, be := newMirrorJobContext(t)
	m := newTestMirrorPull(t, cfg, be, io.Discard)
	m.stallTimeout = realGitStallTimeout

	src := newSlowSource(t, 150<<10)
	// About 50 KB a second: slow, but far above the minimum rate.
	url, _ := slowGitRemote(t, src, 256, 5*time.Millisecond)
	r := newRepoWithRemotes(t, map[string]string{"origin": url})
	removeWhenFreed(t, r.Path)

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if err := m.fetchMirror(ctx, "m", r.Path, []string{"origin"}, nil); err != nil {
		t.Fatalf("fetch from a slow remote: %v", err)
	}
}

// removeWhenFreed removes dir when the test ends, trying again for a while
// while it is still in use. On Windows, stopping git does not stop the
// children it started, and one still receiving the pack keeps files in dir
// open until it notices; Windows cannot delete open files. It runs before
// the t.TempDir cleanup that made dir, so that one finds nothing left.
func removeWhenFreed(t *testing.T, dir string) {
	t.Helper()
	t.Cleanup(func() {
		deadline := time.Now().Add(15 * time.Second)
		for os.RemoveAll(dir) != nil && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
		}
	})
}

// relayPackets copies the pkt-lines in from to w. The payload of a packet on
// sideband 1 (pack data) goes out in packets of at most piece bytes, with
// delay before each.
func relayPackets(w io.Writer, in *bufio.Reader, piece int, delay time.Duration) {
	var head [4]byte
	for {
		if _, err := io.ReadFull(in, head[:]); err != nil {
			return
		}
		n, err := strconv.ParseUint(string(head[:]), 16, 16)
		if err != nil {
			return
		}
		if n < 4 { // flush, delimiter, end of response
			if _, err := w.Write(head[:]); err != nil {
				return
			}
			continue
		}
		payload := make([]byte, n-4)
		if _, err := io.ReadFull(in, payload); err != nil {
			return
		}
		if len(payload) < 2 || payload[0] != 1 {
			if _, err := w.Write(append(head[:], payload...)); err != nil {
				return
			}
			continue
		}
		for data := payload[1:]; len(data) > 0; {
			k := min(piece, len(data))
			time.Sleep(delay)
			if _, err := fmt.Fprintf(w, "%04x\x01%s", k+5, data[:k]); err != nil {
				return
			}
			data = data[k:]
		}
	}
}
