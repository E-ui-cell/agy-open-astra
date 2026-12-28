//go:build !windows

package tui

import (
	"errors"
	"os/exec"
	"strings"
)

var errClipboardUnavailable = errors.New("Clipboard utility not found")

func readClipboard() (string, error) {
	for _, argv := range [][]string{
		{"wl-paste"},
		{"xclip", "-selection", "clipboard", "-o"},
		{"xsel", "--clipboard", "--output"},
	} {
		if _, err := exec.LookPath(argv[0]); err != nil {
			continue
		}
		b, err := exec.Command(argv[0], argv[1:]...).Output()
		if err != nil {
			continue
		}
		return string(b), nil
	}
	return "", errClipboardUnavailable
}

func writeClipboard(text string) error {
	for _, argv := range [][]string{
		{"wl-copy"},
		{"xclip", "-selection", "clipboard"},
		{"xsel", "--clipboard", "--input"},
	} {
		if _, err := exec.LookPath(argv[0]); err != nil {
			continue
		}
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return errClipboardUnavailable
}
