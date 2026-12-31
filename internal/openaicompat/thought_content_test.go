package openaicompat

import (
	"context"
	"strings"
	"testing"
)

// Reasoning tags can be split across arbitrary SSE chunk boundaries.
func TestThinkContentSplitterHandlesSplitTags(t *testing.T) {
	var s thinkContentSplitter
	var answer, thought strings.Builder
	for _, delta := range []string{"before <thi", "nk>plan", "ning</thi", "nk>after"} {
		a, th := s.Split(delta)
		answer.WriteString(a)
		thought.WriteString(th)
	}
	a, th := s.Finish()
	answer.WriteString(a)
	thought.WriteString(th)
	if thought.String() != "planning" {
		t.Fatalf("thought = %q, want %q", thought.String(), "planning")
	}
	if answer.String() != "before after" {
		t.Fatalf("answer = %q, want %q", answer.String(), "before after")
	}
}

func TestThinkContentSplitterDropsThoughtsWhenDisabled(t *testing.T) {
	var s thinkContentSplitter
	answer, thought := s.Split("<think>hidden</think>visible")
	if thought != "hidden" || answer != "visible" {
		t.Fatalf("answer=%q thought=%q", answer, thought)
	}
	if _, tail := s.Finish(); tail != "" {
		t.Fatalf("tail thought = %q, want empty", tail)
	}
}

// A complete content stream with embedded reasoning must produce a thought part
// only when the visibility preference is on, and must never leak the tags.
func TestReadStreamSplitsEmbeddedThinkBlocks(t *testing.T) {
	stream := "data: {\"choices\":[{\"delta\":{\"content\":\"<think>internal plan</think>\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"final answer\"},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: [DONE]\n\n"
	client := &Client{Provider: "openrouter", Model: "deepseek/deepseek-chat"}
	for _, enabled := range []bool{false, true} {
		var streamed strings.Builder
		content, err := client.readStream(context.Background(), strings.NewReader(stream), func(value string) {
			streamed.WriteString(value)
		}, enabled)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(streamed.String(), "<think>") || strings.Contains(streamed.String(), "</think>") {
			t.Fatalf("enabled=%t leaked think tags: %q", enabled, streamed.String())
		}
		if !enabled {
			if len(content.Parts) != 1 || content.Parts[0].Text != "final answer" {
				t.Fatalf("enabled=%t parts = %#v, want answer only", enabled, content.Parts)
			}
			continue
		}
		if len(content.Parts) != 2 || !content.Parts[0].Thought || content.Parts[0].Text != "internal plan" {
			t.Fatalf("enabled=%t parts = %#v, want thought then answer", enabled, content.Parts)
		}
	}
}

// OpenRouter returns reasoning as reasoning_details entries rather than a
// top-level reasoning string.
func TestDecodeCompletionReadsReasoningDetails(t *testing.T) {
	raw := []byte(`{"choices":[{"message":{"reasoning_details":[{"type":"reasoning.text","text":"internal plan"}],"content":"final answer"}}]}`)
	hidden, err := decodeCompletion(raw, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(hidden.Parts) != 1 || hidden.Parts[0].Text != "final answer" {
		t.Fatalf("hidden parts = %#v", hidden.Parts)
	}
	visible, err := decodeCompletion(raw, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(visible.Parts) != 2 || !visible.Parts[0].Thought || visible.Parts[0].Text != "internal plan" {
		t.Fatalf("visible parts = %#v", visible.Parts)
	}
}

func TestSplitThinkBlocksOneShot(t *testing.T) {
	answer, thought := splitThinkBlocks("a<think>b</think>c")
	if answer != "ac" || thought != "b" {
		t.Fatalf("answer=%q thought=%q", answer, thought)
	}
}
