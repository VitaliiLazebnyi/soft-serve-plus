package backend

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The error names the command, whose remote URL can carry credentials, as
// an import's clone does, so they are removed there too.
func TestRunRemoteGitRedactsCommand(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// A port nothing listens on, so git fails at once.
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() //nolint:errcheck

	err = RunRemoteGit(t.Context(), t.TempDir(), nil, "ls-remote", "--", "http://user:secret@"+addr+"/x.git?token=abc")
	if err == nil {
		t.Fatal("git succeeded against a closed port")
	}
	msg := err.Error()
	if !strings.Contains(msg, "git ls-remote -- http://"+addr+"/x.git") {
		t.Errorf("error %q does not name the command", msg)
	}
	for _, secret := range []string{"user", "secret", "token=abc"} {
		if strings.Contains(msg, secret) {
			t.Errorf("error %q leaks %q", msg, secret)
		}
	}
}

// The buffer keeps all of a short output, and of a long one its start and
// its end, cut to whole words, with a mark for what it left out between.
func TestHeadTailBuffer(t *testing.T) {
	t.Parallel()
	short := headTailBuffer{limit: 8}
	writeAll(&short, "ab", "cdef ", "gh")
	if got := short.String(); got != "abcdef gh" {
		t.Errorf("short output = %q, want all of it", got)
	}

	long := headTailBuffer{limit: 8}
	writeAll(&long, "one two three", " four five six ", "seven eight")
	// Kept: "one two " (head) and "en eight" (tail), cut forward to
	// " eight".
	want := "one two \n... (23 bytes left out) ...\n eight"
	if got := long.String(); got != want {
		t.Errorf("long output = %q, want %q", got, want)
	}

	// A single write longer than the buffer.
	big := headTailBuffer{limit: 4}
	writeAll(&big, "a b c d e f g h")
	if got, want := big.String(), "a b \n... (7 bytes left out) ...\n g h"; got != want {
		t.Errorf("one long write = %q, want %q", got, want)
	}
}

// writeAll writes each chunk to b, as os/exec does with what it reads from
// git's pipe.
func writeAll(b *headTailBuffer, chunks ...string) {
	for _, c := range chunks {
		_, _ = b.Write([]byte(c))
	}
}

// A URL cut by the cap must not survive in part: cut just before "@", the
// rest reads as a URL whose host is the token, which redaction keeps. The
// kept text ends and starts at whitespace instead, whichever end of the
// buffer the URL falls on and wherever in it the cut lands, the limit
// itself included.
func TestRemoteGitOutputCutURL(t *testing.T) {
	t.Parallel()
	const token = "ghp_SECRETTOKEN"
	url := "https://" + token + "@github.com/o/r.git"
	filler := strings.Repeat("remote: noise\n", remoteGitOutputLimit/7)
	half := remoteGitOutputLimit / 2
	for cut := 0; cut <= len(url); cut++ {
		// The head ends cut bytes into the URL.
		b := headTailBuffer{limit: half}
		pad := strings.Repeat("x", half-len(" fatal: ")-cut)
		writeAll(&b, pad+" fatal: "+url+" more\n", filler)
		assertNoToken(t, "head", cut, remoteGitOutput(&b), token)

		// The tail starts cut bytes into the URL.
		b = headTailBuffer{limit: half}
		after := url[cut:] + " tail\n"
		writeAll(&b, filler, "remote: "+url+" tail\n", strings.Repeat("y", half-len(after)-1)+"\n")
		assertNoToken(t, "tail", cut, remoteGitOutput(&b), token)
	}
}

func assertNoToken(t *testing.T, where string, cut int, out, token string) {
	t.Helper()
	// Even a prefix of the token is too much.
	if strings.Contains(out, token[:4]) {
		t.Errorf("%s cut at %d keeps part of the token: %q", where, cut, out)
	}
	if !strings.Contains(out, "bytes left out") {
		t.Errorf("%s cut at %d: the output is not marked as cut", where, cut)
	}
}

// os/exec copies git's stderr pipe into the buffer with io.Copy, which
// prefers the writer's ReadFrom, so the cap must hold on that path too.
func TestHeadTailBufferCopyFromPipe(t *testing.T) {
	t.Parallel()
	if _, ok := any(&headTailBuffer{}).(io.ReaderFrom); ok {
		t.Fatal("headTailBuffer implements io.ReaderFrom, which bypasses its limit")
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close() //nolint:errcheck

	const total = 1 << 20
	go func() {
		defer w.Close() //nolint:errcheck
		_, _ = w.Write(bytes.Repeat([]byte("x "), total/2))
	}()

	b := headTailBuffer{limit: 2048}
	n, err := io.Copy(&b, r)
	if err != nil {
		t.Fatal(err)
	}
	if n != total {
		t.Errorf("io.Copy copied %d bytes, want %d", n, total)
	}
	if len(b.head) != 2048 || len(b.tail) != 2048 || b.dropped != total-4096 {
		t.Errorf("kept %d+%d bytes, left out %d; want 2048+2048 and %d", len(b.head), len(b.tail), b.dropped, total-4096)
	}
}

func TestRedactURLs(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ in, want string }{
		{
			in:   "fatal: unable to access 'http://127.0.0.1:9/x.git?token=abc/': Failed to connect",
			want: "fatal: unable to access 'http://127.0.0.1:9/x.git': Failed to connect",
		},
		{
			in:   "remote: see https://u:p@example.com/a?k=v and git://h/r.git",
			want: "remote: see https://example.com/a and git://h/r.git",
		},
		{
			in:   "fatal: could not read from remote repository",
			want: "fatal: could not read from remote repository",
		},
	} {
		if got := redactURLs(tt.in); got != tt.want {
			t.Errorf("redactURLs(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// A git command in a repository runs the repository's own hooks, so a hook
// of an operator's core.hooksPath cannot abort it.
func TestRunRemoteGitIgnoresOperatorHooks(t *testing.T) {
	hooks := t.TempDir()
	if err := os.WriteFile(filepath.Join(hooks, "reference-transaction"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "repo.git")
	if out, err := exec.CommandContext(t.Context(), "git", "init", "--bare", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.hooksPath")
	t.Setenv("GIT_CONFIG_VALUE_0", hooks)
	if err := RunRemoteGit(t.Context(), dir, nil, "symbolic-ref", "HEAD", "refs/heads/other"); err != nil {
		t.Fatalf("RunRemoteGit: %v", err)
	}
}

// The server account's own git configuration and ~/.netrc do not apply to a
// remote: a global alias, its credential helper and the .netrc entry for the
// remote's host are all out of reach of the git that RunRemoteGit runs.
func TestRunRemoteGitIgnoresAccountConfig(t *testing.T) {
	home := t.TempDir()
	marker := filepath.Join(t.TempDir(), "helper-ran")
	helper := filepath.Join(t.TempDir(), "helper.sh")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "[credential]\n\thelper = " + helper + "\n[alias]\n\tprobe = !touch " + marker + "\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".netrc"), []byte("machine 127.0.0.1 login netrcuser password netrcpass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	// The global alias is not defined for the command.
	if err := RunRemoteGit(t.Context(), t.TempDir(), nil, "probe"); err == nil {
		t.Error("git ran an alias of the account's global configuration")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("alias of the account's global configuration ran")
	}

	var gotAuth atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			gotAuth.Store(true)
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	// git asks the helper only after a 401 challenge, and curl sends .netrc
	// credentials at once or on that challenge; either shows here.
	err := RunRemoteGit(t.Context(), t.TempDir(), nil, "ls-remote", "--", srv.URL+"/x.git")
	if err == nil {
		t.Fatal("ls-remote succeeded against a server that wants credentials")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the account's credential helper ran")
	}
	if gotAuth.Load() {
		t.Error("credentials from the account's .netrc or helper were sent")
	}
}

// A git command that fails in a repository leaves no stale temporary packs
// behind, and does not touch what another git may be writing.
func TestRunRemoteGitRemovesStaleTempPacks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo.git")
	if out, err := exec.CommandContext(t.Context(), "git", "init", "--bare", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	packDir := filepath.Join(dir, "objects", "pack")
	old := time.Now().Add(-time.Hour)
	write := func(path string, mtime time.Time) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	stale := []string{
		filepath.Join(packDir, "tmp_pack_aaa"),
		filepath.Join(packDir, "tmp_idx_aaa"),
		filepath.Join(dir, "objects", "incoming-abc", "pack", "tmp_pack_bbb"),
	}
	for _, p := range stale {
		write(p, old)
	}
	keep := []string{
		filepath.Join(packDir, "tmp_pack_fresh"),
		filepath.Join(packDir, "pack-1.pack"),
	}
	write(keep[0], time.Now())
	write(keep[1], old)

	if err := RunRemoteGit(t.Context(), dir, nil, "fetch", "--no-such-option"); err == nil {
		t.Fatal("RunRemoteGit succeeded, want an error")
	}
	for _, p := range stale {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still exists (err %v)", p, err)
		}
	}
	for _, p := range keep {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}

	// A command that succeeds leaves them alone.
	write(stale[0], old)
	if err := RunRemoteGit(t.Context(), dir, nil, "rev-parse", "--git-dir"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale[0]); err != nil {
		t.Errorf("removed after success: %v", err)
	}
}

// A caller that watches a git command for life is told of everything git
// prints, from either of its streams.
func TestRunRemoteGitReportsActivity(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	ctx := WithRemoteGitActivity(t.Context(), func() { n.Add(1) })
	if err := RunRemoteGit(ctx, "", nil, "--version"); err != nil {
		t.Fatal(err)
	}
	if n.Load() == 0 {
		t.Error("the output of git was not reported as activity")
	}
	// Without a hook nothing happens.
	NoteRemoteGitActivity(t.Context())
}
