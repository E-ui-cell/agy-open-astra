# agy-open
<img src="assets/term.svg">   

> A lightweight terminal AI coding agent in Go for older Linux systems.

<img width="943" height="896" alt="2026-11-05-105427_943x896_scrot" src="https://github.com/user-attachments/assets/74782691-8ed9-4e9e-8d63-631a9112fea5" />

> Lite **web UI** with some themes.

agy-open is an independent Go implementation of a terminal-first Antigravity-compatible workflow. It keeps the local client small enough for older x86_64 Linux systems while sending model inference to Google's hosted Antigravity service.

**agy-open is not Google's Antigravity CLI and is not affiliated with Google.**

## Interaction notes

- In the full-screen terminal interface, **Ctrl+O** folds or unfolds thought and tool-output details. **Alt+S** opens the shell handoff; existing saved Ctrl+O shell bindings are migrated to Alt+S when effective keybindings are resolved.
- The web prompt offers slash-command name suggestions and Tab completion. `/config` and `/settings` open web configuration. Other slash commands are currently terminal-only and receive an explicit unsupported notice instead of being sent to the model.
- The web sidebar's **Open full settings…** dialog is generated from the configuration catalog. Values are validated and saved through the service; provider credentials are not displayed or editable in this dialog.
- Portable settings and field-wise portable-over-user precedence are not implemented yet. Settings continue to use the normal per-user configuration location.
- Windows 7 classic-console behavior has **not** been manually verified for this working branch. The user must verify console input/output, resize, Unicode/paste, Ctrl+O, Alt+S handoff, and settings persistence on the target system before relying on it.

## AI Agent Operating Protocol

AI assistants and software engineering agents performing repository work must read and follow [`Agents.rst`](Agents.rst), the source of truth for repository scope, task continuity, branch discipline, build standards, safety, and CI verification.


## Installation

### Linux x86_64 — recommended

Install the latest release directly into `~/.local/bin`:

```bash
curl -fsSL https://raw.githubusercontent.com/AmrUser-48/agy-open/main/install.sh | sh
```

### OAuth sign-in

Sign in only to the OAuth providers:

```bash
agy login gemini
agy login openai
agy login openai --browser
```
