# Local verification checklist for this branch

Run these checks only in a disposable test profile, never against the developer's normal profile. Record the Go version, exact command, and result in `28-12-2026-review.md`. **Do not trigger GitHub Actions or other CI workflows.** Use a Go 1.20 toolchain for compatibility checks; do not claim a check passed unless it actually ran. OAuth token-file tests have been removed. Remaining tests that override `HOME` also override Windows `USERPROFILE`; the legacy config-path test checks that writes stay inside its temporary home.

On Windows PowerShell, establish an isolated profile in the same shell before running Go commands:

```powershell
$testHome = Join-Path $env:TEMP 'agy-open-test-profile'
New-Item -ItemType Directory -Force $testHome | Out-Null
$env:HOME = $testHome
$env:USERPROFILE = $testHome
$env:APPDATA = Join-Path $testHome 'AppData\Roaming'
$env:LOCALAPPDATA = Join-Path $testHome 'AppData\Local'
$env:XDG_CONFIG_HOME = Join-Path $testHome '.config'
```

Do not proceed if those environment variables do not point into the disposable directory.

## 1. Format and inspect

From the repository root:

```sh
gofmt -w cmd/agy/main.go cmd/agy/main_test.go \
  internal/agent/steering.go internal/agent/steering_test.go \
  internal/config/config.go internal/config/config_test.go \
  internal/config/hotkeys.go internal/config/hotkeys_test.go internal/config/settings_test.go \
  internal/gemini/client.go internal/gemini/client_test.go \
  internal/server/server.go internal/server/server_test.go \
  internal/tools/read_video.go internal/tools/read_video_test.go \
  internal/tools/tools.go internal/tools/tools_test.go internal/tools/workspace_policy_windows_test.go \
  internal/tui/clipboard_windows.go internal/tui/commands.go \
  internal/tui/render_test.go internal/tui/terminal_output_windows.go \
  internal/tui/terminal_output_windows_test.go internal/tui/tui.go

git diff --check
```

Review the complete diff after formatting, especially `.github/workflows/*.yml`, credentials/settings handling, Windows console I/O, and the web settings API.

## 2. Go tests and static checks (local only)

```sh
go version
go vet ./...
go test ./...
go test -modfile=go.windows7.mod ./...
```

The normal module and Windows 7 compatibility module are both Go 1.20 graphs. Run all package tests; at minimum confirm the changed packages `./cmd/agy ./internal/agent ./internal/config ./internal/gemini ./internal/server ./internal/tools ./internal/tui` pass under both module graphs. If a command fails, capture the first actionable failure and do not report the suite as passing.

## 3. Windows cross-builds

With the Go 1.20 toolchain and the repository's Windows 7 module graph:

```sh
GOOS=windows GOARCH=amd64 go build -modfile=go.windows7.mod ./cmd/agy
GOOS=windows GOARCH=386 GO386=softfloat go build -modfile=go.windows7.mod ./cmd/agy
```

On Windows, also run `go test -modfile=go.windows7.mod ./...` so Windows-only console, clipboard, shell-policy, and UTF-8 output tests actually execute. Cross-compilation alone does not verify classic-console behavior.

## 4. Web/manual smoke checks

Run the app locally (do not use CI) and check:

- `/` loads; slash suggestions filter as text is entered and Tab completes the selected command.
- `/config` and `/settings` open web configuration; terminal-only and unknown slash commands show an explanatory message and are **not** sent to the model.
- The full settings dialog loads every catalog category and setting, search filters correctly, boolean/enum/text/number/multiline controls save, invalid values show an error and restore the last accepted value, and reload preserves successful edits.
- Credentials never appear in the settings catalog, page, logs, or error responses; direct attempts to write the credentials setting are rejected. Verify same-origin protection remains enforced.
- Existing sidebar settings, chat, session restore, tool/thought disclosures, and approval flow still work.

## 5. Windows 7 classic-console manual verification (required)

On the user's actual Windows 7 target, compare behavior with the known-working `arena` binary. Test x64 and x86 if both are targets. Verify startup and exit, prompt editing and Unicode/paste, streaming, resize/narrow width, Ctrl+C, Ctrl+O fold/unfold, Alt+S shell handoff and return, clipboard copy/paste, long console output, approval interaction, settings save/restart/reload, and alternate-screen/scrollback behavior. Also exercise a dumb-terminal fallback. Record the OS/architecture/console host, exact steps, and pass/fail results; do not label Windows 7 verified based only on Linux tests or cross-builds.

## 6. Remaining review items

Tests do not by themselves close the remaining design tasks. Track the still-open items in `28-12-2026-review.md`: portable settings and precedence/atomic persistence; shared slash-command registry, aliases, argument completion, and web actions; unified save/load failure handling in the older sidebar; full setting-dependent runtime/reload parity; transcript grouping and renderer/input behavior; and authoritative references for provider-specific audit claims.