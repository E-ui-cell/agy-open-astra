package fsutil

import (
	"unicode/utf8"
)

// TruncateUTF8 truncates s to at most maxBytes bytes without splitting a
// multi-byte rune: the result is always valid UTF-8. (From heli's fsutil.)
func TruncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	for maxBytes > 0 && !utf8.ValidString(s[:maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}
