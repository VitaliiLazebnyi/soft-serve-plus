package web

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// readFromSpy is a response writer with a ReadFrom that records the sources
// it was handed.
type readFromSpy struct {
	http.ResponseWriter
	buf   bytes.Buffer
	calls []int64
	plain int
}

func (s *readFromSpy) Write(p []byte) (int, error) {
	s.plain++
	return s.buf.Write(p)
}

func (s *readFromSpy) ReadFrom(src io.Reader) (int64, error) {
	n, err := s.buf.ReadFrom(src)
	s.calls = append(s.calls, n)
	return n, err
}

// readerOnly hides WriterTo, so io.Copy goes through the writer's ReadFrom.
type readerOnly struct{ io.Reader }

// plainWriter has no ReadFrom.
type plainWriter struct {
	http.ResponseWriter
	buf bytes.Buffer
}

func (p *plainWriter) Write(b []byte) (int, error) { return p.buf.Write(b) }

func TestLogWriterReadFrom(t *testing.T) {
	t.Parallel()
	data := bytes.Repeat([]byte("x"), 1000)

	spy := &readFromSpy{}
	w := &logWriter{ResponseWriter: spy, code: http.StatusOK}
	n, err := io.Copy(w, readerOnly{bytes.NewReader(data)})
	if err != nil || n != 1000 {
		t.Fatalf("Copy = %d, %v", n, err)
	}
	if len(spy.calls) != 1 || spy.plain != 0 {
		t.Fatalf("ReadFrom calls %v, Write calls %d; want the underlying ReadFrom used", spy.calls, spy.plain)
	}
	if w.bytes != 1000 {
		t.Fatalf("bytes = %d, want 1000", w.bytes)
	}

	pw := &plainWriter{}
	w = &logWriter{ResponseWriter: pw, code: http.StatusOK}
	if n, err := w.ReadFrom(bytes.NewReader(data)); err != nil || n != 1000 {
		t.Fatalf("ReadFrom = %d, %v", n, err)
	}
	if w.bytes != 1000 || pw.buf.Len() != 1000 {
		t.Fatalf("bytes = %d, written %d, want 1000", w.bytes, pw.buf.Len())
	}
}

func TestDeadlineWriterReadFrom(t *testing.T) {
	t.Parallel()
	size := 3*readFromChunk + 123
	data := bytes.Repeat([]byte("y"), size)

	for _, limited := range []bool{false, true} {
		spy := &readFromSpy{}
		d := &deadlines{rc: http.NewResponseController(spy), idle: time.Second}
		w := &deadlineWriter{ResponseWriter: spy, d: d}
		var src io.Reader = readerOnly{bytes.NewReader(append(data, "tail"...))}
		if limited {
			src = &io.LimitedReader{R: src, N: int64(size)}
		}
		n, err := io.Copy(w, src)
		if err != nil || n != int64(size) && limited || !limited && n != int64(size)+4 {
			t.Fatalf("limited=%v: Copy = %d, %v", limited, n, err)
		}
		if spy.plain != 0 || len(spy.calls) != 4 {
			t.Fatalf("limited=%v: ReadFrom calls %v, Write calls %d; want 4 chunks", limited, spy.calls, spy.plain)
		}
		if !bytes.HasPrefix(spy.buf.Bytes(), data) {
			t.Fatalf("limited=%v: content differs", limited)
		}
		if limited {
			if lr := src.(*io.LimitedReader); lr.N != 0 {
				t.Fatalf("limit left %d", lr.N)
			}
		}
		if d.writing != 0 {
			t.Fatalf("writing = %d after ReadFrom", d.writing)
		}
	}

	pw := &plainWriter{}
	w := &deadlineWriter{ResponseWriter: pw, d: &deadlines{rc: http.NewResponseController(pw), idle: time.Second}}
	if n, err := w.ReadFrom(bytes.NewReader(data)); err != nil || n != int64(size) {
		t.Fatalf("ReadFrom = %d, %v", n, err)
	}
}

// TestRequestLimitsServeContent sends a file over a real connection through
// the deadline writer, which takes the sendfile path.
func TestRequestLimitsServeContent(t *testing.T) {
	t.Parallel()
	content := bytes.Repeat([]byte("0123456789"), 100000)
	name := filepath.Join(t.TempDir(), "obj")
	if err := os.WriteFile(name, content, 0o600); err != nil {
		t.Fatal(err)
	}
	url := serveLimits(t, &requestDeadlines{idle: workIdle, max: time.Minute}, func(w http.ResponseWriter, r *http.Request) {
		f, err := os.Open(name)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close() //nolint: errcheck
		http.ServeContent(&logWriter{ResponseWriter: w}, r, "", time.Time{}, f)
	})
	for _, rng := range []string{"", "bytes=5-700000"} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
		want := content
		if rng != "" {
			req.Header.Set("Range", rng)
			want = content[5:700001]
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("range %q: read %d bytes, err %v; want %d", rng, len(got), err, len(want))
		}
	}
}
