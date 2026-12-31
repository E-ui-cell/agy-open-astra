package tui

import (
	"bytes"
	"testing"
)

func TestFrameBufferEmitsCompleteFrame(t *testing.T) {
	var f frameBuffer
	got := f.feed([]byte("before\x1b[?2026hframe one\x1b[?2026lafter"))
	if len(got) != 3 {
		t.Fatalf("chunks = %d, want 3 (before, frame, after)", len(got))
	}
	if string(got[0]) != "before" {
		t.Fatalf("prefix = %q", got[0])
	}
	if !bytes.HasPrefix(got[1], []byte(frameOpenMarker)) || !bytes.HasSuffix(got[1], []byte(frameCloseMarker)) {
		t.Fatalf("frame = %q", got[1])
	}
	if string(got[2]) != "after" {
		t.Fatalf("suffix = %q", got[2])
	}
}

func TestFrameBufferJoinsSplitFrame(t *testing.T) {
	var f frameBuffer
	if got := f.feed([]byte("\x1b[?2026hpartial")); len(got) != 0 {
		t.Fatalf("partial frame flushed early: %q", got)
	}
	got := f.feed([]byte(" rest\x1b[?2026l"))
	if len(got) != 1 || !bytes.Contains(got[0], []byte("partial rest")) {
		t.Fatalf("joined frame = %q", got)
	}
}

func TestFrameBufferFlushesOversizedUnterminatedFrame(t *testing.T) {
	var f frameBuffer
	big := make([]byte, maxFrameBytes+1)
	got := f.feed(append([]byte(frameOpenMarker), big...))
	if len(got) != 1 || f.active {
		t.Fatalf("oversized frame was not flushed: chunks=%d active=%t", len(got), f.active)
	}
}
