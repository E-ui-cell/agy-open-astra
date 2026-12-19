//go:build !windows

package auth

import (
	"errors"
	"os/exec"
)

func openBrowser(target string) error {
	for _, name := range []string{"xdg-open", "gio", "sensible-browser"} {
		if _, err := exec.LookPath(name); err != nil {
			continue
		}
		if err := exec.Command(name, target).Start(); err == nil {
			return nil
		}
	}
	return errors.New("browser launcher not found")
}
