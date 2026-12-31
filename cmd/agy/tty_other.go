//go:build !windows && !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package main

import "os"

func isTerminalFile(f *os.File) bool {
	return false
}
