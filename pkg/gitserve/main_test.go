package gitserve

import (
	"os"
	"testing"
)

// TestMain keeps the git commands the tests and the code under test run from
// reading the host's system and global configuration, so signing, hooks,
// templates and the like on the developer machine cannot change a result. It
// is set once here, rather than with t.Setenv in each test, so the tests can
// run in parallel. A test that needs a config file sets its own with t.Setenv.
func TestMain(m *testing.M) {
	_ = os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	_ = os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	os.Exit(m.Run())
}
