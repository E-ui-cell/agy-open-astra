//go:build !windows && !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package fsutil

import (
	"os"
)

// IsTerminalFile falls back to false on platforms without an ioctl-based
// terminal check. (From heli's tty helpers, consolidated.)
func IsTerminalFile(f *os.File) bool {
	return false
}
