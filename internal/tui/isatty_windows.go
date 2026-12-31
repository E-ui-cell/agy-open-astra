//go:build windows

package tui

import (
	"os"

	"golang.org/x/sys/windows"
)

func IsTerminal() bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &mode) == nil
}
