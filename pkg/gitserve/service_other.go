//go:build windows

package gitserve

import "os/exec"

// Windows has no process groups to signal; the default cancellation kills
// git alone, and WaitDelay keeps the handler from waiting on its helpers.

func ownProcessGroup(*exec.Cmd)      {}
func terminateGroup(*exec.Cmd) error { return nil }
func killGroup(*exec.Cmd)            {}
