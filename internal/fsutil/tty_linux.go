//go:build linux

package fsutil

import (
	"os"

	"golang.org/x/sys/unix"
)

// IsTerminalFile reports whether f is a real terminal, via TCGETS ioctl.
// Unlike the ModeCharDevice stat heuristic it correctly rejects /dev/null
// and other character devices. (From heli's tty helpers, consolidated.)
func IsTerminalFile(f *os.File) bool {
	if f == nil {
		return false
	}
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}
