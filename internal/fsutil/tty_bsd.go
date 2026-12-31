//go:build darwin || freebsd || openbsd || netbsd || dragonfly

package fsutil

import (
	"os"

	"golang.org/x/sys/unix"
)

// IsTerminalFile reports whether f is a real terminal, via TIOCGETA ioctl.
// (From heli's tty helpers, consolidated.)
func IsTerminalFile(f *os.File) bool {
	if f == nil {
		return false
	}
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TIOCGETA)
	return err == nil
}
