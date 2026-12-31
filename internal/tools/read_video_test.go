package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVideoFormatLabelHandlesExtensionlessFiles(t *testing.T) {
	if got := videoFormatLabel("sample"); got != "UNKNOWN" {
		t.Fatalf("extensionless unknown format label = %q, want UNKNOWN", got)
	}
	if got := videoFormatLabel("sample.MKV"); got != "MKV" {
		t.Fatalf("format label = %q, want MKV", got)
	}
}

func TestSniffVideoFormat(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name  string
		data  []byte
		ext   string
		want  string
		empty bool
	}{
		{name: "mp4 magic", data: append([]byte{0, 0, 0, 24}, []byte("ftypisom")...), ext: ".mp4", want: "mp4"},
		{name: "avi magic", data: append([]byte("RIFF"), append(make([]byte, 4), []byte("AVI ")...)...), ext: ".avi", want: "avi"},
		{name: "matroska magic", data: []byte{0x1a, 0x45, 0xdf, 0xa3, 0x00, 0x01}, ext: ".mkv", want: "mkv"},
		{name: "unknown magic with mp4 extension", data: []byte("garbage-bytes"), ext: ".mp4", want: "mp4"},
		{name: "unknown magic with webm extension", data: []byte("other-bytes"), ext: ".WEBM", want: "webm"},
		{name: "unsupported", data: []byte("plain text file"), ext: ".txt", empty: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, "sample"+strings.ToLower(tc.ext))
			if err := os.WriteFile(path, tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			got := sniffVideoFormat(path)
			if tc.empty {
				if got != "" {
					t.Fatalf("sniffVideoFormat(%s) = %q, want empty", tc.ext, got)
				}
				return
			}
			if got == "" {
				t.Fatalf("sniffVideoFormat(%s) = empty, want %q", tc.ext, tc.want)
			}
		})
	}
}

func TestReadVideoRejectsUnsupportedFormatBeforeToolchain(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(path, []byte("this is not a video"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := New(dir, ModeReadOnly)
	result := w.ReadVideoContext(context.Background(), path, 0)
	if result.OK {
		t.Fatalf("text file must not be accepted as video: %#v", result)
	}
	if !strings.Contains(result.Output, "unsupported video format") {
		t.Fatalf("output = %q", result.Output)
	}
	if len(result.Frames) != 0 {
		t.Fatalf("frames attached for a non-video: %#v", result.Frames)
	}
}

func TestReadVideoMissingFile(t *testing.T) {
	w := New(t.TempDir(), ModeReadOnly)
	result := w.ReadVideoContext(context.Background(), filepath.Join(t.TempDir(), "missing.mp4"), 0)
	if result.OK || result.Output == "" {
		t.Fatalf("missing file must fail: %#v", result)
	}
}

func TestVideoFrameOffsets(t *testing.T) {
	offsets := videoFrameOffsets(12, 3)
	if len(offsets) != 3 {
		t.Fatalf("offsets = %#v", offsets)
	}
	for _, offset := range offsets {
		if offset <= 0 || offset >= 12 {
			t.Fatalf("offset %.2f outside (0, duration)", offset)
		}
	}
	fallback := videoFrameOffsets(0, 3)
	if len(fallback) != 3 || fallback[0] <= 0 || fallback[2] <= fallback[1] {
		t.Fatalf("fallback offsets = %#v", fallback)
	}
}

// TestReadVideoExtractsRealFrames runs a real ffmpeg pass over a tiny
// generated clip. It skips on machines without ffmpeg/ffprobe (for example
// CI runners), where only the rejection tests above apply.
func TestReadVideoExtractsRealFrames(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not on PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe is not on PATH")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "clip.mp4")
	// One second of the built-in test source, tiny resolution.
	generate := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=1:size=128x96:rate=10",
		"-pix_fmt", "yuv420p", path)
	if out, err := generate.CombinedOutput(); err != nil {
		t.Skipf("could not generate a test clip: %v: %s", err, out)
	}

	w := New(dir, ModeReadOnly)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	result := w.ReadVideoContext(ctx, path, 2)
	if !result.OK {
		t.Fatalf("read video failed: %s", result.Output)
	}
	if len(result.Frames) != 2 {
		t.Fatalf("frames = %d, want 2 (output: %s)", len(result.Frames), result.Output)
	}
	for i, frame := range result.Frames {
		if frame.Mime != "image/jpeg" {
			t.Fatalf("frame %d mime = %q", i, frame.Mime)
		}
		if len(frame.Data) == 0 || string(frame.Data[:2]) != "\xff\xd8" {
			t.Fatalf("frame %d is not a JPEG (%d bytes)", i, len(frame.Data))
		}
	}
	if !strings.Contains(result.Output, "attached 2 evenly spaced frame(s)") {
		t.Fatalf("summary = %q", result.Output)
	}
}
