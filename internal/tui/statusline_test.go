package tui

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRequestTokenDeltaUsesProviderReportedSamples(t *testing.T) {
	tests := []struct {
		name                           string
		total, samples                 int64
		previousTotal, previousSamples int64
		want                           string
	}{
		{name: "new reported tokens", total: 353, samples: 2, previousTotal: 40, previousSamples: 1, want: "313"},
		{name: "missing counter", total: 0, samples: 1, previousSamples: 1, want: "—"},
		{name: "first response without usage", want: "—"},
		{name: "reported zero", total: 0, samples: 1, want: "0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := requestTokenDelta(tt.total, tt.samples, tt.previousTotal, tt.previousSamples); got != tt.want {
				t.Fatalf("requestTokenDelta() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRequestStatusRenderSequencePlacesStatusBelowResponse(t *testing.T) {
	sequence := requestStatusRenderSequence('k', "⠇  1.8  ↑ 2442  ↓ 1", false, false)
	if !strings.Contains(sequence, "\r\n\r\x1b[2K⠇  1.8  ↑ 2442  ↓ 1") {
		t.Fatalf("status sequence = %q, want a new row after response", sequence)
	}
	if !strings.HasSuffix(sequence, "\x1b[u") {
		t.Fatalf("streaming status sequence must restore the response cursor: %q", sequence)
	}
	if strings.Contains(sequence, "\x1b[1A") {
		t.Fatalf("status sequence must not move above the response: %q", sequence)
	}
}

func TestRequestStatusRenderSequenceReplacesBottomRowAsOutputGrows(t *testing.T) {
	sequence := requestStatusRenderSequence('x', "⠹  2.0", true, false)
	if !strings.HasPrefix(sequence, requestStatusEraseSequence('x')) {
		t.Fatalf("status update = %q, want old bottom row cleared first", sequence)
	}
	if !strings.HasSuffix(sequence, "\x1b[u") {
		t.Fatalf("status update must restore the response cursor: %q", sequence)
	}
}

func TestRequestStatusRenderSequenceUsesCurrentRowAfterHardNewline(t *testing.T) {
	sequence := requestStatusRenderSequence('\n', "⠼  3.1", false, false)
	if strings.Contains(sequence, "\r\n") {
		t.Fatalf("status after hard newline must use current row without adding a blank line: %q", sequence)
	}
	if !strings.Contains(sequence, "\r\x1b[2K⠼  3.1") {
		t.Fatalf("status sequence = %q, want status on current row", sequence)
	}
}

func TestRequestStatusRenderSequenceLeavesPromptRowAfterFinalStatus(t *testing.T) {
	sequence := requestStatusRenderSequence('\n', "⠇  1.8  ↑ 2442  ↓ 1", true, true)
	if !strings.HasSuffix(sequence, "\r\n") {
		t.Fatalf("final status sequence must leave cursor below status: %q", sequence)
	}
	if strings.HasSuffix(sequence, "\x1b[u") {
		t.Fatalf("final status sequence must not restore cursor above the status row: %q", sequence)
	}
}

func TestRequestStatusTextShowsElapsedSecondsAndAnimationFrame(t *testing.T) {
	ui := &UI{
		requestStarted:     time.Now().Add(-1600 * time.Millisecond),
		requestStatusFrame: 1,
	}
	got := ui.requestStatusText(false)
	if !strings.HasPrefix(got, "⠙  ") {
		t.Fatalf("status = %q, want the second Braille spinner frame", got)
	}
	if !strings.Contains(got, ".") || strings.Contains(got, "Thinking") ||
		got[len(got)-1] < '0' || got[len(got)-1] > '9' {
		t.Fatalf("status = %q, want a decimal elapsed-seconds value", got)
	}
}

func TestAnimateDoesNotRedrawRequestStatusWhileApprovalPending(t *testing.T) {
	readPipe, writePipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldStdout := os.Stdout
	os.Stdout = writePipe

	ui := &UI{
		working:             true,
		lineMode:            true,
		approval:            &approvalRequest{action: "shell", target: "make test"},
		requestStatusActive: true,
		requestStatusFrame:  7,
		requestStarted:      time.Now().Add(-2 * time.Second),
		termCols:            80,
	}
	ui.animate()

	if err := writePipe.Close(); err != nil {
		t.Fatal(err)
	}
	os.Stdout = oldStdout
	output, err := io.ReadAll(readPipe)
	_ = readPipe.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(output) != 0 {
		t.Fatalf("animate wrote %q while approval was pending; want no terminal redraw", output)
	}
	if ui.requestStatusFrame != 7 {
		t.Fatalf("request status frame advanced to %d while approval was pending", ui.requestStatusFrame)
	}
	if !ui.requestStatusActive {
		t.Fatal("request status was disabled instead of simply pausing its redraw")
	}
}

func TestSchedulerEscapeErasesCurrentOverlayBeforeClosing(t *testing.T) {
	ui := &UI{
		lineMode:        true,
		overlay:         &overlay{kind: "scheduler-home"},
		lineOverlayRows: 3,
	}
	ui.handleLineOverlay(context.Background(), "ESC")
	if ui.overlay != nil {
		t.Fatalf("scheduler home overlay should close, got %#v", ui.overlay)
	}
	if ui.lineOverlayRows != 0 {
		t.Fatalf("stale overlay row count = %d, want 0", ui.lineOverlayRows)
	}
}

func TestDisplayCellWidthCountsTerminalCells(t *testing.T) {
	if got := displayCellWidth("› nemotron-3-ultra-550b-a55b"); got != 28 {
		t.Fatalf("displayCellWidth() = %d, want 28", got)
	}
	if got := displayCellWidth("界"); got != 2 {
		t.Fatalf("wide rune cell width = %d, want 2", got)
	}
}
