//go:build !windows

package auth

import (
	"errors"
	"os/exec"
)

func openBrowser(target string) error {
	for _, cmd := range []string{"xdg-open", "gio", "sensible-browser"} {
		if _, err := exec.LookPath(cmd); err != nil {
			continue
		}
		if err := exec.Command(cmd, target).Start(); err == nil {
			return nil
		}
	}
	return errors.New("browser launcher not found")
}
