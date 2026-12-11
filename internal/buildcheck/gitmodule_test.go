package buildcheck

import (
	"os"
	"path/filepath"
	"strings"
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

// TestBuildWorkflowChecksGitModuleFork checks that CI runs go vet and go
// test, with the race detector, inside third_party/git-module. The fork is
// its own module, so go vet ./... and go test -race ./... from the root never
// reach it, and nothing else would run its tests.
func TestBuildWorkflowChecksGitModuleFork(t *testing.T) {
	t.Parallel()
	w := readWorkflow(t, "build.yml")
	var vet, test, race bool
	for _, job := range w.Jobs {
		for _, step := range job.Steps {
			if !strings.Contains(step.Run, "-C third_party/git-module") {
				continue
			}
			switch {
			case strings.HasPrefix(step.Run, "go vet "):
				vet = true
			case strings.HasPrefix(step.Run, "go test ") && strings.Contains(step.Run, " -race"):
				race = true
			case strings.HasPrefix(step.Run, "go test "):
				test = true
			}
		}
	}
	if !vet {
		t.Error("build.yml does not run go vet -C third_party/git-module")
	}
	if !test {
		t.Error("build.yml does not run go test -C third_party/git-module")
	}
	if !race {
		t.Error("build.yml does not run go test -C third_party/git-module -race")
	}
}

// TestGitModuleReadmeListsFork checks that README.fork.md names the fork's
// additions that have no counterpart upstream, so the list of differences
// does not fall behind the code.
func TestGitModuleReadmeListsFork(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(repoRoot, "third_party", "git-module", "README.fork.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"MaxCommitObjectSize", "CatFileCommits", "go vet", "-race"} {
		if !strings.Contains(string(b), name) {
			t.Errorf("README.fork.md does not mention %s", name)
		}
	}
}
