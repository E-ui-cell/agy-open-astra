package tools

import (
	"strings"
	"testing"
)

func TestShellCommandEnvelopeFramesWithoutAddingOutputNewlines(t *testing.T) {
	for _, backend := range []string{"cmd", "powershell", "pwsh", "bash", "sh"} {
		input, err := shellCommandEnvelope(backend, "printf test", "MARKER")
		if err != nil {
			t.Fatalf("%s envelope: %v", backend, err)
		}
		if strings.Contains(input, "\nMARKER:") || strings.Contains(input, "\r\necho MARKER:") {
			t.Errorf("%s envelope inserts a newline before its output marker: %q", backend, input)
		}
	}
}

func TestParseShellMarkerPreservesUnterminatedOutput(t *testing.T) {
	prefix, code, ok := parseShellMarker("output-without-newline__AGY_END_test:7\r\n", "__AGY_END_test")
	if !ok || prefix != "output-without-newline" || code != 7 {
		t.Fatalf("parsed marker = (%q, %d, %v), want output prefix and exit 7", prefix, code, ok)
	}
}
