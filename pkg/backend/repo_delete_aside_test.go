package backend

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/charmbracelet/soft-serve/pkg/proto"
)

// A directory a delete cannot remove, as when a writer still fills it, does
// not keep the name: the directory is moved aside first, so the name is
// free, and the failure is logged with where the leftover is.
func TestDeleteRepositoryFreesNameWhenDirRemovalFails(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs directory permissions to be enforced")
	}
	var logs bytes.Buffer
	be, cfg := newTestBackendWithLog(t, &logs)
	ctx := asAdmin(t, be, backendTestContext(be, cfg))
	if _, err := be.CreateRepository(ctx, "busy", defaultAdmin(t, be), proto.RepositoryOptions{}); err != nil {
		t.Fatal(err)
	}

	// A non-empty directory that cannot be emptied stands in for a writer.
	locked := filepath.Join(be.repoPath("busy"), "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		filepath.WalkDir(filepath.Join(cfg.DataPath, "repos"), func(p string, d os.DirEntry, err error) error { //nolint:errcheck
			if err == nil && d.IsDir() {
				os.Chmod(p, 0o755) //nolint:errcheck
			}
			return nil
		})
	})

	if err := be.DeleteRepository(ctx, nil, "busy"); err != nil {
		t.Fatalf("DeleteRepository => %v", err)
	}
	if be.repoPathExists("busy") {
		t.Fatal("the repository's name is still occupied by its directory")
	}
	if !strings.Contains(logs.String(), ".deleted-") {
		t.Errorf("log does not name the leftover directory:\n%s", logs.String())
	}
	if _, err := be.CreateRepository(ctx, "busy", defaultAdmin(t, be), proto.RepositoryOptions{}); err != nil {
		t.Fatalf("CreateRepository after delete => %v", err)
	}
	if got := orphansOf(t, be); len(got) != 0 {
		t.Errorf("leftover reported as orphan repositories: %q", got)
	}
}
