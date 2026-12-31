//go:build windows

package fsutil

import (
	"os"

	"golang.org/x/sys/windows"
)

// IsTerminalFile reports whether f is a console handle. (From heli's tty
// helpers, consolidated.)
func IsTerminalFile(f *os.File) bool {
	if f == nil {
		return false
	}
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}
