package storage

import (
	"path/filepath"
	"strconv"
)

// RepoDir returns the directory under dataPath that holds the LFS objects of
// the repository with the given ID.
func RepoDir(dataPath string, repoID int64) string {
	return filepath.Join(dataPath, "lfs", strconv.FormatInt(repoID, 10))
}

// ForRepo returns the LFS storage of the repository with the given ID. Objects
// are stored on the local file system only.
func ForRepo(dataPath string, repoID int64) *Local {
	return NewLocal(RepoDir(dataPath, repoID))
}
