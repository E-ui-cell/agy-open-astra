package tui

import (
	"bufio"
	"strings"
	"testing"

	"github.com/AmrUser-48/agy-open/internal/config"
)

// Alt+S must survive the full key path: terminal bytes -> logical key name ->
// effective hotkey resolution. The default openShell binding depends on it.
func TestAltSLanguageRoundTrip(t *testing.T) {
	key, err := readKey(bufio.NewReader(strings.NewReader("\x1bs")))
	if err != nil {
		t.Fatal(err)
	}
	if key != "ALT-S" {
		t.Fatalf("readKey(\\x1bs) = %q, want ALT-S", key)
	}
	resolved := config.ResolveHotkey(config.Config{}, "ALT-S")
	if resolved != "CTRL-O" {
		t.Fatalf("ResolveHotkey(defaults, ALT-S) = %q, want CTRL-O", resolved)
	}
}

// Every Alt+letter is a remappable hotkey; unknown letters must not collapse
// into a bare Escape press.
func TestReadEscapeDecodesEveryAltLetter(t *testing.T) {
	for ch := 'a'; ch <= 'z'; ch++ {
		key, err := readKey(bufio.NewReader(strings.NewReader("\x1b" + string(ch))))
		if err != nil {
			t.Fatalf("alt+%c: %v", ch, err)
		}
		want := "ALT-" + strings.ToUpper(string(ch))
		if key != want {
			t.Fatalf("readKey(alt+%c) = %q, want %q", ch, key, want)
		}
	}
}

// Alt plus a non-letter remains Escape, so a lone Escape press still works.
func TestReadEscapeKeepsNonLetterAsEscape(t *testing.T) {
	for _, input := range []string{"\x1b1", "\x1b ", "\x1b\x1b"} {
		key, err := readKey(bufio.NewReader(strings.NewReader(input)))
		if err != nil {
			t.Fatalf("%q: %v", input, err)
		}
		if key != "ESC" {
			t.Fatalf("readKey(%q) = %q, want ESC", input, key)
		}
	}
}
