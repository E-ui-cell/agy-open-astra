package tui

import "testing"

func TestCompactTokenCount(t *testing.T) {
	tests := []struct {
		in   int64
		want string
	}{
		{-5, "0"},
		{0, "0"},
		{999, "999"},
		{1000, "1k"},
		{1500, "1.5k"},
		{45_200, "45.2k"},
		{128_000, "128k"},
		{1_000_000, "1M"},
		{1_500_000, "1.5M"},
		{12_345_678, "12.3M"},
	}
	for _, tc := range tests {
		if got := compactTokenCount(tc.in); got != tc.want {
			t.Errorf("compactTokenCount(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTokenStatusSegmentWithoutAgent(t *testing.T) {
	u := &UI{}
	if seg := u.tokenStatusSegment(); seg != "" {
		t.Fatalf("tokenStatusSegment with nil agent = %q, want empty", seg)
	}
}
