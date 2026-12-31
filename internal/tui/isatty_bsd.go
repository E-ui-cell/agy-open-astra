//go:build darwin || freebsd || openbsd || netbsd || dragonfly

package tui

import (
	"os"

	"golang.org/x/sys/unix"
)

func IsTerminal() bool {
	_, err := unix.IoctlGetTermios(int(os.Stdin.Fd()), unix.TIOCGETA)
	return err == nil
}
