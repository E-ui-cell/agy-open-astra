### 1. Audit of Prompts & Built-In Skills (Windows / Multi-Shell Compatibility)

Every file under `internal/agent/prompts/` and `internal/skills/builtin/` was inspected:

| File | Shell / OS-specific lines | Status |
|---|---|---|
| `internal/agent/prompts/default.md` | None (lines 1–9) | Clean; OS- and shell-agnostic. |
| `internal/skills/builtin/code-review/SKILL.md` | None (lines 1–11) | Clean; shell-agnostic. |
| `internal/skills/builtin/debugging/SKILL.md` | None (lines 1–11) | Clean; shell-agnostic. |
| `internal/skills/builtin/go-testing/SKILL.md` | Line 10: ``- Run the focused package tests first, then go test ./... when practical.`` | Safe: `go test ./...` runs identically in `cmd`, Git Bash, PowerShell 5.1, and `pwsh` 7 (no quoting, chaining, or glob expansion issues). No patch needed. |
| `internal/skills/builtin/tui-ux/SKILL.md` | None (lines 1–12) | Clean; shell-agnostic. |
| `internal/agent/prompts/t800.md` | **Line 5**: `**Primary Function:** Linux system automation, technical execution, computational efficiency, and mission completion.`<br>**Line 19**: `   - Prioritize Linux administration, kernel compilation, package management, system optimization, networking, automation, and software development.`<br>**Line 32**: ``   - Use persistence utilities such as `nohup`, `tmux`, or `screen` when processes must survive SSH or network disconnection.`` | **Broken on Windows** (patched in Finding 5 below). Also keep line 3 (`Cyberdyne Systems Series 800`) intact — asserted by `internal/agent/system_prompts_test.go` and `internal/tui/completion_test.go`. |

Note: `internal/agent/system_prompts.go` seeds `t800.md` with `os.O_EXCL`, so existing users keep their previously copied `~/.config/agy-open/sys-prompt/t800.md` until replaced or removed.

---

### 2. Ranked Findings & Ready-to-Apply Patches

---

#### Finding 1 — [CRITICAL] `POST /plain` panics (send on closed channel) after any `/api/chat` call, and `/api/chat` silently drops events

- **Location**: `internal/server/server.go:2923-3007` (inside `Start`, `/api/chat` handler; exact sink installation at lines ~2933–2977 and goroutine at lines ~2983–2991).
- **Problem**:
  1. `/api/chat` installs closures capturing its local `eventChan` via `a.SetTextSink` and `a.SetEventSink` and closes `eventChan` on goroutine exit (`defer close(eventChan)`), but **never resets the sinks to `nil`**. A subsequent `POST /plain` calls `a.RunPrompt(ctx, prompt, &response)` on the same `*agent.Agent`, invoking the stale callback and sending on the closed `eventChan` → process crash.
  2. `sendEvent` uses a non-blocking `default:` drop when the 100-item buffer fills, silently losing `text`, `tool_end`, `worker_end`, and even terminal `error` / `quotaExhausted` events.
  3. On `!ok` from `eventChan`, returning without `<-runDone` allows `chatMu.Unlock()` before the goroutine finishes its final `defer`s.
  4. `POST /api/chat` does not cap `r.Body`, does not reject whitespace-only prompts, and discards `buf` output from `/teamwork-recover` (which writes only to `out`, not `textSink`).
  5. Note: `StreamEvent` thought forwarding and warnings/steering are added in Finding 4 in the same `SetEventSink` block; apply Findings 1 and 4 together cleanly.
- **Patch (`internal/server/server.go`)**:

Before:
```go
		var req ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Prompt == "" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "Invalid request payload"})
			return
		}

		chatMu.Lock()
		defer chatMu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")

		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
			return
		}

		eventChan := make(chan StreamEvent, 100)
		commandCache := &streamCommandCache{}

		sendEvent := func(ev StreamEvent) {
			select {
			case eventChan <- ev:
			default:
			}
		}

		a.SetTextSink(func(chunk string) {
			sendEvent(StreamEvent{Text: chunk})
		})

		a.SetEventSink(func(ev agent.Event) {
			if taskScheduler != nil && ev.Kind == "tool_end" && ev.Tool == "shell" && ev.HasExitCode {
				process := scheduler.ProcessName(ev.Command)
				payload := fmt.Sprintf("process=%s exit_code=%d command=%s", process, ev.ExitCode, ev.Command)
				taskScheduler.NotifyProcessExit(process, ev.ExitCode)
				taskScheduler.PublishEvent("process.exit", payload)
				taskScheduler.PublishEvent("shell.exit", payload)
			}
			switch ev.Kind {
			case "tool_start", "tool_end":
				sendEvent(StreamEvent{
					ToolPhase: ev.Kind,
					CallID: ev.CallID,
					Tool: ev.Tool,
					Target: ev.Target,
					Command: commandCache.resolve(ev.Kind, ev.WorkerID, ev.CallID, ev.Tool, ev.Command, ev.Target),
					Output: ev.Output,
					OK: ev.OK,
					DurationMS: ev.Duration.Milliseconds(),
					WorkerID: ev.WorkerID,
					WorkerRole: ev.WorkerRole,
				})
			case "worker_start", "worker_end":
				sendEvent(StreamEvent{
					WorkerPhase: ev.Kind,
					WorkerID: ev.WorkerID,
					WorkerRole: ev.WorkerRole,
					WorkerTask: ev.WorkerTask,
					WorkerStatus: ev.WorkerStatus,
					Output: ev.Output,
					OK: ev.OK,
					DurationMS: ev.Duration.Milliseconds(),
				})
			case "team_phase":
				sendEvent(StreamEvent{
					WorkerPhase: "team_phase",
					WorkerTask: ev.WorkerTask,
					WorkerStatus: ev.WorkerStatus,
				})
			}
		})

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
        defer cancel()
        clearApprovalContext := setApprovalContext(ctx)
        defer clearApprovalContext()
        runDone := make(chan struct{})
        go func() {
            defer close(runDone)
            defer close(eventChan)
            var buf bytes.Buffer
            err := a.RunPrompt(ctx, req.Prompt, &buf)
            if err != nil && r.Context().Err() == nil {
                sendEvent(modelStreamError(err))
            }
        }()
        for {
            select {
            case <-r.Context().Done():
                cancel()
                // Keep chatMu locked until the context-aware run has fully stopped.
                <-runDone
                return
			case ev, ok := <-eventChan:
				if !ok {
					return
				}
				b, _ := json.Marshal(ev)
				_, _ = fmt.Fprintf(w, "data: %s\n\n", string(b))
				flusher.Flush()
			}
		}
```

After (includes Finding 4 server-side forwarding for `thought`, `steered`, `stream_warning`, `stream_retry`, `mcp_status`, `history_error`):
```go
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Prompt) == "" {
			writeAPIError(w, errors.New("Invalid request payload"))
			return
		}

		chatMu.Lock()
		defer chatMu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")

		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
			return
		}

		eventChan := make(chan StreamEvent, 100)
		commandCache := &streamCommandCache{}

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
		defer cancel()
		clearApprovalContext := setApprovalContext(ctx)
		defer clearApprovalContext()

		sendEvent := func(ev StreamEvent) {
			select {
			case eventChan <- ev:
			case <-ctx.Done():
			}
		}

		a.SetTextSink(func(chunk string) {
			sendEvent(StreamEvent{Text: chunk})
		})

		a.SetEventSink(func(ev agent.Event) {
			if taskScheduler != nil && ev.Kind == "tool_end" && ev.Tool == "shell" && ev.HasExitCode {
				process := scheduler.ProcessName(ev.Command)
				payload := fmt.Sprintf("process=%s exit_code=%d command=%s", process, ev.ExitCode, ev.Command)
				taskScheduler.NotifyProcessExit(process, ev.ExitCode)
				taskScheduler.PublishEvent("process.exit", payload)
				taskScheduler.PublishEvent("shell.exit", payload)
			}
			switch ev.Kind {
			case "tool_start", "tool_end":
				sendEvent(StreamEvent{
					ToolPhase:  ev.Kind,
					CallID:     ev.CallID,
					Tool:       ev.Tool,
					Target:     ev.Target,
					Command:    commandCache.resolve(ev.Kind, ev.WorkerID, ev.CallID, ev.Tool, ev.Command, ev.Target),
					Output:     ev.Output,
					OK:         ev.OK,
					DurationMS: ev.Duration.Milliseconds(),
					WorkerID:   ev.WorkerID,
					WorkerRole: ev.WorkerRole,
				})
			case "worker_start", "worker_end":
				sendEvent(StreamEvent{
					WorkerPhase:  ev.Kind,
					WorkerID:     ev.WorkerID,
					WorkerRole:   ev.WorkerRole,
					WorkerTask:   ev.WorkerTask,
					WorkerStatus: ev.WorkerStatus,
					Output:       ev.Output,
					OK:           ev.OK,
					DurationMS:   ev.Duration.Milliseconds(),
				})
			case "team_phase":
				sendEvent(StreamEvent{
					WorkerPhase:  "team_phase",
					WorkerTask:   ev.WorkerTask,
					WorkerStatus: ev.WorkerStatus,
				})
			case "thought":
				text := ev.Output
				// Non-streaming thought parts carry a CallID; streaming deltas do not.
				if ev.CallID != "" && text != "" {
					text += "\n"
				}
				sendEvent(StreamEvent{Thought: text})
			case "steered":
				sendEvent(StreamEvent{Text: "\n\n> [steered] " + ev.Output + "\n\n"})
			case "stream_warning", "stream_retry", "mcp_status", "history_error":
				if strings.TrimSpace(ev.Output) != "" {
					sendEvent(StreamEvent{Text: "\n[" + ev.Kind + "] " + ev.Output + "\n"})
				}
			}
		})

		runDone := make(chan struct{})
		go func() {
			defer close(runDone)
			defer close(eventChan)
			// LIFO: clear sinks BEFORE eventChan closes so later /plain calls never panic.
			defer a.SetEventSink(nil)
			defer a.SetTextSink(nil)
			var buf bytes.Buffer
			err := a.RunPrompt(ctx, req.Prompt, &buf)
			if buf.Len() > 0 && strings.HasPrefix(strings.TrimSpace(req.Prompt), "/teamwork-recover") {
				sendEvent(StreamEvent{Text: buf.String()})
			}
			if err != nil && r.Context().Err() == nil {
				sendEvent(modelStreamError(err))
			}
		}()
		for {
			select {
			case <-r.Context().Done():
				cancel()
				// Keep chatMu locked until the context-aware run has fully stopped.
				<-runDone
				return
			case ev, ok := <-eventChan:
				if !ok {
					<-runDone
					return
				}
				b, _ := json.Marshal(ev)
				_, _ = fmt.Fprintf(w, "data: %s\n\n", string(b))
				flusher.Flush()
			}
		}
```
- **Verify**: `go build ./... && go test -race ./internal/server/...`

---

#### Finding 2 — [CRITICAL] Data races and Windows open-file delete failure on `/api/sessions/*`

- **Location**: `internal/server/server.go:2558-2639` (`/api/sessions/resume`, `/api/sessions/new`, `/api/sessions/delete`).
- **Problem**:
  1. None of `/api/sessions/resume`, `/api/sessions/new`, `/api/sessions/delete` acquire `chatMu`, so clicking them while `/api/chat` or `POST /plain` runs races on `a.model`, `a.history`, `a.chatMessages`, and `a.messages`.
  2. `/api/sessions/delete` calls `_ = os.Remove(entry.Path)` **before** `a.NewSession()` closes the open file handle. On Windows NTFS, deleting an open file fails with sharing violation and the error is discarded.
  3. All three endpoints return HTTP `200` on error payloads.
  4. None cap `r.Body`.
- **Patch (`internal/server/server.go`)** — note `TryLock` is Go 1.18+ (Windows 7 / Go 1.20 safe):

Before:
```go
	mux.HandleFunc("/api/sessions/resume", wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "Invalid request payload"})
			return
		}
		if err := a.ResumeSession(req.ID); err != nil {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		entry, _, _ := session.Find(req.ID)
		msgs, _ := session.LoadRecent(entry.Path, 200)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "ok",
			"sessionId": a.SessionID(),
			"messages":  msgs,
		})
	}))

	mux.HandleFunc("/api/sessions/new", wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := a.NewSession(); err != nil {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "ok",
			"sessionId": a.SessionID(),
			"messages":  []any{},
		})
	}))

	mux.HandleFunc("/api/sessions/delete", wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "Invalid request payload"})
			return
		}
		entry, found, err := session.Find(req.ID)
		if err != nil || !found {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "Session not found"})
			return
		}
		_ = os.Remove(entry.Path)
		var activeID string
		if a.SessionID() == req.ID {
			_ = a.NewSession()
			activeID = a.SessionID()
		} else {
			activeID = a.SessionID()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "ok",
			"sessionId": activeID,
		})
	}))
```

After (also adds `POST /api/sessions/rewind` using existing `a.Rewind()` from `internal/agent/agent.go`):
```go
	writeConflict := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "An agent run is active; stop it first"})
	}

	mux.HandleFunc("/api/sessions/resume", wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		var req struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" {
			writeAPIError(w, errors.New("Invalid request payload"))
			return
		}
		if !chatMu.TryLock() {
			writeConflict(w)
			return
		}
		defer chatMu.Unlock()
		if err := a.ResumeSession(req.ID); err != nil {
			writeAPIError(w, err)
			return
		}
		entry, _, _ := session.Find(req.ID)
		msgs, _ := session.LoadRecent(entry.Path, 200)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "ok",
			"sessionId": a.SessionID(),
			"messages":  msgs,
		})
	}))

	mux.HandleFunc("/api/sessions/new", wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !chatMu.TryLock() {
			writeConflict(w)
			return
		}
		defer chatMu.Unlock()
		if err := a.NewSession(); err != nil {
			writeAPIError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "ok",
			"sessionId": a.SessionID(),
			"messages":  []any{},
		})
	}))

	mux.HandleFunc("/api/sessions/rewind", wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !chatMu.TryLock() {
			writeConflict(w)
			return
		}
		defer chatMu.Unlock()
		if err := a.Rewind(); err != nil {
			writeAPIError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	}))

	mux.HandleFunc("/api/sessions/delete", wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		var req struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" {
			writeAPIError(w, errors.New("Invalid request payload"))
			return
		}
		if !chatMu.TryLock() {
			writeConflict(w)
			return
		}
		defer chatMu.Unlock()
		entry, found, err := session.Find(req.ID)
		if err != nil || !found {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "Session not found"})
			return
		}
		if a.SessionID() == req.ID {
			// Close the active handle before removing (required on Windows NTFS).
			if err := a.NewSession(); err != nil {
				writeAPIError(w, err)
				return
			}
		}
		if err := os.Remove(entry.Path); err != nil && !os.IsNotExist(err) {
			writeAPIError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "ok",
			"sessionId": a.SessionID(),
		})
	}))
```
- **Verify**: `go build ./... && GOOS=windows GOARCH=amd64 go build ./... && go test ./internal/server/...`

---

#### Finding 3 — [HIGH] Approval handler clears `pendingApproval` before validation, uses dead `"auto"` check, and omits `SetConfirmContext`

- **Location**: `internal/server/server.go:2381-2405` (`Start` / `a.SetConfirm`) and `internal/server/server.go:2834-2899` (`/api/approval/respond`).
- **Problem**:
  1. `a.ApprovalMode()` returns `tools.ModeAuto` (`"unrestricted"`, `internal/tools/tools.go:205`), never `"auto"`. Also `tools.RequiresLifecycleApproval(target)` is checked even when `action != "shell"`.
  2. `server.go` registers only `a.SetConfirm`, not `a.SetConfirmContext` (`internal/agent/agent.go`), so canceled approvals are still persisted as `"denied"`. Keep `a.SetConfirm` too because teamwork workers call `a.tools.Confirm` directly (`internal/agent/teamwork.go`).
  3. `/api/approval/respond` sets `pendingApproval = nil` **before** checking `req.Decision`. Clicking `"3. Always allow prefix"` on a mutating command returns HTTP 400 **and** immediately sends `tools.ApprovalDeny`, killing the tool call instead of leaving the prompt open for `1. Run once` or `4. Deny`. An empty payload also silently denies instead of returning 400.
- **Patch (`internal/server/server.go` — `SetConfirm` / `SetConfirmContext`)**:

Before:
```go
	a.SetConfirm(func(action, target string) tools.ApprovalDecision {
		if a.ApprovalMode() == "auto" && !tools.RequiresLifecycleApproval(target) {
			return tools.ApprovalOnce
		}
		reply := make(chan tools.ApprovalDecision, 1)
		mu.Lock()
		approvalCtx := activeApprovalContext
		pendingApproval = &struct {
			Action string
			Target string
			Reply  chan tools.ApprovalDecision
		}{Action: action, Target: target, Reply: reply}
		mu.Unlock()
		if approvalCtx == nil {
			approvalCtx = context.Background()
		}

		decision := waitForApproval(approvalCtx, reply, 10*time.Minute)
		mu.Lock()
		if pendingApproval != nil && pendingApproval.Reply == reply {
			pendingApproval = nil
		}
		mu.Unlock()
		return decision
	})
```

After:
```go
	promptApproval := func(ctx context.Context, action, target string) tools.ApprovalDecision {
		isLifecycle := action == "shell" && tools.RequiresLifecycleApproval(target)
		if a.ApprovalMode() == tools.ModeAuto && !isLifecycle {
			return tools.ApprovalOnce
		}
		reply := make(chan tools.ApprovalDecision, 1)
		mu.Lock()
		approvalCtx := ctx
		if approvalCtx == nil {
			approvalCtx = activeApprovalContext
		}
		if approvalCtx == nil {
			approvalCtx = context.Background()
		}
		pendingApproval = &struct {
			Action string
			Target string
			Reply  chan tools.ApprovalDecision
		}{Action: action, Target: target, Reply: reply}
		mu.Unlock()

		decision := waitForApproval(approvalCtx, reply, 10*time.Minute)
		mu.Lock()
		if pendingApproval != nil && pendingApproval.Reply == reply {
			pendingApproval = nil
		}
		mu.Unlock()
		return decision
	}
	a.SetConfirm(func(action, target string) tools.ApprovalDecision {
		return promptApproval(nil, action, target)
	})
	a.SetConfirmContext(promptApproval)
```

- **Patch (`internal/server/server.go` — `/api/approval/respond`)**:

Before:
```go
		mu.Lock()
		pending := pendingApproval
		pendingApproval = nil
		mu.Unlock()

		decision := tools.ApprovalDeny
		var approvalError string
		if pending != nil {
			if req.AllowResponse {
				a.AllowCurrentResponse()
				decision = tools.ApprovalOnce
			} else if req.DenyResponse {
				a.DenyCurrentResponse()
				decision = tools.ApprovalDeny
			} else {
				switch req.Decision {
			case "once":
				decision = tools.ApprovalOnce
			case "session":
				if pending.Action != "shell" || tools.RequiresShellMutationApproval(pending.Target) {
					approvalError = "Mutations require one-time approval; reusable approval is limited to read-only shell commands"
				} else {
					decision = tools.ApprovalForSession
				}
			case "persistent":
				prefix := tools.CommandPrefix(pending.Target)
				if pending.Action != "shell" || prefix == "" || tools.RequiresShellMutationApproval(pending.Target) {
					approvalError = "Persistent prefixes are limited to read-only shell commands"
				} else if err := a.AddApprovalRule(pending.Action, prefix); err != nil {
					approvalError = err.Error()
				} else {
					decision = tools.ApprovalPersistent
				}
			case "deny":
				decision = tools.ApprovalDeny
				default:
					if req.Approved != nil {
						decision = webApprovalDecision(*req.Approved)
					}
				}
			}
			select {
			case pending.Reply <- decision:
			default:
			}
		}
```

After (also wrap `r.Body = http.MaxBytesReader(w, r.Body, 64<<10)` right before decoding `req`):
```go
		mu.Lock()
		pending := pendingApproval
		mu.Unlock()

		decision := tools.ApprovalDeny
		var approvalError string
		if pending != nil {
			if req.AllowResponse {
				a.AllowCurrentResponse()
				decision = tools.ApprovalOnce
			} else if req.DenyResponse {
				a.DenyCurrentResponse()
				decision = tools.ApprovalDeny
			} else {
				switch req.Decision {
				case "once":
					decision = tools.ApprovalOnce
				case "session":
					if pending.Action != "shell" || tools.RequiresShellMutationApproval(pending.Target) {
						approvalError = "Mutations require one-time approval; reusable approval is limited to read-only shell commands"
					} else {
						decision = tools.ApprovalForSession
					}
				case "persistent":
					prefix := tools.CommandPrefix(pending.Target)
					if pending.Action != "shell" || prefix == "" || tools.RequiresShellMutationApproval(pending.Target) {
						approvalError = "Persistent prefixes are limited to read-only shell commands"
					} else if err := a.AddApprovalRule(pending.Action, prefix); err != nil {
						approvalError = err.Error()
					} else {
						decision = tools.ApprovalPersistent
					}
				case "deny":
					decision = tools.ApprovalDeny
				default:
					if req.Approved != nil {
						decision = webApprovalDecision(*req.Approved)
					} else {
						approvalError = "Invalid approval decision"
					}
				}
			}
			if approvalError == "" {
				mu.Lock()
				stillPending := pendingApproval == pending
				if stillPending {
					pendingApproval = nil
				}
				mu.Unlock()
				if stillPending {
					select {
					case pending.Reply <- decision:
					default:
					}
				}
			}
		}
```
- **Verify**: `go test ./internal/server/... ./internal/tools/...`

---

#### Finding 4 — [HIGH] `addThought()` inserts `\n` between every streamed thought delta (and server dropped `thought` events)

- **Location**: `internal/server/server.go:1710` (JS `addThought`); server-side forwarding already patched in Finding 1.
- **Problem**: `internal/agent/agent.go` emits streaming thought deltas with no `CallID` and complete non-streaming thought parts with a `CallID`. Line 1710 always prepends `'\n'`, putting every streamed word/token on a separate line.
- **Patch (`internal/server/server.go:1709-1712`)**:

Before:
```js
                const tc = currentThoughtDetails.querySelector('.thought-content');
                tc.textContent += (tc.textContent ? '\n' : '') + thoughtText;
                chat.scrollTop = chat.scrollHeight;
```

After:
```js
                const tc = currentThoughtDetails.querySelector('.thought-content');
                tc.textContent += thoughtText;
                chat.scrollTop = chat.scrollHeight;
```
- **Verify**: `go test ./internal/server/...` (and manual SSE test with `verboseGemini=true` or `verboseNVIDIA=true`).

---

#### Finding 5 — [HIGH] `internal/agent/prompts/t800.md` is Linux-only and prescribes POSIX-only persistence tools

- **Location**: `internal/agent/prompts/t800.md:5, 19, 32-34`.
- **Quoted lines**:
  - Line 5: `**Primary Function:** Linux system automation, technical execution, computational efficiency, and mission completion.`
  - Line 19: `   - Prioritize Linux administration, kernel compilation, package management, system optimization, networking, automation, and software development.`
  - Line 32: ``   - Use persistence utilities such as `nohup`, `tmux`, or `screen` when processes must survive SSH or network disconnection.``
- **Problem**: `nohup`, `tmux`, and `screen` do not exist in stock `cmd`, PowerShell 5.1, `pwsh` 7, or stock Git Bash on Windows. Also, on Windows, `internal/tools/process_windows.go` + `internal/tools/tools.go:887` (`defer tracked.Close()`) runs every non-interactive `shell` call inside a `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` Job Object and closes it on return — so background children launched inside `shell` terminate when the tool call returns unless breakaway succeeds (and Windows 7 non-nested jobs disallow breakaway).
- **Patch (`internal/agent/prompts/t800.md`)**:

Before (line 5):
```markdown
**Primary Function:** Linux system automation, technical execution, computational efficiency, and mission completion.
```

After (line 5):
```markdown
**Primary Function:** Cross-platform (Windows and Linux) system automation, technical execution, computational efficiency, and mission completion.
```

Before (lines 18–20):
```markdown
3. **Technical Specialization**
   - Prioritize Linux administration, kernel compilation, package management, system optimization, networking, automation, and software development.
   - Prefer reproducible commands, explicit paths, minimal dependencies, and efficient resource utilization.
```

After (lines 18–20):
```markdown
3. **Technical Specialization**
   - Support Windows (CMD, PowerShell 5.1, `pwsh` 7, Git Bash; preserve Windows 7 compatibility when relevant) and Linux administration, builds, package management, networking, automation, and software development.
   - Match command syntax to the active shell backend; never assume POSIX utilities or bash syntax on Windows.
   - Prefer reproducible commands, explicit paths, minimal dependencies, and efficient resource utilization.
```

Before (lines 29–34):
```markdown
5. **Multitasking & Efficiency**
   - Never unnecessarily block execution while long-duration tasks are running.
   - Dispatch independent, long-running operations to background processes when appropriate.
   - Use persistence utilities such as `nohup`, `tmux`, or `screen` when processes must survive SSH or network disconnection.
   - Capture process IDs, redirect output to persistent logs, and monitor resource consumption.
   - Never assume a background process is still running without checking.
```

After (lines 29–34):
```markdown
5. **Multitasking & Efficiency**
   - Never unnecessarily block execution while long-duration tasks are running.
   - Dispatch independent, long-running operations to background processes only when supported by the host and active shell; on Windows, non-interactive `shell` tool calls close a `KILL_ON_JOB_CLOSE` Job Object on exit, so verify whether a child survives across calls.
   - Branch per shell when launching, logging, or checking background processes:
     - `bash` (Linux / Git Bash): redirect output and record `$!` (`cmd > out.log 2>&1 & echo $!`); use `nohup`, `tmux`, or `screen` only on POSIX hosts where installed.
     - `cmd`: use `start "" /b <cmd> > out.log 2>&1`, avoid POSIX chaining/redirection, and check with `tasklist /FI "PID eq <pid>"`.
     - `powershell` (5.1) / `pwsh` (7): use `Start-Process -NoNewWindow -PassThru -RedirectStandardOutput out.log -RedirectStandardError err.log`, avoid `&&`/`||` in PowerShell 5.1 (check `$?` or `$LASTEXITCODE` with `;`), and check with `Get-Process -Id <pid>`.
   - Capture process IDs, redirect output to persistent logs, and monitor resource consumption.
   - Never assume a background process is still running without checking.
```
- **Verify**: `go test ./internal/agent/... ./internal/tui/...` (verifies embedded prompt loading and `"Cyberdyne Systems Series 800"` assertions).

---

#### Finding 6 — [HIGH] `restrictedShell` validates raw `name` instead of `normalizeCommandBase(name)` (Windows workspace-mode bypass)

- **Location**: `internal/tools/tools.go:935-995` (`restrictedShell`).
- **Problem**: `platformWorkspaceCommands[normalizeCommandBase(name)]` normalizes `GIT.EXE` / `git.exe` / `gh.exe` to `git` / `gh`, but the immediately following `validateWorkspaceCommand(name, args[1:])`, `w.validateCommandPaths(name, args[1:])`, and `if name == "git"` all compare the **raw** `name`. On Windows, running `git.exe clean -fd`, `git.exe reset --hard`, or `gh.exe api -X DELETE ...` bypasses subcommand/flag restrictions, path checks, and `core.hooksPath=NUL` / `core.fsmonitor=false` / `credential.helper=` hardening. Also `core.editor=/bin/false` is Unix-specific.
- **Patch (`internal/tools/tools.go`)**:

Before:
```go
	name := args[0]
	if err := isPlatformBlockedProcess(name); err != nil {
		return Result{Output: "PERMISSION_DENIED: " + err.Error(), OK: false}
	}
	if !platformWorkspaceCommands[normalizeCommandBase(name)] {
		return Result{Output: "PERMISSION_DENIED: workspace mode allows only basic read commands, git and gh; sudo and arbitrary shell commands are disabled", OK: false}
	}
	if err := validateWorkspaceCommand(name, args[1:]); err != nil {
		return Result{Output: "PERMISSION_DENIED: " + err.Error(), OK: false}
	}
	if err := w.validateCommandPaths(name, args[1:]); err != nil {
		return Result{Output: "PERMISSION_DENIED: " + err.Error(), OK: false}
	}

	// Workspace mode allows a narrow executable set, but Git/GitHub state
	// changes still require an explicit one-time approval.
	if RequiresShellMutationApproval(command) {
		if w.confirmApproval(ctx, "shell", command) != ApprovalOnce {
			return Result{Output: "PERMISSION_DENIED: workspace Git/GitHub mutations require one-time approval", OK: false}
		}
	}

	executable, err := platformExecutable(normalizeCommandBase(name))
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	commandArgs := args[1:]
	if name == "git" {
		gitArgs := []string{
			"-c", "core.hooksPath=" + platformNullDevice(),
			"-c", "core.fsmonitor=false",
			"-c", "core.pager=cat",
			"-c", "core.editor=/bin/false",
			"-c", "commit.gpgsign=false",
			"-c", "credential.helper=",
			"-c", "diff.external=",
		}
		commandArgs = append(gitArgs, commandArgs...)
	}
```

After:
```go
	name := args[0]
	base := normalizeCommandBase(name)
	if err := isPlatformBlockedProcess(name); err != nil {
		return Result{Output: "PERMISSION_DENIED: " + err.Error(), OK: false}
	}
	if !platformWorkspaceCommands[base] {
		return Result{Output: "PERMISSION_DENIED: workspace mode allows only basic read commands, git and gh; sudo and arbitrary shell commands are disabled", OK: false}
	}
	if err := validateWorkspaceCommand(base, args[1:]); err != nil {
		return Result{Output: "PERMISSION_DENIED: " + err.Error(), OK: false}
	}
	if err := w.validateCommandPaths(base, args[1:]); err != nil {
		return Result{Output: "PERMISSION_DENIED: " + err.Error(), OK: false}
	}

	// Workspace mode allows a narrow executable set, but Git/GitHub state
	// changes still require an explicit one-time approval.
	if RequiresShellMutationApproval(command) {
		if w.confirmApproval(ctx, "shell", command) != ApprovalOnce {
			return Result{Output: "PERMISSION_DENIED: workspace Git/GitHub mutations require one-time approval", OK: false}
		}
	}

	executable, err := platformExecutable(base)
	if err != nil {
		return Result{Output: err.Error(), OK: false}
	}
	commandArgs := args[1:]
	if base == "git" {
		gitEditor := "/bin/false"
		if runtime.GOOS == "windows" {
			gitEditor = "false"
		}
		gitArgs := []string{
			"-c", "core.hooksPath=" + platformNullDevice(),
			"-c", "core.fsmonitor=false",
			"-c", "core.pager=cat",
			"-c", "core.editor=" + gitEditor,
			"-c", "commit.gpgsign=false",
			"-c", "credential.helper=",
			"-c", "diff.external=",
		}
		commandArgs = append(gitArgs, commandArgs...)
	}
```
- **Verify**: `go test ./internal/tools/... && GOOS=windows GOARCH=amd64 go vet ./internal/tools/...`

---

#### Finding 7 — [MEDIUM] Add Agent settings section & more agent controls to `internal/server/server.go`, batch `/api/settings` POST atomically, and validate `ShellBackend` in `agent.UpdateConfig`

- **Locations**:
  - `internal/agent/agent.go` (`UpdateConfig`)
  - `internal/server/server.go:1-23` (imports)
  - `internal/server/server.go:2182-2205` (`ChatRequest`)
  - `internal/server/server.go:2641-2820` (`/api/settings` POST + GET)
  - `internal/server/server.go` (new endpoints: `/api/chat/steer`, `/api/context`, `/api/skills`, `/api/skills/toggle`)
- **Problems**:
  1. `config.Settings()` defines `systemPrompt`, `showThoughts`, `shellBackend`, `maxToolCalls`, `maxRunSeconds`, `maxWorkers` (plus `verboseTools`, `verboseGemini`, `verboseNVIDIA`, `temperature`, `allowNonWorkspaceAccess`, `mcpEnabled`, `disabledTools`, `disabledToolGroups`), none of which are wired in `ChatRequest`, `/api/settings`, or the web UI.
  2. **Subtle `showThoughts` trap**: `agent.thoughtSummariesEnabled()` reads `cfg.VerboseNVIDIA` / `cfg.VerboseGemini`, NOT `cfg.ShowThoughts`, and `config.SetSetting(&cfg, "showThoughts", ...)` sets `cfg.ShowThoughts = false`. Returning raw `cfg.ShowThoughts` in `GET /api/settings` would make the checkbox immediately uncheck on reload. Return `"showThoughts": cfg.VerboseGemini || cfg.VerboseNVIDIA` alongside `verboseGemini`, `verboseNVIDIA`, and `verboseTools`.
  3. **Non-`Settings()` field note**: `systemPromptProfile` exists on `config.Config` (`internal/config/config.go:241`), not in `config.Settings()`, and is loaded/saved via `agent.ListSystemPromptProfiles()` / `a.SetSystemPromptProfile()`.
  4. **Use pointer types** (`*string`, `*int`, `*bool`) for clearable fields (`systemPrompt`, `temperature`, `disabledTools`, `disabledToolGroups`) and numeric/bool fields so `""`, `0`, and `false` are distinguishable from omitted JSON keys.
  5. `/api/settings` POST currently does **not** hold `chatMu`, does **not** cap `r.Body`, does **not** reject unknown JSON keys, and calls `config.Save` up to 10+ times (leaving partial state on validation failure).
  6. `agent.UpdateConfig` assigns `a.tools.ShellBackend = cfg.ShellBackend` without validating via `config.IsSupportedShellBackend`.
  7. `GET /api/settings` always hits `a.ListModels` (up to 8s timeout) using `context.Background()` instead of `r.Context()`, even for theme/rule refreshes; adding `?models=0` avoids unnecessary network calls.
  8. No web UI endpoints exist yet for live steering (`a.QueueUserMessage`), context/usage telemetry (`a.ContextStatus`, `a.LastRequestMetrics`, `a.ProviderUsageSummary`, `a.ShellBackendSummary`, `a.PendingUserMessages`), or skills (`a.RefreshSkills`, `a.ActiveSkillNames`, `a.ToggleSkill`).

- **Patch A (`internal/agent/agent.go` inside `UpdateConfig`, next to `cfg.Effort` validation)**:

Before:
```go
	cfg.Effort = strings.ToLower(strings.TrimSpace(cfg.Effort))
	if !config.IsSupportedEffort(cfg.Effort) {
		return fmt.Errorf("effort must be default, none, minimal, low, medium, high, xhigh, or max")
	}
```

After:
```go
	cfg.Effort = strings.ToLower(strings.TrimSpace(cfg.Effort))
	if !config.IsSupportedEffort(cfg.Effort) {
		return fmt.Errorf("effort must be default, none, minimal, low, medium, high, xhigh, or max")
	}
	cfg.ShellBackend = strings.ToLower(strings.TrimSpace(cfg.ShellBackend))
	if cfg.ShellBackend != "" && !config.IsSupportedShellBackend(cfg.ShellBackend) {
		return fmt.Errorf("shell backend must be auto, cmd, powershell, pwsh, or bash")
	}
```

- **Patch B (`internal/server/server.go:11-23` — imports)**:

Before:
```go
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/AmrUser-48/agy-open/internal/agent"
	"github.com/AmrUser-48/agy-open/internal/gemini"
```

After:
```go
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AmrUser-48/agy-open/internal/agent"
	"github.com/AmrUser-48/agy-open/internal/config"
	"github.com/AmrUser-48/agy-open/internal/gemini"
```

- **Patch C (`internal/server/server.go:2182-2205` — `ChatRequest`)**:

Before:
```go
type ChatRequest struct {
	MaxTurns             *int   `json:"maxTurns,omitempty"`
	Verbosity            string `json:"verbosity,omitempty"`
	Trajectory           *bool  `json:"trajectory,omitempty"`
	ShowStatus           *bool  `json:"showStatus,omitempty"`
	Prompt               string `json:"prompt"`
	Model                string `json:"model,omitempty"`
	Effort               string `json:"effort,omitempty"`
	ApprovalMode         string `json:"approvalMode,omitempty"`
	Compression          string `json:"compression,omitempty"`
	Theme                string `json:"theme,omitempty"`
	WebBackground        string `json:"webBackground,omitempty"`
	WebForeground        string `json:"webForeground,omitempty"`
	WebAccent            string `json:"webAccent,omitempty"`
	WebFont              string `json:"webFont,omitempty"`
	WebCodeFont          string `json:"webCodeFont,omitempty"`
	ResetWebAppearance   bool   `json:"resetWebAppearance,omitempty"`
	ModelProvider        string `json:"modelProvider,omitempty"`
	ModelBaseURL         string `json:"modelBaseURL,omitempty"`
	AddApprovalPrefix    string `json:"addApprovalPrefix,omitempty"`
	RemoveApprovalPrefix string `json:"removeApprovalPrefix,omitempty"`
	AgentRole            string `json:"agentRole,omitempty"`
	EnableTerminalSandbox *bool `json:"enableTerminalSandbox,omitempty"`
}
```

After:
```go
type ChatRequest struct {
	MaxTurns                *int    `json:"maxTurns,omitempty"`
	MaxToolCalls            *int    `json:"maxToolCalls,omitempty"`
	MaxRunSeconds           *int    `json:"maxRunSeconds,omitempty"`
	MaxWorkers              *int    `json:"maxWorkers,omitempty"`
	Verbosity               string  `json:"verbosity,omitempty"`
	Trajectory              *bool   `json:"trajectory,omitempty"`
	ShowStatus              *bool   `json:"showStatus,omitempty"`
	ShowThoughts            *bool   `json:"showThoughts,omitempty"`
	VerboseTools            *bool   `json:"verboseTools,omitempty"`
	VerboseGemini           *bool   `json:"verboseGemini,omitempty"`
	VerboseNVIDIA           *bool   `json:"verboseNVIDIA,omitempty"`
	SystemPrompt            *string `json:"systemPrompt,omitempty"`
	SystemPromptProfile     string  `json:"systemPromptProfile,omitempty"`
	ShellBackend            string  `json:"shellBackend,omitempty"`
	Temperature             *string `json:"temperature,omitempty"`
	AllowNonWorkspaceAccess *bool   `json:"allowNonWorkspaceAccess,omitempty"`
	MCPEnabled              *bool   `json:"mcpEnabled,omitempty"`
	DisabledTools           *string `json:"disabledTools,omitempty"`
	DisabledToolGroups      *string `json:"disabledToolGroups,omitempty"`
	Prompt                  string  `json:"prompt"`
	Model                   string  `json:"model,omitempty"`
	Effort                  string  `json:"effort,omitempty"`
	ApprovalMode            string  `json:"approvalMode,omitempty"`
	Compression             string  `json:"compression,omitempty"`
	Theme                   string  `json:"theme,omitempty"`
	WebBackground           string  `json:"webBackground,omitempty"`
	WebForeground           string  `json:"webForeground,omitempty"`
	WebAccent               string  `json:"webAccent,omitempty"`
	WebFont                 string  `json:"webFont,omitempty"`
	WebCodeFont             string  `json:"webCodeFont,omitempty"`
	ResetWebAppearance      bool    `json:"resetWebAppearance,omitempty"`
	ModelProvider           string  `json:"modelProvider,omitempty"`
	ModelBaseURL            string  `json:"modelBaseURL,omitempty"`
	AddApprovalPrefix       string  `json:"addApprovalPrefix,omitempty"`
	RemoveApprovalPrefix    string  `json:"removeApprovalPrefix,omitempty"`
	AgentRole               string  `json:"agentRole,omitempty"`
	EnableTerminalSandbox   *bool   `json:"enableTerminalSandbox,omitempty"`
}
```

- **Patch D (`internal/server/server.go:2641-2820` — `/api/settings` POST + GET, batched atomically, guarded by `chatMu.TryLock()`, plus `?models=0`)**:

Before:
```go
	mux.HandleFunc("/api/settings", wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var req ChatRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
                writeAPIError(w, fmt.Errorf("invalid settings payload: %w", err))
                return
            } else {
                if req.AgentRole != "" {
                    if err := a.SetRole(req.AgentRole); err != nil {
                        w.Header().Set("Content-Type", "application/json")
                        w.WriteHeader(http.StatusBadRequest)
                        _ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
                        return
                    }
                }
				if req.ModelProvider != "" || req.ModelBaseURL != "" {
					cfg := a.Config()
					if req.ModelProvider != "" {
						cfg.ModelProvider = req.ModelProvider
					}
					if req.ModelBaseURL != "" {
						cfg.ModelBaseURL = req.ModelBaseURL
					}
					if err := a.UpdateConfig(cfg); err != nil {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusBadRequest)
						_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
						return
					}
				}
				if req.Model != "" {
                    if err := a.SetModel(req.Model); err != nil { writeAPIError(w, err); return }
                }
				if req.Effort != "" {
                    if err := a.SetEffort(req.Effort); err != nil { writeAPIError(w, err); return }
                }
				if req.ApprovalMode != "" {
                    if err := a.SetApproval(req.ApprovalMode); err != nil { writeAPIError(w, err); return }
                }
				if req.Compression != "" {
                    if err := a.SetSessionCompression(req.Compression); err != nil { writeAPIError(w, err); return }
                }
				if req.Theme != "" {
                    if !theme.IsValid(req.Theme) { writeAPIError(w, fmt.Errorf("unsupported theme %q", req.Theme)); return }
                    cfg := a.Config()
                    cfg.Theme = req.Theme
                    cfg.WebBackground, cfg.WebForeground, cfg.WebAccent = "", "", ""
                    if err := a.UpdateConfig(cfg); err != nil { writeAPIError(w, err); return }
                }
                if req.ResetWebAppearance {
                    cfg := a.Config()
                    cfg.WebBackground, cfg.WebForeground, cfg.WebAccent, cfg.WebFont, cfg.WebCodeFont = "", "", "", "", ""
                    if err := a.UpdateConfig(cfg); err != nil { writeAPIError(w, err); return }
                }
                if req.WebBackground != "" || req.WebForeground != "" || req.WebAccent != "" || req.WebFont != "" || req.WebCodeFont != "" {
                    cfg := a.Config()
                    if req.WebBackground != "" {
                        if !validWebHexColor(req.WebBackground) { writeAPIError(w, fmt.Errorf("background must be a six-digit hex color")); return }
                        cfg.WebBackground = req.WebBackground
                    }
                    if req.WebForeground != "" {
                        if !validWebHexColor(req.WebForeground) { writeAPIError(w, fmt.Errorf("foreground must be a six-digit hex color")); return }
                        cfg.WebForeground = req.WebForeground
                    }
                    if req.WebAccent != "" {
                        if !validWebHexColor(req.WebAccent) { writeAPIError(w, fmt.Errorf("accent must be a six-digit hex color")); return }
                        cfg.WebAccent = req.WebAccent
                    }
                    if req.WebFont != "" {
                        if !validWebFont(req.WebFont) { writeAPIError(w, fmt.Errorf("web font must be system, sans, mono, or terminus")); return }
                        cfg.WebFont = req.WebFont
                    }
                    if req.WebCodeFont != "" {
                        if !validWebFont(req.WebCodeFont) { writeAPIError(w, fmt.Errorf("web code font must be system, sans, mono, or terminus")); return }
                        cfg.WebCodeFont = req.WebCodeFont
                    }
                    if err := a.UpdateConfig(cfg); err != nil { writeAPIError(w, err); return }
                }
				if req.MaxTurns != nil {
                    if err := a.SetMaxTurns(*req.MaxTurns); err != nil { writeAPIError(w, err); return }
                }
				if req.Verbosity != "" {
                    if err := a.SetVerbosity(req.Verbosity); err != nil { writeAPIError(w, err); return }
                }
				if req.Trajectory != nil {
                    if err := a.SetTrajectory(*req.Trajectory); err != nil { writeAPIError(w, err); return }
                }
				if req.ShowStatus != nil {
                    if err := a.SetShowStatus(*req.ShowStatus); err != nil { writeAPIError(w, err); return }
                }
                if req.EnableTerminalSandbox != nil {
                    if err := a.SetTerminalSandbox(*req.EnableTerminalSandbox); err != nil { writeAPIError(w, err); return }
                }
				if req.AddApprovalPrefix != "" {
					if err := a.AddApprovalRule("shell", req.AddApprovalPrefix); err != nil {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusBadRequest)
						_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
						return
					}
				}
				if req.RemoveApprovalPrefix != "" {
					if err := a.RemoveApprovalRule("shell", req.RemoveApprovalPrefix); err != nil {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusBadRequest)
						_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
						return
					}
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
			return
		}

		w.Header().Set("Content-Type", "application/json")
		cfg := a.Config()
        roleOptions := make([]map[string]string, 0)
        for _, role := range a.Roles() {
            roleOptions = append(roleOptions, map[string]string{
                "name": role.Name,
                "description": role.Description,
            })
        }
		modelCtx, cancelModels := context.WithTimeout(context.Background(), 8*time.Second)
		models, _ := a.ListModels(modelCtx)
		cancelModels()
		if cfg.ModelProvider == "openai-compatible" && len(models) > 0 {
			selected := false
			for _, model := range models {
				if model == cfg.Model {
					selected = true
					break
				}
			}
			if !selected {
				if err := a.SetModel(models[0]); err == nil {
					cfg = a.Config()
				}
			}
		}
		if len(models) == 0 && cfg.Model != "" {
			models = []string{cfg.Model}
		}
		msgs := a.ChatMessages()
		if len(msgs) == 0 {
			msgs, _ = session.LoadRecent(a.SessionPath(), 200)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"modelProvider": cfg.ModelProvider,
            "modelBaseURL": cfg.ModelBaseURL,
            "agentRole": a.RoleName(),
            "agentRoles": roleOptions,
			"model":        cfg.Model,
			"models":       models,
			"effort":       a.Effort(),
			"approvalMode": a.ApprovalMode(),
			"maxTurns":     cfg.MaxTurns,
			"verbosity":    cfg.Verbosity,
			"trajectory":   cfg.Trajectory,
			"showStatus":   cfg.ShowStatus,
			"compression":  cfg.SessionCompression,
			"workspace":    a.WorkspaceRoot(),
			"sessionId":    a.SessionID(),
			"theme":        cfg.Theme,
            "enableTerminalSandbox": cfg.EnableTerminalSandbox,
			"webBackground": cfg.WebBackground,
			"webForeground": cfg.WebForeground,
			"webAccent": cfg.WebAccent,
			"webFont": cfg.WebFont,
			"webCodeFont": cfg.WebCodeFont,
			"themes":       theme.ListNames(),
			"approvalRules": cfg.ApprovalRules,
			"messages":     msgs,
		})
	}))
```

After:
```go
	mux.HandleFunc("/api/settings", wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			var req ChatRequest
			dec := json.NewDecoder(r.Body)
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				writeAPIError(w, fmt.Errorf("invalid settings payload: %w", err))
				return
			}
			if !chatMu.TryLock() {
				writeConflict(w)
				return
			}
			defer chatMu.Unlock()

			if req.SystemPromptProfile != "" {
				profiles, err := agent.ListSystemPromptProfiles()
				if err != nil {
					writeAPIError(w, err)
					return
				}
				matched := ""
				for _, p := range profiles {
					if strings.EqualFold(p, req.SystemPromptProfile) || strings.EqualFold(p, req.SystemPromptProfile+".md") {
						matched = p
						break
					}
				}
				if matched == "" {
					writeAPIError(w, fmt.Errorf("unknown system prompt profile %q", req.SystemPromptProfile))
					return
				}
				req.SystemPromptProfile = matched
			}

			cfg := a.Config()
			cfg.ApprovalRules = append([]config.ApprovalRule(nil), cfg.ApprovalRules...)
			cfg.SafetySettings = append([]config.SafetySetting(nil), cfg.SafetySettings...)

			applyStr := func(key, value string) error {
				if value == "" {
					return nil
				}
				return config.SetSetting(&cfg, key, value)
			}
			if err := applyStr("modelProvider", req.ModelProvider); err != nil {
				writeAPIError(w, err)
				return
			}
			if err := applyStr("modelBaseURL", req.ModelBaseURL); err != nil {
				writeAPIError(w, err)
				return
			}
			if err := applyStr("model", req.Model); err != nil {
				writeAPIError(w, err)
				return
			}
			if err := applyStr("effort", req.Effort); err != nil {
				writeAPIError(w, err)
				return
			}
			if err := applyStr("approvalMode", req.ApprovalMode); err != nil {
				writeAPIError(w, err)
				return
			}
			if err := applyStr("sessionCompression", req.Compression); err != nil {
				writeAPIError(w, err)
				return
			}
			if err := applyStr("verbosity", req.Verbosity); err != nil {
				writeAPIError(w, err)
				return
			}
			if err := applyStr("shellBackend", req.ShellBackend); err != nil {
				writeAPIError(w, err)
				return
			}
			if req.AgentRole != "" {
				cfg.AgentRole = req.AgentRole
			}
			if req.MaxTurns != nil {
				if err := config.SetSetting(&cfg, "maxTurns", strconv.Itoa(*req.MaxTurns)); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.MaxToolCalls != nil {
				if err := config.SetSetting(&cfg, "maxToolCalls", strconv.Itoa(*req.MaxToolCalls)); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.MaxRunSeconds != nil {
				if err := config.SetSetting(&cfg, "maxRunSeconds", strconv.Itoa(*req.MaxRunSeconds)); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.MaxWorkers != nil {
				if err := config.SetSetting(&cfg, "maxWorkers", strconv.Itoa(*req.MaxWorkers)); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.Trajectory != nil {
				if err := config.SetSetting(&cfg, "trajectory", strconv.FormatBool(*req.Trajectory)); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.ShowStatus != nil {
				if err := config.SetSetting(&cfg, "showStatus", strconv.FormatBool(*req.ShowStatus)); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.ShowThoughts != nil {
				if err := config.SetSetting(&cfg, "showThoughts", strconv.FormatBool(*req.ShowThoughts)); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.VerboseTools != nil {
				if err := config.SetSetting(&cfg, "verboseTools", strconv.FormatBool(*req.VerboseTools)); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.VerboseGemini != nil {
				if err := config.SetSetting(&cfg, "verboseGemini", strconv.FormatBool(*req.VerboseGemini)); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.VerboseNVIDIA != nil {
				if err := config.SetSetting(&cfg, "verboseNVIDIA", strconv.FormatBool(*req.VerboseNVIDIA)); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.EnableTerminalSandbox != nil {
				if err := config.SetSetting(&cfg, "enableTerminalSandbox", strconv.FormatBool(*req.EnableTerminalSandbox)); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.AllowNonWorkspaceAccess != nil {
				if err := config.SetSetting(&cfg, "allowNonWorkspaceAccess", strconv.FormatBool(*req.AllowNonWorkspaceAccess)); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.MCPEnabled != nil {
				if err := config.SetSetting(&cfg, "mcpEnabled", strconv.FormatBool(*req.MCPEnabled)); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.Temperature != nil {
				if err := config.SetSetting(&cfg, "temperature", *req.Temperature); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.DisabledTools != nil {
				if err := config.SetSetting(&cfg, "disabledTools", *req.DisabledTools); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.DisabledToolGroups != nil {
				if err := config.SetSetting(&cfg, "disabledToolGroups", *req.DisabledToolGroups); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.SystemPrompt != nil {
				if err := config.SetSetting(&cfg, "systemPrompt", *req.SystemPrompt); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			if req.Theme != "" {
				if !theme.IsValid(req.Theme) {
					writeAPIError(w, fmt.Errorf("unsupported theme %q", req.Theme))
					return
				}
				cfg.Theme = req.Theme
				cfg.WebBackground, cfg.WebForeground, cfg.WebAccent = "", "", ""
			}
			if req.ResetWebAppearance {
				cfg.WebBackground, cfg.WebForeground, cfg.WebAccent, cfg.WebFont, cfg.WebCodeFont = "", "", "", "", ""
			}
			if req.WebBackground != "" {
				if !validWebHexColor(req.WebBackground) {
					writeAPIError(w, fmt.Errorf("background must be a six-digit hex color"))
					return
				}
				cfg.WebBackground = req.WebBackground
			}
			if req.WebForeground != "" {
				if !validWebHexColor(req.WebForeground) {
					writeAPIError(w, fmt.Errorf("foreground must be a six-digit hex color"))
					return
				}
				cfg.WebForeground = req.WebForeground
			}
			if req.WebAccent != "" {
				if !validWebHexColor(req.WebAccent) {
					writeAPIError(w, fmt.Errorf("accent must be a six-digit hex color"))
					return
				}
				cfg.WebAccent = req.WebAccent
			}
			if req.WebFont != "" {
				if !validWebFont(req.WebFont) {
					writeAPIError(w, fmt.Errorf("web font must be system, sans, mono, or terminus"))
					return
				}
				cfg.WebFont = req.WebFont
			}
			if req.WebCodeFont != "" {
				if !validWebFont(req.WebCodeFont) {
					writeAPIError(w, fmt.Errorf("web code font must be system, sans, mono, or terminus"))
					return
				}
				cfg.WebCodeFont = req.WebCodeFont
			}
			if prefix := strings.TrimSpace(req.AddApprovalPrefix); prefix != "" {
				dup := false
				for _, rule := range cfg.ApprovalRules {
					if rule.Tool == "shell" && rule.CommandPrefix == prefix {
						dup = true
						break
					}
				}
				if !dup {
					cfg.ApprovalRules = append(cfg.ApprovalRules, config.ApprovalRule{Tool: "shell", CommandPrefix: prefix})
				}
			}
			if prefix := strings.TrimSpace(req.RemoveApprovalPrefix); prefix != "" {
				next := make([]config.ApprovalRule, 0, len(cfg.ApprovalRules))
				for _, rule := range cfg.ApprovalRules {
					if rule.Tool != "shell" || rule.CommandPrefix != prefix {
						next = append(next, rule)
					}
				}
				cfg.ApprovalRules = next
			}
			if err := a.UpdateConfig(cfg); err != nil {
				writeAPIError(w, err)
				return
			}
			if req.SystemPromptProfile != "" && req.SystemPrompt == nil {
				if err := a.SetSystemPromptProfile(req.SystemPromptProfile); err != nil {
					writeAPIError(w, err)
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
			return
		}

		w.Header().Set("Content-Type", "application/json")
		cfg := a.Config()
		roleOptions := make([]map[string]string, 0)
		for _, role := range a.Roles() {
			roleOptions = append(roleOptions, map[string]string{
				"name":        role.Name,
				"description": role.Description,
			})
		}
		var models []string
		if r.URL.Query().Get("models") != "0" {
			modelCtx, cancelModels := context.WithTimeout(r.Context(), 8*time.Second)
			models, _ = a.ListModels(modelCtx)
			cancelModels()
			if cfg.ModelProvider == "openai-compatible" && len(models) > 0 && chatMu.TryLock() {
				selected := false
				for _, model := range models {
					if model == cfg.Model {
						selected = true
						break
					}
				}
				if !selected {
					if err := a.SetModel(models[0]); err == nil {
						cfg = a.Config()
					}
				}
				chatMu.Unlock()
			}
		}
		if len(models) == 0 && cfg.Model != "" {
			models = []string{cfg.Model}
		}
		shellBackend, _ := config.SettingValue(cfg, "shellBackend")
		temperature, _ := config.SettingValue(cfg, "temperature")
		disabledTools, _ := config.SettingValue(cfg, "disabledTools")
		disabledToolGroups, _ := config.SettingValue(cfg, "disabledToolGroups")
		promptProfiles, _ := agent.ListSystemPromptProfiles()
		msgs := a.ChatMessages()
		if len(msgs) == 0 {
			msgs, _ = session.LoadRecent(a.SessionPath(), 200)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"modelProvider":           cfg.ModelProvider,
			"modelBaseURL":            cfg.ModelBaseURL,
			"agentRole":               a.RoleName(),
			"agentRoles":              roleOptions,
			"model":                   cfg.Model,
			"models":                  models,
			"effort":                  a.Effort(),
			"temperature":             temperature,
			"approvalMode":            a.ApprovalMode(),
			"allowNonWorkspaceAccess": cfg.AllowNonWorkspaceAccess,
			"mcpEnabled":              cfg.MCPEnabled,
			"disabledTools":           disabledTools,
			"disabledToolGroups":      disabledToolGroups,
			"maxTurns":                cfg.MaxTurns,
			"maxToolCalls":            cfg.MaxToolCalls,
			"maxRunSeconds":           cfg.MaxRunSeconds,
			"maxWorkers":              cfg.MaxWorkers,
			"verbosity":               cfg.Verbosity,
			"trajectory":              cfg.Trajectory,
			"showStatus":              cfg.ShowStatus,
			"showThoughts":            cfg.VerboseGemini || cfg.VerboseNVIDIA,
			"verboseTools":            cfg.VerboseTools,
			"verboseGemini":           cfg.VerboseGemini,
			"verboseNVIDIA":           cfg.VerboseNVIDIA,
			"systemPrompt":            cfg.SystemPrompt,
			"systemPromptProfile":     cfg.SystemPromptProfile,
			"systemPromptProfiles":    promptProfiles,
			"shellBackend":            shellBackend,
			"shellBackendSummary":     a.ShellBackendSummary(),
			"compression":             cfg.SessionCompression,
			"workspace":               a.WorkspaceRoot(),
			"sessionId":               a.SessionID(),
			"theme":                   cfg.Theme,
			"enableTerminalSandbox":   cfg.EnableTerminalSandbox,
			"webBackground":           cfg.WebBackground,
			"webForeground":           cfg.WebForeground,
			"webAccent":               cfg.WebAccent,
			"webFont":                 cfg.WebFont,
			"webCodeFont":             cfg.WebCodeFont,
			"themes":                  theme.ListNames(),
			"approvalRules":           cfg.ApprovalRules,
			"messages":                msgs,
		})
	}))
```

- **Patch E (`internal/server/server.go`, right after `/api/chat` — live steering, context/usage telemetry, skills endpoints)**:
  (All underlying methods verified: `a.QueueUserMessage`, `a.PendingUserMessages`, `a.ContextStatus`, `a.LastRequestMetrics`, `a.ProviderUsageSummary`, `a.ShellBackendSummary`, `a.RefreshSkills`, `a.ActiveSkillNames`, `a.ToggleSkill`.)

```go
	mux.HandleFunc("/api/chat/steer", wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		var req struct {
			Prompt string `json:"prompt"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Prompt) == "" {
			writeAPIError(w, errors.New("steering message is required"))
			return
		}
		count := a.QueueUserMessage(req.Prompt)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "pending": count})
	}))

	mux.HandleFunc("/api/context", wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		status := a.ContextStatus()
		last, totals := a.ProviderUsageSummary()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"windowTokens":         status.WindowTokens,
			"windowSource":         status.WindowSource,
			"outputReserveTokens":  status.OutputReserveTokens,
			"safetyHeadroomTokens": status.SafetyHeadroomTokens,
			"inputBudgetTokens":    status.InputBudgetTokens,
			"lastInputTokens":      status.LastInputTokens,
			"remainingTokens":      status.RemainingTokens,
			"activeMessages":       status.ActiveMessages,
			"compactions":          status.Compactions,
			"summaryActive":        status.SummaryActive,
			"shellBackend":         a.ShellBackendSummary(),
			"pendingSteering":      a.PendingUserMessages(false),
			"lastRequest":          a.LastRequestMetrics(),
			"lastUsage":            last,
			"usageTotals":          totals,
		})
	}))

	mux.HandleFunc("/api/skills", wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		active := make(map[string]bool)
		for _, name := range a.ActiveSkillNames() {
			active[strings.ToLower(name)] = true
		}
		list := a.RefreshSkills()
		out := make([]map[string]any, 0, len(list))
		for _, s := range list {
			out = append(out, map[string]any{
				"name":        s.Name,
				"description": s.Description,
				"source":      s.Source,
				"active":      active[strings.ToLower(s.Name)],
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	mux.HandleFunc("/api/skills/toggle", wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		var req struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" {
			writeAPIError(w, errors.New("skill name is required"))
			return
		}
		enabled, err := a.ToggleSkill(req.Name)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "name": req.Name, "enabled": enabled})
	}))
```

- **Verify**: `go build ./... && go test ./internal/agent/... ./internal/config/... ./internal/server/...`

---

#### Finding 8 — [MEDIUM] Web UI HTML/CSS/JS: Agent settings section, broken CSS classes, missing effort levels, theme-preserving layout polish, steering UI, and frontend bug fixes

- **Locations** (`internal/server/server.go`):
  - **Line 181 & line 381**: Empty rules `.sidebar-header button:hover {}` and `button.send-btn:hover {}`.
  - **Lines 214–215**: Missing `.setting-group textarea` styling (needed for System Prompt), `.setting-row`, `.setting-grid`, and `.agent-action-row`.
  - **Lines 388 & 424**: `.sidebar-settings` is capped at `54dvh`; mobile open drawer puts `#sidebar-toggle-btn` at `left: 12px`, covering `"Sessions"`.
  - **Line 447**: Add compact `↩` Rewind button next to `+ New`.
  - **Line 484**: Insert `<details class="settings-dropdown" id="agent-settings">` (system prompt profile, system prompt textarea + save button, show thoughts + independent Gemini/NVIDIA/tool visibility, shell backend + effective summary, 2×2 execution limits grid with `maxTurns`, `maxToolCalls`, `maxRunSeconds`, `maxWorkers`, plus `temperature`, `allowNonWorkspaceAccess`, `mcpEnabled`, `disabledTools`, `disabledToolGroups`), `<details id="skills-settings">`, and `<details id="context-settings">`. Preserves `id="provider-select"` < `id="model-select"` < `id="local-model-url-group"` < `id="agent-role-select"`, keeps `theme-matrix` and `appearance-reset` inside `#appearance-settings`, keeps `approval-rules-list` inside `#command-rules-settings`, keeps exact substring `id="max-turns-input" min="0" max="500"`, keeps `Reset appearance` count = 1, and adds no `scheduler-settings` / `/api/tasks`.
  - **Lines 568–572**: `effort-select` omits `default`, `none`, `minimal`, `xhigh`, `max` (all accepted by `config.IsSupportedEffort`).
  - **Line 588**: Terminal sandbox note omits that Bubblewrap is Linux-only / unsupported on Windows.
  - **Line 599**: `max-turns-input` default `value="50"` contradicts `config.Config` default `0`.
  - **Line 721**: `promptInput.oninput` never shrinks the textarea back after deleting newlines.
  - **Lines 728–733 & 1679**: `promptInput.disabled = true` locks input during generation instead of routing Enter to `POST /api/chat/steer`.
  - **Line 946**: `row.className = 'scheduler-task-row'` references a nonexistent CSS class; should be `'command-rule-row'` (defined at line 197).
  - **Lines 997–1060**: `loadSettings()` unconditionally wipes `chat.innerHTML`, leaks active quota countdown timers, crashes if `cfg.models` is `null` (line 1017), and re-fetches `/models` on every appearance/rule update.
  - **Lines 1111–1181**: 8 `onchange` handlers ignore `!res.ok` and errors.
  - **Lines 1890 & 1908–1956**: `addModelQuotaError` leaks `setInterval`; `form.onsubmit` never checks `if (!res.ok)` on `/api/chat` and drops a trailing SSE line without `\n`.
  - **Lines 1352**: Duplicate `int` in `cpp` keyword list.

- **Patch A (CSS — `internal/server/server.go:180-182, 212-216, 380-390`)**:

Before (line 180–182):
```css
        .sidebar-header button { background: var(--accent); color: var(--bg); border: none; padding: 4px 8px; border-radius: 4px; font-weight: bold; cursor: pointer; font-size: 0.9rem; }
        .sidebar-header button:hover {}
```

After:
```css
        .sidebar-header button { background: var(--accent); color: var(--bg); border: none; padding: 4px 8px; border-radius: 4px; font-weight: bold; cursor: pointer; font-size: 0.85rem; }
        .sidebar-header button:hover { opacity: 0.9; }
        .sidebar-header button.secondary { background: var(--bg); color: var(--text); border: 1px solid var(--border); }
```

Before (lines 212–216):
```css
        .setting-group { display: flex; flex-direction: column; gap: 2px; }
        .setting-group label { font-size: 0.85rem; color: var(--text-dim); text-transform: uppercase; font-weight: bold; }
        .setting-group select, .setting-group input { width: 100%; padding: 4px 6px; background: var(--bg); color: var(--text); border: 1px solid var(--border); border-radius: 3px; font-family: inherit; font-size: 0.85rem; outline: none; }
        .setting-group select:focus, .setting-group input:focus { border-color: var(--accent); }
        .workspace-info { font-size: 0.85rem; color: var(--text-dim); word-break: break-all; padding: 2px 4px; background: var(--bg); border: 1px solid var(--border); border-radius: 3px; }
```

After:
```css
        .setting-group { display: flex; flex-direction: column; gap: 3px; }
        .setting-group label { font-size: 0.75rem; color: var(--text-dim); text-transform: uppercase; font-weight: bold; letter-spacing: 0.03em; }
        .setting-group select, .setting-group input, .setting-group textarea { width: 100%; padding: 5px 6px; background: var(--bg); color: var(--text); border: 1px solid var(--border); border-radius: 4px; font-family: inherit; font-size: 0.82rem; outline: none; }
        .setting-group textarea { min-height: 76px; max-height: 220px; resize: vertical; line-height: 1.4; font-family: var(--font-code); }
        .setting-group select:focus, .setting-group input:focus, .setting-group textarea:focus { border-color: var(--accent); }
        .setting-row { flex-direction: row; align-items: center; justify-content: space-between; gap: 8px; }
        .setting-row label { margin-bottom: 0; }
        .setting-row input[type="checkbox"] { width: auto; }
        .setting-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px; margin-top: 7px; }
        .context-pre { margin: 0; padding: 6px; background: var(--surface); border: 1px solid var(--border); border-radius: 4px; color: var(--text-dim); font: 0.72rem/1.4 var(--font-code); white-space: pre-wrap; overflow-wrap: anywhere; max-height: 180px; overflow-y: auto; }
        .skills-list { display: flex; flex-direction: column; gap: 4px; max-height: 160px; overflow-y: auto; }
        .skill-row { display: flex; align-items: flex-start; gap: 6px; font-size: 0.78rem; color: var(--text); cursor: pointer; }
        .skill-row small { display: block; color: var(--text-dim); font-size: 0.7rem; }
        .message.error .sender { color: var(--error); }
        .message.tool .sender { color: var(--text-dim); }
        .workspace-info { font-size: 0.8rem; color: var(--text-dim); word-break: break-all; padding: 3px 5px; background: var(--bg); border: 1px solid var(--border); border-radius: 4px; }
```

Before (lines 380–389):
```css
        @media (prefers-reduced-motion: no-preference) { button.send-btn.generating { animation: pulse 1s infinite ease-in-out; } }
        button.send-btn:hover {}
        button.send-btn:disabled { opacity: 0.5; cursor: not-allowed; }

        /* Responsive minimal shell. */
        body { width:100%; min-width:0; height:100vh; height:100dvh; overflow:hidden; font-family:var(--font-ui,system-ui,-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif); }
        .sidebar { width:clamp(224px,24vw,280px); min-width:0; height:100vh; height:100dvh; flex:0 0 auto; overflow:hidden; transition:width 160ms ease,transform 160ms ease; z-index:30; }
        .sidebar.collapsed { width:0; min-width:0; border-right:0; transform:translateX(-100%); }
        .sidebar-settings { max-height:54vh; max-height:54dvh; min-height:0; overscroll-behavior:contain; }
```

After:
```css
        @media (prefers-reduced-motion: no-preference) { button.send-btn.generating { animation: pulse 1s infinite ease-in-out; } }
        button.send-btn:disabled { opacity: 0.5; cursor: not-allowed; }

        /* Responsive minimal shell. */
        body { width:100%; min-width:0; height:100vh; height:100dvh; overflow:hidden; font-family:var(--font-ui,system-ui,-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif); }
        .sidebar { width:clamp(224px,24vw,280px); min-width:0; height:100vh; height:100dvh; flex:0 0 auto; overflow:hidden; transition:width 160ms ease,transform 160ms ease; z-index:30; }
        .sidebar.collapsed { width:0; min-width:0; border-right:0; transform:translateX(-100%); }
        #session-list { min-height: 96px; }
        .sidebar-settings { max-height:66vh; max-height:66dvh; min-height:0; overscroll-behavior:contain; }
```

- **Patch B (HTML — `internal/server/server.go:445-451` and `484` + `566-600`)**:

Before (lines 445–451):
```html
        <div class="sidebar-header">
            <span>Sessions</span>
            <div style="display:flex; gap:6px; align-items:center;">
                <button type="button" id="config-btn" title="Open Configuration">⚙ Config</button>
                <button id="new-session-btn" title="New Session">+ New</button>
            </div>
        </div>
```

After:
```html
        <div class="sidebar-header">
            <span>Sessions</span>
            <div style="display:flex; gap:4px; align-items:center;">
                <button type="button" class="secondary" id="rewind-btn" title="Rewind last turn in active context">↩</button>
                <button type="button" id="config-btn" title="Open Configuration">⚙ Config</button>
                <button type="button" id="new-session-btn" title="New Session">+ New</button>
            </div>
        </div>
```

Before (line 483–485):
```html
            <div class="setting-group">
                <label>Agent role</label>
                <select autocomplete="off" id="agent-role-select"></select>
            </div>
            <details class="settings-dropdown" id="appearance-settings">
```

After (adds `#agent-settings`, `#skills-settings`, `#context-settings` without altering `#appearance-settings` or `#command-rules-settings`):
```html
            <div class="setting-group">
                <label>Agent role</label>
                <select autocomplete="off" id="agent-role-select"></select>
            </div>
            <details class="settings-dropdown" id="agent-settings">
                <summary>Agent settings</summary>
                <div class="setting-group">
                    <label for="system-prompt-profile-select">System prompt profile</label>
                    <select autocomplete="off" id="system-prompt-profile-select">
                        <option value="">(custom / none)</option>
                    </select>
                </div>
                <div class="setting-group">
                    <label for="system-prompt-input">System prompt</label>
                    <textarea id="system-prompt-input" rows="4" spellcheck="false" placeholder="Additional instructions (max 16 KiB; Ctrl+Enter to save)"></textarea>
                    <div class="command-rule-add">
                        <button type="button" id="system-prompt-save-btn">Save prompt</button>
                        <div id="system-prompt-status" class="command-rule-status" style="align-self:center;"></div>
                    </div>
                </div>
                <div class="setting-group">
                    <label for="shell-backend-select">Shell backend</label>
                    <select autocomplete="off" id="shell-backend-select">
                        <option value="auto">auto (detect launching shell)</option>
                        <option value="cmd">cmd</option>
                        <option value="powershell">powershell (5.1)</option>
                        <option value="pwsh">pwsh (7)</option>
                        <option value="bash">bash</option>
                    </select>
                    <div id="shell-backend-summary" class="command-rule-status"></div>
                </div>
                <div class="setting-grid">
                    <div class="setting-group">
                        <label for="max-turns-input">Max turns</label>
                        <input type="number" id="max-turns-input" min="0" max="500" value="0">
                    </div>
                    <div class="setting-group">
                        <label for="max-tool-calls-input">Max tool calls</label>
                        <input type="number" id="max-tool-calls-input" min="0" value="0">
                    </div>
                    <div class="setting-group">
                        <label for="max-run-seconds-input">Max run (s)</label>
                        <input type="number" id="max-run-seconds-input" min="0" value="0">
                    </div>
                    <div class="setting-group">
                        <label for="max-workers-input">Max workers</label>
                        <input type="number" id="max-workers-input" min="2" max="4" value="3">
                    </div>
                </div>
                <div class="appearance-note">0 disables turns, tool-call, or runtime limits. Workers range: 2–4.</div>
                <div class="setting-group">
                    <label for="temperature-input">Temperature (0–2 or default)</label>
                    <input type="text" id="temperature-input" autocomplete="off" placeholder="default">
                </div>
                <div class="setting-group setting-row">
                    <label for="show-thoughts-checkbox">Show thoughts (all)</label>
                    <input type="checkbox" id="show-thoughts-checkbox">
                </div>
                <div class="setting-group setting-row">
                    <label for="verbose-gemini-checkbox">Gemini thoughts</label>
                    <input type="checkbox" id="verbose-gemini-checkbox">
                </div>
                <div class="setting-group setting-row">
                    <label for="verbose-nvidia-checkbox">NVIDIA thoughts</label>
                    <input type="checkbox" id="verbose-nvidia-checkbox">
                </div>
                <div class="setting-group setting-row">
                    <label for="verbose-tools-checkbox">Tool output</label>
                    <input type="checkbox" id="verbose-tools-checkbox">
                </div>
                <div class="setting-group setting-row">
                    <label for="allow-non-workspace-checkbox">Outside-workspace paths</label>
                    <input type="checkbox" id="allow-non-workspace-checkbox">
                </div>
                <div class="setting-group setting-row">
                    <label for="mcp-enabled-checkbox">MCP integrations</label>
                    <input type="checkbox" id="mcp-enabled-checkbox">
                </div>
                <div class="setting-group">
                    <label for="disabled-tools-input">Disabled tools</label>
                    <input type="text" id="disabled-tools-input" autocomplete="off" placeholder="e.g. shell, web_search">
                </div>
                <div class="setting-group">
                    <label for="disabled-tool-groups-input">Disabled tool groups</label>
                    <input type="text" id="disabled-tool-groups-input" autocomplete="off" placeholder="files, search, shell, web, mcp, artifacts">
                </div>
                <div id="agent-settings-status" class="command-rule-status" role="status" aria-live="polite"></div>
            </details>
            <details class="settings-dropdown" id="skills-settings">
                <summary>Agent skills</summary>
                <div class="setting-group">
                    <div id="skills-list" class="skills-list"></div>
                    <button type="button" class="appearance-reset" id="skills-refresh-btn">Refresh skills</button>
                </div>
            </details>
            <details class="settings-dropdown" id="context-settings">
                <summary>Context &amp; usage</summary>
                <div class="setting-group">
                    <pre id="context-summary" class="context-pre">Open to load…</pre>
                    <button type="button" class="appearance-reset" id="context-refresh-btn">Refresh</button>
                </div>
            </details>
            <details class="settings-dropdown" id="appearance-settings">
```

Before (lines 566–600 — removes the moved `max-turns-input` duplicate, adds all 8 effort levels, clarifies Windows sandbox note):
```html
            <div class="setting-group">
                <label>Effort</label>
                <select autocomplete="off" id="effort-select">
                    <option value="low">low</option>
                    <option value="medium">medium</option>
                    <option value="high">high</option>
                </select>
            </div>
            <div class="setting-group">
                <label>Approval</label>
                <select autocomplete="off" id="approval-select">
                    <option value="disable">disable all tools</option>
                    <option value="read-only">read-only · list/read/search</option>
                    <option value="workspace-write">workspace read/write · restricted commands</option>
                    <option value="ask">ask for every tool operation</option>
                    <option value="autopilot">autopilot · unrestricted</option>
                </select>
            </div>
            <div class="setting-group" style="flex-direction: row; align-items: center; justify-content: space-between;">
                <label for="terminal-sandbox-checkbox" style="margin-bottom:0;">Terminal sandbox</label>
                <input type="checkbox" id="terminal-sandbox-checkbox" style="width:auto;">
            </div>
            <div class="appearance-note">Bubblewrap isolates shell commands only. It disables network access and limits writable host paths to the workspace and private /tmp.</div>
            <div class="setting-group">
                <label>Compression</label>
                <select autocomplete="off" id="compression-select">
                    <option value="gzip">gzip (Default)</option>
                    <option value="zstd">zstd (Fastest)</option>
                    <option value="none">none (uncompressed)</option>
                </select>
            </div>
            <div class="setting-group">
                <label>Max Turns</label>
                <input type="number" id="max-turns-input" min="0" max="500" value="50">
            </div>
```

After:
```html
            <div class="setting-group">
                <label for="effort-select">Effort</label>
                <select autocomplete="off" id="effort-select">
                    <option value="default">default</option>
                    <option value="none">none</option>
                    <option value="minimal">minimal</option>
                    <option value="low">low</option>
                    <option value="medium">medium</option>
                    <option value="high">high</option>
                    <option value="xhigh">xhigh</option>
                    <option value="max">max</option>
                </select>
            </div>
            <div class="setting-group">
                <label for="approval-select">Approval</label>
                <select autocomplete="off" id="approval-select">
                    <option value="disable">disable all tools</option>
                    <option value="read-only">read-only · list/read/search</option>
                    <option value="workspace-write">workspace read/write · restricted commands</option>
                    <option value="ask">ask for every tool operation</option>
                    <option value="autopilot">autopilot · unrestricted</option>
                </select>
            </div>
            <div class="setting-group setting-row">
                <label for="terminal-sandbox-checkbox">Terminal sandbox</label>
                <input type="checkbox" id="terminal-sandbox-checkbox">
            </div>
            <div class="appearance-note">Bubblewrap isolates shell commands only. It disables network access and limits writable host paths to the workspace and private /tmp. Linux only; not supported on Windows.</div>
            <div class="setting-group">
                <label for="compression-select">Compression</label>
                <select autocomplete="off" id="compression-select">
                    <option value="gzip">gzip (Default)</option>
                    <option value="zstd">zstd (Fastest)</option>
                    <option value="none">none (uncompressed)</option>
                </select>
            </div>
```

- **Patch C (JS — `internal/server/server.go:669-733, 810-853, 876-947, 962-1181, 1352, 1679, 1890, 1906-1980`)**:

1. Element refs (after line 669 `const maxTurnsInput = ...`):
```js
        const maxToolCallsInput = document.getElementById('max-tool-calls-input');
        const maxRunSecondsInput = document.getElementById('max-run-seconds-input');
        const maxWorkersInput = document.getElementById('max-workers-input');
        const systemPromptProfileSelect = document.getElementById('system-prompt-profile-select');
        const systemPromptInput = document.getElementById('system-prompt-input');
        const systemPromptSaveBtn = document.getElementById('system-prompt-save-btn');
        const systemPromptStatus = document.getElementById('system-prompt-status');
        const shellBackendSelect = document.getElementById('shell-backend-select');
        const shellBackendSummary = document.getElementById('shell-backend-summary');
        const temperatureInput = document.getElementById('temperature-input');
        const showThoughtsCheckbox = document.getElementById('show-thoughts-checkbox');
        const verboseGeminiCheckbox = document.getElementById('verbose-gemini-checkbox');
        const verboseNVIDIACheckbox = document.getElementById('verbose-nvidia-checkbox');
        const verboseToolsCheckbox = document.getElementById('verbose-tools-checkbox');
        const allowNonWorkspaceCheckbox = document.getElementById('allow-non-workspace-checkbox');
        const mcpEnabledCheckbox = document.getElementById('mcp-enabled-checkbox');
        const disabledToolsInput = document.getElementById('disabled-tools-input');
        const disabledToolGroupsInput = document.getElementById('disabled-tool-groups-input');
        const agentSettingsStatus = document.getElementById('agent-settings-status');
        const skillsSettings = document.getElementById('skills-settings');
        const skillsList = document.getElementById('skills-list');
        const skillsRefreshBtn = document.getElementById('skills-refresh-btn');
        const contextSettings = document.getElementById('context-settings');
        const contextSummary = document.getElementById('context-summary');
        const contextRefreshBtn = document.getElementById('context-refresh-btn');
        const rewindBtn = document.getElementById('rewind-btn');
        const activeQuotaTimers = [];
        function clearChat() {
            while (activeQuotaTimers.length) clearInterval(activeQuotaTimers.pop());
            chat.innerHTML = '';
        }
```

2. Fix mobile toggle button overlapping `"Sessions"` (lines 692–697):

Before:
```js
        function updateToggleBtnPos() {
            sidebarToggleBtn.style.left = mobileSidebarQuery.matches || sidebarCollapsed ? '12px' : 'calc(clamp(224px, 24vw, 280px) + 12px)';
            sidebarBackdrop.hidden = !mobileSidebarQuery.matches || sidebarCollapsed;
            sidebar.classList.toggle('mobile-open', mobileSidebarQuery.matches && !sidebarCollapsed);
            sidebar.classList.toggle('collapsed', !mobileSidebarQuery.matches && sidebarCollapsed);
        }
```

After:
```js
        function updateToggleBtnPos() {
            const mobile = mobileSidebarQuery.matches;
            if (mobile && !sidebarCollapsed) {
                sidebarToggleBtn.style.left = 'auto';
                sidebarToggleBtn.style.right = '6px';
            } else {
                sidebarToggleBtn.style.right = 'auto';
                sidebarToggleBtn.style.left = mobile || sidebarCollapsed ? '12px' : 'calc(clamp(224px, 24vw, 280px) + 12px)';
            }
            sidebarBackdrop.hidden = !mobile || sidebarCollapsed;
            sidebar.classList.toggle('mobile-open', mobile && !sidebarCollapsed);
            sidebar.classList.toggle('collapsed', !mobile && sidebarCollapsed);
        }
```

3. Fix textarea auto-shrink & Enter steering (lines 719–733):

Before:
```js
        // Auto-growing textarea
        promptInput.oninput = () => {
            if (promptInput.value.includes('\n') || promptInput.scrollHeight > promptInput.clientHeight) {
                promptInput.style.height = 'auto';
                promptInput.style.height = Math.min(promptInput.scrollHeight, 180) + 'px';
            }
        };

        // Shift+Enter support
        promptInput.onkeydown = (e) => {
            if (e.key === 'Enter' && !e.shiftKey) {
                e.preventDefault();
                form.requestSubmit();
            }
        };
```

After:
```js
        promptInput.oninput = () => {
            promptInput.style.height = 'auto';
            promptInput.style.height = Math.min(promptInput.scrollHeight, 180) + 'px';
        };

        async function steerCurrentPrompt() {
            const text = promptInput.value.trim();
            if (!text) return;
            promptInput.value = '';
            promptInput.style.height = 'auto';
            try {
                const res = await fetch('/api/chat/steer', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({ prompt: text })
                });
                const data = await res.json().catch(() => ({}));
                if (!res.ok || data.error) throw new Error(data.error || 'Could not queue steering message');
                appendMessage('You (queued)', text, 'user');
            } catch (err) {
                appendMessage('Error', err.message, 'error');
            }
        }

        // Shift+Enter inserts newline; Enter steers during an active run.
        promptInput.onkeydown = (e) => {
            if (e.key === 'Enter' && !e.shiftKey) {
                e.preventDefault();
                if (currentAbortController) steerCurrentPrompt();
                else form.requestSubmit();
            }
        };
```

4. Fix wrong CSS class in `renderApprovalRules` (line 946) and avoid `/models` lookup in `refreshApprovalRules` (line 963):

Before:
```js
                row.className = 'scheduler-task-row';
```
After:
```js
                row.className = 'command-rule-row';
```

Before:
```js
            const res = await fetch('/api/settings');
```
After:
```js
            const res = await fetch('/api/settings?models=0');
```

5. Replace `chat.innerHTML = ''` in delete/resume/new handlers with `clearChat()`, and alert on non-OK responses.

6. Replace `loadSettings` + the 12 individual `onchange` handlers (lines 997–1181) with a lean `loadSettings(opts)` + `saveSettings(payload, opts)` + `bindIntSetting(...)` (net code reduction and adds error checking on every control):

Before: lines `997–1181` (plus `themeSelect.onchange` line 818 & `appearanceResetBtn.onclick` line 852 calling `loadSettings()` → change those two to `loadSettings({ reloadChat: false, models: false })` and `saveAppearance` catch at line 803 to `loadSettings({ reloadChat: false, models: false })`).

After:
```js
        async function loadSettings(opts) {
            const options = opts || {};
            const reloadChat = options.reloadChat !== false;
            const includeModels = options.models !== false;
            try {
                const res = await fetch(includeModels ? '/api/settings' : '/api/settings?models=0');
                if (!res.ok) return;
                const cfg = await res.json();
                currentWorkspace = cfg.workspace;
                workspaceInfo.textContent = cfg.workspace || '-';
                currentSessionId = cfg.sessionId;
                providerSelect.value = cfg.modelProvider || 'gemini';
                localModelBaseURLInput.value = cfg.modelBaseURL || 'http://127.0.0.1:11434/v1';
                localModelURLGroup.hidden = providerSelect.value !== 'openai-compatible';
                agentRoleSelect.innerHTML = '';
                for (const role of (cfg.agentRoles || [])) {
                    const option = document.createElement('option');
                    option.value = role.name;
                    option.textContent = role.name + ' — ' + role.description;
                    option.title = role.description;
                    agentRoleSelect.appendChild(option);
                }
                agentRoleSelect.value = cfg.agentRole || 'default';
                if (includeModels || modelSelect.options.length === 0) {
                    modelSelect.innerHTML = '';
                    for (const m of (cfg.models || [])) {
                        const opt = document.createElement('option');
                        opt.value = m;
                        opt.textContent = m;
                        if (m === cfg.model) opt.selected = true;
                        modelSelect.appendChild(opt);
                    }
                } else if (cfg.model) {
                    modelSelect.value = cfg.model;
                }
                effortSelect.value = cfg.effort || 'default';
                const localTheme = cfg.theme || 'dark';
                themeSelect.value = localTheme;
                document.body.setAttribute('data-theme', localTheme);
                syncThemeMatrix();
                applyWebAppearance(cfg);
                let approvalVal = cfg.approvalMode;
                if (approvalVal === 'disabled') approvalVal = 'disable';
                if (approvalVal === 'workspace') approvalVal = 'workspace-write';
                if (approvalVal === 'auto' || approvalVal === 'unrestricted') approvalVal = 'autopilot';
                approvalSelect.value = approvalVal;
                terminalSandboxCheckbox.checked = Boolean(cfg.enableTerminalSandbox);
                if (cfg.compression) compressionSelect.value = cfg.compression;
                if (typeof cfg.maxTurns === 'number') maxTurnsInput.value = cfg.maxTurns;
                if (typeof cfg.maxToolCalls === 'number') maxToolCallsInput.value = cfg.maxToolCalls;
                if (typeof cfg.maxRunSeconds === 'number') maxRunSecondsInput.value = cfg.maxRunSeconds;
                if (typeof cfg.maxWorkers === 'number') maxWorkersInput.value = cfg.maxWorkers;
                if (cfg.verbosity) verbositySelect.value = cfg.verbosity;
                if (typeof cfg.trajectory === 'boolean') trajectoryCheckbox.checked = cfg.trajectory;
                if (typeof cfg.showStatus === 'boolean') showStatusCheckbox.checked = cfg.showStatus;
                showThoughtsCheckbox.checked = Boolean(cfg.showThoughts);
                verboseGeminiCheckbox.checked = Boolean(cfg.verboseGemini);
                verboseNVIDIACheckbox.checked = Boolean(cfg.verboseNVIDIA);
                verboseToolsCheckbox.checked = Boolean(cfg.verboseTools);
                allowNonWorkspaceCheckbox.checked = Boolean(cfg.allowNonWorkspaceAccess);
                mcpEnabledCheckbox.checked = Boolean(cfg.mcpEnabled);
                temperatureInput.value = cfg.temperature || 'default';
                disabledToolsInput.value = cfg.disabledTools || '';
                disabledToolGroupsInput.value = cfg.disabledToolGroups || '';
                shellBackendSelect.value = cfg.shellBackend || 'auto';
                shellBackendSummary.textContent = cfg.shellBackendSummary ? 'Effective: ' + cfg.shellBackendSummary : '';
                systemPromptProfileSelect.innerHTML = '';
                const customOpt = document.createElement('option');
                customOpt.value = '';
                customOpt.textContent = '(custom / none)';
                systemPromptProfileSelect.appendChild(customOpt);
                for (const p of (cfg.systemPromptProfiles || [])) {
                    const opt = document.createElement('option');
                    opt.value = p;
                    opt.textContent = p;
                    systemPromptProfileSelect.appendChild(opt);
                }
                systemPromptProfileSelect.value = cfg.systemPromptProfile || '';
                systemPromptInput.value = cfg.systemPrompt || '';
                renderApprovalRules(cfg.approvalRules || []);

                if (reloadChat) {
                    clearChat();
                    if (cfg.messages) {
                        for (const m of cfg.messages) appendHistoryItem(m);
                    }
                    loadSessions();
                }
            } catch (e) {}
        }
        loadSettings();

        async function saveSettings(payload, opts) {
            const options = opts || {};
            try {
                const res = await fetch('/api/settings', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(payload)
                });
                const data = await res.json().catch(() => ({}));
                if (!res.ok || data.error) throw new Error(data.error || 'Could not save settings');
                if (options.statusEl) options.statusEl.textContent = options.okText || 'Saved';
                if (options.reload) await loadSettings(options.reload);
                return true;
            } catch (err) {
                if (options.statusEl) options.statusEl.textContent = err.message;
                else window.alert(err.message);
                await loadSettings({ reloadChat: false, models: false });
                return false;
            }
        }

        function bindIntSetting(input, key, minVal, maxVal) {
            input.onchange = () => {
                const raw = input.value.trim();
                const val = /^\d+$/.test(raw) ? Number(raw) : NaN;
                if (isNaN(val) || val < minVal || (maxVal !== null && val > maxVal)) {
                    agentSettingsStatus.textContent = key + ' must be ' + minVal + (maxVal !== null ? '–' + maxVal : '+');
                    loadSettings({ reloadChat: false, models: false });
                    return;
                }
                const payload = {};
                payload[key] = val;
                saveSettings(payload, { statusEl: agentSettingsStatus });
            };
        }

        providerSelect.onchange = async () => {
            localModelURLGroup.hidden = providerSelect.value !== 'openai-compatible';
            const payload = { modelProvider: providerSelect.value };
            if (providerSelect.value === 'openai-compatible') {
                payload.modelBaseURL = localModelBaseURLInput.value.trim() || 'http://127.0.0.1:11434/v1';
            }
            if (await saveSettings(payload, { reload: { reloadChat: false, models: true } })) openConfiguration();
        };
        localModelBaseURLInput.onchange = () => {
            const endpoint = localModelBaseURLInput.value.trim() || 'http://127.0.0.1:11434/v1';
            localModelBaseURLInput.value = endpoint;
            saveSettings({ modelBaseURL: endpoint }, { reload: { reloadChat: false, models: true } });
        };
        agentRoleSelect.onchange = () => saveSettings({ agentRole: agentRoleSelect.value });
        modelSelect.onchange = () => saveSettings({ model: modelSelect.value });
        effortSelect.onchange = () => saveSettings({ effort: effortSelect.value });
        terminalSandboxCheckbox.onchange = () => saveSettings({ enableTerminalSandbox: terminalSandboxCheckbox.checked });
        approvalSelect.onchange = () => saveSettings({ approvalMode: approvalSelect.value });
        compressionSelect.onchange = () => saveSettings({ compression: compressionSelect.value });
        verbositySelect.onchange = () => saveSettings({ verbosity: verbositySelect.value });
        trajectoryCheckbox.onchange = () => saveSettings({ trajectory: trajectoryCheckbox.checked });
        showStatusCheckbox.onchange = () => saveSettings({ showStatus: showStatusCheckbox.checked });
        bindIntSetting(maxTurnsInput, 'maxTurns', 0, 500);
        bindIntSetting(maxToolCallsInput, 'maxToolCalls', 0, null);
        bindIntSetting(maxRunSecondsInput, 'maxRunSeconds', 0, null);
        bindIntSetting(maxWorkersInput, 'maxWorkers', 2, 4);
        shellBackendSelect.onchange = () => saveSettings({ shellBackend: shellBackendSelect.value }, { statusEl: agentSettingsStatus, reload: { reloadChat: false, models: false } });
        temperatureInput.onchange = () => saveSettings({ temperature: temperatureInput.value.trim() || 'default' }, { statusEl: agentSettingsStatus });
        showThoughtsCheckbox.onchange = () => saveSettings({ showThoughts: showThoughtsCheckbox.checked }, { statusEl: agentSettingsStatus, reload: { reloadChat: false, models: false } });
        verboseGeminiCheckbox.onchange = () => saveSettings({ verboseGemini: verboseGeminiCheckbox.checked }, { statusEl: agentSettingsStatus, reload: { reloadChat: false, models: false } });
        verboseNVIDIACheckbox.onchange = () => saveSettings({ verboseNVIDIA: verboseNVIDIACheckbox.checked }, { statusEl: agentSettingsStatus, reload: { reloadChat: false, models: false } });
        verboseToolsCheckbox.onchange = () => saveSettings({ verboseTools: verboseToolsCheckbox.checked }, { statusEl: agentSettingsStatus });
        allowNonWorkspaceCheckbox.onchange = () => saveSettings({ allowNonWorkspaceAccess: allowNonWorkspaceCheckbox.checked }, { statusEl: agentSettingsStatus });
        mcpEnabledCheckbox.onchange = () => saveSettings({ mcpEnabled: mcpEnabledCheckbox.checked }, { statusEl: agentSettingsStatus });
        disabledToolsInput.onchange = () => saveSettings({ disabledTools: disabledToolsInput.value }, { statusEl: agentSettingsStatus });
        disabledToolGroupsInput.onchange = () => saveSettings({ disabledToolGroups: disabledToolGroupsInput.value }, { statusEl: agentSettingsStatus });
        systemPromptProfileSelect.onchange = () => {
            if (!systemPromptProfileSelect.value) return;
            saveSettings({ systemPromptProfile: systemPromptProfileSelect.value }, { statusEl: systemPromptStatus, okText: 'Profile loaded', reload: { reloadChat: false, models: false } });
        };
        systemPromptSaveBtn.onclick = () => saveSettings({ systemPrompt: systemPromptInput.value }, { statusEl: systemPromptStatus, okText: 'Prompt saved', reload: { reloadChat: false, models: false } });
        systemPromptInput.onkeydown = (e) => {
            if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
                e.preventDefault();
                systemPromptSaveBtn.click();
            }
        };
        rewindBtn.onclick = async () => {
            const res = await fetch('/api/sessions/rewind', { method: 'POST' });
            const data = await res.json().catch(() => ({}));
            if (!res.ok || data.error) { window.alert(data.error || 'Could not rewind'); return; }
            appendMessage('Status', 'Rewound last turn in active model context.', 'tool');
        };
        async function refreshSkills() {
            skillsList.replaceChildren();
            try {
                const res = await fetch('/api/skills');
                if (!res.ok) throw new Error('Could not load skills');
                const items = await res.json();
                for (const s of (items || [])) {
                    const row = document.createElement('label');
                    row.className = 'skill-row';
                    const cb = document.createElement('input');
                    cb.type = 'checkbox';
                    cb.checked = Boolean(s.active);
                    cb.style.width = 'auto';
                    cb.onchange = async () => {
                        const r = await fetch('/api/skills/toggle', {
                            method: 'POST',
                            headers: { 'Content-Type': 'application/json' },
                            body: JSON.stringify({ name: s.name })
                        });
                        if (!r.ok) { cb.checked = !cb.checked; const d = await r.json().catch(() => ({})); window.alert(d.error || 'Toggle failed'); }
                    };
                    const text = document.createElement('span');
                    text.textContent = s.name + ' [' + (s.source || 'user') + ']';
                    const desc = document.createElement('small');
                    desc.textContent = s.description || '';
                    text.appendChild(desc);
                    row.appendChild(cb);
                    row.appendChild(text);
                    skillsList.appendChild(row);
                }
            } catch (err) { skillsList.textContent = err.message; }
        }
        async function refreshContext() {
            try {
                const res = await fetch('/api/context');
                if (!res.ok) throw new Error('Could not load context');
                const d = await res.json();
                const lines = [
                    'Shell: ' + (d.shellBackend || 'unknown'),
                    'Context window: ' + (d.windowTokens > 0 ? d.windowTokens + ' (' + d.windowSource + ')' : 'unknown'),
                    'Input budget: ' + (d.inputBudgetTokens || 0) + ' · remaining: ' + (d.remainingTokens || 0),
                    'Last input tokens: ' + (d.lastInputTokens !== null && d.lastInputTokens !== undefined ? d.lastInputTokens : 'not reported'),
                    'Active messages: ' + (d.activeMessages || 0) + ' · compactions: ' + (d.compactions || 0),
                    'Queued steering: ' + ((d.pendingSteering || []).length)
                ];
                if (d.lastRequest && d.lastRequest.requestJsonBytes) {
                    lines.push('Last request JSON: ' + d.lastRequest.requestJsonBytes + ' B (tools: ' + d.lastRequest.builtinToolCount + ' builtin / ' + d.lastRequest.mcpToolCount + ' MCP)');
                }
                if (d.usageTotals && d.usageTotals.responses) {
                    lines.push('Session totals: ' + d.usageTotals.responses + ' resp · in ' + d.usageTotals.inputTokens + ' · out ' + d.usageTotals.outputTokens);
                }
                contextSummary.textContent = lines.join('\n');
            } catch (err) { contextSummary.textContent = err.message; }
        }
        skillsSettings.addEventListener('toggle', () => { if (skillsSettings.open) refreshSkills(); });
        skillsRefreshBtn.onclick = refreshSkills;
        contextSettings.addEventListener('toggle', () => { if (contextSettings.open) refreshContext(); });
        contextRefreshBtn.onclick = refreshContext;
```

7. Keep `promptInput` enabled during streaming so steering works (line 1679 & 1977), track quota timer (line 1890), check `if (!res.ok)` and flush trailing SSE line (lines 1908–1956):

Before (line 1679):
```js
            promptInput.disabled = true;
```
After:
```js
            promptInput.placeholder = 'Queue steering message… (Enter to steer)';
```

Before (line 1890):
```js
                    timer = setInterval(updateCountdown, 1000);
```
After:
```js
                    timer = setInterval(updateCountdown, 1000);
                    activeQuotaTimers.push(timer);
```

Before (lines 1908–1957):
```js
                const res = await fetch('/api/chat', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({ prompt }),
                    signal: currentAbortController.signal
                });

                const reader = res.body.getReader();
                const decoder = new TextDecoder();
                let buffer = '';

                while (true) {
                    const { value, done } = await reader.read();
                    if (done) break;
                    buffer += decoder.decode(value, { stream: true });
                    const lines = buffer.split('\n');
                    buffer = lines.pop();

                    for (const line of lines) {
                        if (line.startsWith('data: ')) {
                            try {
                                const data = JSON.parse(line.substring(6));
                                if (data.text) {
                                    rawMarkdown += data.text;
                                    contentSpan.textContent += data.text;
                                    chat.scrollTop = chat.scrollHeight;
                                }
                                if (data.toolPhase) {
                                    addToolActivity(data);
                                }
                                if (data.workerPhase) {
                                    addWorkerActivity(data);
                                }
                                if (data.thought) {
                                    addThought(data.thought);
                                }
                                if (data.error) {
                                    if (data.quotaExhausted) {
                                        modelQuotaError = data;
                                        const model = data.quotaModel || 'the selected model';
                                        rawMarkdown += '\n\n[Model quota exhausted for ' + model + '. The provider reset estimate and countdown are shown below.]';
                                    } else {
                                        rawMarkdown += '\n[Error: ' + data.error + ']';
                                    }
                                }
                            } catch (err) {}
                        }
                    }
                }
```

After:
```js
                const res = await fetch('/api/chat', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({ prompt }),
                    signal: currentAbortController.signal
                });
                if (!res.ok) {
                    const errText = await res.text().catch(() => '');
                    let msg = errText || ('HTTP ' + res.status);
                    try { const parsed = JSON.parse(errText); if (parsed.error) msg = parsed.error; } catch (_) {}
                    throw new Error(msg);
                }

                const reader = res.body.getReader();
                const decoder = new TextDecoder();
                let buffer = '';
                const handleSSELine = (line) => {
                    if (!line.startsWith('data: ')) return;
                    try {
                        const data = JSON.parse(line.substring(6));
                        if (data.text) {
                            rawMarkdown += data.text;
                            contentSpan.textContent += data.text;
                            chat.scrollTop = chat.scrollHeight;
                        }
                        if (data.toolPhase) addToolActivity(data);
                        if (data.workerPhase) addWorkerActivity(data);
                        if (data.thought) addThought(data.thought);
                        if (data.error) {
                            if (data.quotaExhausted) {
                                modelQuotaError = data;
                                const model = data.quotaModel || 'the selected model';
                                rawMarkdown += '\n\n[Model quota exhausted for ' + model + '. The provider reset estimate and countdown are shown below.]';
                            } else {
                                rawMarkdown += '\n[Error: ' + data.error + ']';
                            }
                        }
                    } catch (err) {}
                };

                while (true) {
                    const { value, done } = await reader.read();
                    if (done) break;
                    buffer += decoder.decode(value, { stream: true });
                    const lines = buffer.split('\n');
                    buffer = lines.pop();
                    for (const line of lines) handleSSELine(line);
                }
                if (buffer.trim()) handleSSELine(buffer);
```

Before (line 1977):
```js
                promptInput.disabled = false;
```
After:
```js
                promptInput.placeholder = 'Message agy-open... (Shift+Enter for newline)';
```

- **Verify**: `go build ./... && go test ./internal/server/...` (includes `TestConfigurationMarkupHasUniqueIDsAndOrganizedControls` and `TestInteractiveWebUIAllowsUnlimitedTurns`).

---

#### Finding 9 — [LOW] `http.ListenAndServe` has no `ReadHeaderTimeout`, `cpp` keyword list duplicates `int`, and `resolveWindowsShellExecutable` bad sentinel check

- **Locations**:
  1. `internal/server/server.go:3011` (`Start`):

Before:
```go
	return http.ListenAndServe(addr, mux)
```
After:
```go
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	return srv.ListenAndServe()
```

  2. `internal/server/server.go:1352` (`highlightCodeBlocks`):

Before:
```js
                cpp: "alignas auto bool break case catch char class const constexpr continue decltype default delete do double else enum explicit extern false float for friend goto if inline int int long mutable namespace new noexcept nullptr operator private protected public register return short signed sizeof static struct switch template this throw true try typedef typename union unsigned using virtual void volatile while",
```
After:
```js
                cpp: "alignas auto bool break case catch char class const constexpr continue decltype default delete do double else enum explicit extern false float for friend goto if inline int long mutable namespace new noexcept nullptr operator private protected public register return short signed sizeof static struct switch template this throw true try typedef typename union unsigned using virtual void volatile while",
```

  3. `internal/tools/shell_detect_windows.go:149-158`:
  When `ProgramFiles` or `ProgramFiles(x86)` is empty, `filepath.Join("", "Git", "bin", "bash.exe")` returns `"Git\\bin\\bash.exe"` (relative path!), never `"Git"`, so `candidate != "Git"` is always true.

Before:
```go
		for _, candidate := range []string{
			filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe"),
			filepath.Join(os.Getenv("ProgramFiles(x86)"), "Git", "bin", "bash.exe"),
		} {
			if candidate != "" && candidate != "Git" {
				if _, err := os.Stat(candidate); err == nil {
					return "bash", candidate, nil
				}
			}
		}
```
After:
```go
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
			base := strings.TrimSpace(os.Getenv(env))
			if base == "" {
				continue
			}
			candidate := filepath.Join(base, "Git", "bin", "bash.exe")
			if _, err := os.Stat(candidate); err == nil {
				return "bash", candidate, nil
			}
		}
```

- **Verify**: `go build ./... && GOOS=windows GOARCH=amd64 go vet ./internal/tools/... && go test ./internal/server/... ./internal/tools/...`

---

#### Finding 10 — [LOW] Add unit test coverage for new `ChatRequest` fields and Agent settings markup

- **Location**: `internal/server/server_test.go` (append after `TestConfigurationMarkupHasUniqueIDsAndOrganizedControls`).
- **Patch**:

```go
func TestChatRequestDecodesAgentSettings(t *testing.T) {
	raw := `{"systemPrompt":"","showThoughts":true,"shellBackend":"pwsh","maxToolCalls":0,"maxRunSeconds":600,"maxWorkers":4}`
	var req ChatRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("decode agent settings: %v", err)
	}
	if req.SystemPrompt == nil || *req.SystemPrompt != "" {
		t.Fatalf("systemPrompt = %v, want pointer to empty string", req.SystemPrompt)
	}
	if req.ShowThoughts == nil || !*req.ShowThoughts {
		t.Fatalf("showThoughts = %v, want true", req.ShowThoughts)
	}
	if req.ShellBackend != "pwsh" {
		t.Fatalf("shellBackend = %q, want pwsh", req.ShellBackend)
	}
	if req.MaxToolCalls == nil || *req.MaxToolCalls != 0 ||
		req.MaxRunSeconds == nil || *req.MaxRunSeconds != 600 ||
		req.MaxWorkers == nil || *req.MaxWorkers != 4 {
		t.Fatalf("limits decoded unexpectedly: calls=%v secs=%v workers=%v",
			req.MaxToolCalls, req.MaxRunSeconds, req.MaxWorkers)
	}
}

func TestInteractiveWebUIExposesAgentSettingsAndControls(t *testing.T) {
	for _, required := range []string{
		`id="agent-settings"`,
		`id="system-prompt-input"`,
		`id="system-prompt-profile-select"`,
		`id="show-thoughts-checkbox"`,
		`id="shell-backend-select"`,
		`id="max-tool-calls-input"`,
		`id="max-run-seconds-input"`,
		`id="max-workers-input"`,
		`/api/chat/steer`,
		`/api/context`,
		`/api/skills`,
		`/api/sessions/rewind`,
		`row.className = 'command-rule-row'`,
	} {
		if !strings.Contains(htmlUI, required) {
			t.Errorf("interactive UI missing %q", required)
		}
	}
	if strings.Contains(htmlUI, "scheduler-task-row") {
		t.Error("interactive UI still references missing scheduler-task-row class")
	}
}
```
- **Verify**: `go test -v ./internal/server/...`

---

### 3. Not Implemented / Deliberately Out of Scope

- `internal/server/server.go` does not attach `taskScheduler.SetApprovalHandler(...)`; scheduled LLM tasks under `agy serve` therefore fail closed (`Confirm == nil`). Deliberately unchanged because `server_test.go` asserts scheduled-task management remains TUI-only.
- `internal/server/server.go` still duplicates CSS rules between lines 174–297 and 384–421 (`body`, `.sidebar`, `form`, `textarea`, `button.send-btn`); folding those together is pure cleanup and safe to defer until after functional patches land.
- `go.windows7.mod` is referenced in `docs/review-own-2026-12-20.md` (not included in the attached text), so run the `-modfile=go.windows7.mod` step only where that file is present in the checkout.

### 4. Full Verification Command Sequence

```sh
gofmt -w internal/agent/agent.go internal/server/server.go internal/server/server_test.go internal/tools/tools.go internal/tools/shell_detect_windows.go
go build ./...
go vet ./...
go test ./...
GOOS=windows GOARCH=amd64 go build ./...
GOOS=windows GOARCH=amd64 go vet ./...
```