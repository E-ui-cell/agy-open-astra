# Checklist-to-code mapping — 2026-12-29 repair pass

Companion to `28-12-2026-review.md`. Statuses below were verified against this
source tree by reading the code and, where toolchain-dependent, by actually
running the checks (Go 1.20.14 linux/amd64, disposable profile; see the
verification matrix in the review file). "Broken" means a defect reproducible in
this tree; "incomplete" means intentionally partial and tracked as open work.

## 1. Review findings (F-xx)

| Finding | Status | Evidence / change |
|---|---|---|
| F-01 retained-screen mode selection | **Implemented** | `lineModeForTerminal`, `wantsAltScreen`, `applyTerminalMode` in `internal/tui/tui.go`; covered by `TestTerminalModeSelectionKeepsSupportedTTYsInRetainedMode`. Manual Win7 verification still pending (by design — needs the target machine). |
| F-02 prompt redraw flicker | **Was broken → fixed this pass** | `printPrompt` did ~12 unbuffered partial writes per keystroke. Now one buffered write wrapped in DECSET 2026 synchronized-update markers (`internal/tui/tui.go`, commit "one buffered write per line-mode prompt redraw"). Live perception on Termux/Win7 still needs owner confirmation. |
| F-03 Ctrl+O collision / Alt+S migration | **Implemented** | Defaults `"openShell": "ALT-S"`, `"toggleDetails": "CTRL-O"`; legacy CTRL-O migration in `internal/config/hotkeys.go:107`; migration/collision tests in `hotkeys_test.go`. |
| F-04 detail folding (global) | **Implemented (global scope)** | `detailsFolded: true` default, `foldedDetailSummary`, `toggleDetails` cache invalidation. Per-call groups / individual fold state remain open (structural P1 task). |
| F-05 browser slash commands | **Implemented (canonical names only)** | `tui.SlashCommandCatalog()` → `GET /api/commands` (52 entries), typing filter + Tab completion, terminal-only notice, unknown slash never sent to model. Aliases and argument completion still open. |
| F-06 full web settings popup | **Implemented** | `full-settings-dialog`, `GET /api/settings/catalog` (17 categories / 70 settings), `POST /api/settings/value` via `config.SetSetting`/`Agent.UpdateConfig`; credentials secret-marked, value-less, write-rejected. Parity test enforces catalog coverage. |
| F-07 sidebar save-error handling | **Was broken → fixed this pass** | `loadSettings` had `catch (e) {}`; twelve controls posted fire-and-forget; four used `window.alert`. All sidebar saves now go through `saveSetting(payload, label)` with a shared `role=status` area and reload-on-failure; `loadSettings` surfaces errors; theme uses `saveAppearance`. Static parity test added. |
| F-08 portable settings + precedence | **Incomplete (not started, tracked)** | `config.path()` still resolves only XDG/`~/.config`; no portable layer. Deliberately out of this pass's scope. |
| F-09 malformed settings JSON | **Implemented** | `decode settings file %q: …` path-bearing error before any rewrite (`internal/config/config.go:353-357`); file left untouched. |
| F-10 user-message `›` marker | **Implemented (fresh paths)** | Full-screen user messages get `›` (`renderVisualMessage`), line-mode prompts use `›`. Resumed scrollback replay remains to verify. |
| F-11 duplicated command metadata | **Incomplete (tracked)** | Names/descriptions still TUI globals; web reads them via `SlashCommandCatalog()`. Shared registry with aliases/completers still open. |

## 2. Supplemental plan items (C1–C13, H-xx)

| Item | Status | Notes |
|---|---|---|
| C1 Go 1.21 `min` builtins | **Implemented** | Ordinary `min`/`max` helpers in `internal/tui/tui.go`; no `slices`/`maps`/`cmp` imports. Full suite compiles under Go 1.20. |
| C2 Gemini inline-data filtering | **Implemented (per prior review)** | `validRequestParts` retains `InlineData`, allocates separately. Tests pass in this run. |
| C3 Windows command-alias policy | **Implemented (source-verified)** | `restrictedShell` normalizes the basename after raw-path rejection. Windows execution still needs the owner's machine. |
| C4 Win32 burst/paste | **Partially supported — open** | Burst framing exists; Enter-in-burst misclassification still needs Windows input-record tests. Not touched this pass. |
| C5 Win32 output UTF-8 / SGR 7 / large writes | **Partial — open** | `completeUTF8OutputPrefix` buffering implemented and type-checks for Windows; SGR 7/27 non-idempotence and unchunked WriteConsole remain open. |
| C6 zero `--print-timeout` | **Implemented** | `printContext` used on the stream-json path; zero-timeout test passes. |
| C9 extensionless video panic | **Implemented** | Safe format-label helper; covered by `read_video_test.go`. |
| C10 clipboard owner handle | **Implemented (source)** | Console window handle passed as owner; copy/paste verification needs Win7. |
| C11 settings persistence | **Was broken → fixed this pass** | `config.Save` was a direct `os.WriteFile` (truncating overwrite — matches the owner's corruption report). Now temp file + fsync + rename with cleanup on every failure path; tests cover replace, no temp leaks, and old-file survival. |
| C12 Chrome 109 `color-mix()` | **Unverified external claim** | Usage present in embedded CSS; needs a Chrome 109 smoke test. Not touched. |
| C13 provider matrix claims | **Unverified external facts** | Left as-is pending authoritative sources. |
| H5 CRLF steering | **Implemented** | CRLF normalized to LF; tests pass. |
| H10 context sizing image payloads | **Open (tracked)** | Not touched this pass. |

## 3. Test-failure triage (first real full run of this snapshot)

The suite had never fully executed before (the prior session's environment had
no Go toolchain; the user's Windows run died on the duplicate declaration).
First complete run here found **four failures**:

1. `TestToolResultVisibilityIsDisplayOnly` — SIGSEGV in `UI.render`
   (`u.agent` nil). **Fixed** + regression test.
2. `TestTerminalThemeUsesConfiguredANSI16Palette` — chroma
   `InSubCategory` granularity bug; classes painted with the function color.
   **Fixed** (exact token-type comparison).
3. `TestFoldedDetailsKeepSummaryAndCanExpand` — broken test (asserted folded
   output while its `detailsFolded` was false); never ran before because the
   panic above killed the binary. **Test fixed**; production behavior verified.
4. `TestWebSettingsCatalogExposesValidatedSettingsWithoutSecrets` — catalog
   advertised safety settings whose values errored on sparse configs.
   **Fixed** (known-but-absent categories read as the app default).

## 4. Commit map for review

| Commit | Change |
|---|---|
| `3d57c88` | tui: render must not dereference a nil agent |
| `566d25d` | tui: Name-class tokens rendered with the function color |
| `3120252` | config: catalog safety settings must read on sparse configs |
| `9d47feb` | config: persist settings.json atomically |
| `214065d` | tui: one buffered write per line-mode prompt redraw (F-02) |
| `facfc26` | web: unify sidebar setting saves behind one error-aware helper (F-07) |
| `41a4dc7` | chore: gofmt files merged without formatting (whitespace only) |
| `0947ded` | docs: record the verified repair pass in `28-12-2026-review.md` |

## 5. Still open (owner-directed priorities, not attempted here)

- Retained-screen transcript architecture: typed items, stable per-call IDs,
  per-call fold state (P1 structural).
- Shared command registry: aliases, argument completion, web actions.
- Portable settings layer with field-wise precedence.
- Exact Windows-only test failures from the `f85dc137` run (agent/auth/config/
  roles/tools) — need names/logs from a Windows disposable-profile run; not
  reproducible from Linux.
- Windows 7 classic-console manual verification and the Android/Termux visual
  check of the new prompt redraw.
- Browser-interactive checks (typing, Tab UX, dialog controls) — only verified
  structurally here.
