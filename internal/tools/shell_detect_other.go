//go:build !windows

package tools

import (
	"os"
	"path/filepath"
	"strings"
)

func detectParentShellBackend() string {
	name := strings.ToLower(filepath.Base(strings.TrimSpace(os.Getenv("SHELL"))))
	switch name {
	case "bash":
		return "bash"
	case "sh", "dash", "ash":
		return "sh"
	default:
		return ""
	}
}
