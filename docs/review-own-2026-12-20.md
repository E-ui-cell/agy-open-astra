# Independent Review & Change Log — `agy-open-astra` (astra branch)

This is my own review of the `agy-open-astra-astra` snapshot, performed after the
"hydrogen" review, with both applied. It covers: (A) what the hydrogen review
found that I verified and applied, (B) new findings of my own review with their
fixes, (C) explicit non-goals still open, and (D) the verification matrix.

Baseline before changes: Linux build/tests green, Windows cross-compile green.

---

## A. Hydrogen review — applied fixes (verified against source first)

All items below were confirmed in the source before patching; none were applied blindly.

| # | Fix | Files |
|---|-----|-------|
| 1 | **Native Win7 clipboard** (CF_UNICODETEXT via user32/kernel32, retry on busy, size-guarded; wl-copy/xclip/xsel kept on Linux) and wiring of `paste()` / `copyLast()` | `internal/tui/clipboard_windows.go`, `clipboard_other.go`, `tui.go` |
| 2 | **ConHost burst-paste protection**: `GetNumberOfConsoleInputEvents` + burst drain; pasted newlines emit `\x1b[200~…\x1b[201~` so paste is one undoable insert and never submits; short bursts (fast menu typing) still pass through as raw keys | `internal/tui/terminal_input_windows.go` |
| 3 | **Alt+\<letter\> on Windows** (`ALT+P/O/B/F/D/Z/Y` now emit `\x1b<key>`; AltGr Ctrl+Alt excluded) and **`Alt+P` on all platforms** (missing `case 'p','P'` in `readEscape`) | `terminal_input_windows.go`, `tui.go` |
| 4 | **OAuth browser on Windows** (`rundll32 url.dll,FileProtocolHandler`, https-only guard) and **proxy fixes**: `refresh()`/`fetchUserInfo()` now use `oauthHTTPClient` (proxy-aware); `openai` + `openaicompat` transports set `Proxy = auth.ProxyForRequest` | `internal/auth/browser_windows.go`, `browser_other.go`, `oauth.go`, `openai/client.go`, `openaicompat/client.go` |
| 5 | **Windows process-tree cleanup**: Job Objects with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, `CREATE_BREAKAWAY_FROM_JOB` with Win7 non-nested-job fallback, `CTRL_BREAK_EVENT` interrupt; build tag `!linux && !windows` for the fallback file; execution path now starts every tool command through `startTrackedCommand` + `KillTree()` on cancel/timeout | `internal/tools/process_windows.go`, `process_other.go`, `process_linux.go`, `tools.go` |
| 6 | **Windows workspace policy split**: `platformWorkspaceCommands` (dir/type/findstr/where/attrib/...), `exec.LookPath` instead of `/usr/bin`, Windows-safe restricted environment (SYSTEMROOT/COMSPEC/PATHEXT...), case-insensitive containment check in `safe()`, `.exe`-stripped lowercase command names, Windows destructive/lifecycle regexes (`del`/`rd`/`rmdir`/`format`/`diskpart`/`reg add|delete`/`Remove-Item`/`Stop-Process`/`taskkill`/`shutdown /s /r /h`/`Stop-Computer`), git `core.hooksPath=NUL` on Windows (native git rejects `/dev/null`) | `workspace_policy_windows.go`, `workspace_policy_other.go`, `tools.go`, `agent/teamwork.go` |
| 7 | **Single-source settings metadata**: `config.Setting` gained `Category/Default/RequiresRestart/Secret`; `config.SettingCategories()` is the one source of truth; TUI `settingsGroups` is now derived from it (hand-written category map deleted); settings overlays show category descriptions and support `/` search over key+label+description via per-row search hints | `internal/config/settings.go`, `config.go`, `internal/tui/tui.go`, `overlay_search.go` |
| 8 | **Tool switchboard**: `config.DisabledTools` / `DisabledToolGroups` (+ `ToolGroup`, `IsToolDisabled`, settings entries and validation); enforcement in `agent.toolUnavailableReason()` gates **both** model advertisement (`declarationsAsToolsWithMCP`) and execution (`callToolWithMCPActivation`); kept strictly separate from approval modes | `config.go`, `settings.go`, `internal/agent/agent.go` |
| 9 | **Atomic `edit_file`**: optional `expected_sha256` precondition (`STALE_FILE` rejection), NUL-byte binary refusal, UTF-8 BOM + CRLF/LF detection and preservation, temp-file + fsync + rename replacement, hash-before/after summary; schema wording kept inside the existing payload budget | `internal/tools/edit_atomic.go`, `tools.go`, `agent.go` |
| 10 | **Typed thought events**: non-streaming path emits `Event{Kind:"thought"}` when an event sink is attached (fallback to the old `[thought]` line otherwise); streaming adapters (`gemini/stream.go`, `gemini/aistudio.go`, `openaicompat`) route thought deltas through a context-carried `WithThoughtSink`/`EmitThought` so they never mix into the answer stream; TUI renders them as separate dimmed rows in both modes | `internal/agent/agent.go`, `internal/gemini/thought_sink.go`, `stream.go`, `aistudio.go`, `openaicompat/client.go`, `tui.go` |
| 11 | **Hygiene**: `bytes.IndexByte` in `terminal_output_windows.go`; `stripANSI()` extended with CSI finals `d E F G h l` + OSC stripping; wiki NVIDIA max-output-tokens default corrected to 32768; `gofmt` applied to every touched file | `terminal_output_windows.go`, `tui.go`, `wiki/Providers-and-Authentication.md` |
| 12 | **CI**: committed `go.windows7.sum` matching `go.windows7.mod` (root cause of the red `windows-native` job in the issue thread: module-graph swap without matching checksums); cross-compile steps no longer need `-mod=mod`; new `windows-native` job (Go 1.20.14 on windows-latest): vet + full tests + build | `go.windows7.sum`, `.github/workflows/ci.yml` |

Notes where I deviated from hydrogen:
- **Process tree**: hydrogen's `startCommandInJob` mutated `cmd.SysProcAttr` without
  integrating into the execution path. I wired it in properly via
  `startTrackedCommand` (`trackedProcess`) so Job Objects actually cover tool
  commands, and `KillTree()` runs from the existing cancel watcher.
- **Burst paste**: hydrogen's burst loop could swallow a non-paste key that
  arrived inside a paste burst; I end the burst and pass that key through raw
  after the paste frame.

---

## B. My own findings and fixes (beyond hydrogen)

### B1. NVIDIA reasoning effort: on/off models rejected `/effort low|medium|high` — and Qwen was unsupported entirely

Root cause (my review, `internal/openaicompat/client.go`):
- `nvidiaModelOption` had **no qwen entry at all** → `ReasoningKnown=false` → any
  explicit effort failed the pre-flight with `no verified reasoning-effort
  mapping for NVIDIA model "qwen/…"` (hard error, request aborted), and with
  `/effort default` nothing was sent — thinking could never be toggled.
- The on/off models (`nemotron-3.5-bolt`, `nano-omni`, `gemma-4-31b`) listed
  `SupportedEfforts = {none, high}` → `/effort low` errored even though the
  upstream model simply has a thinking switch.

Fix (full-provider support):
- **Qwen3/Qwen4 family** added via prefix match: thinking is an on/off switch
  (`chat_template_kwargs.enable_thinking`); every non-`none` level (low/medium/
  high/xhigh/max) enables thinking, `none` disables it; default `high`.
- **On/off-only models** now accept all graded levels (they translate to on);
  `none` still means off. `/effort` no longer errors for them.
- `openai/gpt-oss-120b` added next to gpt-oss-20b (same `reasoning_effort` enum).
- Documented the on/off translation in `wiki/Getting-Started.md`.
- Tests: 7 new cases in `TestAPIProviderReasoningMappingsAreModelSpecific`
  (qwen4 high/low/none, qwen3 medium, gpt-oss-120b low, bolt low→on).

### B2. No image support anywhere — added `read_graphics` (screenshots/pictures)

My review found `gemini.Part` had no inline-data support, no provider could
send images, and `read_file` is text-only. Implemented end-to-end:

- **Tool**: `read_graphics(path)` — magic-byte sniffing (PNG/JPEG/GIF/WebP/BMP),
  8 MiB bound, header-only dimension parsing (no image dependency added),
  read-only classification, permission-gated.
- **Envelope**: `gemini.Blob` + `Part.InlineData`; tool results carry
  `ImageData/ImageMime`; the agent attaches the image as a user-role content
  part right after the tool response (both normal and Live paths).
- **Providers**: gemini native (inlineData, automatic), OpenAI-compatible/
  OpenRouter/Groq/NVIDIA (content-parts array with `image_url` data URLs),
  OpenAI Responses API (`input_image` items). AI Studio degrades honestly with
  a visible note (no verified inline-image step in the Interactions path).
- **Payload safety**: older images are trimmed from requests (newest 3 kept,
  older ones replaced by a short placeholder) so long screenshot-heavy
  sessions cannot bloat every subsequent payload.
- Tool count/schema-budget tests updated; 5 new tests.

### B3. Input was dead while a task ran — added Cline-style steering + message queue

The TUI silently dropped typing/Enter while `working`, and the agent enforces
single-flight runs. Implemented:

- **Agent**: `QueueUserMessage` / `PendingUserMessages` and a turn-boundary
  drain that appends queued messages as real user turns (persisted to session
  history) before the next model call, emitting `Event{Kind:"steered"}`.
- **TUI**: typing, backspace, ctrl-d/ctrl-k/ctrl-u/ctrl-w, yank, transpose,
  and paste now work while a task runs; **Enter queues** the message (shown as
  `> message` + confirmation row); Ctrl+C still cancels; messages queued after
  the run finished are resubmitted as fresh prompts, oldest first.
- Steering text is plain user text (slash-command routing deliberately stays
  submit-only).

### B4. Stub / misleading slash commands — removed

Removed (all were non-functional or lied in their description): `/add-dir`,
`/artifact` (was just `/diff`), `/btw` (was `/boost` in disguise), `/browser`,
`/credits`, `/fork`+`/branch` (wiped context, did not fork), `/plugin`+
`/plugins`, `/quota`, `/record`, `/remote-control`, `/rename` (printed success,
never persisted), `/voice`, and the `/statusline delete|reset` pseudo-subcommands.
Registry, descriptions, completion, mention-commands, tests, Repl help line and
the wiki command table were all updated to match. Added **`/shell [backend]`**
(see B6).

### B5. Payload/provider efficiency audit (user ask: "not bloating the payload")

Verified (no change needed): tool schemas are budget-enforced by tests
(`< 3200` bytes for 10 tools, descriptions `≤ 1020`), the default system prompt
is ~1.3 KB, thought summaries never enter model history, tool outputs are
offloaded to artifacts, and slash-command documentation is TUI-only (never sent
to the model). New: image trimming (B2) and the audit-trimmed tool descriptions
after adding `read_graphics`/`expected_sha256`.

One deliberate non-change: AI Studio always sends the native
`code_execution`/`google_search`/`url_context` trio. My review initially
flagged this as bloat, but it is documented behavior (`wiki/Providers-and-…`)
and pinned by tests; removing it would silently change grounding behavior. Left
as-is and noted here as a conscious tradeoff.

Also found and fixed: `go.mod` carried an unused `golang.org/x/term` requirement
(no importer anywhere) — `go mod tidy` removed it; transports already set sane
keep-alive limits; proxies were the real gap (fixed in A4).

### B6. Shell always `cmd.exe` on Windows — backend selection with ancestry detection

- `internal/tools/shell_detect_windows.go`: `CreateToolhelp32Snapshot` +
  `Process32FirstW/NextW` ancestry walk, skipping `conhost.exe`/`openconsole.exe`/
  `winpty-agent.exe`; `cmd.exe`/`explorer.exe` → **cmd**, `powershell.exe` →
  **powershell**, `pwsh.exe` → **pwsh**, `bash.exe`/`sh.exe` → **bash**
  (Git Bash preferred over the System32 WSL shim); fallback **cmd**.
- `newShellCommand` builds per-backend invocations: `cmd /d /c`,
  `powershell/pwsh -NoProfile -NonInteractive -Command` with a **PS 2.0-safe
  UTF-8 prefix** (`New-Object System.Text.UTF8Encoding $false`, no `::new()`),
  `bash -c`. Interactive `openShell()` honors the same backend.
- Config: `shellBackend` setting (auto|cmd|powershell|pwsh|bash, validated),
  `--shell` CLI override, `/shell [backend]` command, backend shown in
  `/sandbox` status. Non-Windows keeps `sh -c` (bash honored if selected;
  Windows-only backends fail with a clear error).

### B7. Smaller own findings (fixed)

- `openBrowser` accepted any URI scheme (Linux path) — Windows variant refuses
  non-HTTP(S) sign-in URLs.
- Settings overlays had search explicitly disabled — enabled with metadata
  hints (key/label/description) so `/` finds settings the visible row doesn't
  contain.
- Windows input reader returned raw `\r` for Return inside bursts — now
  classified as paste-capable (covered by A2).

---

## C. Open items (not done in this pass — no silent partial implementations)

- **Persistent shell sessions** (issue §6): backend selection, detection and
  per-backend invocation are in; the stateful session manager (framed protocol,
  CWD/env persistence, single-command cancel) is not.
- **`find_files` tool, `search` glob/literal/context extensions, `apply_patch`**
  (issue §8): not implemented; `edit_file` hardening is.
- **TUI decomposition** (issue §1): only targeted extraction happened
  (`steering.go`, clipboard, shell policy). `tui.go` remains large; no risky
  big-bang split.
- **Tools screen overlay** (`/tools` UI): enforcement and settings entries
  exist; no dedicated catalog screen yet.
- **Collapsible thought blocks**: typed events + separate rows exist; per-block
  collapse/expand interaction is not implemented.
- **Editing an already-sent user message** (Cline's message edit) is not
  implemented; steering (live follow-up) and the post-run queue are.
- ai-studio inline images unsupported (degrades with a visible note).

## D. Verification

```
go build ./...                          OK (linux/amd64, Go 1.23.4)
go vet ./...                            OK
go test ./...                           OK (all packages)
GOOS=windows GOARCH=amd64 go build ./... OK
GOOS=windows GOARCH=amd64 go vet ./...  OK (type-checks windows-only tests)
GOOS=windows GOARCH=amd64 go test -c ./cmd/agy  OK
GOOS=windows GOARCH=amd64 go build -modfile=go.windows7.mod ./cmd/agy  OK (Go 1.20 graph)
GOOS=windows GOARCH=386  go build -modfile=go.windows7.mod ./cmd/agy  OK (GO386=softfloat)
gofmt                                    clean on all touched files
```

New tests: atomic edit (4), read_graphics (3), inline images (2), NVIDIA
reasoning mappings (7 cases), steering (3), settings search behavior (updated),
plus recalibrated count/budget tests.

Go 1.20 compatibility was re-verified after every feature: no `slices`/`maps`/
`cmp` imports and no builtin `min`/`max` were introduced; Win32 usage is limited
to Windows 7-era APIs (clipboard, toolhelp snapshot, job objects, console input).

Approximate change size: 59 files touched, 20 new files, ~3.2k added / ~1.9k
removed lines (includes gofmt normalization of edited files).

---

## E. Second pass — 2026-12-21 (after real-world testing of the patched build)

Field test on Windows 7 surfaced: NVIDIA requests failing with
`400 {"detail":"Function id '…': DEGRADED function cannot be invoked"}` on
nemotron hosts, a `503 content safety screening is temporarily unavailable`
right after attaching an image, word-by-word `[thought]` spam plus the same
thought printed a second time after the answer, and a double
"Loading current model catalog…" on repeated picker opens. All verified
against the TUI transcript and fixed:

| # | Fix | Files |
|---|-----|-------|
| E1 | **Transient 5xx retry** (500/502/503/504): two automatic retries with short bounded backoff (`Retry-After` honored as a minimum), then a provider-labeled error; covers the NVIDIA content-safety 503 and every OpenAI-compatible provider | `internal/openaicompat/client.go` |
| E2 | **NVIDIA DEGRADED / 410 mapping**: `400 DEGRADED function cannot be invoked` (confirmed NVIDIA-side outage on their forums, reproducible with curl) becomes an actionable message — "degraded on NVIDIA's servers… switch to another model with /model"; `410` names the retired model; no useless retry | `internal/openaicompat/client.go` |
| E3 | **Provider-labeled errors**: generic failures now read "NVIDIA API returned 400 …" instead of "local model API returned …" | `internal/openaicompat/client.go` |
| E4 | **Thought rendering rework**: TUI buffers streamed thought deltas and renders ONE dimmed, wrapped block when the answer starts / a tool runs / the turn ends (both line and visual modes); partial thoughts are dropped on interrupt like the answer stream | `internal/tui/tui.go` |
| E5 | **Thought duplication fix**: the agent no longer re-emits the accumulated full thought as a second event after the stream already delivered every delta through the sink (fixes the doubled `[thought] …` block after answers) | `internal/agent/agent.go` |
| E6 | **`read_video` tool**: container sniffing (MP4/MOV/MKV/WebM/AVI/WMV/FLV/TS/MPEG/3GP), `ffprobe` duration, evenly spaced frame extraction via `ffmpeg` (`scale=min(1280,iw):-2`, JPEG q=4, 1–6 frames, default 3), frames attached like `read_graphics`; video bytes never enter the payload; honest ffmpeg-missing error with the Windows 7 build hint; 2 GiB bound; int64 bound for 386 builds | `internal/tools/read_video.go` (new), `tools.go`, `agent.go` |
| E7 | **Vision metadata** (opencode-style): `ModelOption.Vision` with NVIDIA `-vl`/`vision`/qwen-vl heuristics, Groq Llama 4, OpenRouter `input_modalities`; `· vision` tag in the picker; text-only models get a visible warning when a tool attaches an image | `gemini/models.go`, `openaicompat/client.go`, `agent.go` |
| E8 | **read_graphics polish**: oversized-image note (>1 MiB or >2048 px) suggesting a smaller screenshot | `internal/tools/read_graphics.go` |
| E9 | **Model-catalog cache**: reopening the model picker within 5 minutes reuses the loaded catalogue instead of re-fetching (fixes the doubled "Loading current model catalog…") | `internal/tui/tui.go` |
| E10 | **Startup hints**: the tip line now advertises Ctrl+J (newline), Ctrl+G (external prompt editor), and `!` (interactive shell) — the Cline-style editor flow existed but was undiscoverable | `internal/tui/tui.go` |
| E11 | **Web settings uplift**: dynamic effort picker driven by the model's supported levels + default, vision/text-only capability note, thought-summaries toggle (provider-aware), verbose tools, notification bell, Windows shell-backend picker, per-group tool switches (files/search/shell/web/mcp/artifacts), and the full round-trip over `/api/settings` | `internal/server/server.go` |

Verification for this pass:

```
go build ./...                            OK (linux/amd64, Go 1.23.4)
go vet ./...                              OK
go test ./...                             OK (all packages)
GOOS=windows GOARCH=amd64 go build ./...  OK
GOOS=windows GOARCH=amd64 go vet ./...    OK
GOOS=windows GOARCH=amd64 go test -c ./cmd/agy  OK
GOOS=windows GOARCH=amd64 go build -modfile=go.windows7.mod ./cmd/agy  OK (Go 1.20 graph)
GOOS=windows GOARCH=386 GO386=softfloat go build -modfile=go.windows7.mod ./cmd/agy  OK
gofmt                                     clean on every touched file
```

New tests: NVIDIA transient retry/exhaustion (2), DEGRADED/410 mapping (2),
provider error labels (1), streamed-thought dedupe (1), read_video sniffing/
offsets/rejections (4) plus a real ffmpeg end-to-end extraction test that
skips when ffmpeg is absent, NVIDIA/Groq/OpenRouter vision metadata (3),
tool declaration/budget recalibration (11 tools, <3500 schema bytes).
Web round-trip verified live: `agy serve` + `/api/settings` GET/POST for the
new fields, including rejection filtering of unknown tool groups.
