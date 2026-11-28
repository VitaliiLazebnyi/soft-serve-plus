package serve

import (
	"os"
	"testing"

	"github.com/charmbracelet/soft-serve/internal/testnet"
)

// TestMain makes HTTP clients without a transport of their own retry a
// loopback connect that timed out (see testnet.Dial), and keeps the git
// commands the tests and the code under test run from reading the host's
// system and global configuration.
func TestMain(m *testing.M) {
	_ = os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	_ = os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	testnet.UseDialForDefaultTransport()
	os.Exit(m.Run())
}
