package tui

import (
	"strings"
	"testing"
)

func TestThoughtSummariesCollapseAndExpand(t *testing.T) {
	u := &UI{}
	input := message{kind: "thought", text: "first thought line\nsecond thought line"}
	collapsed := strings.Join(u.transcriptMessageLines(input, 120), "\n")
	if !strings.Contains(collapsed, "Thought summary") || !strings.Contains(collapsed, "first thought line") {
		t.Fatalf("collapsed thought preview = %q", collapsed)
	}
	if strings.Contains(collapsed, "second thought line") {
		t.Fatalf("collapsed thought leaked expanded content: %q", collapsed)
	}

	u.showThoughtDetails = true
	expanded := strings.Join(u.transcriptMessageLines(input, 120), "\n")
	if !strings.Contains(expanded, "first thought line") || !strings.Contains(expanded, "second thought line") {
		t.Fatalf("expanded thought content missing: %q", expanded)
	}
}

func TestThoughtPreviewBoundsLongFirstLine(t *testing.T) {
	preview := thoughtPreview(strings.Repeat("x", 300) + "\nprivate second line")
	if len([]rune(preview)) > 140 {
		t.Fatalf("thought preview is not bounded: %d runes", len([]rune(preview)))
	}
	if strings.Contains(preview, "private second line") {
		t.Fatal("collapsed thought preview exposed subsequent lines")
	}
}
