package tui

import (
	"strings"
	"testing"
)

// A provider streams reasoning as many small deltas. They must render as one
// thought block, never one block per delta, in both folded and expanded mode.
func TestThoughtDeltasGroupIntoOneBlock(t *testing.T) {
	for _, folded := range []bool{true, false} {
		u := &UI{detailsFolded: folded}
		for _, delta := range []string{"alpha ", "beta ", "gamma ", "delta ", "epsilon"} {
			u.handleEvent(uiEvent{kind: "thought", output: delta})
		}
		if len(u.lines) != 0 {
			t.Fatalf("folded=%t: buffered thoughts rendered rows before the turn moved on: %#v", folded, u.lines)
		}
		u.handleEvent(uiEvent{kind: "tool_start", tool: "read_file"})

		headings, outputs := 0, 0
		joined := ""
		for _, line := range u.lines {
			switch line.kind {
			case "thought-heading":
				headings++
			case "thought-output":
				outputs++
				joined += line.text
			}
		}
		if joined != "alpha beta gamma delta epsilon" {
			t.Fatalf("folded=%t: thought text = %q, want all deltas concatenated", folded, joined)
		}
		if outputs != 1 {
			t.Fatalf("folded=%t: thought-output rows = %d, want exactly 1", folded, outputs)
		}
		if folded && headings != 0 {
			t.Fatalf("folded mode kept %d thought-heading rows; want the fold summary only", headings)
		}
		if !folded && headings != 1 {
			t.Fatalf("expanded mode thought-heading rows = %d, want exactly 1", headings)
		}
	}
}

// Answer chunks can arrive through streamNotify (appendStreamText) rather than
// u.events. A pending thought must still render before that answer text.
func TestThoughtFlushesBeforeStreamedAnswerText(t *testing.T) {
	u := &UI{detailsFolded: false}
	u.handleEvent(uiEvent{kind: "thought", output: "considering"})
	u.appendStreamText("the answer")
	if len(u.lines) < 3 {
		t.Fatalf("lines = %#v, want thought heading, thought output, then answer", u.lines)
	}
	if u.lines[0].kind != "thought-heading" || u.lines[1].kind != "thought-output" ||
		!strings.Contains(u.lines[1].text, "considering") {
		t.Fatalf("thought was not flushed before answer text: %#v", u.lines)
	}
	if u.lines[2].kind != "agent-stream" {
		t.Fatalf("answer row kind = %q, want agent-stream", u.lines[2].kind)
	}
}

// Text streamed before a tool call (or any non-stream row) must survive in the
// transcript instead of being blanked when a later row becomes the last row.
func TestStreamedTextSurvivesFollowingEvent(t *testing.T) {
	u := &UI{}
	u.appendStreamText("checking the workspace")
	if len(u.lines) != 1 || u.lines[0].kind != "agent-stream" {
		t.Fatalf("stream row = %#v, want one agent-stream row", u.lines)
	}
	u.handleEvent(uiEvent{kind: "tool_start", tool: "read_file"})
	if len(u.lines) != 2 {
		t.Fatalf("lines after tool start = %#v, want committed text plus tool row", u.lines)
	}
	if u.lines[0].kind != "agent" || !strings.Contains(u.lines[0].text, "checking the workspace") {
		t.Fatalf("streamed text was lost: %#v", u.lines[0])
	}
	if u.streamText.Len() != 0 {
		t.Fatalf("stream buffer was not reset after commit: %q", u.streamText.String())
	}
}
