//go:build !windows

package fsutil

import (
	"path/filepath"
	"strings"
)

func IsPathContained(base, target string) bool {
	evalBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		evalBase = base
	}
	evalTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		evalTarget = target
	}
	absBase, err := filepath.Abs(evalBase)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(evalTarget)
	if err != nil {
		return false
	}
	absBase = filepath.Clean(absBase)
	absTarget = filepath.Clean(absTarget)

	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
