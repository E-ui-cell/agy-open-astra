//go:build linux

package tui

func installWindowsConsoleOutput() (func(), error) { return func() {}, nil }
