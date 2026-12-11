package storage

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestForRepo(t *testing.T) {
	data := t.TempDir()
	want := filepath.Join(data, "lfs", "42")
	if got := RepoDir(data, 42); got != want {
		t.Fatalf("RepoDir = %q, want %q", got, want)
	}

	if _, err := ForRepo(data, 42).Put("objects/a", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	ok, err := NewLocal(want).Exists("objects/a")
	if err != nil || !ok {
		t.Fatalf("object not under %s: %v %v", want, ok, err)
	}
	if ok, _ := ForRepo(data, 43).Exists("objects/a"); ok {
		t.Fatal("repositories share storage")
	}
}
