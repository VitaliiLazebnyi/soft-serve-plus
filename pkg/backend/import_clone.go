package backend

import (
	"context"

	"github.com/charmbracelet/soft-serve/git"
)

// cloneImport clones imp.remote into imp.path as a bare repository, a
// mirror when asked for. ctx stops the clone (see RunRemoteGit), so a remote
// that stalls cannot keep git and its helpers running once the import is
// given up.
func cloneImport(ctx context.Context, imp importSpec) error {
	// The new repository runs its own hooks, never those of an operator's
	// core.hooksPath, as every command in a repository does (see
	// RunRemoteGit); git accepts a hooks path that does not exist yet.
	hooksPath := git.HooksPathConfig(imp.path)
	args := []string{"-c", hooksPath.Key + "=" + hooksPath.Value, "clone", "--bare", "--quiet"}
	if imp.opts.Mirror {
		args = append(args, "--mirror")
	}
	args = append(args, "--end-of-options", imp.remote, imp.path)
	// A remote can be as large as it likes, so the clone is held to the
	// size a push may have.
	return RunRemoteGitLimited(ctx, "", imp.env, imp.path, imp.maxSize, args...)
}
