package agent

import "testing"

func TestTrimSteeringTextPreservesWindowsCRLFPaste(t *testing.T) {
	got := trimSteeringText("  first line\r\nsecond line\r\n  ")
	if got != "first line\nsecond line" {
		t.Fatalf("trimSteeringText = %q, want normalized CRLF text", got)
	}
}

func TestTrimSteeringTextRejectsOtherControls(t *testing.T) {
	if got := trimSteeringText("first\rsecond"); got != "" {
		t.Fatalf("standalone carriage return should be rejected; got %q", got)
	}
}
