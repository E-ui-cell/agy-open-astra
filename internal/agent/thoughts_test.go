package agent

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AmrUser-48/agy-open/internal/config"
	"github.com/AmrUser-48/agy-open/internal/gemini"
	"github.com/AmrUser-48/agy-open/internal/tools"
)

func TestSplitThoughtPartsKeepsThoughtsOutOfConversation(t *testing.T) {
	call := &gemini.FunctionCall{ID: "call-1", Name: "shell", Args: map[string]any{"command": "pwd"}}
	input := gemini.Content{Role: "model", Parts: []gemini.Part{
		{Text: "internal summary", Thought: true},
		{Text: "answer"},
		{Text: "thought and call", Thought: true, FunctionCall: call},
	}}
	filtered, thoughts := splitThoughtParts(input)
	if len(thoughts) != 2 || thoughts[0].Text != "internal summary" {
		t.Fatalf("thought summaries = %#v", thoughts)
	}
	if len(filtered.Parts) != 2 || filtered.Parts[0].Text != "answer" {
		t.Fatalf("conversation parts = %#v", filtered.Parts)
	}
	if filtered.Parts[1].FunctionCall == nil || filtered.Parts[1].Text != "" || filtered.Parts[1].Thought {
		t.Fatalf("thought-bearing tool call was not preserved cleanly: %#v", filtered.Parts[1])
	}
}

func TestSetShowThoughtsPersistsIndependently(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	a := &Agent{cfg: config.Config{Effort: "high", ShowThoughts: false}}
	if err := a.SetShowThoughts(true); err != nil {
		t.Fatal(err)
	}
	stored, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !stored.ShowThoughts || stored.Effort != "high" {
		t.Fatalf("stored config = %#v; thought output should be on while effort stays high", stored)
	}
	if err := a.SetShowThoughts(false); err != nil {
		t.Fatal(err)
	}
	stored, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if stored.ShowThoughts || stored.Effort != "high" {
		t.Fatalf("stored config after off = %#v; effort should remain high", stored)
	}
}

type thoughtStreamingStub struct {
	scriptedAgentModel
}

// GenerateStream mirrors the openaicompat/Gemini adapters: reasoning deltas
// go through the context thought sink, the answer through onText, and the
// final content still carries the thought part.
func (m *thoughtStreamingStub) GenerateStream(ctx context.Context, request gemini.Request, onText func(string)) (gemini.Content, error) {
	gemini.EmitThought(ctx, "alpha ")
	gemini.EmitThought(ctx, "beta")
	if onText != nil {
		onText("answer body")
	}
	return gemini.Content{Role: "model", Parts: []gemini.Part{
		{Text: "alpha beta", Thought: true},
		{Text: "answer body"},
	}}, nil
}

func TestStreamedThoughtsAreNotReEmittedAsFullBlocks(t *testing.T) {
	base := &scriptedAgentModel{}
	a := newScriptedAgent(t, tools.ModeReadOnly, base)
	a.model = &thoughtStreamingStub{scriptedAgentModel: *base}
	a.cfg.ModelProvider = "nvidia"
	a.cfg.VerboseNVIDIA = true
	var events []Event
	a.SetEventSink(func(event Event) { events = append(events, event) })
	var streamed []string
	a.SetTextSink(func(text string) { streamed = append(streamed, text) })

	if err := a.RunContext(context.Background(), "hello", io.Discard); err != nil {
		t.Fatalf("RunContext: %v", err)
	}
	var thoughts []string
	for _, event := range events {
		if event.Kind == "thought" {
			thoughts = append(thoughts, event.Output)
		}
	}
	if len(thoughts) != 2 || thoughts[0] != "alpha " || thoughts[1] != "beta" {
		t.Fatalf("thought events = %#v; exactly the two streamed deltas should be emitted, never the accumulated re-emit", thoughts)
	}
	joined := strings.Join(streamed, "")
	if strings.Contains(joined, "alpha") {
		t.Fatalf("answer stream contaminated with thought text: %q", joined)
	}
	if !strings.Contains(joined, "answer body") {
		t.Fatalf("answer stream missing the model answer: %q", joined)
	}
	if a.LastResponse() != "answer body" {
		t.Fatalf("persisted answer = %q; thought text must stay out of it", a.LastResponse())
	}
}
