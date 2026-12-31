package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AmrUser-48/agy-open/internal/agent"
	"github.com/AmrUser-48/agy-open/internal/config"
)

func newSteeringUI(t *testing.T) (*UI, *agent.Agent) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	cfg := config.Config{
		AgentRole:          "default",
		ModelProvider:      "openai-compatible",
		ModelBaseURL:       config.DefaultLocalModelBaseURL,
		Model:              "test-model",
		SessionCompression: "gzip",
		ApprovalMode:       "ask",
		MaxWorkers:         2,
	}
	a, err := agent.New(t.TempDir(), cfg)
	if err != nil {
		t.Fatalf("create test agent: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	u := &UI{agent: a, cfg: a.Config(), lines: make([]message, 0), termCols: 80, termRows: 24}
	return u, a
}

func TestSteeringQueuesInsteadOfSubmitting(t *testing.T) {
	u, agent := newSteeringUI(t)
	u.working = true
	u.input = []rune("stop after the tests pass")
	u.cursor = len(u.input)

	u.submitOnEnter(context.Background())

	if pending := agent.PendingUserMessages(false); len(pending) != 1 || pending[0] != "stop after the tests pass" {
		t.Fatalf("steering queue = %#v", pending)
	}
	if len(u.input) != 0 || u.cursor != 0 {
		t.Fatalf("steering left input %q (cursor %d)", string(u.input), u.cursor)
	}
}

func TestSteeringAllowsTypingWhileWorking(t *testing.T) {
	u, _ := newSteeringUI(t)
	u.working = true
	u.handleLineKey(context.Background(), "RUNE:h")
	u.handleLineKey(context.Background(), "RUNE:i")
	if string(u.input) != "hi" {
		t.Fatalf("input while working = %q", string(u.input))
	}
	// Backspace must also keep working.
	u.handleLineKey(context.Background(), "BACKSPACE")
	if string(u.input) != "h" {
		t.Fatalf("backspace while working = %q", string(u.input))
	}
}

func TestPendingSteeringMessagesBecomePromptsAfterRun(t *testing.T) {
	u, agent := newSteeringUI(t)
	agent.QueueUserMessage("follow-up one")
	agent.QueueUserMessage("follow-up two")
	u.working = false
	u.overlay = nil
	u.approval = nil

	// resubmitPendingSteering starts a run with the oldest message and
	// re-queues the rest for the run that follows.
	u.resubmitPendingSteering(context.Background())

	if !u.working {
		t.Fatal("resubmitted steering did not start a run")
	}
	pending := agent.PendingUserMessages(false)
	if len(pending) != 1 || pending[0] != "follow-up two" {
		t.Fatalf("requeued steering = %#v", pending)
	}
	if !strings.Contains(u.status, "Thinking") {
		t.Fatalf("status = %q", u.status)
	}
	if u.cancel == nil {
		t.Fatal("resubmitted run has no cancel function")
	}
	u.cancel()
	_ = os.Stdout
}
