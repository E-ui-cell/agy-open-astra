package tui

import (
	"strings"
	"testing"
)

func TestFrameBurstPasteKeepsShortBurstBytes(t *testing.T) {
	// Fast typing "abc" must return all three characters, not just the first.
	got := frameBurstPaste([]rune("abc"), false, []byte("abc"), nil)
	if string(got) != "abc" {
		t.Fatalf("short burst = %q, want %q", got, "abc")
	}
}

func TestFrameBurstPasteFramesMultilinePaste(t *testing.T) {
	got := frameBurstPaste([]rune("line one\nline two"), true, nil, []byte{0x03})
	if !strings.HasPrefix(string(got), "\x1b[200~") || !strings.Contains(string(got), "\x1b[201~\x03") {
		t.Fatalf("multiline paste frame = %q", got)
	}
}

func TestFrameBurstPasteKeepsTerminatingNonPasteKey(t *testing.T) {
	got := frameBurstPaste([]rune("pasted text"), true, []byte("pasted text"), []byte("\x1b"))
	if !strings.HasSuffix(string(got), "\x1b[201~\x1b") {
		t.Fatalf("terminating key was dropped: %q", got)
	}
}
