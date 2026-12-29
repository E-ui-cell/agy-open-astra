//go:build windows

package tui

import "testing"

func TestCompleteUTF8OutputPrefixRetainsIncompleteTrailingRune(t *testing.T) {
	input := []byte("hello €")
	for trim := 1; trim <= 2; trim++ {
		partial := input[:len(input)-trim]
		got := completeUTF8OutputPrefix(partial)
		if string(partial[:got]) != "hello " {
			t.Fatalf("complete prefix = %q, want %q", partial[:got], "hello ")
		}
	}
}

func TestCompleteUTF8OutputPrefixAcceptsMalformedBytesForReplacement(t *testing.T) {
	input := []byte{'a', 0xff, 'b'}
	if got := completeUTF8OutputPrefix(input); got != len(input) {
		t.Fatalf("complete prefix length = %d, want %d", got, len(input))
	}
}
