//go:build windows

package fsutil

import (
	"os/exec"
	"syscall"
)

func HideWindowProcess(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}
