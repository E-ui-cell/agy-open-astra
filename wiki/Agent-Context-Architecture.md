# Agent Context, MCP Discovery, and Usage Architecture

Status: accepted design direction; implementation is staged.
Target branch: `work`.
Baseline: `d93df49ca38bc2c2bb93cd901398eb04a09a4f76`.
Last verified baseline CI: run #2069, successful.
No changes to `main`, no release, and no tag are part of this work.

## 1. Goal

Fix avoidable model-request growth and improve long-running agent reliability without reducing tool capability.

The design must preserve:

- `maxTurns=500` capability. Turns are not a token or context budget.
- Every configured MCP server remains connected and every discovered MCP tool remains callable through the complete registry.
- Existing role, approval, permission, workspace, and mutation controls remain authoritative.
- Complete execution traces and recoverable original tool outputs.
- Existing Gemini OAuth, Gemini API, AI Studio/Interactions, OpenAI OAuth, Groq, NVIDIA, and OpenAI-compatible behavior.
- Existing session files and resume compatibility.

This is an incremental redesign of Agy's existing agent loop. It is not a framework replacement.

## 2. Evidence from the current implementation

The following was verified in the source at the checkpoint:

1. `internal/agent/agent.go`: `RunContext` refreshes configured MCP servers, appends the user message to `a.messages`, and constructs a new model request on every generation cycle using the complete in-memory history.
2. `declarationsAsTools()` appends every discovered MCP schema to the declarations sent to the model when the active role and global permissions allow MCP.
3. `internal/mcp/client.go`: `mcp.Manager` independently owns the connected clients, complete tool map, server states, and the `Call` path. It can remain the authority for tool availability while model-facing declarations become selective.
4. `internal/openaicompat/client.go`: provider request construction serializes request history and flattens declared functions into OpenAI-compatible tool definitions. Current response decoding does not retain the provider usage object.
5. `internal/gemini/client.go` defines `Response.Usage`, but the current public Generate/stream path returns content only. `internal/gemini/stream.go` does not retain streamed `usageMetadata`.
6. The agent's `modelClient` interface currently returns `gemini.Content` and an error; it has no provider-neutral usage result.
7. `internal/session/session.go` persists a structured transcript and tool activity. gzip/Zstandard are storage compression only. They do not reduce the model request.
8. `Agent.ContextChars()` and `/context` provide a character estimate, not tokenizer-backed context usage.
9. `internal/openaicompat/nvidia_rate_limit.go` estimates token use from serialized bytes divided by four plus reserved output. This is a heuristic, not provider metering.
10. Groq currently has one configured TPM budget, not independently configurable ITPM and OTPM budgets.

The 105 tools observed in the user's test (91 GitHub and 14 Git) demonstrate why model-visible definitions must be decoupled from the actual registry. Their schemas have not yet been measured with a provider tokenizer; do not attribute a precise portion of the reported 24,890/36,430 input tokens to schemas without measurement.

## 3. Architecture decision

Use a hybrid of established public patterns:

| Reference | Adopt | Do not copy |
|---|---|---|
| Anthropic Claude tool search | Deferred discovery and on-demand full tool definitions | Anthropic-only API dependencies |
| OpenAI Codex | Context accounting, token thresholds, usage breakdown, compaction discipline | Entire Responses API runtime |
| Gemini CLI | MCP tool filtering concepts, selective tool-result handling, context telemetry | Static allowlists as a substitute for discovery |
| OpenCode | Summary plus a preserved recent tail; stale tool-output pruning | Its full session/runtime architecture |
| Aichat | Simple interactive function calling and compression behavior as a benchmark | Its simpler one-shell-tool assumptions |

Agy should retain its current agent loop, provider identities, MCP client, permission manager, event/trace system, and session store.

### 3.1 Deferred MCP discovery — preferred approach

Expose a compact discovery function initially, such as `mcp_search_tools`.

- Search the manager's complete registry using deterministic name, server, and description matching.
- Return a compact ranked list containing stable qualified names, server, short description, and schema-size metadata.
- When a tool is selected, make its actual function declaration and full schema available to the model.
- Keep its qualified name and schema available for subsequent turns while needed.
- Execute the original namespaced function through the existing `mcp.Manager.Call` route.
- Apply the existing `toolAllowed`, approval, role, read-only, and worker restrictions to both discovery and execution.
- If the model needs another tool, it can search again. There is no fixed small cap on the manager registry or total accessible tools.

Do not replace typed model-visible functions with one generic `mcp_call(server, name, arguments)` as the default architecture. Generic dispatch saves schema tokens but weakens provider-side argument validation and makes tool calls less transparent. It may remain an optional fallback for providers with strict tool-definition constraints.

Discovery must never confer permission. A result being discoverable does not mean it is executable.

### 3.2 Request-scoped tool activation

The MCP manager remains the source of truth. A separate request-scoped activation view determines which full schemas are currently exposed to the model.

The activation view must be rebuilt or validated after context compaction and session resume. It must not own or terminate MCP processes. A stale activated name must be checked against the live registry at execution time.

Provider differences matter: some APIs treat tool definitions as stateless request input; some support provider-managed deferred loading. Agy's own registry and discovery path must be the portable baseline.

## 4. Context management

### 4.1 Separate canonical history from active model context

- **Canonical history:** the complete existing transcript, structured tool calls/results, approvals, worker events, provider-native steps, and recoverable outputs.
- **Active model context:** a request-time view containing essential instructions, a summary of older work, recent exact conversation turns, valid function-call/result pairs, relevant tool definitions, and a bounded selection of tool outputs.

Do not delete or rewrite canonical session records to compact the model request.

### 4.2 Compaction policy

Use a Codex/OpenCode-style token-aware policy:

1. Determine the selected model's known context window where reliable metadata exists.
2. Estimate active input size and reserve output capacity plus a configurable safety margin.
3. Trigger compaction before the request approaches the effective input budget.
4. Summarize older complete interaction groups, retaining decisions, constraints, task state, important paths, command results, errors, and unfinished work.
5. Preserve a recent exact tail of user/assistant turns and tool interactions.
6. Replace old oversized tool output in active context with an explicit reference to the canonical output record or a durable output artifact.
7. Verify the compacted provider request is structurally valid before sending it.

If model context size is unknown, use a conservative configurable threshold and clearly label it as estimated. Never assume a context window based only on a model-name substring.

### 4.3 Structural invariants

- Never split a function call from its matching function response.
- Preserve ordering, call IDs, and tool names.
- Preserve model-specific thought signatures or other fields needed for valid replay.
- Preserve AI Studio Interactions native steps; do not reconstruct them as ordinary text.
- Do not compress away recent exact tool evidence needed for the next action.
- Do not compact during a tool call or between a call and its result.
- Keep original tool output recoverable and retain the execution trace even when an abbreviated result is sent to the model.

Disk gzip/Zstandard compression is independent from this context policy.

## 5. Usage accounting and request telemetry

Introduce a provider-neutral per-generation usage record with fields for:

- Input/prompt tokens.
- Cached input tokens.
- Cache-write input tokens, if reported.
- Output/completion tokens.
- Reasoning tokens, if separately reported.
- Total tokens.
- Provider-specific counters and metadata.
- Whether the usage is provider-reported or estimated.

Aggregate usage per generation, run, and session. A missing provider metric must remain unknown, not silently become zero.

### 5.1 Request-size diagnostics

Before behavior-changing optimization, measure:

- System-instruction bytes.
- Built-in tool-schema bytes.
- MCP schema bytes, split into activated and available-but-not-advertised definitions.
- Conversation-history bytes.
- Tool-call argument bytes.
- Tool-result bytes.
- Current user-prompt bytes.
- Total serialized provider request bytes.

Use the exact serialized wire payload size where the transport layer can observe it. If a metric is computed before provider-specific conversion, label it as an Agy request-model estimate, not exact wire bytes.

Log provider, model, turn number, request ID where available, counts, and measurement method. Never log API keys, OAuth tokens, raw request bodies, full prompts, arguments, or tool output in telemetry.

Add tests that prove the counters match the actual serialized payload and that telemetry contains no sensitive content.

## 6. Groq quota accounting

Treat quota limits as organization/model/account-specific; never hard-code public-tier assumptions. Groq's documented dimensions include requests per minute (RPM), requests per day (RPD), combined tokens per minute (TPM), tokens per day (TPD), and, where applicable, independent input tokens per minute (ITPM) and output tokens per minute (OTPM).

The local configuration represents each dimension independently: `groqRPM`, `groqRPD`, `groqITPM`, `groqOTPM`, `groqTPM`, and `groqTPD`. A zero value disables only that local cap. The Groq limiter is separate from NVIDIA and shared across the Groq API endpoint within one Agy process. Since Groq quotas can differ by model, configure conservative values no higher than the lowest applicable limit among models used by that Agy instance. Local RPD/TPD enforcement uses rolling 24-hour windows; it is a safety cap, not a claim to reproduce the provider's daily reset boundary.

Preflight reserves input and output separately. Input is a documented byte/4 estimate; output is reserved at the configured maximum completion size. Successful provider usage reconciles each reported counter independently. Cached prompt tokens are removed from actual input usage. A missing usage counter remains estimated rather than being silently changed to zero.

Groq's documented response headers are interpreted by their actual scope:

- `x-ratelimit-*-requests` and `x-ratelimit-reset-requests` describe RPD.
- `x-ratelimit-*-tokens` and `x-ratelimit-reset-tokens` describe combined TPM.
- These headers do not provide independent ITPM, OTPM, or TPD accounting. A reset is applied only to its matching exhausted remaining counter; `Retry-After` and the provider retry message are also supported.

A 413 diagnostic reports serialized request bytes, approximate input tokens, reserved output tokens, local quota caps, and available provider quota counters. It must not include credentials, prompt text, tool arguments, or the raw error body.

Streaming usage is requested only through the existing OpenAI-compatible option. When a provider rejects `stream_options.include_usage`, the client falls back to a request without that option; mock response tests cover the fallback/usage path. Do not assume every OpenAI-compatible streaming provider implements identical behavior.

### Stage 4 implementation status — 2026-11-17

Implemented on branch `work`. The Groq-specific limiter, independent configuration settings, TUI grouping, actual-usage reconciliation, matching reset-header handling, retry policy, and safe 413 diagnostics are covered by regression tests. CI run #2093 (`44026563526`) passed shell/completion checks, gofmt, `go test ./...`, `go vet ./...`, static Linux amd64 build, and artifact upload. Live requests against the user's Groq account and its current account/model limits have not been performed.

### Stage 5 implementation status — 2026-11-17

- Implemented the `/context` and `/usage` TUI reporting work on `work` in commit [`badf427`](https://github.com/AmrUser-48/agy-open/commit/badf4272bb4b1247f9a16d9636e2dca85ecf596e).
- `/context` separates character counts from token counts, reports the known window/source and output reserve, calculates usable input budget after reserve, identifies the latest provider-reported input and its provenance, reports remaining budget only when supported by usage data, and exposes active-summary/compaction state plus request-size/schema diagnostics.
- Approximate tokens derived from request bytes are explicitly marked as a rough bytes-per-four heuristic, not provider metering. Exact provider JSON body size is shown only for adapters that measured it.
- `/usage` distinguishes latest provider counters from session totals, combines providers/models within the session, preserves partial/unknown counter states, includes provider-reported compaction usage in totals, and excludes local quota preflight estimates.
- Added tests for known/unknown windows, reserve-adjusted capacity, missing counters, mixed sample coverage, MCP schema counts, request-size provenance, and exact provider-body reporting.
- CI run [#2095](https://github.com/AmrUser-48/agy-open/actions/runs/44028081610) passed shell/completion checks, gofmt, `go test ./...`, `go vet ./...`, static Linux amd64 build, and artifact upload.
- **Automated Stage 5 TUI verification is complete; live end-to-end validation remains open.** The remaining matrix requires account-backed provider usage/authentication, ordinary conversations with MCP OFF, explicit ON/OFF and recovery with the user's configured Git/GitHub MCP servers, and long sessions that cross compaction boundaries. Mocked CI cannot establish those live behaviors.
- The implementation preserves the 500-turn capability, full MCP registry, existing execution authorization, canonical history, and provider identities. No changes to `main`, no merge, tag, or release.

## 7. TUI and observability

- `/context` should report estimated active context, model limit (only if known), safety reserve, remaining estimated capacity, history summary status, and active MCP schema count.
- `/usage` should report last generation and accumulated session provider usage, clearly separating actual from estimated values.
- Request diagnostics should be concise, useful for debugging 413 errors, and available without exposing prompts or secrets.
- Existing tool trajectory must continue showing the exact command/function and actual output, not just a generic “tool executed” event.

Do not mislabel account quota endpoints as per-request token usage.

## 8. Phased implementation plan

### Stage 0 — instrumentation only

No request behavior changes.

- Add safe request-size breakdown metrics.
- Measure actual serialized wire payload bytes in provider transports where possible.
- Add a typed diagnostics record and tests.
- Preserve existing provider calls and tool declarations exactly.
- Do not add automatic context truncation or compaction.

Exit gate: baseline sizes can be inspected for no MCP, built-in tools, Git MCP, GitHub MCP, and both MCP servers. Metrics are proven to describe the measured representation and do not expose content or credentials.

### Stage 1 — MCP discovery and schema activation

- Add compact search over the complete MCP registry.
- Add request-scoped schema activation.
- Keep all actual MCP execution and authorization paths unchanged.
- Add deterministic ranking and ambiguity behavior.
- Verify all tools remain accessible, including tools beyond any single response page.

Exit gate: tests demonstrate complete registry preservation, discovery of every test tool, activated schema integrity, execution of selected tools, and unchanged permissions.

### Stage 2 — provider-neutral usage accounting

- Add usage to provider response types and preserve it through streaming/non-streaming decoders.
- Extend the provider interface compatibly, avoiding unnecessary changes to tool execution interfaces.
- Aggregate per turn/run/session.
- Clearly represent unknown and estimated counters.

Exit gate: mock fixtures for Groq, NVIDIA-compatible, OpenAI, Gemini Developer API, and Gemini OAuth paths verify parsing and aggregation. Providers that do not return usage must remain explicitly unknown.

### Stage 3 — context manager and compaction

- Introduce a dedicated component to build an active request view.
- Add model context metadata and output reserve handling.
- Add safe compaction boundaries and summary records.
- Retain complete canonical history and output artifacts.
- Preserve provider-specific replay requirements.

Exit gate: long-session tests demonstrate request-size reduction, valid call/result structure, successful resume, and unchanged canonical history.

### Stage 4 — Groq quota handling

- Split applicable limits into separate settings.
- Keep the current shared limiter behavior where valid, but make reservations dimensionally correct.
- Reconcile actual usage and response quota headers.
- Add useful 413 diagnostics and retry behavior.

Exit gate: mocked tests cover independent ITPM/OTPM, combined TPM, RPM/RPD, reset headers, concurrent workers, requests larger than a single-window budget, and unknown limits.

### Stage 5 — TUI and end-to-end regression

- Improve `/context`, `/usage`, and configuration menus.
- Add user-visible explanations for actual versus estimated values.
- Verify ordinary sessions and long-running agent runs.

## 9. Regression matrix

| Scenario | Required assertion |
|---|---|
| Fresh Groq Qwen, no MCP | Valid simple response; baseline request measured |
| Fresh Groq GPT-OSS, no MCP | Valid simple response; baseline request measured |
| Built-in tools only | Existing tool behavior and approvals unchanged |
| Git MCP | All 14 observed tools stay registered and callable |
| GitHub MCP | All 91 observed tools stay registered and callable |
| Both MCP servers | All 105 observed tools stay registered and callable |
| Tool search | Finds tools by exact name, partial name, server, and description |
| Repeated turns | Only relevant schemas are exposed; activated schema can be rediscovered |
| Tool execution | Same namespaced route, role gates, approvals, and execution trace |
| Large tool output | Active request can reference abbreviated content; full output remains recoverable |
| Compaction boundary | Call/result pairing, ordering, IDs, and provider-native state remain valid |
| Resume after compaction | Session reload rebuilds active context and complete MCP registry |
| 500-turn capability | No reduction of maxTurns; long task continues subject to separate runtime/tool limits |
| Gemini OAuth | Existing tool loop and schema sanitization continue to work |
| AI Studio Interactions | Native steps remain preserved and replayable |
| NVIDIA | Existing quota and request behavior do not regress |
| Session formats | Existing gzip, zstd, and uncompressed sessions remain readable |
| Permissions | Discovery never bypasses role/approval/read-only/workspace controls |
| Observability | No secrets, raw prompts, arguments, or tool outputs in metrics |
| CI | Formatting, all tests, vet, static Linux AMD64 build pass |

## 10. Explicit non-goals and prohibitions

- Do not lower the 500-turn capability to solve context growth.
- Do not disable MCP servers or permanently hide tools to fit a small context.
- Do not impose a fixed cap on the MCP registry or total accessible tools.
- Do not replace MCP with a generic dispatch function as the only execution interface.
- Do not delete canonical history to compact active context.
- Do not confuse gzip/Zstandard storage compression with context compaction.
- Do not claim exact token counts from bytes divided by four.
- Do not claim provider usage if the provider did not return it.
- Do not put sensitive content into diagnostic logs.
- Do not bundle all phases into one large patch.
- Do not modify `main`, merge, tag, or publish a release as part of these stages.

## 11. Upstream references

Use these as implementation references, not as evidence of private internals:

- Aichat configuration: https://github.com/sigoden/aichat/blob/main/config.example.yaml
- Aichat FAQ: https://github.com/sigoden/aichat/wiki/FAQ
- Aichat configuration guide: https://github.com/sigoden/aichat/wiki/Configuration-Guide
- Gemini CLI MCP servers: https://github.com/google-gemini/gemini-cli/blob/main/docs/tools/mcp-server.md
- Gemini CLI context compression: https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/context/chatCompressionService.ts
- Gemini CLI context telemetry: https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/core/loggingContentGenerator.ts
- Codex context window: https://github.com/openai/codex/blob/main/codex-rs/core/src/session/context_window.rs
- Codex token usage UI: https://github.com/openai/codex/blob/main/codex-rs/tui/src/token_usage.rs
- Codex agent-loop compaction: https://openai.com/index/unrolling-the-codex-agent-loop/
- Anthropic tool context management: https://platform.claude.com/docs/en/agents-and-tools/tool-use/manage-tool-context
- Anthropic advanced tool use: https://www.anthropic.com/research/advanced-tool-use
- OpenCode compaction: https://opencode.ai/docs/compaction/
- OpenCode configuration: https://opencode.ai/docs/config/
- Groq API reference: https://console.groq.com/docs/api-reference#chat-create
- Groq rate limits: https://console.groq.com/docs/rate-limits

## 12. Implementation log

- Baseline checkpoint `d93df49`: architecture research recorded in `ai.log`; no source changes.
- CI run #2069 for the baseline commit: completed successfully.
- Documentation is kept under `wiki/` in the repository because the connected GitHub integration does not provide a wiki-page write endpoint. This is versioned repo documentation; it is not a claim that the separate GitHub Wiki site was edited.
- Stage 0 is the first implementation step. No behavior-changing stage should begin until Stage 0 has a clean CI result and measured baseline.

## Stage 0 implementation status — 2026-11-17

Status: **completed; CI verified**.

- Provider-neutral request breakdown and `/context` display: commit [54308bf](https://github.com/AmrUser-48/agy-open/commit/54308bf4a65a722b787740398d7a57905f6e0602), CI run [#2073](https://github.com/AmrUser-48/agy-open/actions/runs/43985245052) — success.
- Exact OpenAI-compatible Chat Completions JSON-body length, carried in a non-serialized diagnostics pointer and shown separately in `/context`: commit [c56fcfc](https://github.com/AmrUser-48/agy-open/commit/c56fcfca69a8fd932b0569e16b69c3bda9348879), CI run [#2075](https://github.com/AmrUser-48/agy-open/actions/runs/43985745253) — success.
- The exact body measurement covers Groq, NVIDIA, OpenRouter, and other clients using the OpenAI-compatible Chat Completions adapter. It measures the byte slice passed as the HTTP request body, excluding headers; it is not a token count.
- Gemini Developer API, Antigravity OAuth, AI Studio/Interactions, OpenAI Responses/OAuth, and Gemini Live are not yet instrumented at their transport boundaries. For those adapters the displayed Agy request JSON size is only the provider-neutral request representation.
- Tests verify the OpenAI-compatible body byte count against the received HTTP body and ensure the internal diagnostics pointer is not serialized into the request.
- Stage 0 did not change request contents, tool visibility, MCP connectivity, permission checks, rate-limiter reservations, context history, or turn limits. Live account-level baselines still need to be captured on the user's configured providers and MCP servers.

Next stage: deterministic compact MCP discovery with dynamic activation of real tool schemas. Retain the full MCP registry and existing execution/permission route. Add focused tests before enabling it by default.


## Stage 1 implementation status — 2026-11-17

Status: **implemented; CI verified**.

- Commit [783b606](https://github.com/AmrUser-48/agy-open/commit/783b606faaf3eedd52131fc6f266c3b6ecac9cd3), CI run [#2077](https://github.com/AmrUser-48/agy-open/actions/runs/43991533108) — success.
- Added `mcp.Manager.SearchTools`: case-insensitive deterministic ranking across qualified/remote tool names, server names, and descriptions. Search pages are limited to 25 entries for bounded responses, with offset pagination and no cap on the complete registry or total reachable tools.
- Added the `mcp_search_tools` model function for stateless providers. A search activates the real namespaced function declarations and their complete input schemas for the next generation request. Subsequent searches add further schemas for the rest of that run.
- Unactivated remote function calls are rejected. Selected tools still execute through the existing `mcp.Manager.Call` path and must pass `toolAllowed`, role restrictions, workspace/worker restrictions, and the existing MCP approval check. Discovery itself does not grant execution permission.
- Global disabled/read-only modes, read-only roles, forced-read-only workers, and isolated non-writer workers do not receive MCP discovery.
- Gemini Live retains the full legacy MCP declaration set. Its function declarations are sent once during WebSocket setup; the current transport does not support adding schema declarations mid-session. Other stateless provider adapters use lazy activation.
- MCP `tools/list` now follows pagination until the server stops returning a cursor, detects repeated cursors, and no longer silently discards tools solely because one input schema exceeds 64 KiB.
- Regression coverage verifies exact/partial/server/description matching, deterministic paging across a synthetic 131-tool registry, loading a server registry spread over 101 MCP pages, role/permission gates, initial schema deferral, next-request activation, and execution of the selected tool.
- No changes to `maxTurns`, provider identities, the canonical session history, approval semantics, or `main`. Live validation against the user's configured Git and GitHub MCP servers remains outstanding.

Stage 1 exit gate is met for the unit/integration fixtures and CI. The real 14-tool Git + 91-tool GitHub configuration should still be exercised in an interactive run before treating live-server behavior as verified.


## Stage 2 implementation status — provider-reported token usage — 2026-11-17

Status: **implemented; CI verified**.

- Commit [80645fc](https://github.com/AmrUser-48/agy-open/commit/80645fcf5ffe2f1f37718a6f5bf84dbc7dfcbd8c), CI run [#2079](https://github.com/AmrUser-48/agy-open/actions/runs/43999699430) — success.

- Added the provider-neutral `internal/usage` representation. It preserves input, cached input, cache-write input, output, reasoning, tool-use, and total counters as optional values. A missing counter remains unknown; a reported zero remains zero.
- Usage adapters now capture:
  - OpenAI-compatible Chat Completions response JSON and streamed usage chunks. Groq and NVIDIA request the optional Chat Completions usage trailer and retry once without that option if a provider explicitly rejects it. OpenRouter does not receive `stream_options`; its final usage chunk is parsed when present.
  - OpenAI Responses API usage from the completed response event.
  - Gemini Developer API and Antigravity OAuth `usageMetadata`, including SSE streaming; Gemini Live top-level and server-content usage metadata.
  - Google AI Studio/Gemini Interactions API top-level `usage`.
- Provider counters travel on `gemini.Content.Usage`, which is excluded from request JSON. They are stored as dedicated `provider_usage` history rows, not appended to `chatMessages` or model context. `session.LoadRecent` excludes those accounting rows from transcript views, while `LoadProviderUsage` scans the complete original session archive (plain, gzip, or zstd) to restore totals on resume.
- A marker is persisted for every successful model response, including responses with no usage object. This keeps the latest response indicator accurate. Session totals include every completed response while maintaining per-field sample counts, so incomplete provider reporting is explicit instead of being silently treated as zero.
- `/usage` displays the latest provider-reported counters and session totals.
- Regression tests cover provider field mapping, reported-zero vs missing counters, partial totals, streamed Groq usage and unsupported-option fallback, OpenRouter usage without an opt-in field, Gemini standard/SSE/Live, OpenAI Responses, AI Studio Interactions, and history restore for plain/gzip/zstd sessions.
- This is usage returned by provider APIs, not byte-derived estimates. It does not claim that every provider/model will return a usage object for every successful request. Live verification with the configured accounts remains outstanding.
- No changes to provider identities, MCP execution/permissions, raw AI Studio step replay, canonical model history, session compression settings, or `maxTurns=500`.

The next stage is context management: threshold-based compaction of the active model context while retaining canonical history and exact tool-call/result links. Stage 2 has passed CI; interactive provider smoke tests remain outstanding.


Stage 2 CI verification details: formatting, shell/completion checks, `go test ./...`, `go vet ./...`, static Linux amd64 build, and artifact upload all passed in run #2079.

## Stage 3 implementation status — 2026-11-17

Status: **implemented; CI verified**.

- Final implementation checkpoint: [5d7d6c8](https://github.com/AmrUser-48/agy-open/commit/5d7d6c8012a6b4e4d5a8f51413307e07ed4bf273), CI run [#2084](https://github.com/AmrUser-48/agy-open/actions/runs/44015818142) — success.
- The implementation was built in commits [bb7b223](https://github.com/AmrUser-48/agy-open/commit/bb7b2233c4d89e050a521be723ad7583e10e5007), [cd1dfa8](https://github.com/AmrUser-48/agy-open/commit/cd1dfa8b63ca0efb032deb34bfeab65cf6a9e734), and [5d7d6c8](https://github.com/AmrUser-48/agy-open/commit/5d7d6c8012a6b4e4d5a8f51413307e07ed4bf273). The first two CI attempts exposed a compaction helper type error and restore/boundary test regressions; those were corrected before the final green run.

- Adds verified model context-window use from provider catalogues and explicit `contextWindowTokens` / `contextOutputReserveTokens` settings. A missing limit remains unknown; automatic compaction does not guess from model names or serialized bytes.
- Adds threshold-based compaction at complete model-loop boundaries, using actual provider-reported input-token counts. The summary call carries no tool declarations and does not consume a normal agent turn.
- The summary request is bounded and preserves the initial goal plus recent complete interaction groups. Compaction cut points are rejected while function calls remain unmatched; orphaned results are not compacted as valid boundaries.
- The compacted active context is persisted as a `context_snapshot` session metadata record. It retains `NativeSteps`, function-call IDs/arguments and result links. Canonical transcript rows and original tool activity are not deleted or rewritten.
- Resume restores the latest snapshot plus all subsequent records. Post-snapshot records are not arbitrarily truncated, preventing call/result relationships from being split. Internal usage/snapshot records remain hidden from transcript consumers.
- `/context` reports known window/source, output reserve, latest provider input, remaining capacity, active message count and compaction count. Unknown windows and unreported input usage are explicitly labelled.
- `maxTurns` is unchanged. No provider identity, MCP permission, execution route, approval rule, or session compression format is changed by Stage 3.
- Resume without a snapshot retains the existing legacy model-context behavior. Snapshot-based resume restores the saved context and subsequent tool events; the original visible transcript and structured tool trace remain intact.
- CI run #2084 passed shell/completion checks, formatting, go test ./..., go vet ./..., static Linux amd64 build, and artifact upload.
- Live-account tests remain outstanding for provider-specific threshold behavior, summary quality, and AI Studio native step replay.
## MCP global opt-in switch — 2026-11-17

Remote MCP is globally disabled by default. Existing `mcpServers` entries are preserved in settings but remain inactive until an explicit `/mcp on` or `mcpEnabled=true` setting.

- `/mcp on` enables configured, non-disabled servers and performs initial discovery. `/mcp off` disables remote integrations, stops all managed MCP subprocesses, clears cached remote tools/statuses, and blocks MCP discovery and calls.
- Per-server `/mcp enable <name>` / `/mcp disable <name>` remain separate from the global master switch.
- Ordinary chat does not start a server, send `tools/list`, advertise remote schemas, or call a remote tool while the global switch is off.
- For enabled integrations, successful discovery is reused across subsequent chat requests. Failed startup or discovery does not retry on every ordinary request; `/mcp connect` is the explicit retry/forced rediscovery operation. A previously healthy process that exits can receive one automatic recovery attempt.
- Lazy `mcp_search_tools`, full registry retention, namespaced real schemas, role checks, approval controls, and existing `Manager.Call` execution remain in place.
- Regression tests cover default-off behavior, no MCP child startup/schema advertisement while off, one `tools/list` across consecutive ordinary requests, no repeated retry after a failed discovery, and clearing cached status/tools on close.

Status: **implemented; CI verified**.

- Global switch implementation: [f04fc49](https://github.com/AmrUser-48/agy-open/commit/f04fc49bf35f7522da45ad80a7d516a6a63779c2), CI run [#2086](https://github.com/AmrUser-48/agy-open/actions/runs/44016701702) — success.
- Dead-process recovery follow-up: [44093dc](https://github.com/AmrUser-48/agy-open/commit/44093dc04c758cf16a1c43f8c9eff98fe64895dd), CI run [#2087](https://github.com/AmrUser-48/agy-open/actions/runs/44016974166) — success.
- Both runs passed shell/completion checks, formatting, `go test ./...`, `go vet ./...`, static Linux amd64 build and artifact upload.
- Recovery policy: first activation occurs only after the global switch is on; an established process that exits receives one restart attempt. A failed start/discovery/recovery remains idle until explicit `/mcp connect`.

### MCP shutdown lifecycle regression — 2026-11-17

- Commit [7da5579](https://github.com/AmrUser-48/agy-open/commit/7da5579f6d86e45e33e89db4efeb2e03bd87db81) adds a test that starts a real helper subprocess, disables the global MCP switch through `Agent.UpdateConfig`, and verifies the connected tool cache/statuses are cleared and both MCP discovery and remote calls are rejected.
- CI run [#2089](https://github.com/AmrUser-48/agy-open/actions/runs/44018104663) passed all jobs, including `go test ./...`, `go vet ./...`, formatting, shell/completion checks and static Linux amd64 build.

## Image inspection

The `read_graphics` tool loads a workspace image (PNG, JPEG, GIF, WebP or BMP,
up to 8 MiB), reports its format and dimensions, and attaches it to the
conversation as an inline image for visual inspection. Supported on Gemini
providers and OpenAI-compatible endpoints (including Groq, NVIDIA and
OpenRouter) and the OpenAI Responses API; AI Studio shows a note instead.
Older images are dropped from later requests (the three most recent stay
attached) so long sessions do not grow every payload.

## Video inspection

The `read_video` tool reads a workspace video (MP4, MOV, MKV, WebM, AVI, WMV,
FLV, TS, MPEG, 3GP — detected by container magic bytes with an extension
fallback) by extracting evenly spaced, downscaled JPEG frames with
`ffmpeg`/`ffprobe` from `PATH` and attaching them like `read_graphics` output.
The video bytes never enter the conversation; only the frames do.

- Frames default to 3 and can be requested with `frames` (1–6); the width is
  capped at 1280 pixels so payloads stay small.
- When the container reports no duration (live/raw streams), fixed early
  offsets are used instead of refusing the read.
- Without ffmpeg/ffprobe on `PATH` the tool explains the requirement. On
  Windows 7, use an ffmpeg 4.4.x-era static build (for example a gyan.dev
  archive) and keep `ffmpeg.exe`/`ffprobe.exe` on `PATH`.

## Vision-capability metadata

Model catalogues now carry an image-input flag: NVIDIA `-vl`/`vision`
variants, Groq's Llama 4 models, and OpenRouter's `input_modalities` are
recognised, and vision models are tagged in the model picker (`· vision`) and
the web UI. When the active model is known to be text-only and a tool attaches
an image, Agy emits a visible warning that the provider may ignore or reject
the image, and suggests a vision variant via `/model`.
