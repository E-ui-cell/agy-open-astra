package tui

import (
	"context"
	"strings"
)

// steerCurrentInput queues the current input as a steering message for the
// running task (Cline-style follow-up). The message is delivered to the
// active run before its next model call; if the run has already finished by
// then, the done handler resubmits it as a fresh prompt.
func (u *UI) steerCurrentInput() {
	text := strings.TrimSpace(string(u.input))
	if text == "" {
		return
	}
	u.input = nil
	u.cursor = 0
	u.completionActive = false
	u.history.add(text)
	u.agent.QueueUserMessage(text)
	u.notifyMessage("info", "Message queued · it steers the running task at the next step (Ctrl+C still cancels)")
	if u.lineMode {
		u.clearPrompt()
		if !u.working {
			u.printPrompt()
		} else {
			u.printSpinner()
		}
	} else {
		u.render()
	}
}

// resubmitPendingSteering runs after a run completes: any messages queued
// too late to be delivered mid-run become normal prompts, oldest first.
func (u *UI) resubmitPendingSteering(ctx context.Context) {
	pending := u.agent.PendingUserMessages(true)
	if len(pending) == 0 || u.working || u.overlay != nil || u.approval != nil {
		return
	}
	first := pending[0]
	rest := pending[1:]
	for _, message := range rest {
		u.agent.QueueUserMessage(message)
	}
	u.startAgent(ctx, first)
}
