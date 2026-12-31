//go:build !windows

package fsutil

import (
	"os/exec"
)

func HideWindowProcess(cmd *exec.Cmd) {}
