package tools

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// maxVideoReadBytes bounds the source video file size. Only extracted
	// frames, never the video bytes, enter the conversation payload. Typed
	// int64 so the bound also works on 32-bit builds.
	maxVideoReadBytes = int64(2 << 30)
	// defaultVideoFrames is the number of evenly spaced frames extracted
	// when the model does not specify a count.
	defaultVideoFrames = 3
	// maxVideoFrames bounds how many frames one call may attach.
	maxVideoFrames = 6
	// videoFrameWidth caps the width of extracted frames; the height
	// follows the aspect ratio. This keeps payloads small without
	// rendering text in the video unreadable.
	videoFrameWidth = 1280
	// videoFrameTimeout bounds each ffmpeg frame extraction.
	videoFrameTimeout = 40 * time.Second
	// videoProbeTimeout bounds the ffprobe duration lookup.
	videoProbeTimeout = 15 * time.Second
)

// ImageFrame is a single extracted video frame attached to the conversation.
type ImageFrame struct {
	Mime string
	Data []byte
}

// ReadVideo loads a video file (MP4, MOV, MKV, WebM, AVI, ...) by extracting
// evenly spaced, downscaled frames with ffmpeg and attaching them for visual
// inspection. The video bytes themselves never enter the conversation. The
// operation is read-only and permission-gated like read_graphics.
func (w *Workspace) ReadVideo(path string, frames int) Result {
	return w.ReadVideoContext(context.Background(), path, frames)
}

func (w *Workspace) ReadVideoContext(ctx context.Context, path string, frames int) Result {
	if ctx == nil {
		ctx = context.Background()
	}
	if !w.AuthorizeContext(ctx, "read_video", path, false) || ctx.Err() != nil {
		return Result{Output: "PERMISSION_DENIED: read_video", OK: false}
	}
	p, err := w.safe(path)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	info, err := os.Stat(p)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	if info.IsDir() {
		return Result{Output: "path is a directory, not a video file", OK: false}
	}
	if info.Size() > maxVideoReadBytes {
		return Result{Output: fmt.Sprintf("video exceeds %d byte limit (%d bytes)", maxVideoReadBytes, info.Size()), OK: false}
	}
	if format := sniffVideoFormat(p); format == "" {
		return Result{Output: "unsupported video format; supported containers: MP4, MOV, M4V, MKV, WebM, AVI, WMV, FLV, TS, MPEG, 3GP", OK: false}
	}
	if frames <= 0 {
		frames = defaultVideoFrames
	}
	if frames > maxVideoFrames {
		frames = maxVideoFrames
	}
	ffmpeg, ffprobe, err := videoToolchain()
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	duration, durationErr := videoDuration(ctx, ffprobe, p)
	offsets := videoFrameOffsets(duration, frames)

	extracted := make([]ImageFrame, 0, len(offsets))
	var failures []string
	for _, offset := range offsets {
		frame, err := extractVideoFrame(ctx, ffmpeg, p, offset)
		if err != nil {
			failures = append(failures, err.Error())
			continue
		}
		extracted = append(extracted, ImageFrame{Mime: "image/jpeg", Data: frame})
	}
	if len(extracted) == 0 {
		if len(failures) > 0 {
			return Result{Output: "could not extract frames from the video: " + failures[0], OK: false}
		}
		return Result{Output: "no frames extracted from the video", OK: false}
	}

	var summary strings.Builder
	fmt.Fprintf(&summary, "read %s (%s, %d bytes", rel(w.workspaceRoot(), p), videoFormatLabel(p), info.Size())
	if duration > 0 {
		summary.WriteString(", " + formatVideoDuration(duration))
	}
	if durationErr != nil {
		summary.WriteString(", duration unknown")
	}
	fmt.Fprintf(&summary, "); attached %d evenly spaced frame(s) at %s for visual inspection", len(extracted), formatVideoOffsets(offsets))
	if len(failures) > 0 {
		fmt.Fprintf(&summary, "; %d frame(s) failed to extract", len(failures))
	}
	return Result{Output: summary.String(), OK: true, Frames: extracted}
}

func videoFormatLabel(path string) string {
	format := strings.TrimPrefix(filepath.Ext(path), ".")
	if format == "" {
		format = sniffVideoFormat(path)
	}
	if format == "" {
		format = "unknown"
	}
	return strings.ToUpper(format)
}

// sniffVideoFormat detects common video containers by magic bytes, falling
// back to a plausible video extension. Empty string means unsupported.
func sniffVideoFormat(path string) string {
	data := make([]byte, 16)
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	n, _ := file.Read(data)
	_ = file.Close()
	data = data[:n]
	switch {
	case len(data) >= 12 && string(data[4:8]) == "ftyp":
		return "mp4"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "AVI ":
		return "avi"
	case len(data) >= 4 && binary.BigEndian.Uint32(data[:4]) == 0x1A45DFA3:
		return "mkv"
	case len(data) >= 5 && string(data[:5]) == "OggS\x00":
		return "ogg"
	}
	switch ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), ".")); ext {
	case "mp4", "m4v", "mov", "mkv", "webm", "avi", "wmv", "flv", "ts", "mpg", "mpeg", "3gp":
		// Return the normalized extension instead of always "mp4": callers use
		// it to choose a decoder and to describe the attachment.
		return ext
	default:
		return ""
	}
}

// videoToolchain resolves ffmpeg and ffprobe on PATH and explains the
// requirement when they are missing.
func videoToolchain() (ffmpeg, ffprobe string, err error) {
	ffmpeg, err = exec.LookPath("ffmpeg")
	if err != nil {
		return "", "", fmt.Errorf("reading videos requires ffmpeg on PATH; install an ffmpeg build compatible with your system (on Windows 7 use an ffmpeg 4.4.x era static build, for example from gyan.dev releases) and retry")
	}
	ffprobe, err = exec.LookPath("ffprobe")
	if err != nil {
		return "", "", fmt.Errorf("reading videos requires ffprobe on PATH; install it alongside ffmpeg (same archive) and retry")
	}
	return ffmpeg, ffprobe, nil
}

// videoDuration reads the container duration in seconds via ffprobe.
func videoDuration(ctx context.Context, ffprobe, path string) (float64, error) {
	probeCtx, cancel := context.WithTimeout(ctx, videoProbeTimeout)
	defer cancel()
	probeCmd := exec.CommandContext(probeCtx, ffprobe,
		"-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", path)
	hideCommandLine(probeCmd)
	out, err := probeCmd.Output()
	if err != nil {
		return 0, err
	}
	seconds, parseErr := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if parseErr != nil || seconds <= 0 {
		return 0, fmt.Errorf("no usable duration reported")
	}
	return seconds, nil
}

// videoFrameOffsets picks evenly spaced midpoints across the duration. When
// the duration is unknown (live recordings, raw streams), fixed early offsets
// are used instead of refusing the read.
func videoFrameOffsets(duration float64, frames int) []float64 {
	offsets := make([]float64, 0, frames)
	if duration > 0 {
		for i := 0; i < frames; i++ {
			offsets = append(offsets, duration*(float64(i)+0.5)/float64(frames))
		}
		return offsets
	}
	for i := 0; i < frames; i++ {
		offsets = append(offsets, float64(2+4*i))
	}
	return offsets
}

// extractVideoFrame seeks to offset and returns one downscaled JPEG frame.
func extractVideoFrame(ctx context.Context, ffmpeg, path string, offset float64) ([]byte, error) {
	frameCtx, cancel := context.WithTimeout(ctx, videoFrameTimeout)
	defer cancel()
	cmd := exec.CommandContext(frameCtx, ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-ss", strconv.FormatFloat(offset, 'f', 3, 64),
		"-i", path,
		"-frames:v", "1",
		"-vf", fmt.Sprintf("scale='min(%d,iw)':-2", videoFrameWidth),
		"-q:v", "4",
		"-f", "image2", "-")
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	hideCommandLine(cmd)
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return nil, fmt.Errorf("%s", message)
	}
	frame := stdout.Bytes()
	if len(frame) == 0 {
		return nil, fmt.Errorf("empty frame at offset %.1fs", offset)
	}
	return frame, nil
}

func formatVideoDuration(seconds float64) string {
	if seconds < 60 {
		return fmt.Sprintf("%.1fs", seconds)
	}
	minutes := int(seconds) / 60
	rest := seconds - float64(minutes*60)
	return fmt.Sprintf("%dm%04.1fs", minutes, rest)
}

func formatVideoOffsets(offsets []float64) string {
	parts := make([]string, 0, len(offsets))
	for _, offset := range offsets {
		parts = append(parts, fmt.Sprintf("%.1fs", offset))
	}
	return strings.Join(parts, ", ")
}
