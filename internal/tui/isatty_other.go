//go:build !windows && !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package tui

func IsTerminal() bool {
	return false
}
