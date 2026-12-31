//go:build !windows

package tools

import "os/exec"

// hideCommandLine is a no-op outside Windows.
func hideCommandLine(*exec.Cmd) {}
