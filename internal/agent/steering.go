package agent

import (
	"context"
	"strings"
	"time"

	"github.com/AmrUser-48/agy-open/internal/gemini"
	"github.com/AmrUser-48/agy-open/internal/session"
)

// Steering lets the user send additional instructions while a run is
// active, like Cline's follow-up messages. Queued messages are injected as
// ordinary user turns at the next model-call boundary of the running task,
// so the model can change course mid-task instead of only afterwards.

// QueueUserMessage queues a follow-up user message for the active run. The
// message is delivered before the next model call of the current run; if
// the run has already finished, the TUI resubmits it as a new prompt.
// Queued steering text is plain user text: slash commands are not routed.
func (a *Agent) QueueUserMessage(text string) int {
	text = trimSteeringText(text)
	if text == "" {
		return a.pendingUserMessageCount()
	}
	a.steerMu.Lock()
	a.steerQueue = append(a.steerQueue, text)
	count := len(a.steerQueue)
	a.steerMu.Unlock()
	return count
}

// PendingUserMessages returns messages still queued for delivery. The
// caller may pass clear=true to take ownership of the queue.
func (a *Agent) PendingUserMessages(clear bool) []string {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	pending := append([]string(nil), a.steerQueue...)
	if clear {
		a.steerQueue = nil
	}
	return pending
}

func (a *Agent) pendingUserMessageCount() int {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	return len(a.steerQueue)
}

func trimSteeringText(text string) string {
	const maxSteeringRunes = 65536
	// Windows clipboard and console input commonly produce CRLF. Normalize
	// those pairs before rejecting other control characters.
	text = strings.ReplaceAll(text, "\r\n", "\n")
	runes := []rune(text)
	if len(runes) > maxSteeringRunes {
		runes = runes[:maxSteeringRunes]
	}
	text = string(runes)
	for _, r := range text {
		if r == '\n' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return ""
		}
	}
	return trimSpaceNoTabs(text)
}

func trimSpaceNoTabs(text string) string {
	start := 0
	for start < len(text) && (text[start] == ' ' || text[start] == '\n') {
		start++
	}
	end := len(text)
	for end > start && (text[end-1] == ' ' || text[end-1] == '\n') {
		end--
	}
	return text[start:end]
}

// drainSteeredMessagesForRun delivers queued user messages into the active
// conversation before the next model call. It returns an error only when the
// run context is cancelled.
func (a *Agent) drainSteeredMessagesForRun(ctx context.Context, runGeneration uint64) error {
	a.steerMu.Lock()
	messages := a.steerQueue
	a.steerQueue = nil
	a.steerMu.Unlock()
	for _, message := range messages {
		if !a.appendActiveContextForRun(runGeneration, gemini.Content{
			Role:  "user",
			Parts: []gemini.Part{{Text: message}},
		}) {
			return context.Canceled
		}
		if err := a.persistActivityForRun(runGeneration, session.Message{Role: "user", Content: message}); err != nil {
			return err
		}
		a.notifyForContext(ctx, Event{
			Kind:   "steered",
			Output: message,
			At:     time.Now(),
		})
	}
	return nil
}
