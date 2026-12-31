//go:build windows

package fsutil

import (
	"path/filepath"
	"strings"
)

func IsPathContained(base, target string) bool {
	absBase, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	absBase = filepath.Clean(absBase)
	absTarget = filepath.Clean(absTarget)
	if !strings.EqualFold(filepath.VolumeName(absBase), filepath.VolumeName(absTarget)) {
		return false
	}

	rel, err := filepath.Rel(strings.ToLower(absBase), strings.ToLower(absTarget))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
