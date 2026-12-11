package buildcheck

import (
	"os"
	"path/filepath"
	"testing"
)

// TestGitModuleCarriesNoUpstreamRepositoryFiles checks that the vendored
// git-module fork has no upstream CI or lint configuration. Those files
// only run on upstream's repository, so here they do nothing and suggest
// checks that never happen. The root repository's workflows and lint config
// are the ones that apply.
func TestGitModuleCarriesNoUpstreamRepositoryFiles(t *testing.T) {
	dir := filepath.Join(repoRoot, "third_party", "git-module")
	for _, name := range []string{".github", ".golangci.yml"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s is upstream's repository file and must not be in third_party/git-module", name)
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}
