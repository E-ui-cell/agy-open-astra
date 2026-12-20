//go:build windows

package auth

import (
	"errors"
	"net/url"
	"os/exec"
)

// openBrowser launches the default Windows browser via the shell URL
// protocol handler. rundll32 is present on every Windows 7 installation.
func openBrowser(target string) error {
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return errors.New("refusing to open non-HTTP(S) sign-in URL")
	}
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
}
