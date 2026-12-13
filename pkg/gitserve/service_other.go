//go:build windows

package gitserve

import "os/exec"

// Windows has no process groups to signal. Cancelling closes git's input, as
// on Unix, and WaitDelay kills git alone if it did not exit by then; nothing
// stops the helpers it started, which end when their pipes break.

func ownProcessGroup(*exec.Cmd)      {}
func terminateGroup(*exec.Cmd) error { return nil }
func killGroup(*exec.Cmd)            {}
