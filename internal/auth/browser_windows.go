//go:build windows

package auth

import (
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
)

// openBrowser launches the default Windows browser via the shell URL
// protocol handler. rundll32.exe is resolved under System32 to avoid PATH hijacking.
func openBrowser(target string) error {
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return errors.New("refusing to open non-HTTP(S) sign-in URL")
	}
	bin := "rundll32.exe"
	if sysRoot := os.Getenv("SystemRoot"); sysRoot != "" {
		bin = filepath.Join(sysRoot, "System32", "rundll32.exe")
	}
	return exec.Command(bin, "url.dll,FileProtocolHandler", target).Start()
}
