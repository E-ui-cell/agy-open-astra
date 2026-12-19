//go:build windows

package auth

import (
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
)

func openBrowser(target string) error {
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return errors.New("refusing to open non-HTTP(S) sign-in URL")
	}
	launcher := "rundll32.exe"
	if root := os.Getenv("SystemRoot"); root != "" {
		candidate := filepath.Join(root, "System32", launcher)
		if _, statErr := os.Stat(candidate); statErr == nil {
			launcher = candidate
		}
	}
	return exec.Command(launcher, "url.dll,FileProtocolHandler", target).Start()
}
