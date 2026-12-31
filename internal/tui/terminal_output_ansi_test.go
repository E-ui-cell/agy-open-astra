package tui

import "testing"

func TestSGRReverseIsIdempotent(t *testing.T) {
	s := newSGRState(0x07)
	if got := s.apply([]int{27}); got != 0x07 {
		t.Fatalf("SGR 27 while already off changed attribute to %#x", got)
	}
	if got := s.apply([]int{7}); got != 0x70 {
		t.Fatalf("SGR 7 attribute = %#x, want 0x70 (swapped)", got)
	}
	if got := s.apply([]int{27}); got != 0x07 {
		t.Fatalf("SGR 27 did not restore normal video: %#x", got)
	}
	if s.reversed {
		t.Fatal("SGR 27 left reversed=true")
	}
}

func TestSGRDefaultColorDoesNotCancelReverse(t *testing.T) {
	s := newSGRState(0x07)
	s.apply([]int{7})
	if got := s.apply([]int{39}); got != 0x70 {
		t.Fatalf("SGR 39 while reversed changed attribute to %#x, want 0x70", got)
	}
	if !s.reversed {
		t.Fatal("SGR 39 cleared reverse video")
	}
}

func TestSGRBoldAndReverseAttributeMath(t *testing.T) {
	s := newSGRState(0x07)
	s.apply([]int{1, 31}) // bold red on default background
	if got := s.attribute(); got != 0x0c {
		t.Fatalf("bold red attribute = %#x, want 0x0c", got)
	}
	if got := s.apply([]int{7}); got != 0xc0 {
		t.Fatalf("reversed bold red attribute = %#x, want 0xc0", got)
	}
	if got := s.apply([]int{0}); got != 0x07 {
		t.Fatalf("SGR 0 did not restore defaults: %#x", got)
	}
}

func TestPrivateCSIPrefixIsNeverInterpreted(t *testing.T) {
	for _, raw := range []string{">1", ">4;2", "<", "=", ">4"} {
		if !csiPrivatePrefix(raw) {
			t.Fatalf("csiPrivatePrefix(%q) = false, want true", raw)
		}
	}
	for _, raw := range []string{"", "?25", "2", "0;1"} {
		if csiPrivatePrefix(raw) {
			t.Fatalf("csiPrivatePrefix(%q) = true, want false", raw)
		}
	}
}

func TestSplitUTF16ChunksKeepsSurrogatePairs(t *testing.T) {
	// U+1F600 is D83D DE00; place the high surrogate exactly on a boundary.
	input := make([]uint16, 0, 8194)
	for i := 0; i < 8191; i++ {
		input = append(input, 'a')
	}
	input = append(input, 0xD83D, 0xDE00, 'b')
	chunks := splitUTF16Chunks(input, 8192)
	if len(chunks) != 2 {
		t.Fatalf("chunks = %d, want 2", len(chunks))
	}
	last := chunks[0][len(chunks[0])-1]
	if last == 0xD83D {
		t.Fatal("chunk boundary split a surrogate pair")
	}
	if got := len(chunks[0]) + len(chunks[1]); got != len(input) {
		t.Fatalf("chunked length = %d, want %d", got, len(input))
	}
}

func TestParseParamsAbsentReturnsNil(t *testing.T) {
	if got := parseParams(""); got != nil {
		t.Fatalf("parseParams(\"\") = %#v, want nil so defaults apply", got)
	}
	if got := parseParams("0"); len(got) != 1 || got[0] != 0 {
		t.Fatalf("parseParams(\"0\") = %#v, want explicit zero", got)
	}
	if got := param1([]int{0}, 0); got != 1 {
		t.Fatalf("param1(zero) = %d, want 1", got)
	}
	if got := param(nil, 0, 1); got != 1 {
		t.Fatalf("param(nil) = %d, want default 1", got)
	}
}
