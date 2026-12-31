//go:build windows

package mcp

import (
	"os/exec"
	"syscall"
)

// hideCommandLine keeps MCP server subprocesses from flashing a console
// window when AGY is launched from a GUI or classic-console parent.
func hideCommandLine(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}
