//go:build !windows

package mcp

import "os/exec"

// hideCommandLine is a no-op outside Windows.
func hideCommandLine(*exec.Cmd) {}
