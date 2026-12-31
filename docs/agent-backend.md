# Onboarding a New AI Agent Backend

This is the path, the change points, the constraints, and the pitfalls you must walk through when adding a new Agent backend (for example a CLI, in-process SDK, or Gateway-native protocol). Read all of it before writing code — the `agentruntime.Runtime` interface looks narrow, but the supporting pieces you have to fill in are spread across entity / repo / service / runtime / wire / daemon / device facts / dispatch / frontend layers.

A backend type is a **runtime type of an engine profile**: the user configures it as an engine profile (`engine_profiles`, `engine_profile_entity.EngineProfile`) that names no device, and dispatch decides per session which device runs it. The model — profiles, device facts, dispatch, pinning — is described in [architecture.md](architecture.md#engine-profiles-devices-and-dispatch); this document covers what a new runtime type has to plug into it.

> Prerequisite reading: [architecture.md](architecture.md) (layering conventions), [develop.md](develop.md) (TDD/BDD + Fix Discipline).

---

## 0. Questions to settle first

Ask yourself before writing code, and **if anything is unclear, stop and ask the user** — don't get halfway and discover you have to start over:

1. **Run mode**: is it in-process (like builtin, directly consuming an LLMProvider through cago app/coding), does it wrap a local CLI subprocess (like claudecode / codex / piagent), or does it drive a **separately started service** the user runs and stops themselves (like openclaw's Gateway / hermes' `serve`)? The three shapes are completely different in ProviderType matching, cli_path validation, env passthrough, process ownership, and Prober implementation — the third one has no local process at all, so "who starts it" must be settled explicitly.
2. **Remote execution support**: does it need to be dispatched to a LAN machine via the `agentred` daemon? If so, make sure the `RuntimeFor` that init() registers does not depend on desktop-only services (chat_repo / GUI), and that the wire protocol covers all RPC frames.
3. **Capability matrix**: what can it do with a message sent while a turn runs — read it in that turn, take it back, confirm that the AI read it, accept images ([§2.4 A](#a-steerer-and-its-companions--messages-sent-while-a-turn-runs))? Can it abort? Does it have a `can_use_tool` protocol? Does it support ask_user_question? Does it support plan / permission mode switching? Can it fork a session? List these out item by item — this directly determines which optional `agentruntime` sub-interfaces you need to implement.
4. **Protocol shape**: is the event stream stdout JSONL (claudecode), JSON-RPC over stdio (codex app-server), WebSocket RPC (OpenClaw Gateway), or an in-memory channel (builtin)? Whether the translator is a stateless pure function vs. a stateful aggregator determines where you write your first test.
5. **Session reuse vs. single spawn**: does each turn start a new process (codex's current approach), or is the subprocess long-lived and reused via an LRU cache (claudecode)? Reuse means managing idle evict, abort unlocking, and cross-turn state (permission mode / steer queue).

---

## 0.5 Quick reference for existing backends (interface / capability / Permission Mode)

The repository currently has eight backend types, with clearly distinct roles. **Pick the right slot for your new backend before you start** by mapping it to one of these:

- **builtin** — runs cago `app/coding` in-process, directly consuming the `llm_provider` config. Its role is "lightweight built-in"; it exposes steer / cancel / abort / image input — the capabilities that an in-process single-provider mode naturally supports — without CLI subprocess overhead, and without advanced protocols like plan / tool approval.
- **claudecode** — wraps the local `claude` CLI (Anthropic family), communicating bidirectionally via stdout JSONL + `control_request` frames, with the subprocess long-lived and the session reused via LRU. The most fully featured: it can run plan / `can_use_tool` / `AskUserQuestion` / Subagent / fork-session / mid-turn permission-mode switching / image input.
- **codex** — wraps the local `codex` CLI (OpenAI family), interacting via the JSON-RPC-over-stdio app-server protocol. The app-server process is cached per session and restarted when its launch identity changes. Natively supports context-window reporting, native compact turns, image input, and tool approval via the app-server `requestApproval` protocol (allow/deny + remember-for-session, though with **no DenyReason feedback** and no `can_use_tool`-shaped control frames), but cannot switch permission mode mid-turn. Its sub-agents are threads of the same app-server process: they show as sub-agent cards, can be stopped one by one, and may outlive the turn that spawned them ([§2.4 H](#h-subagent-lifecycle--normalized-runtime-contract)).
- **piagent** — wraps the local `pi` CLI (Pi coding agent RPC mode). Unbound, it reads Pi's own `~/.pi/agent` config and auth; bound to an Agentre `LLMProvider` (anthropic / openai-chat / openai-response), it goes through the session gateway like the other CLI backends — the Pi process and its subagents get only the gateway URL and `AGENTRE_GATEWAY_TOKEN` (`internal/pkg/agentruntime/piagentprovider.go`), never the real key. Supports steer / abort / compact / image input / context-window reporting / fork-session plus structured official/flat-single extension subagent streaming and replay; Pi owns the Session storage location, while Agentre persists the native Session ID returned by RPC plus each turn's native user-entry anchor, and resumes with `--session <id>`. It does not support tool approval, reverse Q&A, or permission mode meta.
- **openclaw** — connects directly to OpenClaw Gateway WebSocket RPC protocol 4. It is not a CLI/ACP/HTTP adapter and is not bound to an Agentre `LLMProvider`. It supports local Gateway discovery, stable per-chat session keys, streamed text/thinking/tool/usage events, abort, messages and images sent while a run is in progress, the turns the Gateway opens for finished background commands, reconnect reconciliation, a backend-neutral approval lifecycle spanning exec/plugin/system-agent, reverse Q&A via `question.*`, and keeping a yielded (`yielded:true`) turn open until its follow-up run ends. It runs on desktops only: dispatch never places an OpenClaw profile on an `agentred` (`ReasonRuntimeDesktopOnly`), and the runtime is not registered there, although an `agentred` can hold a profile's Gateway token in its `state.json` (enrolled through the device credential RPCs, [§2.8](#28-openclaw-gateway-backend-implemented-reference)).
- **hermes** — connects to an **already-running** `hermes serve` over its TUI-gateway JSON-RPC (newline-delimited JSON over a WebSocket; the gateway serves the same dispatch over stdio and WS). It is not a CLI wrapper and is not bound to an Agentre `LLMProvider` — Hermes owns provider/model/auth. The backend carries exactly one transport field, `hermesUrl`; a loopback serve needs no login (its device fact carries `credential_optional`, so dispatch accepts it without a stored credential), while a gated (non-loopback) serve authenticates through the PKCE native flow and keeps only the refresh token in the OS keychain (`hermesAuthProvider` / `hermesUserId` are display-only). It declares abort, messages sent while a turn runs, image input, the turns Hermes opens for messages it had not read, the same backend-neutral approval lifecycle (its `approval` server request), and reverse Q&A (its `clarify` server request) — permissions / compaction / fork / native reuse are not wired and honestly report unsupported; a reverse request it has no card for (`sudo`, `secret`, `vault.*`, …) is answered immediately and left as a transcript notice instead of hanging the turn. A serve can be signed in to from an `agentred` (the daemon keeps that login in its `state.json`), but a turn never runs there: dispatch never places a Hermes profile on an `agentred` (`ReasonRuntimeDesktopOnly`), the runtime is not registered there, `RuntimeHandlers.Run` refuses a Hermes profile, and `chat_svc` refuses a hermes turn pinned to a remote device with a readable error instead of failing silently. See [§2.9](#29-hermes-backend-implemented-reference).
- **acp** — Agentre acts as an **ACP Client**: it spawns any external ACP Agent (`hermes acp`, `gemini --acp`, `npx -y @agentclientprotocol/codex-acp`, …) as a local CLI subprocess and speaks the Agent Client Protocol over stdio JSON-RPC (protocol **v1 only**, negotiated at initialize). It is not bound to an Agentre `LLMProvider` — the ACP agent owns provider/model/auth. The backend carries exactly two fields, `acpCommand` / `acpArgs`; it supports `session/cancel`, `session/request_permission`, context-window reporting, negotiated image input, negotiated MCP HTTP injection, and messages held on our side until the running turn is over; everything else is honestly reported unsupported. Remote `agentred` execution works like claudecode/codex (it is a local CLI subprocess on the daemon box). See [§2.10](#210-acp-backend-implemented-reference).
- **antigravity** — wraps the local `agy` CLI in its ACP mode (`agy acp`). It is the acp runtime above with a different launch profile, not a second implementation. It is bound to a `gemini` provider, and its LLM traffic goes through the Agentre gateway: agy receives the session gateway token as its API key, and the gateway rewrites the model in the request path, so the model picked in Agentre is the model that runs. Its capabilities are acp's. See [§2.11](#211-antigravity-backend-implemented-reference).

> The repository also has `runtimes/remote/`, which is **not a standalone backend** — it is the proxy used when the desktop calls a remote `agentred` daemon. Its capability is synced from the daemon-side real backend via `Prefetch`, so it is not listed separately in this section.

Data sources (any schema change must be synced in three places):

- The `Capabilities()` implementation in `internal/pkg/agentruntime/runtimes/{builtin,claudecode,codex,piagent,openclaw,hermes,acp}/runtime.go` (antigravity is a second instance of the acp runtime and shares its `Capabilities()`)
- The cap constants in `internal/pkg/agentruntime/capability/capability.go`
- The matrix assertions in `runtime_test.go::TestXxxCapabilities`

### Capability matrix (Capabilities)

Each row is a **reverse channel** (host→backend), **except the final `CapAutonomousTurn` row, which is the only forward channel** (backend→host: the backend spontaneously emits a whole turn). The rightmost column gives the capability's semantics and "why ❌" — before copying anything, confirm whether your backend actually has an equivalent protocol; if not, honestly return `ErrUnsupported` instead of force-fitting a fake implementation.

| Capability (constant / wire string) | Sub-interface | builtin | claudecode | codex | piagent | openclaw | hermes | acp | antigravity | Description |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `CapSteer` / `"steer"` | `Steerer` | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | the backend takes a message while a turn runs. When and how it reaches the AI differs per engine, see [Delivery of messages sent while a turn runs](#delivery-of-messages-sent-while-a-turn-runs) |
| `CapCancelSteer` / `"cancel_steer"` | `SteerCanceler` | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | withdraw a message the AI has not read. Whether one particular message can still be withdrawn is `SteerReceipt.Cancellable` |
| `CapDrainSteer` / `"drain_steer"` | `SteerDrainer` | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | at the end of a turn, hand back the messages held in `NextTurnSteers`; the host runs them as the next turn |
| `CapAbort` / `"abort"` | `Aborter` | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ `session/cancel` | ✅ `session/cancel` | the "Stop" button; must be idempotent + must unblock all blocking I/O, otherwise the frontend will be stuck on "generating" forever. OpenClaw uses `chat.abort {sessionKey,runId}` |
| `CapSetPermission` / `"set_permission_mode"` | `PermissionModeSetter` | ❌ | ✅ mid-turn | ✅ launch only | ❌ | ❌ | ❌ | ❌ | ❌ | switch permission mode at runtime; the codex protocol does not allow mid-turn switching, so it persists to DB and takes effect on the next spawn; piagent and OpenClaw do not expose permission mode meta |
| `CapAnswerUserAsk` / `"answer_user_ask"` | `AskAnswerSink` | ❌ | ✅ | ✅ | ❌ | ✅ | ✅ | ❌ | ❌ | reverse-asking the user a question (single-select / multi-select / Other / password field); Skip must go through deny rather than an empty map, otherwise the turn silently hangs. OpenClaw requests the `operator.questions` scope at connect and maps Gateway `question.requested` / `question.resolve` onto this sink: each question answers as a string array, per-question `isOther` sets `AskQuestion.DisallowOther`, `isSecret` masks the input and the resolved answer is redacted to "answered, no content" (`agentruntime.RedactSecretAnswers`), and skip sends `{id, cancel:true}`. Hermes maps the v7 `clarify` server request onto this sink: single-select answers the chosen option's text, multi-select answers a JSON-array string, a question with no options answers free text, a batch aggregates by `qid`; single-question skip answers `""`, batch skip cancels the whole group; a question with options never offers Other |
| `CapToolPermission` / `"tool_permission_gate"` | `ToolPermissionSink` | ❌ | ✅ `can_use_tool` | ✅ `requestApproval` | ❌ | ❌ | ❌ | ✅ `session/request_permission` | ✅ `session/request_permission` (agy offers allow_once / reject_once only) | allow/deny approval before tool execution + "Remember for session" (alwaysAllowSession). claudecode goes through the `can_use_tool` control_request and feeds DenyReason back to the LLM as a tool_result; codex goes through the app-server `requestApproval` protocol — it carries allow/deny + remember-for-session but has **no DenyReason feedback** (the deny-message param is ignored, the protocol has no deny field). piagent has no equivalent protocol; OpenClaw and Hermes route approval-shaped requests through `CapExecApproval` instead — `ToolPermissionSink` stays unimplemented for both |
| `CapExecApproval` / `"exec_approval"` | `ExecApprovalSink` | ❌ | ❌ | ❌ | ❌ | ✅ | ✅ | ❌ | ❌ | backend-neutral approval lifecycle (the name predates the non-exec kinds it now also carries): decisions normalize to `allow-once` / `allow-session` / `allow-always` / `deny`, and a producer lists only the ones its backend accepts in `AllowedDecisions`. OpenClaw declares `caps:["approvals"]` at connect (otherwise the Gateway treats the connection as unable to deliver any of them) and covers three kinds — `exec` (command + the Gateway's `warningText`), `plugin` (plugin/tool/description), `system-agent` (description only — upstream system-agent requests carry title/description and no scope); an exec or plugin request's `scope` (`message-send` / `payment` / `external-post` / `standing-grant`) fills the card's action category and its scope fields — via `exec.approval.*` / `plugin.approval.*` / `openclaw.approval.*` plus the kind-agnostic `approval.resolve`/`approval.get`; it offers only allow-once/allow-always/deny (no per-session grant) and reconnect reconciles all three kinds by re-listing. Hermes maps its v7 `approval` server request (kind `hermes`) onto the same sink, offers whichever of once/session/always/deny the request's `choices` list, and converges a Gateway-withdrawn (`request.cancel`) or turn-end-unanswered card to expired while an answered-elsewhere card converges to resolved |
| `CapForkSession` / `"fork_session"` | `RunRequest.ForkAnchor` built in | ✅ rebuilt history | ✅ `--fork-session` | ✅ `thread/turns/list` + `thread/revert` | ✅ RPC `fork` | ❌ | ❌ | ❌ | ❌ | "Regenerate" derives a new session from a given provider anchor and reruns; builtin has no provider session to derive, it replays the transcript up to that point; Pi forks and prompts in one RPC process, returning the new native Session ID and user-entry anchor; OpenClaw does not expose fork semantics |
| `CapReportContextWindow` / `"report_context_window"` | emit `ContextWindowUpdated` | ❌ | ✅ | ✅ | ✅ | ❌ | ❌ | ✅ | ✅ | the runtime emits after probing the model's actual context-window size, for the frontend usage bar; Claude Code has a number of its own only when its env or `autoCompactWindow` setting decides the limit; otherwise the `system.init` report carries `Tokens: 0` and the model, and the host resolves it (the filled-in window, then the model catalogue) without storing it; piagent exclusively uses Pi RPC metadata: `get_state.model.contextWindow` supplies the synchronous startup denominator, `get_session_stats.contextUsage.contextWindow` corrects it before/after the round, and every usage snapshot carries the latest value because a custom Pi provider may reuse a public model ID with a different configured window. OpenClaw reports usage only |
| `CapCompact` / `"compact"` | `RunRequest.Compact=true` | ❌ | ❌ | ✅ | ✅ | ❌ | ❌ | ❌ | ❌ | native compact turn — have the LLM summarize history and then clear the occupied space; piagent goes through Pi RPC compact; OpenClaw does not claim native compaction |
| `CapImageInput` / `"image_input"` | `RunRequest.UserBlocks` contains `blocks.ImageBlock` | ✅ | ✅ | ✅ | ✅ | ✅ `chat.send` turns | ✅ | ✅ | ✅ | the user message can carry PNG / JPEG / WebP images. builtin passes cago blocks through directly; claudecode encodes inline images into a base64 `image` content block of the stream-json user frame (image first, text after — natively supported by the CLI); codex materializes inline images into temporary local files and then goes through the app-server `localImage`; piagent passes the RPC image content through; OpenClaw sends attachments on `chat.send` and refuses images on a turn it has to open with `agent`; Hermes uploads them with `image.attach_bytes` before the prompt. Images in a message sent while a turn runs are `DeliveryProfile.ImagesMidTurn` |
| `CapGoal` / `"goal"` | `GoalController` | ❌ | ❌ | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ | session/thread-level **objective** state: the host reads/sets/clears a persistent goal (`Objective` + `Status` + optional `TokenBudget`, plus `TokensUsed` / `TimeUsedSeconds` counters) bound to the provider thread. Only codex has it natively (app-server thread-goal protocol, `runtimes/codex/runtime.go` `GetGoal/SetGoal/ClearGoal`); chat_svc surfaces it via `GetGoal` / `SetGoal` / `StartGoal` / `ClearGoal`, and `remote.Runtime` forwards it over `runtime.goal.{get,set,clear}` (on a direct connection with the provider leases, which `agentred` holds until the process running the goal exits). Goals and turns must resolve to the same launch identity, because they share one app-server process and a mismatch restarts it and kills a running goal. Turns the CLI starts for a goal by itself belong to no `Run`: `pkg/codex` keeps their usage and drops their content, and the host books that usage by following the process (`SetGoal` returns `Goal.ProcessID` / `Exited`). builtin / claudecode / piagent / OpenClaw don't declare it, so chat_svc returns `ErrUnsupported` |
| `CapMCPTools` / `"mcp_tools"` | `RunRequest.MCPServers` (no sub-interface) | ❌ | ✅ | ✅ | ✅ | ❌ | ❌ | ✅ | ✅ | host→backend **launch-time MCP injection**: the runtime accepts `RunRequest.MCPServers` (`[]MCPServerSpec`: `Name` / `URL` / `Headers`, http transport) and starts the turn with those extra MCP tool servers wired in. claudecode renders each spec into a `--mcp-config` entry (`{"mcpServers":{"<name>":{"type":"http","url":"...","headers":{...}}}}`) and auto-adds `mcp__<Name>__<tool>` entries to `--allowedTools`; codex renders each spec into one-shot `--config mcp_servers.<name>...` overrides (`url`, `http_headers`, `enabled_tools`, `default_tools_approval_mode="approve"`) and bypasses its persistent app-server cache for MCP-injected turns so launch-time config is always loaded; piagent loads an embedded bridge extension with a per-process config (`runtimes/piagent/mcpbridge`). The `org` and `subagent` MCP tools are the primary consumers — `chat_svc` checks `BackendHasCapability(CapMCPTools)` before injecting tool servers; builtin ignores `RunRequest.MCPServers`, while OpenClaw tools remain Gateway-owned |
| `CapSkills` / `"skills"` | `RunRequest.EnabledPlugins` (no sub-interface) | ❌ | ✅ | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ | host→backend **launch-time skill-pack/plugin injection**: the runtime accepts `RunRequest.EnabledPlugins` (`map[string]bool`, **sparse** — only the agent's explicit overrides: force-on=true / force-off=false; plugins not listed inherit the user's global CLI config). claudecode merges it into `--settings`'s `enabledPlugins` at spawn (`buildSkillsSettings`); codex renders it into one-shot `--config plugins."<id>".enabled=<bool>` overrides and bypasses its persistent app-server cache for plugin-injected turns so launch-time config is always loaded. Granularity is **per-plugin / skill-pack only** for Agentre's cross-backend UI. builtin / piagent ignore `RunRequest.EnabledPlugins`; OpenClaw plugin approvals are not implemented. See §7 |
| `CapStopBackgroundTask` / `"stop_background_task"` | `BackgroundTaskStopper` | ❌ | ✅ `control_request{stop_task}` | ✅ `turn/interrupt` on the sub-agent's thread | ❌ | ❌ | ❌ | ❌ | ❌ | stop one background task (a `run_in_background` Bash or a subagent) by its CLI task id (codex: the sub-agent's thread id) — the "Stop" button on a background-task panel row / AgentSpawn card. Unlike `Aborter` it must not require an in-flight turn, only the still-alive backend session; backends without background tasks don't declare it, which hides the button |
| `CapReasoningEffort` / `"reasoning_effort"` | `Backend.ReasoningEffort` (no sub-interface) | ✅ | ✅ `--effort` | ✅ `model_reasoning_effort` | ✅ `--thinking` | ❌ | ❌ | ❌ | ❌ | the runtime really passes the backend's reasoning effort to its engine; the composer's session-level reasoning-effort picker renders only for a backend that declares it, and is not rendered at all otherwise |
| `CapAutonomousTurn` / `"autonomous_turn"` | `AutonomousTurnSource` | ❌ | ✅ | ❌ | ❌ | ✅ | ✅ | ❌ | ❌ | **the only forward channel (backend→host)**: the backend opens a whole turn that the host did not ask for. claudecode does so after a background task finishes and for messages in its own queue, OpenClaw after a background command finishes, Hermes for messages the previous turn did not read. A turn that answers the user's queued messages carries them in `AutonomousTurn.Queued` and is shown as an ordinary user turn; any other is a **pure assistant turn (no user row)**. See [§2.4 I](#i-autonomousturnsource--the-forward-turn-backendhost). Backends without this behavior simply don't declare the cap |

> **Rule**: calling the corresponding interface of an undeclared cap must return `agentruntime.ErrUnsupported` (a sentinel error, transparent across processes, which chat_svc translates into a wire code accordingly). Declaring cap=true but not implementing the interface will be caught by the `TestXxxCapabilities` matrix test (type-assert failure).

### Delivery of messages sent while a turn runs

What each engine declares in `agentruntime.DeliveryProfile`, and how it does it. "Held" means the message waits on our side in `NextTurnSteers`; "stop and resend" is `agentruntime.StopAndResend`. Both are described in [§2.4 A](#a-steerer-and-its-companions--messages-sent-while-a-turn-runs).

| | builtin | claudecode | codex | piagent | openclaw | hermes | acp / antigravity |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `insert` — into the running turn | cago `Runner.SteerBlocks` | the CLI's queue, priority `next` | `turn/steer` | `steer` | `chat.send` with `queueMode: steer` | `session.steer` | ❌ |
| `after_turn` — once it is over | held | the CLI's queue, priority `later` | held | held | held | held | held |
| `now` — do not wait for the current step | same turn, after its running bash commands moved to the background | the CLI's queue, priority `now` | stop and resend | stop and resend | stop and resend | stop and resend, only for messages Hermes does not have yet | stop and resend (`session/cancel`) |
| `NowKeepsCommands` — `now` leaves running commands alone | ✅ | ✅ from CLI 2.1.286 | ❌ | ❌ | ❌ | ❌ | ❌ |
| `WithdrawInserted` — an inserted, unread message can be withdrawn | ✅ | ✅ `cancel_async_message` | ❌ | ✅ `clear_queue`, then the others go back in order; ❌ on a Pi without that command (before 0.84.4) | ✅ `chat.abort` with the message's `runId` | ❌ | no insert |
| `Receipts` — the engine reports which inserted message was read | ✅ | ✅ | ✅ | ✅ | ✅ | ❌ known only when the turn ends | no insert |
| `ImagesMidTurn` — images can be inserted | ✅ | ✅ | ✅ | ✅ | ✅ | ❌ the message goes `after_turn` | no insert |
| Turns the engine opens itself | ❌ | finished background tasks; queued messages | ❌ | ❌ | finished background commands | messages the turn did not read | ❌ |

A session can differ from its column:

- **claudecode**: a CLI whose `init` frame does not list `interrupt_cancel_queued_v1` has no usable queue. That session gets `after_turn` (held) and `now` (stop and resend) only.
- **openclaw**: a turn that had to be opened with the `agent` method gets `after_turn` and `now` only, and refuses images.

### Runtime characteristics

This table answers "what does it look like when it runs" — process shape, session lifetime, translator design, plan / Subagent event sources. Which slot a new backend falls into is basically determined by the protocol shape you pick, so **decide first, then write code** — don't switch midway.

| Dimension | builtin | claudecode | codex | piagent | openclaw | hermes | acp | antigravity | Notes |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Run shape | in-process (cago app/coding + LLMProvider) | CLI subprocess (stdout JSONL) | CLI subprocess (JSON-RPC over stdio app-server) | CLI subprocess (Pi RPC mode) | Gateway WebSocket RPC 4 | WebSocket JSON-RPC to an already-running `hermes serve` (Agentre never starts it) | CLI subprocess (stdio JSON-RPC, Agentre as ACP client, protocol v1 with negotiation) | CLI subprocess `agy acp` (the acp runtime with the antigravity profile) | determines the Prober / cli_path validation / transport ownership path |
| ProviderType binding | any LLM provider | Anthropic family (incl. gateway proxy) | OpenAI / Codex family | Anthropic + OpenAI family through the session gateway, or unbound reading `~/.pi/agent` | Gateway-owned agent/model/auth | not bound: Hermes owns provider/model/auth; `ProviderTypeMatch` false | not bound: the ACP agent owns provider/model/auth; `ProviderTypeMatch` false | `gemini` only (`ProviderTypeMatch`); LLM traffic goes through the Agentre gateway with the session gateway token | the entity `BackendKind.ProviderTypeMatch` implementation; OpenClaw always returns false |
| Session mode | turn-scoped cago `Runner`, destroyed when the turn ends | long-lived subprocess + LRU cache reuse, reusing the session across turns | long-lived app-server process + LRU cache reuse; restarted when the launch identity changes | new Pi client per turn; Pi stores native JSONL in its configured/default root and Agentre resumes by the persisted native Session ID | stable `agentre:<conversation id>` key; the connection outlives a turn while the Gateway still owes a run for a background command | one WebSocket per turn, kept for the turns Hermes opens right behind it; Hermes owns session storage, Agentre resumes by the persisted native session id | long-lived subprocess + LRU cache reuse; one ACP session per chat session, resumed by the persisted ACP sessionId via `session/load` when negotiated (`session/new` + warn otherwise) | same as acp, under its own pool key; `authenticate("gemini-api-key")` runs after `initialize` and before `session/new` / `session/load` | reuse means managing idle evict / abort unlocking / cross-turn state; OpenClaw returns the stable key as `ProviderSessionID` |
| Translator | pure function (cago events → sealed) | pure function + `task_aggregator` maintaining the Subagent list across turns | pure function | pure RPC mapper + turn-local subagent tracker in the `Run` drain loop | run/session/seq filter + payload translator | pure function (gateway frame → sealed event) | pure function (`SessionUpdate` union → sealed events); tool-call title/status aggregation stays in the `Run` drain loop | same as acp | state aggregation stays at the drain boundary and the translator itself must remain independently table-testable; OpenClaw reconnect aggregation belongs in the runtime, not service/repository |
| Plan source | does not emit | `TodoWrite` tool inline (canonical) + `Task*` incremental aggregation (PlanUpdated snapshot) | `turn/plan/updated` (Steps) + `item/plan/delta` (Text) merged into a single PlanUpdated | does not emit | does not emit | `todo.updated` → PlanUpdated | `plan` (Entries) → PlanUpdated | same as acp | what downstream chat_svc sees is the same sealed `agentruntime.PlanUpdated`; OpenClaw plan capability is not claimed |
| Reverse Q&A | not supported | control_request `can_use_tool` + `AskUserQuestion` tool | app-server `item/tool/requestUserInput` JSON-RPC | not supported | Gateway `question.requested` / `question.resolve` RPC (requires the `operator.questions` scope) | v7 `clarify` server→client request (requires `client.capabilities {server_requests:true}`, §2.9) | `session/request_permission` JSON-RPC (select by option **kind**; no deny-reason feedback channel) | same as acp (agy offers only allow_once / reject_once) | claudecode uses the question text as the key, codex uses the question ID as the key, OpenClaw uses the Gateway `questionId`, Hermes uses `qid`; see [§2.4 D](#d-askanswersink--reverse-asking-the-user-a-question) for the full answer-shape comparison |
| Subagent events | ❌ | ✅ `SubagentStarted/Progress/Done` | ✅ the same three, also after the turn (`SubagentCardSource`) | ✅ official bundled + flat-single extension snapshots | ❌ | ❌ | ❌ | ❌ | claudecode translates its native `Task` protocol; codex maps the child threads of the app-server (`pkg/codex/agent_run.go`); Pi recognizes supported extension envelopes at the stateful drain boundary; OpenClaw MVP does not map subagent events |
| Remote daemon | ✅ | ✅ | ✅ | ✅ | ❌ | ❌ (refused: a hermes backend has no LAN `agentred` dispatch path) | ✅ | ✅ (the daemon resolves the provider and signs its own gateway token) | the runtime must not depend on desktop-only services (chat_repo / GUI); OpenClaw and Hermes runtimes are not registered on `agentred` (their device-local credentials are enrolled there, §2.8 / §2.9) |
| New-session provider selection | ✅ any provider | ✅ Anthropic family | ✅ OpenAI / Codex family | ✅ Anthropic + OpenAI family | ❌ never rendered | ❌ never rendered | ❌ never rendered | ✅ `gemini` only | a new-session (`sessionId===0`) composer `ProviderPill` lists only the LLM providers compatible with the backend, gated by `ProviderTypeMatch` (builtin→any, claudecode→anthropic, codex→openai-response, piagent→anthropic/openai-chat/openai-response, openclaw→none — the pill is not rendered for it). Picking one persists `chat_sessions.provider_key`; each turn resolves `effectiveProviderKey = firstNonEmpty(sess.ProviderKey, be.LLMProviderKey)` → that provider's default model. Existing sessions use the same picker for session targets; Claude Code / Codex / Pi CLI-login sessions, local or on `agentred`, also expose inherit-agent / CLI-default / fixed CLI choices — see [§2.4 J](#j-per-turn-model-and-session-choices) |

### PermissionModeMeta

Permission mode is a **session-level permission state machine** (not plan content). Each backend's mode set and mid-turn switching ability are completely different — the frontend `PermissionModePill` reads this meta directly to decide rendering; backends that do not declare `CapSetPermission` (builtin / piagent / openclaw) have no meta.

| Field | builtin | claudecode | codex | piagent | openclaw | hermes | acp | antigravity | Field meaning |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `AllowedModes` | — | `default, acceptEdits, plan, bypassPermissions` | `default, plan` | — | — | — | — | — | the service whitelist when a backend declares `CapSetPermission` |
| `DefaultMode` | — | `"acceptEdits"` | `"default"` | — | — | — | — | — | default mode used for UI computation |
| `LaunchDefaultMode` | — | `""` | `"default"` | — | — | — | — | — | launch fallback when a runtime has permission modes |
| `SwitchableDuringTurn` | — | `true` | `false` | — | — | — | — | — | whether the frontend pill is interactive during a turn |
| `Order` | — | same as AllowedModes | same as AllowedModes | — | — | — | — | — | UI cycle order |

> **Easily confused fields**: `chat_sessions.permission_mode` = the CLI runtime's current mode (modified by SetPermissionMode); `chat_sessions.permission_mode_at_launch` = the snapshot delivered at spawn (returned by the runtime via `RunResult.LaunchPermissionMode`). The frontend uses the former to display the current state; the latter decides whether `bypassPermissions` appears in the pill — the item only shows if bypass was explicitly chosen at launch, to avoid it being abused after the fact.

---

## 1. The overall onboarding path (the 8 layers)

A new backend = one cut along each of the following layers:

| Layer | Location | Mandatory? |
| --- | --- | --- |
| 0. Runtime catalog | `pkg/syncwire/engineruntime` (one row), then regenerate `engine-runtimes.gen.ts` | Yes |
| 1. Entity type | `internal/model/entity/engine_profile_entity/{backend.go, kinds.go, engine_profile.go, config.go}` | Yes |
| 2. Database migration | `migrations/YYYYMMDDNNNN_*.go` + append to the end of `migrationList()` | Only for a column **shared across runtime types**; settings only your type owns need no migration (see 2.1) |
| 3. Probe/config wiring | CLI: `clienv.go` + prober/resolve-cli; Gateway: a leaf protocol client + service-owned secret/config resolver | Yes; exact files depend on transport |
| 4. Runtime + Translator | `internal/pkg/agentruntime/runtimes/<name>/{runtime.go, translator.go}` | Yes |
| 5. Daemon import + wire profile fields | blank import in `internal/daemon/runtime_imports.go`; settings the daemon needs on the `EngineProfile` message (`pkg/wire/proto/agentre/wire/wire.proto`) | Mandatory if the runtime runs on `agentred` |
| 6. Device facts + dispatch | Covered by the catalog row; code only for a native login (`devicefacts/login.go`) or a new kind of eligibility (`pkg/syncwire/dispatch`) | Only in those two cases |
| 7. Wails bindings and svc types | `internal/service/engine_profile_svc/engine_profile_types.go` (+ `types.go` for tests and probes) + one thin `internal/app/<domain>.go` binding file | Only when new fields/actions are introduced |
| 8. Frontend bindings + UI gating | regenerate `frontend/wailsjs/` (`make generate`) + engine-profile editor + capability pill / selector | Yes |

---

## 2. What must be done at each layer

### 2.0 Runtime catalog (`engineruntime`)

`pkg/syncwire/engineruntime` is the only list of runtimes. Start here: add the ID constant and one row to `runtimes` — product name, whether it only runs on a desktop, and for a CLI runtime its command name, minimum version, whether it has its own login, and whether finding the CLI is enough to create a usable profile (`AutoCreate`). Then regenerate the frontend's copy (`engine-runtimes.gen.ts`, [architecture.md](architecture.md#generated--self-managed-files)).

Device facts, CLI lookup and scanning, dispatch's desktop-only rule, default profile names, default command names, and the frontend's device page and "installed" probes all read it; never write another list of runtime IDs or a CLI name literal. The catalog holds facts only — behavior stays behind `BackendKind`, `cliprober`, `Prober` and `Runtime`. Tests compare `backendKinds`, `cliprober.probers`, `devicefacts.LoginFor` and `agrctl`'s `engineTypes` with it, so they fail until the new row has its implementation.

`agentre-server` still has its own runtime lists (`internal/service/engine_svc`, `frontend/src/lib/enginePorts.ts`, `pluginsPort.ts`); update them in the paired change.

### 2.1 Entity (`engine_profile_entity`)

- Add a `BackendType` constant in `backend.go`:

  ```go
  TypeMyAgent BackendType = "myagent"
  ```

- Implement the `BackendKind` interface in `kinds.go` and register it in `backendKinds`:

  ```go
  type myAgentKind struct{}
  func (myAgentKind) KnownAliases() []string { return nil }            // nil if there are no model_routes
  func (myAgentKind) ProviderTypeMatch(t llm_provider_entity.ProviderType) bool {
      return t == llm_provider_entity.TypeXxx
  }
  func (myAgentKind) RequiresProviderModel() bool { return false }     // true if the bound provider must carry a Model
  func (myAgentKind) AllowsCLIPath() bool { return true }              // fill true for the CLI kind
  func (myAgentKind) ValidateExtra(ctx context.Context, b *Backend) error {
      // validate the kind-specific fields here: sandbox / approval / default_permission_mode / env_json;
      // the common fields (name / type / env_json reserved keys / model_routes alias set / reasoning_effort)
      // have already been run through Backend.Check, so **do not repeat them**.
      return nil
  }
  ```

- Settings that **only your type owns** get a `gorm:"-"` field on `EngineProfile` (`engine_profile.go`) plus a matching `omitempty` field in the shared `syncwire.EngineProfileConfig` contract (`pkg/syncwire/payload.go`), mapped by `EngineProfile.Config` / `SetConfig` in `config.go`. `Backend` embeds the profile, so it has the field already; never copy settings between the two types field by field. They persist inside the single `config_json` column of `engine_profiles`, so adding a type costs no migration and no new column — `engine_profiles` is shared by every type, and a column that only one type ever writes states nothing that `BackendKind` does not already own. A migration is only needed for a setting that **several** types read (`reasoning_effort`, `env_json` are the existing ones). A profile never holds a device or a CLI path: the CLI path is a device setting per runtime type (`device_cli_paths`) that the executing side adds at turn time.

  The trade-off is that these settings cannot be query predicates. That has never been needed: they are read on one path only — resolve the profile, then start the subprocess.

- The `IsXxx()` convenience predicate methods are not mandatory, but adding them improves readability for chat_svc / the frontend (see `IsClaudeCode/IsCodex/IsPiAgent`).
- Rich domain model boundary: **new fields go into the entity first, and the methods (validation, defaults, serialization) are written in the entity too**; the service only does cross-entity orchestration. `Backend.Check` already dispatches to `BackendKind.ValidateExtra`, and `EngineProfile.Check` runs the same rules on a `Backend` built from the profile — never write another switch in the service.
- A new profile created without a name is named after its runtime (`DefaultEngineProfileName`, from the catalog's product name).

### 2.2 Database migration

Only touch this when there are new fields. Rules:

- **Create a new** `YYYYMMDDNNNN_xxx.go` in `migrations/`, exporting `migrationYYYYMMDDNNNN()`.
- **Do not modify existing migrations** — even fixes are written as new patch migrations.
- DDL goes through native SQL (`tx.Exec(...)`); do not rely on the implicit behavior of `AutoMigrate`.
- Append to the **end** of `migrations/migrations.go::migrationList()`.
- The default value must let existing rows pass entity.Check (usually `'' / '{}' / 0`).

### 2.3 Prober + CLI probing + Env wiring

`engine_profile_svc.Prober` abstracts "run one self-check round against a backend → return reply or error", for the frontend "test connectivity" button.

> A backend that drives an **already-running service** (openclaw / hermes) skips the CLI-probing and env-wiring parts of this section entirely: it has no local process, and its Prober reuses the protocol dial and stops at the handshake. See [§2.9](#29-hermes-backend-implemented-reference).

- Register in `prober.go`:

  ```go
  var proberRegistry = map[engine_profile_entity.BackendType]Prober{
      engine_profile_entity.TypeBuiltin:   builtinProber{},
      engine_profile_entity.TypeMyAgent:   myAgentProber{},
  }
  ```

- If a CLI-kind backend wants to test through a local gateway, extract the env wiring into `internal/pkg/agentruntime/clienv.go` (`BuildClaudeCodeEnv` / `BuildCodexEnv` / `BuildPiAgentEnv` are all here), **sharing the same wiring rules as the chat-path runtime** (the actual chat run and Test must not drift; see `BuildClaudeCodeEnv` / `BuildCodexEnv` / `BuildPiAgentEnv`). Backends like piagent that do not go through the Agentre gateway must also share the same env builder, to avoid the prober and the runtime drifting in their understanding of `env_json` / reserved keys.
- If it is the CLI kind, add its self-check to `probers` in `internal/pkg/cliprober/probe.go`. Finding the binary needs no code: `cliprober.ResolveCLIPath` reads the command name from the catalog. `engine_profile_svc/resolve_cli.go` is the entry adapter; it does not classify types itself and does not need changing.

### 2.3.1 Device facts and dispatch

Dispatch only sends a session to a device whose reported facts say it can run the profile's runtime, so a new type has to show up in the facts and in the shared rule:

- **CLI runtime** — nothing to register beyond its catalog row ([§2.0](#20-runtime-catalog-engineruntime)): every device reports whether the CLI is found (through `cliprober.ResolveCLIPath`, with this device's `device_cli_paths` override first), its path and `--version`, against the row's `MinimumVersion`. A row with `NativeLogin` (as Claude Code and Codex have) also needs a branch in `devicefacts.LoginFor` (`login.go`) that only checks whether the CLI's credential **exists** — never read or report its value. The desktop and `agentred` share this collector, so there is nothing to add per host.
- **No local CLI, or desktop only** — a catalog row with `DesktopOnly` (builtin / hermes / openclaw) makes `pkg/syncwire/dispatch.Evaluate` skip the installed-runtime check and refuse the profile on a non-desktop device (`ReasonRuntimeDesktopOnly`). A type that has no CLI but can run on `agentred` (as acp) needs its own branch there. Either way add a `dispatch_test.go` case, because the desktop and `agentre-server` both evaluate the same function. A type with a device-local credential reports its presence per profile from `devicefacts` (as Hermes / OpenClaw do) and dispatch checks it (`ReasonNoCredential`).

### 2.4 Runtime (core)

Create a new package `internal/pkg/agentruntime/runtimes/<name>/`, with at least 3 files:

1. **`runtime.go`** — implements the `agentruntime.Runtime` interface:

   ```go
   var defaultRuntime = New()

   func init() {
       agentruntime.RegisterRuntime(engine_profile_entity.TypeMyAgent, defaultRuntime)
   }

   type Runtime struct { /* sessions map[int64]*active */ }

   func New() *Runtime { ... }

   func (r *Runtime) Capabilities() capability.Capabilities { ... }

   func (r *Runtime) Run(ctx context.Context, req agentruntime.RunRequest) (
       <-chan agentruntime.Event, *agentruntime.RunResult, error,
   ) { ... }
   ```

   - **`Capabilities()` must return a stable result** (the same across repeated calls on the same runtime); the frontend capability gating / remote prefetch both depend on this semantics.
   - The channel returned by `Run` **must be closed when the turn ends** (regardless of Done / Error / Abort). **`*RunResult` must not be read before the channel is closed** — `RunResult` is filled asynchronously.
   - When `RunRequest.Cwd` is non-empty, use it directly as cwd; when empty, fall back to `agentruntime.AgentCwd(req.AgentID)`. **Do not reverse-depend on `project_svc`**.
   - When launching a local CLI subprocess, call `procattr.ApplyNoConsoleWindow(cmd)` before `cmd.Start()`. This is required for Windows GUI builds; otherwise every agent turn can flash a transient console window.
   - When `ForkAnchor` is non-empty, implement "Regenerate" — see claudecode using `--fork-session` and codex resolving the turn boundary through `thread/turns/list` before calling `thread/revert`.
   - Call `unregister(sessionID)` to clear the sessions map before the main goroutine exits, to avoid a leak.

2. **`translator.go`** — translates the backend's own events into sealed `agentruntime.Event`:

   ```go
   func translate(ev myAgentEvent) (events []agentruntime.Event, usage *provider.Usage, stopErr error) { ... }
   ```

   - **Keep it a pure function** — one frame in, 0/1/n frames out, **does not read or write runtime state**. State aggregation (merging consecutive `SteerConsumed` arriving at the same safe point, matching a receipt to its message) is done in the `runtime.Run` drain loop.
   - Tool recognition goes through `internal/pkg/agentruntime/canonical` — whatever can be recognized as `FileWrite/FileEdit/PlanUpdate/AgentSpawn` fills `ToolCall.Canonical`, so the UI projection / frontend cards reuse the same set; leave the unrecognizable as raw.
   - `EventUsage`: the translator internally computes `TotalInputTokens` per family (Anthropic = prompt+cached+cacheCreation; OpenAI = prompt), so downstream no longer makes family judgments. This drives what the message and the context bar **show**; it is not what gets booked.
   - **Usage reporting (mandatory)**: every runtime declares, in its own `usage.go`, how the main line and sub-agents report spent tokens by implementing `agentruntime.UsageReporter`. Each lane is `UsageLaneReported` or `UsageLaneNotReported` (the backend cannot give it; say why); a lane that is not wired yet fails the contract test. For a reported lane, emit one `agentruntime.UsageReported` when a model call ends, carrying `usage.Entry` values:
     - `DedupeID` is the backend's own stable ID for the call, so a repeated frame or a replay yields the same value. `Model` is what the backend reported, empty when it did not — never guessed. `Subagent` marks the lane.
     - Fill `usage.Report` with the backend's raw numbers and let `usage.Normalize` turn them into the five buckets; set `InputIncludesCache` for OpenAI-style input. Do not subtract cache or sort cache-write tiers yourself.
     - A backend that only gives running totals keeps a `usage.Baselines` and calls `usage.Advance` for the difference; pass `usage.FirstFromZero` only when the counter is known to start with this session.
     - A backend whose running total mixes the main line with sub-agents sends it as an `Entry` that carries only `DedupeID` and `Reading`. The ledger turns it into spent tokens with `usage.Settle` on the machine that ran the turn; do not subtract the main line yourself.
     - Report calls cut short by stop, steer or an error too. Never report while decoding a stored transcript: imported history is not new spending.
     - The runtime does not write anything. Deduplication across the session, time, attribution and storage belong to `usage_svc` — see [architecture.md](architecture.md#usage-ledger).

3. **`runtime_test.go`** + **`translator_test.go`** — mandatory for TDD:
   - **Capabilities matrix test**: the declared cap=true must match the implemented sub-interfaces (Steerer / Aborter / etc.). See `runtime_test.go::TestXxxCapabilities`.
   - **Translator pure-fn test**: table-driven coverage of every event kind + boundaries (empty tool input / error frame / partial field missing). Use Convey-nested scenario descriptions.
   - **Run integration test**: use a fake backend client / fake session to verify event batch ordering, `SteerConsumed` merging, Abort unlocking, and the RunResult terminal state.

#### Optional control sub-interfaces

Implement according to the Capabilities declaration (**if you declared cap=true, you must implement the corresponding interface**; the matrix test will catch it):

| Cap | Interface | When to implement |
| --- | --- | --- |
| `CapSteer` | `Steerer`, `DeliveryProfiler`, and `SteerModeChanger` when there is more than one mode | takes messages while a turn runs |
| `CapCancelSteer` | `SteerCanceler` | can withdraw a message the AI has not read yet |
| `CapDrainSteer` | `SteerDrainer` | holds messages for the next turn in `NextTurnSteers` |
| `CapAbort` | `Aborter` | the user's "Stop" button — basically must be implemented |
| `CapSetPermission` | `PermissionModeSetter` | switch permission mode at runtime |
| `CapAnswerUserAsk` | `AskAnswerSink` | handle reverse ask_user_question |
| `CapToolPermission` | `ToolPermissionSink` | handle the `can_use_tool` protocol |
| `CapForkSession` | `RunRequest.ForkAnchor` built-in semantics | "Regenerate" goes through fork |
| `CapReportContextWindow` | emit `ContextWindowUpdated` | the runtime can probe the model's actual window (codex has it natively in the protocol; claudecode reports a number only when its own settings decide the limit, else `Tokens: 0` with the model for the host to resolve, see [architecture.md](architecture.md#context-length); piagent exclusively reads Pi RPC metadata (`get_state.model.contextWindow` at startup plus `get_session_stats.contextUsage.contextWindow` refreshes), carrying the live value on usage snapshots so custom-provider model metadata remains authoritative) |
| `CapCompact` | `RunRequest.Compact=true` built-in semantics | native compact turn |
| `CapImageInput` | `RunRequest.UserBlocks` image blocks | supports multimodal user input; when unsupported, chat_svc rejects an image-carrying turn before calling the runtime |
| `CapGoal` | `GoalController` | exposes a session/thread-level objective the host can get / set / clear (codex thread goal; remote-forwarded) |
| `CapMCPTools` | `RunRequest.MCPServers` (no sub-interface) | the runtime consumes MCP tool servers injected at launch; the org/subagent MCP tools gate on this cap — see the matrix above |
| `CapSkills` | `RunRequest.EnabledPlugins` (no sub-interface) | the runtime injects per-agent skill-pack/plugin overrides at launch; sparse map, unlisted plugins inherit global CLI config — see the matrix above and §7 |
| `CapStopBackgroundTask` | `BackgroundTaskStopper` | stops a single background task by CLI task id without an in-flight turn (claudecode `stop_task`) |
| `CapReasoningEffort` | `Backend.ReasoningEffort` (no sub-interface) | the runtime forwards the backend's reasoning effort to its engine; gates the composer's reasoning-effort picker |
| `CapAutonomousTurn` | `AutonomousTurnSource` | the backend spontaneously produces a turn with no user input (claudecode, OpenClaw, Hermes) — **the only forward channel**; see item I below |

For caps you do not implement: **chat_svc returns `ErrUnsupported` when it receives the frontend request** — the error code has already been made a sentinel at the wire layer for transparent cross-process propagation, so **do not invent your own error**.

#### The control interfaces one by one (**must-read before onboarding**)

The following breaks down the protocol details, field semantics, and claudecode/codex/piagent differences of the reverse channels (A–H), plus the **one forward channel** `AutonomousTurnSource` (item I). When onboarding a new backend, **go through each item** against your implementation; don't guess by intuition.

##### A. Steerer and its companions — messages sent while a turn runs

The contract is in `internal/pkg/agentruntime/delivery.go`, with the two queues in `next_turn_steers.go` and `steer_ledger.go`; `SteerCanceler` and `SteerDrainer` are in `runner.go`:

```go
type Steerer interface {
    Steer(ctx context.Context, sessionID int64, req SteerRequest) (SteerReceipt, error)
}
type SteerModeChanger interface {
    ChangeSteerMode(ctx context.Context, sessionID int64, queuedID string, mode DeliveryMode) (SteerReceipt, error)
}
type DeliveryProfiler interface {
    DeliveryProfile(sessionID int64) DeliveryProfile
}
type SteerCanceler interface {
    CancelSteer(ctx context.Context, sessionID int64, queuedID string) ([]string, error)
}
type SteerDrainer interface {
    DrainPending(ctx context.Context, sessionID int64) []ConsumedSteer
}
```

**Order.** The host calls `Steer` for one session one message at a time, in the order the messages reached it (`turnhandover.Table.InOrder`, in chat_svc and in `agentred`). A runtime may therefore wait inside `Steer`, for example until a turn has started; it does not have to order waiting calls.

**What the runtime answers**

- **`DeliveryProfile` is per session**, not per backend: claudecode answers from that session's CLI, OpenClaw from how the running turn was opened. A session the runtime does not know gets the backend's usual answer. The frontend offers exactly what it says.
- **`SteerRequest`** carries the host's `QueuedID`, the text, the full `Blocks` when there is an attachment, and the mode (empty = the profile's default: `insert` if supported, else `after_turn`). Pass it through `DeliveryProfile.Resolve` first: it refuses a mode the profile does not list and turns an insert with an image into `after_turn` where the running turn cannot take images. An image is never dropped to send the text alone.
- **`SteerReceipt`** says what really happened: the mode used (it may differ from the one asked for), the state (`waiting_step` / `after_turn` / `sent`), whether this message can be withdrawn and whether it can be changed to `now`. Answer per message and for this moment.
- **Errors.** An error from `Steer` means the message was not taken and will never be delivered. `ErrNoActiveTurn` makes the host open an ordinary turn with it, so a message that failed because the turn was stopped while it was being handed over needs another error (codex and piagent: `errTurnOver`). `ChangeSteerMode` and `CancelSteer` answer `ErrSteerNotFound` for a message already read, withdrawn or unknown; a failed mode change leaves the message as it was. `CancelSteer("")` withdraws everything.

**Where an accepted message is.** In exactly one place at any time. Two shared types keep track of it. Neither has a lock of its own: guard them with the runtime lock that guards the running turn, because "is a turn running" and "where does this message go" must be one decision.

- `SteerLedger` — handed to the engine, not reported as read. `Add` before handing over, since the receipt can arrive before the engine's answer; then `Sent`, `Consume` on the receipt, or `Withdraw` once the engine confirmed the removal.
- `NextTurnSteers` — held on our side for the next turn. `HoldNow` puts a message before the ordinary ones; `HoldFront` puts back what the engine had but did not read.

**Delivery and the end of a turn**

- When the engine reports that the AI read a message, emit `agentruntime.SteerConsumed` with it, once; only then does it leave the queue and enter the transcript. Match by the message ID the engine echoes. Pi echoes none, so `pkg/piagent` follows its `queue_update` frames; comparing the text alone is not enough. If it cannot be known, say so in `ConsumedSteer.Note`: `unconfirmed` (the turn ended normally) or `sent_before_stop`.
- **Normal end** — an inserted message the turn did not read goes back into `NextTurnSteers` (`HoldFront`), unless the engine opens a turn for it. The host then calls `DrainPending` after every turn that ended normally, user and autonomous alike (chat_svc `leftover_steer.go` for local sessions, `agentred` `handlers/runtime.go` for its own) and runs the batch as the next turn. A non-empty answer also keeps the session "in a turn" until the next `Run` registers (`HandedOff` / `EndHandoff`), so a message arriving in between is held instead of refused. Return nothing while the engine runs a turn of its own.
- **Batches** — `DrainPending` returns plain messages up to the next compact command, or that command alone (`NextTurnSteers`); a batch with a `now` message stops before the first `after_turn` one. The compact command (`agentruntime.IsCompactCommand`) only works as a turn of its own, so it is always `after_turn`, and nothing queued behind it may be inserted. It becomes a `Compact` run on backends with `CapCompact` and an ordinary prompt on claudecode.
- **Error or user stop** — nothing undelivered may run afterwards: withdraw it from the engine and drop what is held. The host moves it to the queue's "undelivered" list (see **What every interface sees** below). It calls `CancelSteer("")` afterwards to be sure; an answer that lists nothing is normal, while an error means the engine may still run them and is logged as a warning. A host that knows accepted messages will not be delivered (stopped while wrapping up, engine gone, next turn not saved) also ends that turn with `ErrAborted` for its clients.

**What every interface sees** is kept by the host, not by the runtime: the executing host owns the queue in `internal/pkg/turnhandover.Table` (chat_svc on the desktop, `agentred`'s `handlers.SessionQueue`). A new engine adds nothing to it, but the host depends on what it answers:

- `Steer` returns a truthful `SteerReceipt` and `DeliveryProfile`: they become the entry's mode, state and offered actions.
- Every accepted message is accounted for with its own `QueuedID` (`SteerConsumed`, `DrainPending`, `CancelSteer` or `AutonomousTurn.Queued`), otherwise it stays queued.
- A message the engine already sent and cannot take back is reported consumed with a `Note`; without one it ends up undelivered and the user may send it twice.

A new executing host (not a new engine) must pass `internal/pkg/turnhandover/queuetest`; `queuetest/guard_test.go` fails for a package that holds a `turnhandover.Table` while neither its tests nor its parent directory's run the suite.

**Stop and resend.** `now` on an engine that can only be interrupted is `StopAndResend(mu, place, stop)`. Give every turn one `TurnPreempt` (`NewTurnPreempt`) when `Run` registers it, and keep this order:

1. `place` runs under the runtime lock. It checks that a turn is running, puts the message at the front (`HoldNow` / `Promote`) and returns that turn with an `undo`; a nil turn means there is nothing to stop and the message just stays held.
2. `stop` runs outside the lock. It returns once the interrupt is written and must not wait for the turn to end. If it fails, `undo` restores the queue; `ErrNoActiveTurn` counts as stopped.
3. When the turn ends: take it out of the runtime's table under the lock, so that no new stop aims at it, then call `TurnPreempt.Settle(result, userStopped)`, then close the event stream. `Settle` waits for a stop still being sent, which could otherwise hit the resent turn. For a turn stopped this way it clears `RunResult.StopErr` and sets `Preempted`, so the host drains the queue as after a normal end; if the user stopped the turn as well, it changes nothing.

**What the host relies on.** After a turn that ended normally, every message `Steer` accepted ends up in exactly one of: `SteerConsumed`, `DrainPending`, the result of `CancelSteer`, or the `Queued` of a turn the engine opened. Otherwise `AutonomousTurns` must close. Until then the host keeps the finished turn waiting and the session running, so a message that is never accounted for leaves it running until the user stops it ([session-lifecycle.md](session-lifecycle.md#turns-the-engine-opens-for-queued-messages)).

**The test every engine must pass** is `runtimes/steertest`. `steertest.Run` drives the runtime against the engine's fake peer (`steertest.Peer`) and takes its expectations from the declared `DeliveryProfile`: each mode delivered and reported once, a message racing the end of the turn, images, withdrawal, order, mode changes, and nothing left to run after a stop or an error. `steertest.RunUsage` runs the same deliveries and endings with a peer that spends tokens and checks that each model call is booked once. Run them once per variant that answers a different profile, as claudecode does for its CLI versions.

**How claudecode does it** (`runtimes/claudecode/steer.go`, `main_turn.go`; protocol in `pkg/claudecode/queue.go`):

- Messages go into the CLI's own queue as user frames with a `uuid` and a priority: `insert` = `next`, `after_turn` = `later`, `now` = `now`. The CLI echoes the `uuid` when it reads the message.
- `cancel_async_message` withdraws one message; only the CLI's confirmation counts. The queue cannot change a priority, so a mode change withdraws the message and queues it again under a new `uuid`. A user stop is an `interrupt` with `cancel_queued`, which empties the queue in the same step.
- What the running turn did not read stays in the CLI, which opens the next turn itself; that turn arrives through `AutonomousTurns` with `Queued`. When a turn reports an error, the runtime withdraws the queue before the CLI closes that turn, because the CLI would start the next message at once.
- The `init` frame tells what the CLI can do: `interrupt_cancel_queued_v1` in `capabilities` for the queue, version 2.1.286 or later for a `now` that keeps commands running. Until a session's first `init`, the profile is that of the last CLI that reported (or a current one), and messages wait on our side.
- A CLI without the queue uses `NextTurnSteers` and `StopAndResend` like the other engines.

**The PostToolUse hook only reports the working directory.** The CLI runs `claudecode hook post-tool` (`agrctl` on the desktop, `agentred`'s own binary on a daemon) after each tool. It calls `GET /hook/v1/location` on the local gateway with `session_id=location:<sid>`, `tool_use_id` and `cwd`; `httpgateway.HookLocations` keeps that until the runtime stamps it on the tool result (`SetHookLocations`). The path and the answer `{"messages":[]}` keep an older shape, because the installed `agrctl` and the running app can be of different versions: an older hook would inject any message the answer lists, and an older app would hand its queued messages to a bare session ID, which the `location:` prefix prevents.

##### B. Aborter — the "Stop" button

Interface signature (`Aborter` in `internal/pkg/agentruntime/runner.go`):

```go
type Aborter interface {
    Abort(ctx context.Context, sessionID int64, turnToken uint64) (AbortOutcome, error)
}
```

- **`turnToken` addresses one turn**: `0` aborts whatever turn is currently active on the session; a non-zero token (exposed on `RunResult` / `AutonomousTurn` / `SubagentActivity`) aborts only while that turn is still the active one, otherwise it is a stale no-op returning `(AbortOutcome{}, nil)` — a late abort must never kill a newer turn. `AbortOutcome.TurnKind` reports which kind of turn was interrupted (`TurnKindUser` / `TurnKindAutonomous` / `TurnKindSubagentActivity`, or `TurnKindNone`).
- **Idempotent + concurrency-safe**: it may be called at the same time as the runner's own drain goroutine.
- **Must unblock I/O**: claudecode writes a `control_request{interrupt}` frame to stdin; codex calls the `turn/interrupt` RPC; piagent writes `clear_queue` and then `abort`; builtin cancels `turnCtx`. **The ctx cancel must unblock all blocking reads** — this is the prerequisite for "Stop" to take effect.
- **Clear the queue too**: a stop also drops every message the AI has not read, on our side and in the engine, or it would start a turn of its own afterwards. claudecode asks for that in the same frame (`cancel_queued`, `Session.InterruptAll`), Pi through `clear_queue`, OpenClaw by aborting the whole session instead of one run while it holds unread messages.
- **Return value**: when the sessionID has no in-flight turn, return `ErrNoActiveTurn`, which chat_svc translates into `code.ChatStopNoActive`.
- **RunResult.StopErr**: when the user actively aborts, the runner **should** fill `agentruntime.ErrAborted`, so that chat_svc can distinguish the three states "normal Done / user abort / real error". A turn the engine opened itself **must**, even when it finished just before the stop: its messages are withdrawn by then, and without `ErrAborted` the host waits for a next turn that never comes.

##### C. ToolPermissionSink — `can_use_tool` tool approval

> **piagent currently does not support this** (no equivalent protocol). **codex does** — via the app-server `requestApproval` protocol (`runtimes/codex/runtime.go` `SubmitToolPermission`); it carries allow/deny + alwaysAllowSession but **drops DenyReason** (the deny-message param is ignored, since the codex protocol has no deny-feedback field). The following uses claudecode as the blueprint; copy the relevant parts when a new backend has an equivalent protocol.

Interface signature (`ToolPermissionSink` in `internal/pkg/agentruntime/runner.go`):

```go
type ToolPermissionSink interface {
    SubmitToolPermission(ctx context.Context, sessionID int64, requestID string,
        allow, alwaysAllowSession bool, denyReason string) error
}
```

**The complete call chain**:

1. **Backend receives a can_use_tool control request** (all tools except AskUserQuestion go through here) → translator/runtime emits:

   ```go
   agentruntime.ToolPermissionRequest{
       RequestID:  "ctl-xxx",        // backend-private handle (claudecode = control_request.request_id)
       ToolCallID: "toolu_xxx",      // links to the tool_use in the assistant stream; may be empty in a race
       ToolName:   "Bash",           // tool name; the service uses it to recognize the ExitPlanMode special case
       Input:      rawInputJSONBytes,// the raw control_request.input bytes; the frontend JSON.parses it itself
   }
   ```

2. **chat_svc persists** (`internal/service/chat_svc/tool_permission.go`):
   - Converts it to a `blocks.ToolPermissionBlock` and adds it to the acc.
   - Projects it into a `ChatBlock{Type:"tool_permission_request"}` pushed to the frontend; canonical carries `ToolPermission{...}` or (when ToolName=="ExitPlanMode") `PlanApproveRequest{...}`.

3. **Frontend renders the approval card**: two buttons Allow / Deny; Allow can check "Remember for session" (alwaysAllowSession), Deny can fill in a deny reason.

4. **Frontend replies → service**: calls `AnswerToolPermission(sessionID, requestID, allow, alwaysAllowSession, denyReason, targetPermissionMode)`.

5. **service projects it back in reverse**:
   - `selectRunner()` type-asserts to `ToolPermissionSink` and calls `SubmitToolPermission(...)`.
   - claudecode implementation: writes a control_response frame to the subprocess stdin:
     - `allow=true` → `PermissionResult{Behavior:"allow", UpdatedInput: parsedInput}`; when `alwaysAllowSession=true`, it additionally attaches `UpdatedPermissions=[{type:"addRules", rules:[{toolName}], behavior:"allow", destination:"session"}]`, and the CLI maintains the subsequent allow rules itself.
     - `allow=false` → `PermissionResult{Behavior:"deny", Message: denyReason || "User denied..."}`; the CLI feeds the Message **back to the LLM as a tool_result**, so the AI gets the specific feedback and re-plans.

6. **After the runtime completes the write-back**, it emits the terminal frame:

   ```go
   agentruntime.ToolPermissionResolved{
       RequestID: "ctl-xxx",
       Allowed: true, AlwaysAllow: true, DenyReason: "",
   }
   ```

   chat_svc patches it back into that ToolPermissionBlock in the acc, ensuring correct on-disk persistence when the turn finalizes.

7. **When the engine stops waiting without an answer** (claudecode: `control_cancel_request`, sent when a stop or an inserted `now` message interrupts the pending call), take the waiter first, so a late answer gets `ErrWaiterNotFound`, then emit the same frame with only `RequestID` and `Expired: true`. The card becomes "no longer valid" instead of "denied" and the session leaves the waiting state. Both hosts report the requests still open when a turn ends the same way (`handlers.AbandonedRequests`). After a turn that ran to its end they first ask `WaiterLister` which ones the engine still waits for: a background subagent's approval may outlive the turn. All of this applies to `UserAskResolved` as well.

**Key points for onboarding a new backend**:
- The ToolName field must be filled — chat_svc uses it for special-case recognition (ExitPlanMode).
- DenyReason is not just a log — it must be feedable back to the LLM as a tool_result by the backend (otherwise the AI does not know why it was denied).
- Pass the Input raw bytes through; do not parse and re-marshal them (the frontend may rely on the original key order / numeric precision).

##### D. AskAnswerSink — reverse-asking the user a question

Interface signature (`AskAnswerSink` in `internal/pkg/agentruntime/runner.go`):

```go
type AskAnswerSink interface {
    SubmitAnswer(ctx context.Context, sessionID int64, requestID string,
        questions []AskQuestion, answers []AskAnswer, skipped bool) error
}
```

**The key difference from ToolPermission**: AskUserQuestion is **structured Q&A** (single-select / multi-select / Other / password field), not a binary allow/deny; the backend must aggregate the answer map according to its own protocol.

**The complete call chain**:

1. **Backend detects the AskUserQuestion tool/control request** → emits:

   ```go
   agentruntime.UserAskRequest{
       RequestID:        "ctl-xxx",
       ToolCallID:       "toolu_xxx",   // may be empty in a race; the frontend uses RequestID as a placeholder
       ParentToolCallID: "task-...",    // when called inside a subagent, points to the outer Agent.tool_use_id
       Questions: []AskQuestion{{
           ID: "q1", Question: "...", Header: "...",
           MultiSelect: true, IsOther: true, IsSecret: false,
           Options: []AskOption{{Label, Description}},
       }},
   }
   ```

2. **chat_svc persists `blocks.UserAskBlock`** + projects ChatBlock + the canonical UserAsk DTO (`internal/service/chat_svc/ask_user_question.go`).

3. **Frontend renders the UserAskCard**: single-select radio / multi-select checkbox / Other text field / IsSecret password field; provides two buttons Answer + Skip.

4. **Frontend replies → service** `AnswerUserQuestion(sessionID, requestID, answers, skipped)`, where answers is `[]AskAnswerDTO{QuestionIndex, Labels[], OtherText}`.

5. **service projects it back in reverse** `sink.SubmitAnswer(ctx, sessionID, requestID, nil, rtAnswers, skipped)`. **Leave the questions parameter nil** — the backend cached the questions list when it became the waiter, so passing nil lets the backend skip the length check.

6. **runtime writes back to the backend**:
   - **claudecode**: writes a control_response; `UpdatedInput.answers` aggregates the csv labels per question text (`OtherAnswerLabel` replaced with `OtherText`); `Behavior:"allow"`.
   - **codex**: responds to the app-server's `item/tool/requestUserInput` JSON-RPC, with payload = `map[codexQuestionID][]string`; assembled per `buildUserInputAnswers`.
   - **builtin Agent**: in-process channel.
   - **piagent**: currently does not declare `CapAnswerUserAsk`, so the frontend will not open this reverse channel.
   - **openclaw**: sends `question.resolve {id, answers:{answers:{qid:[...]}}}` — one string array per question ID (`internal/pkg/agentruntime/runtimes/openclaw/questions.go`). A secret question's raw text goes to the Gateway only; before the event reaches chat_svc it is already redacted by `agentruntime.RedactSecretAnswers`, so `UserAskResolved.Answers` never carries the content.
   - **hermes**: replies to the v7 `clarify` server request on the same request id (`internal/pkg/agentruntime/runtimes/hermes/clarify.go`) — single-select answers the chosen option's text, multi-select answers a JSON-array string, a question with no options answers the free text verbatim, and a batch of questions aggregates the reply by `qid`.

7. **Skipped semantics**: must let the LLM gracefully see the refusal signal; **do not** allow an empty map (which silently hangs the turn, hapi gotcha #4):
   - claudecode: writes a deny message.
   - codex: `SubmitUserInput(requestID, map[string][]string{})` — an explicit empty map.
   - openclaw: sends `question.resolve {id, cancel:true}`.
   - hermes: a single question answers `""`; a batch cancels the whole group (no `answers` field sent at all).

8. **After the runtime completes**, it emits `UserAskResolved{RequestID, Answers, Skipped}` (`Expired` instead when nobody answered, see C.7), and chat_svc patches it back into the UserAskBlock.

**Key points for onboarding a new backend**:
- `OtherAnswerLabel` is a sentinel constant (`agentruntime.OtherAnswerLabel`); when you see this label, replace it with `AskAnswer.OtherText` — do not send it to the LLM as-is.
- AskQuestion.ID is backend-private (codex uses it as the key; claudecode uses the question text as the key; OpenClaw uses the Gateway `questionId`; Hermes uses `qid`) — the translator must preserve it and not drop it.
- AskQuestion.DisallowOther is decided per question by the backend, not globally: claudecode/codex never set it (unchanged behavior); OpenClaw sets it to `!isOther`; Hermes sets it whenever the question carries options, because Hermes rejects free text there.
- waiter cache: when the runtime receives a UserAskRequest, it **must** cache (RequestID → questions), so that SubmitAnswer can look it back up when questions=nil.

##### E. PermissionModeSetter — switching permission mode at runtime

Interface signature (`PermissionModeSetter` in `internal/pkg/agentruntime/runner.go`):

```go
type PermissionModeSetter interface {
    SetPermissionMode(ctx context.Context, sessionID int64, mode string) error
}
```

> This is a **session-level permission switch**, not plan content. Keep the two concepts separate:
> - **PermissionMode** = the runtime state machine for "does it require approval by default / is it in plan mode";
> - **Plan content** = the AI's current todo list (see §F).

**Valid mode values** (from `capability.PermissionModeMeta.AllowedModes`):
- claudecode: `{default, acceptEdits, plan, bypassPermissions}`
- codex: `{default, plan}` (**runtime switching prohibited**, `SwitchableDuringTurn: false`)

**Two different fields**:

| Field | Meaning | Who writes |
| --- | --- | --- |
| `chat_sessions.permission_mode` | the CLI runtime's current mode (changed by SetPermissionMode) | chat_svc's PermissionModeWriter |
| `chat_sessions.permission_mode_at_launch` | the `--permission-mode` snapshot delivered at spawn | the runtime returns it via `RunResult.LaunchPermissionMode`, and chat_svc writes it to DB |

Historical lesson: the runtime must not call `chat_repo.Session().Update...` directly — the agentred daemon does not bootstrap chat_repo, so it would nil-panic. **State is returned via RunResult.**

**DefaultMode vs LaunchDefaultMode** (`capability.PermissionModeMeta`):

| Field | Use | claudecode | codex |
| --- | --- | --- | --- |
| `DefaultMode` | the default mode name for UI display/computation | `"acceptEdits"` | `"default"` |
| `LaunchDefaultMode` | the fallback string the wire layer uses at spawn | `""` (does not attach the flag, letting pkg/claudecode fall back to acceptEdits) | `"default"` (the protocol requires an explicit collaborationMode at every launch) |

**Two trigger paths**:

1. **Active switch** (the frontend clicks the PermissionModePill):
   - frontend → `SetPermissionMode(sessionID, mode)`
   - service persists `chat_sessions.permission_mode` → attempts `runner.SetPermissionMode(ctx, sessionID, mode)`
   - the claudecode runtime writes a control_request to the CLI; codex returns `ErrUnsupported`, and starts the next spawn reading the new mode from DB.

2. **Passive switch** (the CLI reports it itself):
   - the runtime emits `agentruntime.PermissionModeChanged{Mode: "acceptEdits"}`
   - `handlers.PermissionModeChangedHandler` persists a `PermissionModeChangeBlock` + writes to DB via `PermissionModeWriter.SetMode` + emits a `StreamSessionStatus` patch.

**Frontend PermissionModePill behavior** (capability projection):

```ts
const meta = caps.PermissionModeMeta
const canSwitch = meta.SwitchableDuringTurn && agentStatus !== "waiting"
const order = meta.Order         // pill cycle order
const showBypass = session.permission_mode_at_launch === "bypassPermissions"
// bypassPermissions only appears in the pill if it was explicitly chosen at launch, to avoid being abused after the fact
```

##### F. ExitPlanMode — the special approval flow for plan → acceptEdits

ExitPlanMode is a plan-exit protocol implemented by **reusing the ToolPermission channel** (claudecode-specific; codex has no equivalent):

1. After the CLI finishes planning in plan mode, it calls the `ExitPlanMode` tool → the backend emits `ToolPermissionRequest{ToolName: "ExitPlanMode", Input: {plan: "..."}}`.
2. chat_svc detects `ToolName=="ExitPlanMode"` in `internal/pkg/transcript/handlers/tool_permission.go`, and **additionally assembles** `Canonical = PlanApproveRequest{Plan, Actions}`, so the frontend renders with `PlanApproveCard` (instead of the generic ToolPermissionCard).
3. `Actions` is assembled by `handlers.BuildPlanApproveActions(launchPermissionMode)` in the ToolPermissionRequest handler (`internal/pkg/transcript/handlers/plan_approve.go`), with the rules:
   - normal launch (empty / default / acceptEdits / plan) → `[plan.approve.accept_edits, plan.approve.manual, plan.refine]`
   - launch="bypassPermissions" → the first item is **replaced** with `plan.approve.bypass_permissions` (not appended), yielding `[plan.approve.bypass_permissions, plan.approve.manual, plan.refine]`
   - `plan.refine` carries `RequiresFeedback: true` — the frontend expands a feedback textarea; after the user submits, it goes through `Allow=false` + `DenyReason=feedback` (the CLI feeds the message back to the AI as a tool_result to continue planning), **not** allow + switch back to plan mode
4. The frontend calls `AnswerToolPermission` according to the action the user clicked: approve kinds → `Allow=true, TargetPermissionMode=mapPlanApproveAction(actionID)` (see `internal/service/chat_svc/plan_action.go`: bypass→`bypassPermissions` / accept_edits→`acceptEdits` / manual→`default`); refine → `Allow=false, DenyReason=feedback`.
5. The service first calls `SubmitToolPermission()` (after the CLI receives an approve, it automatically switches plan → default). When `Allow=true` and `TargetPermissionMode` is non-empty and not `"default"`, it **relays** a call to `SetPermissionMode()` to switch to the target — so `acceptEdits` / `bypassPermissions` relay, `Manual` (=`default`) does not relay, and `refine` does not relay either since `Allow=false` (`internal/service/chat_svc/tool_permission.go`).

**Key points for onboarding a new backend**: for a backend that has plan-exit semantics, naming the ToolName `"ExitPlanMode"` lets it directly reuse the frontend PlanApproveCard — do not invent a new tool name.

##### G. Plan content update — the PlanUpdated event

Interface shape (**one-way emit, no reverse channel**):

```go
agentruntime.PlanUpdated{Plan: canonical.PlanUpdate{
    Text:    "...",             // the full Markdown plan (codex item/plan/delta passthrough)
    Steps:   []canonical.PlanStep{{Step, Status: pending|inProgress|completed|canceled}},
    Actions: []canonical.PlanAction{...},  // claudecode does not fill it (plan exit goes through the §F ExitPlanMode channel);
                                           // codex, when in plan mode + Text is non-empty, has the translator
                                           // attachPlanModeActions append [Execute, Refine]
}}
```

**Two wire shapes merged into one sealed event**:

- **claudecode has two paths** —
  - `TodoWrite` tool calls go through the translator → `ToolCall.Canonical = canonical.PlanUpdate` (**does not** emit a separate PlanUpdated event; the frontend just reads canonical off the ToolCall);
  - `TaskCreate` / `TaskUpdate` incremental calls have `claudecode/task_aggregator.go` maintain the full task list across turns, emitting a full `agentruntime.PlanUpdated` snapshot on each change.
- **codex**: two triggers — the `turn/plan/updated` notification sends `Steps[]`; `item/plan/delta + item/completed{type:"plan"}` streams `Text`. The translator funnels them into the same PlanUpdated event, so downstream no longer branches on the two states (`internal/pkg/agentruntime/runtimes/codex/translator.go`). codex also, while in plan mode, attaches `[plan.execute, plan.refine]` two actions to the PlanUpdate via `attachPlanModeActions`, and the frontend PlanCard renders the buttons directly.
- **PlanText preserves the trailing newline**: after trimming, the frontend markdown renderer mistakes it for "no trailing newline" and breaks the formatting — use only `strings.TrimSpace` to judge "is it empty", and **do not** trim before emitting.

**chat_svc persists a PlanBlock** (`internal/service/chat_svc/plan_block.go`):
- projects it into a `ChatBlock{Type:"plan"}`
- the frontend PlanCard renders the full text; `TaskProgressBar` reads `steps[].status` for the progress bar
- multiple PlanUpdated within the same turn go through mutate (overwriting by PlanBlock key), without repeatedly landing new blocks

##### H. Subagent lifecycle — normalized runtime contract

Interface shape (**one-way emit, 3 lifecycle events plus nested tool events**):

```go
agentruntime.SubagentStarted{ToolCallID, Info: SubagentInfo{Mode, Runs}}
agentruntime.SubagentProgress{ToolCallID, Info: SubagentInfo{Mode, Runs}}
agentruntime.SubagentDone{ToolCallID, Info: SubagentInfo{Mode, Runs}}
agentruntime.ToolCall{ParentToolCallID, SubagentRunID, ...}
agentruntime.ToolResult{ParentToolCallID, SubagentRunID, ...}
```

- **ToolCallID** is the tool-use ID of the outer parent `Task` / Agent / subagent tool. `SubagentInfo.Runs` is a full snapshot; a producer that reports one run per outer call (claudecode) leaves `Mode` / `Runs` empty.
- **Pi is stateful at the drain boundary**: `runtimes/piagent/translator.go` remains a pure RPC-event mapper, while `drainStream` owns one turn-local tracker per recognized outer subagent call. The Pi-only candidate gate first requires a case-insensitive tool name containing `subagent`, then accepts official single / parallel / chain or generic flat-single inputs without broadening global canonical recognition. Parallel alone is capped at eight input runs; a valid chain is not.
- **Run identity comes from the input slot** (`run-0`, `run-1`, ...), not mutable result text or agent name. Nested calls/results carry both `ParentToolCallID` and `SubagentRunID`; Pi generates their runtime tool-call IDs from an unambiguous `(outer, run, inner)` encoding so equal inner IDs in sibling runs cannot collide.
- **The tracker consumes cumulative snapshots**: per-run call/result identities dedupe repeated updates, orphan results wait for their matching call, final details recover boundaries missed during updates, and sibling boundaries use valid message timestamps with input-index/message-index fallback while preserving order inside each run.
- **Lifecycle ordering is fixed**: outer `ToolCall` precedes `SubagentStarted`; newly recovered nested events precede any full `SubagentProgress` caused by the same snapshot; final nested events and progress precede `SubagentDone`; the outer `ToolResult` closes that subagent lifecycle. On a whole-turn abort with no end frame, the drain emits a terminal snapshot that changes only non-terminal runs to `canceled`, preserves terminal siblings, then discards the tracker.
- **Grouped status remains explicit**: parallel mixed success/failure is `partial`; a failed chain marks untouched later input slots `skipped`; incomplete terminal evidence becomes `unknown` rather than fabricated success. Official `stopReason=aborted` is a failed run, while whole-turn abort cleanup is canceled.
- **claudecode** emits one run per outer call (started → progress → done) and nested `ParentToolCallID`; **builtin** does not emit this lifecycle.
- **codex** makes one card per spawned thread (`runtimes/codex/agent_card.go`), with the thread id as `task_id`. During the turn that spawned it the card travels on that turn's stream. After that, its steps, result and re-invocation (`agentred` stores no steps) arrive on `SubagentCardSource.SubagentCardUpdates`, one stream per process; `chat_svc` and `agentred` write them back to the message that holds the card, after the turn that spawned it has been saved. They belong to no later turn: one that is running, waiting for its first message, or reading a user row off the durable stream is not changed by them.

**Process identity and task ownership.** A runtime whose tasks can outlive a turn reports which local agent process produced each stream: `agentruntime.ProcessID` (from `agentruntime.NewProcessID()`, assigned when the process is spawned; a later process has a larger id, `0` means unknown) on `RunResult.ProcessID` (filled before `Run` returns), `AutonomousTurn.ProcessID` and `SubagentActivity.ProcessID`. Every local backend that produces task cards reports it: claudecode, Codex and Pi (ACP produces none). It stays inside the host and never goes on a wire event.

- The host keeps one `taskowner.Registry` (`internal/pkg/transcript/taskowner`, shared by desktop and `agentred`, no host imports) and hands it, with the session and the turn's process, to the handlers through `turn.TurnContext` (`SessionID` / `ProcessID` / `TaskOwners`; a nil `TaskOwners` means ownership is not checked). A task is keyed by its CLI `task_id`, or by the outer tool call when it has none (`taskowner.KeyFor`).
- `SubagentStarted` — a new task or a re-invocation of an existing one — `Claim`s the task: it succeeds unless a newer process already owns it, and the card write (new block, in-turn resume or cross-turn `ResumeSubagentByTaskID`) runs inside that check. A refused start is a late frame from an older process: no card, no reopening, no live event. The same or a newer process reopens a settled card and the previous status goes into `Resumes`.
- `SubagentProgress` never reopens a settled card: on a completed / failed / canceled / unknown card only a frame carrying a result applies its status and runs. Definite results (`SubagentDone`) still replace `canceled` or `unknown`.
- `WriteIfOwned` (only the owner writes) and `WriteIfUnclaimed` (only while no process has claimed the task in this run) are for settling cards when a process exits and at startup. Each check holds the task's lock for the duration of its write; a write must not call back into the registry.
- chat_svc consumes each process's autonomous-turn and subagent-activity streams with its own watcher (keyed by session + process), so a new process is consumed while the old one drains, and the background-running set records which process started each task: when a process's activity stream closes, only that process's entries are removed. `agentred` forwards each process's autonomous turns the same way. Its registry, exit bookkeeping and forwarder de-duplication live in one `handlers.AgentProcesses` per daemon (`RuntimeDeps.Processes`): handlers are per connection, but a process and its streams outlive the connection that started it, and a stop often arrives on another connection. Its `TurnContext.SessionID` is the backend session key (`runtimeSessionID(conversationID)`).
- **Process exit.** With the identity the runtime also fills `RunResult.ProcessExit` (`*agentruntime.ProcessExitSource`, shared by desktop and `agentred`): `Exited()` closes once the process is reaped, and `Done(streams...)` once it has exited and every stream of the given kinds (`ProcessStreamTurns` / `ProcessStreamAutonomousTurns` / `ProcessStreamSubagentActivity`) it handed out has closed. A closed stream alone does not prove the process is gone, and an exited process may still be delivering frames, so the runtime calls `MarkExited` from the process reaper and `Open(kind)` before handing out each stream (calling the returned func after closing it). A host waits for `Done` of the kinds it consumes, then for its own handling of them, before it settles the cards that process still owns (`WriteIfOwned`) by `SettleUnfinishedSubagent`, and then `Release`s the process from the registry. chat_svc does this in `process_exit.go`; a turn of that process handled after the settle triggers it again; during app shutdown nothing is settled (the next startup does it). `agentred` does the same in `internal/daemon/handlers/process_exit.go`: it waits for `Done(ProcessStreamTurns, ProcessStreamAutonomousTurns)` (it does not consume subagent activity) and for its fanout and autonomous forwarding of that process, lists the conversation's unfinished cards (`RuntimeDeps.OpenCards`) and settles each owned one through `CardSettler` (save, new durable seq, publish to whichever peer is online — none online still allocates); nothing is settled once `agentred` is stopping. Its stop-when-the-agent-is-gone path settles only through `WriteIfUnclaimed`, so a task a live process still owns is left to that process.
- **A stopped or truncated turn** (`handlers.SettleInterruptedTurnCards`): foreground and agrctl cards become `canceled`; background cards stay running (an interrupt does not end the process). If the process does end, its exit handling settles the cards it still owns; when the turn's process is unknown (a runner that reports no identity), they are left for the next startup. The background-running set records them as it does at a normal turn end.
- **A task started without a `task_id`** is claimed under its tool call; when `SubagentProgress` backfills the `task_id`, the same process also claims it under that `task_id`, the key that exit handling and stop use for the stored card.

##### I. AutonomousTurnSource — the forward turn (backend→host)

This is the **only forward channel**: every other sub-interface is the host reaching into the backend, but here the backend tells the host "I opened a whole turn on my own." claudecode, OpenClaw and Hermes implement it.

**Why it exists**: an engine can start a turn the host never asked for. When a claudecode turn ends with a `run_in_background` task still running, the CLI emits `result` but keeps the subprocess alive; when the task finishes it injects a `<task-notification>` and runs a *complete* second turn without any new stdin. It does the same for messages waiting in its own queue. A host that stops reading at the first `result` loses those frames and gets out of step with every later turn.

Interface signature (`internal/pkg/agentruntime/runner.go`):

```go
type AutonomousTurnSource interface {
    AutonomousTurns(sessionID int64) <-chan AutonomousTurn
}
type AutonomousTurn struct {
    Events        <-chan Event // same shape as Run's stream; closes after the turn's result
    Result        *RunResult   // readable after Events closes
    Trigger       string       // why the turn started, see below
    TurnToken     uint64       // addresses this turn in Abort
    ProcessID     ProcessID    // the local process that runs it, 0 = not reported
    CompletedTask *CompletedBackgroundTask
    Queued        []ConsumedSteer // the user's messages this turn answers
}
```

- **`Queued` decides what kind of turn it is.** Non-empty: the engine took these messages from its own queue to open the turn, so it is the user's turn, with a user row and no trigger shown. Empty: a pure assistant turn. The promise a producer makes with it is under "What the host relies on" in [item A](#a-steerer-and-its-companions--messages-sent-while-a-turn-runs).
- **`Trigger`** is `background_task`, `queued_message` (opened for `Queued`) or `external` (something else woke the engine, or it answers a message already in the transcript). A remote session adds `steer` (`agentred` ran held messages as the next turn) and `catchup` (replayed after a disconnect).
- **Register the turn before handing it out.** As soon as the host has it, the session shows as running, so `Steer` and `Abort` must already treat it as the running turn.

Wiring, layer by layer:

- **`pkg/claudecode.Session`** runs one persistent `readLoop` that owns stdout for the subprocess lifetime and assigns each frame to a turn. A turn that *opens* with a background-shaped `task_notification` (`isBackgroundTaskNotification`: has `output_file`, no `subagent_type`), or with the echo of a queued message, is handed out through `Session.AutonomousTurns()`; the others belong to the waiting user turn. This is independent of whether anything consumes the channel.
- **Runtime bridge** (`runtimes/claudecode/autoturn.go`): ranges `Session.AutonomousTurns()` and drains each turn like a user turn (same translator / control protocol / task aggregation) into its own event channel. An approval or question raised in it is answered on that channel, so it does not mix with a user turn running at the same time.
- **chat_svc watcher** (`internal/service/chat_svc/autonomous_turn.go`): `runTurn` lazily type-asserts the runner to `AutonomousTurnSource` and starts one `startAutonomousWatcher` per session and process (deduped on both, so a new process is consumed while the old one drains; exits when the channel closes on evict / `CloseSession`). A turn without `Queued` goes to `driveAutonomousTurn`, which persists it as a **pure assistant message (no user row)**. A turn with `Queued` goes to `takeQueuedTurn` (`queued_turn.go`), which runs it on the same path as a sent message.
- **Concurrency constraint (do not violate)**: the watcher must **never hold the chat per-session lock while draining** `at.Events`. If it blocked on that lock, the Session reader would stall (evOut undrained → active slot never frees → the user's next turn blocks on `Session.turnMu` while holding the chat lock) → deadlock. Cross-turn serialization is provided naturally by the Session's single active slot; the rare overlap (user sends mid-autonomous-turn) is last-write-wins on the session row and reconciled by the frontend `StreamDone → reloadSession`.

**Frontend surfacing**: there is no per-turn stream name for a turn the user never initiated, so the host emits a session-level `chat:autonomous:<sessionID>` event (`StreamAutonomousStarted`, carrying the new rows + the per-turn stream name). `ChatPanel` keeps a standing subscription to that channel; on receipt it inserts the rows + `openStream`s, after which the turn streams exactly like a normal one. A queued turn that directly follows a finished one continues on that turn's stream instead. The transcript renders an `AutoTriggerBanner` before any assistant message whose immediately-preceding message is not a user message (the structural signature of an autonomous turn).

#### Ending the agent process

A CLI backend's close must give the agent a chance to clean up the commands it started, so it never starts with `SIGKILL`. Each backend's close is built on `cliprocess.TerminateGracefully`; for Claude Code and ACP every path that ends the process — pool eviction, session delete, a cancelled startup, one-shot calls (`claudecode.Stream`), model queries and probes — goes through it:

- **Claude Code and ACP** (`claudecode.Session.Close`, `acp` `procTransport.Close`): close stdin, wait 3 s, send `SIGTERM` to the process group, wait at most 5 s, then force-kill the group. **Codex and Pi** send `SIGTERM` directly (no `SIGINT`), wait at most 5 s, then force-kill.
- An early exit ends each wait and sends nothing more; repeated or concurrent closes send `SIGTERM` once. A death by the `SIGTERM` we sent is not reported as a failure. Output written before the process exits still reaches the reader — do not close stdout (or call `Wait`) before the reader sees EOF.
- `Terminate(ctx)` on the Claude and ACP pool entries skips the stdin step and sends `SIGTERM` at once; it is the close for paths that share one limit across agents (app quit, `agentred` stop).
- `CLISessionPool`'s `closeGracePeriod` is only a backstop past these limits; it must not be shorter than the backend's own close.
- Windows has no `SIGTERM`: Claude and ACP keep "close stdin → 3 s → force-kill", and `Terminate` closes stdin and waits at most 5 s.

**Ending every agent at once** (`agentruntime.ShutdownAll(ctx)`, for host shutdown): it first calls `BeginShutdown`, after which `agentruntime.AdmitTurn` and every spawn return `ErrShuttingDown`. Then, under one shared `ShutdownTimeout` (5 s) deadline, it simultaneously sends `SIGTERM` to every registered CLI process, `Terminate`s the pooled sessions, and calls every `AllSessionsCloser` (gateway backends such as Hermes only disconnect). It returns as soon as everything has exited; whatever is still running at the deadline is force-killed. With no agents it returns at once.

Shutdown only sees processes that the spawn itself registered, so a backend must spawn through one of these:

- `cliprocess.Start` (Codex, Pi, ACP) or `claudecode`'s `startProcess`. Each takes a `cliprocess.Lease`: `Admit` before the spawn, `Started` with the direct-close function, and `Exited` once the process is reaped. A process that is still starting when shutdown begins is therefore ended too.
- `cliprocess.Run` for short-lived commands such as the `agy --version` probe and `plugin list`.

A process spawned any other way outlives the shutdown.

#### Sentinel errors (must use them, do not invent new ones)

```go
agentruntime.ErrNoActiveTurn   // the sessionID has no in-flight turn
agentruntime.ErrSteerNotFound  // the queuedID given to CancelSteer / ChangeSteerMode was read, withdrawn or never known
agentruntime.ErrAborted        // the user actively aborted; written to RunResult.StopErr
agentruntime.ErrUnsupported    // the current runtime does not support this cap
```

When a new error must have cross-process semantics, **first add the sentinel + error code in `errors.go` + `wire.go` together**; do not temporarily stringify in the daemon handler.

##### J. Per-turn model and session choices

Sessions can select an Agentre provider/model target (`provider_key` / `model_key`) or a mutually exclusive CLI choice (`cli_model_mode` / `cli_model`). Empty CLI mode inherits the Agent backend binding; `cli-default` omits the model parameter; `fixed` carries the CLI's own alias or model ID. Claude Code, Codex and Pi support these CLI choices when the backend has no Agentre provider binding, both locally and on `agentred`. The composer uses one shared picker for both target families, including transient choices persisted with the first `Send`.

1. **Resolve at the runtime boundary.** Provider targets use the existing effective LLM config. In CLI-login mode, the runtime consumes the session choice from `RunRequest`; `CLIModelSetter` applies idle changes without respawning (Claude Code / Pi `set_model`, Codex on the next `turn/start`). Running-turn selections are persisted for the next turn, and native model changes do not change launch identity. CLI rejection keeps an idle session's selection unchanged; deferred failures fail the next turn instead of continuing with the old model.
2. **`RunResult.Model` must be the model that actually ran**, undecorated — `chat_messages.model` is the per-turn observation field. piagent still strips its bound-provider `agentre-<key>/` prefix (`piUserModelID`, `runtimes/piagent/session.go`) and codex reports the thread's own model, purely so the reported id stays user-facing.
3. **Remote model targets retain their existing wire contract.** `remote.Runtime` serializes `effectiveProviderKey` (session `provider_key` preferred, else agent binding) into `wire.RunParams.LLMProviderKey`; the daemon self-resolves it via `ProviderLookup.FindByKey` and, when the session's key is missing/inactive there, falls back to the agent binding and echoes the dropped key back through `RunAck.ProviderFallbackKey` so chat_svc appends a persistent notice (`internal/daemon/handlers/runtime.go`). The session CLI choice rides `RunParams.CLIModelMode` / `CLIModel`, idle switches go through `RUNTIME_SET_CLI_MODEL`, and the catalog comes from the executing device via `CLI_MODELS_LIST`. A new field on `RunParams` still needs its round-trip test like any other.

### 2.5 Daemon import (remote execution)

To let a new backend run on the `agentred` daemon, change **only** `internal/daemon/runtime_imports.go`:

```go
import (
    _ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/acp"
    _ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/builtin"
    _ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/claudecode"
    _ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/codex"
    _ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
    _ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/myagent"   // ← add this line
)
```

- Registration relies on init() side effects — so a runtime package's `init()` does **only** `RegisterRuntime`, and **does not start a goroutine / read environment variables / open files**, otherwise the daemon process triggers the side effect at startup.
- The daemon side does not bootstrap chat_repo — the runtime internally cannot reverse-depend on the repository package. Runtime state that needs to be persisted (e.g. `LaunchPermissionMode`) is returned to chat_svc via `RunResult` fields.
- `runtime_imports_test.go` enumerates `RegisteredRuntimes()` and runs a round of capability protocol tests — make sure this test still passes after the new runtime is added.
- The daemon builds the turn from `RuntimeRunRequest.engine_profile` plus `cli_path` (`protowire.RunBackendFromProto`). A setting your runtime needs on `agentred` must therefore be a field of the `EngineProfile` message, mapped both ways in `internal/pkg/agentruntime/runtimes/remote/protowire/run.go`, with a round-trip test; an account-side dispatch sends only a stub, and the daemon fills the full `syncwire.EngineProfileConfig` from its engine snapshot (`enginesnapshot.Manager.ResolveEngineProfile`), so a field already in that config needs no extra snapshot work.
- A credential never rides `RunParams`. Provider keys reach `agentred` only as in-memory leases ([architecture.md](architecture.md#remote-execution-remote-chat)). A type whose credential is device-local enrolls it on each device through the device credential RPCs (status, OpenClaw token set, Hermes providers / login / logout, connection test — `RPC_METHOD_BACKEND_CREDENTIAL_STATUS` … `RPC_METHOD_BACKEND_CONNECTION_TEST`), which `agentred` answers from `state.json` without registering the runtime. Anything the daemon's credential handlers need must therefore sit in a side-effect-free package (`internal/pkg/backendcred`, `runtimes/hermes/hermesauth`, `runtimes/hermes/hermesgateway`, `internal/pkg/openclawgateway`) — importing a runtime package would register the runtime through its `init()`. OpenClaw and Hermes are enrolled this way but not blank-imported; `runtime_imports_test.go` pins that neither is registered.

### 2.6 Service / Wails bindings

Only touch this when adding new fields:

- `internal/service/engine_profile_svc/engine_profile_types.go`: add fields to `EngineProfileItem` / `CreateEngineProfileRequest` / `UpdateEngineProfileRequest`; `types.go`: to `TestEngineProfileRequest` (and the internal `engineSettingsItem`, which the probes and the test flow share). **Stable field names, explicit json tags** — `make generate` promotes them into the frontend TS types.
- `internal/service/engine_profile_svc/engine_profile.go`: read/write the new fields through `applyEngineSettings` (create / update) and map them out in `toEngineProfileItem`.
- `internal/app/<domain>.go`: the binding-layer methods do **only** parse → svc → return; business logic stuffed into `App` will be missed by `go test`. Engine-profile CRUD lives in `internal/app/engine_profile.go`; tests, CLI path resolution and Hermes / credential actions in `internal/app/engine_device.go`.

### 2.7 Frontend

- `make generate` regenerates the `frontend/wailsjs/` bindings.
- Engine-profile editor (the shared `packages/agentre-ui/src/engine/engine-profiles*.tsx` and `engine-profile-editor/`, reached through the engine ports in `packages/agentre-ui/src/engine/ports.ts`; the desktop hosts it in `frontend/src/components/agentre/engine-profiles.tsx` with `engine-ports-desktop.ts`, and `agentre-server` renders the same component): add the type option and new-field form controls — **use the shadcn primitives from `@agentre-hub/agentre-ui` uniformly**, and do not add a native `<select>`. The editor has no device or CLI-path field; its read-only "on each device" list (`engine-profile-devices.tsx`) renders the dispatch verdict per device (`EngineProfileAvailability`), so a new reason code needs its copy in `engine-device-reason.ts`.
- Capability gating: the frontend hooks `useBackendCapabilities` / `useSessionCapabilities` (`frontend/src/components/agentre/capability/`) call the Wails bindings `GetBackendCapabilities` / `GetSessionCapabilities` (`internal/app/chat.go` → `chat_svc/ipc/capability.go`), returning `Capabilities.Set` + `PermissionModeMeta` + `delivery` (the session's `DeliveryProfile`). The component reads `caps.has("steer")` / `caps.has("set_permission_mode")` etc. to gate the abort button / permission mode pill / ask_user_question card; the queue bar takes its actions from `delivery` and from each message's receipt, never from the backend type. After adding a new cap to the capability enum, there is no need to change the hook — only change the consuming end.
- Session model selection: the composer's `ProviderPill` (`frontend/src/components/agentre/model-pill/`) uses the same picker for drafts and existing sessions. Provider compatibility remains gated by `isProviderSelectableBackend` / `isProviderCompatible`, matching backend `ProviderTypeMatch`. Native Claude Code / Codex / Pi add their CLI catalog (queried on the backend's executing device) when the backend is unbound; draft CLI choices ride the first `Send`, while existing sessions use `SetChatSessionCLIModel` and append a switch notice. The pill's actual model comes from that session's CLI report, never the catalog's default lookup ([§2.4 J](#j-per-turn-model-and-session-choices)).
- Session changed-file surfacing: the chat context sidebar's Files view is derived from persisted `ChatMessage.blocks` in `frontend/src/components/agentre/chat-context-sidebar/derive.ts`. Those blocks use the generated Wails field names `toolName` / `toolInput` (not backend-protocol names such as `name` / `input`). A backend that edits files must register its exact mutating tool name and path shape there and cover it with a fixture using the real `ChatBlock` wire shape; current mappings include Claude Code `Edit` / `Write` / `MultiEdit` with `file_path`, Codex `file_change` with `changes[].path` (plus `apply_patch`), and Pi `edit` / `write` with `path`.

### 2.8 OpenClaw Gateway backend (implemented reference)

OpenClaw is the reference for a Gateway-native backend whose authentication cannot live in entity DTOs:

1. **Entity/migration** — `TypeOpenClaw` has dedicated Gateway URL, agent, model, and fixed session-mode fields. Loopback may use `ws://`; every non-loopback address requires `wss://`. `engine_profiles` stores no token/ciphertext column.
2. **Secret boundary** — the credential logic lives in `internal/pkg/backendcred`: the token slot is `agentre.openclaw.backend.<syncID>.token` (`backendcred.OpenClawTokenAccount`, keyed by the engine profile's account-wide `sync_id`, so every device names the same profile the same way) and the Ed25519 identity seed has its own per-device slot, generated locally and never sent anywhere. The desktop backs the slots with `internal/pkg/keychain`; `agentred` backs them with `state.json`. DTOs expose `hasToken` only. The OpenClaw-specific Wails methods (`CreateOpenClawEngineProfile` / `UpdateOpenClawEngineProfile` / `TestOpenClawEngineProfile`) accept a transient token argument; the editor never receives the saved token, and deleting the profile clears its slot on this desktop.
3. **Protocol client** — `internal/pkg/openclawgateway` implements challenge/connect, exact protocol-4 negotiation, required operator scopes (`operator.read` / `operator.write` / `operator.approvals` / `operator.questions` — a device paired before `operator.questions` existed gets `PAIRING_REQUIRED` with reason `scope-upgrade` until the operator re-approves it), req/res routing, event sequence gaps, timeouts, reconnect, feature validation, and read-only agent/model discovery. Connect also declares `caps:["approvals"]`; without it the Gateway's `canDeliverApprovals` treats the connection as unable to answer any of the three approval kinds below and either rejects the exec outright (no other approver) or routes it to a different approver, invisible to Agentre.
4. **Runtime** — `internal/pkg/agentruntime/runtimes/openclaw` submits the turn with the UUID `idempotencyKey` required by the official schema and a stable `agentre:<conversation id>` session key (the conversation's global identity, not the local engine-profile/session ids; used only for a session's first turn — later turns reuse the persisted `ProviderSessionID` as is, in whatever format it was saved, and a new session with no conversation id is refused). It submits via `chat.send` by default — after first subscribing to `sessions.messages` on that session key, which is what makes the Gateway record this device as the run's approval reviewer — and falls back to `agent` only when an admin-scoped model override is configured or the Gateway does not advertise `chat.send` / session-subscribe (`runtime.go`, around the `useChatSend` computation); `agent` broadcasts turn events to every subscriber but is not bound to a reviewer device, so approvals raised by an `agent`-submitted turn are still visible, just not reviewer-scoped to this device. (Earlier drafts of this doc said OpenClaw always submits via `agent` — that was never what the code did.) Reconnect/gap reconciliation uses `exec.approval.list` / `plugin.approval.list` / `openclaw.approval.list` / `question.list` followed by `agent.wait`; it never blindly resends the message. Abort sends `chat.abort` with `sessionKey`, `runId` and, when the profile names one, `agentId`; it converges through that stable identity plus a one-call guard because the official closed abort schema rejects an added idempotency field.
5. **Approvals** — `CapExecApproval` / `ExecApprovalSink` is distinct from `CapToolPermission` and, as of the 2026-09-17 approval-and-question-prompts round, backend-neutral: it now covers all three kinds `caps:["approvals"]` makes deliverable — `exec` (command + `warningText`, `exec.approval.*`), `plugin` (plugin/tool/description, `plugin.approval.list` + `plugin.approval.resolve`), and `system-agent` (description, `openclaw.approval.list` + the kind-agnostic `approval.resolve` / `approval.get` — Gateway has no per-kind system-agent resolve RPC; upstream system-agent requests carry only title/description). The Gateway's `ApprovalScope` rides on exec and plugin requests only: `message-send` → message category + target/recipients + recipient count, `payment` → amount + currency and payee, `external-post` → publish target + visibility, `standing-grant` → automation + its command (`approvals.go`'s `applyApprovalScope`). Requested/resolved events persist the same approval block, tagged by `ApprovalKind`. Resolution sends exactly `{id, decision}` to `exec.approval.resolve` / `plugin.approval.resolve`, and `{id, kind, decision}` to `approval.resolve`, because those official closed schemas reject extra idempotency fields and the generic one requires `kind`; duplicate/racing resolutions converge by approval ID and terminal state. OpenClaw offers only `allow-once` / `allow-always` / `deny` — it has no per-session grant, so `allow-session` never appears in `AllowedDecisions`. AgentRE trusts Gateway `allowedDecisions`, never reconstructs a Node `systemRunPlan`, and never treats approval terminal as execution terminal; a turn ending expires every approval still unanswered, and reconnect reconciles all three kinds by re-listing.
6. **Questions** — `CapAnswerUserAsk` / `AskAnswerSink` maps OpenClaw's `question.*` protocol (`internal/pkg/agentruntime/runtimes/openclaw/questions.go`): a `question.requested` record for the turn's session key becomes an `AskQuestion` card, with each question's `isOther` setting `DisallowOther` and `isSecret` masking the input. `SubmitAnswer` sends `question.resolve {id, answers:{answers:{qid:[...]}}}` — one string array per question — or `{id, cancel:true}` to skip. A secret question's raw text goes to the Gateway only: the terminal event, transcript, persistence, and `openclawgateway`'s debug frame logging (`redactQuestionAnswers`) all see it as answered without content (`agentruntime.RedactSecretAnswers`). Withdrawal, expiry, or an answer landing on another surface converge to skipped/answered via `question.resolved`; reconnect reconciles pending questions the same way as approvals, gated by whether the Gateway broadcasts `question.list`.
7. **Yielded turns** — a `chat.final` (or lifecycle-end) payload carrying `yielded:true` does not end the turn: `internal/pkg/agentruntime/runtimes/openclaw/active.go`'s `activeTurn` records the run as yielded and keeps the turn open, waiting for the same session's next run while filtering out any late frames still tagged with the yielded run's own id. A follow-up run's non-yielded terminal ends the turn normally; a follow-up that itself yields keeps the turn open again. Stopping aborts whichever run is currently active; while waiting between runs no run can be named yet, so Stop sends `chat.abort` for the session without a `runId` (aborting whatever the session is running, including a follow-up whose first frame has not arrived) and ends the turn as aborted at once. If the connection drops while a follow-up is unconfirmed and reconnect cannot establish its state, the turn ends with the readable `code.OpenClawYieldFollowUpUnconfirmed` error instead of waiting forever.
8. **Messages while a run is in progress** — `steer.go`. An inserted message is a `chat.send` with `queueMode: steer`; its `idempotencyKey` is the message's own `runId`, so the `chat` `final` frame with that `runId` is the receipt and `chat.abort` with it withdraws the message. The Gateway does not finish the command the run is waiting for first: a running one moves to the background, one that has only just started is interrupted. When a run ends, the Gateway would open a separate run for each message it still holds, so every turn takes those back first (`reclaimInserted`) and sends them as the next turn. `now` stops and resends; `queueMode: interrupt` is not used, because its run starts on a connection that closes with the current turn.
9. **Background commands** — `link.go`. The Gateway opens one run per command that moved to the background, once the command has finished and the session is free. While such runs are owed, the connection stays open after the turn, and each run becomes an `AutonomousTurn` with the trigger `background_task`. The user's next turn takes the connection over and sends its prompt with `queueMode: followup`, so the Gateway does not merge it into one of those runs.
10. **Frontend** — settings use `OpenClawBackendFields`; transcript rendering uses the backend-neutral approval card (`frontend/packages/agentre-ui/src/transcript/openclaw-exec-approval/` — the directory/component name predates the generalization and now also renders Hermes' `hermes` kind, see [§2.9](#29-hermes-backend-implemented-reference)) and the shared question card. Both use production shadcn/design-system primitives and bilingual i18n.
11. **Remote boundary** — `agentred` answers the device credential RPCs for a profile: token status, save/clear (`OpenClawTokenSetRequest`, keyed by the profile's `sync_id`), and a connection test that probes the Gateway with the stored token (or a one-time draft token that is never stored) and the daemon's own identity, returning the desktop's result codes (`AUTH_FAILED`, `OPENCLAW_CONNECTION_FAILED`, …). Responses report only whether a token is saved. OpenClaw runs on desktops only: dispatch rejects a non-desktop device with `ReasonRuntimeDesktopOnly`, the runtime is not registered on the daemon, and `RuntimeHandlers.Run` refuses an OpenClaw profile; `RunParams` contains no OpenClaw secret. Approval and question event codecs are wire-compatible.

### 2.9 Hermes backend (implemented reference)

Hermes is the reference for a backend whose transport is a **separately started service** — Agentre never spawns or stops it — and whose credentials cannot live in entity DTOs:

1. **Entity/migration** — `TypeHermes` owns exactly one transport field, `HermesURL` (canonical `http(s)://host:port`; the runtime swaps the scheme for WS). It deliberately accepts no `cli_path` / interpreter knobs, because there is no local process to launch. `hermesAuthProvider` / `hermesUserId` are non-sensitive display fields in `config_json`; no token/ciphertext column exists.
2. **Secret boundary** — the refresh token is stored under an account derived from the normalized URL (`backendcred.HermesAccount`), so one serve shares one credential on a device and changing the URL forces a new sign-in. The desktop stores it through `internal/pkg/keychain`; `agentred` stores it, with the display identity, in `state.json`. The password is used once and never persisted or logged; deleting a Hermes engine profile clears this desktop's login for its serve unless another active profile still uses that serve.
3. **Protocol client** — the side-effect-free `runtimes/hermes/hermesgateway` owns the WebSocket dial, the loopback token handshake, the gated bearer → one-shot 30-second `ws-ticket` handshake, and failure classification (`ErrGatewayUnreachable` / `ErrGatewayUnauthorized` / …); `runtimes/hermes/hermesauth` implements the PKCE native flow (authorize → password-login → native token → refresh, sentinels `ErrLoginRequired` / `ErrLoginExpired` / …) and never opens a browser or a local listener. The runtime package builds its JSON-RPC session (`client.go` / `frame.go`) on `hermesgateway.Dial` and re-exports both packages' sentinels.
4. **Runtime** — one WebSocket per turn, kept for the turns Hermes opens right behind it (item 8); the connection is the per-session ownership unit the fence guards. Right after `gateway.ready`, the session declares `client.capabilities {server_requests: true}` once (`client.go`'s `defaultSessionFactory` → `declareServerRequests`); Hermes only sends `approval` / `clarify` (or any other server→client request) to a connection that declared this, and otherwise treats every such request as unanswerable and withdraws it — the failure mode this round fixed (spec Problems 1–2). The session is created-or-resumed and the submitted session id returns as `RunResult.ProviderSessionID` for the next turn. A turn does not end at the first `message.complete` while background sub-agents are still out: a top-level `delegate_task` always runs in the background, and Hermes starts another message by itself to pick up the result. `delegation.go` counts this session's own `subagent.start` / `subagent.complete` (the gateway's `active_subagents` covers the whole serve, so it cannot be used) and, once they are all back, waits `followUpGrace` for that message; closing earlier would lose the reply and its usage. How this wait combines with messages the turn did not read is in item 8. Abort sends `session.interrupt`, and ends the turn at once when only sub-agents are being waited for. `Capabilities()` declares abort, approvals, reverse Q&A, messages sent while a turn runs, image input and autonomous turns; everything else honestly reports unsupported.
5. **Translator** — a pure function from gateway event frames (`message.start|delta|interim|complete`, `thinking.delta`, `reasoning.delta`, `tool.start|generating|complete`, `todo.updated` → `PlanUpdated`, `session.usage`) to sealed events; every unknown event frame produces no events (the raw-frame sink logs them), so a frame we do not understand can never wedge the turn. The v7 `approval` and `clarify` messages are not gateway events — they are id-addressed server→client *requests*, routed by `frame.go`'s `routedServerRequests` and synthesized into the ordered stream as `EventServerRequest`, then answered asynchronously by the turn (bullets 6–7 below). This replaced the old v6 event-shaped `approval.request` / `clarify.request` no-op path, which this doc previously (incorrectly) described here — that path never produced a usable card and has been removed from the code entirely.
6. **Approvals** — the v7 `approval` server→client request becomes an `ExecApprovalRequested{ApprovalKind: "hermes"}` card carrying the command, description and tool name Hermes already redacted (`approvals.go`). Its `choices` (`once` / `session` / `always` / `deny`, gated by `allow_session` / `allow_permanent`) map onto normalized decisions (`allow-once` / `allow-session` / `allow-always` / `deny`) in `AllowedDecisions`, in presentation order — Hermes is the only backend that can offer `allow-session`. `ResolveExecApproval` answers `{choice: ...}` on the same request id, serialized so a race or a repeat resolves the Gateway exactly once. `request.cancel` converges the card: reason `resolved` → resolved (answered on another surface), every other reason (timeout / interrupted / shutdown / session_closed) → expired; any card still unanswered when the turn ends also expires.
7. **Questions** — the v7 `clarify` server→client request becomes an `AskQuestion` card (`clarify.go`); a question that carries options never offers Other, because Hermes rejects free text on those. `SubmitAnswer` replies per Hermes' own shape: a single-select question answers the chosen option's text, a multi-select answers a JSON-encoded array of the chosen texts, a question with no options answers the free-text input verbatim, and a batch of questions aggregates the reply by `qid`. Skipping a single question answers an empty string; skipping a batch cancels the whole group (sends no `answers` at all). `request.cancel` and an unanswered card at turn end both converge to skipped, matching the Question cards spec (unlike approvals, clarify withdrawals never resolve to "answered elsewhere").
8. **Messages while a turn runs** — `steer.go` and `followup.go`. `session.steer` takes text only, cannot be undone and has no receipt, so a sent message stays locked until the turn ends. `message.complete` then lists the turn's user rows (`persisted_turn.user_row_ids`), which tells what was read. Hermes itself runs whatever was left right after the turn, also after a stop:
   - after a normal end, that turn is handed to the host as an `AutonomousTurn` with `Queued`. A message whose fate could not be told is reported as delivered with the note `unconfirmed`; if Hermes still answers it later, that turn has an empty `Queued` and the trigger `external`, because the message is already in the transcript;
   - after a stop or an error, a message known to be unread goes back to the user and one that was read, or may have been, is reported with the note `sent_before_stop`. When the turn was stopped for a `now` message, the unread ones go out with it. In all these cases Hermes' own turn for the unread ones is stopped as soon as it starts (`abandonFollowUp`), and the next prompt waits for that;
   - while the turn only waits for background sub-agents (item 4), nothing runs that could read a message, so new ones are held; `now`, like a stop, ends the wait at once. If the message that just completed had left one unread, Hermes answers it right away, before the sub-agents are back: the turn ends there and its follow-up takes over the wait. Where both a result and an unread message are due, the user row of the turn Hermes opens tells which of the two it answers.
9. **Unsupported requests** — `sudo`, `secret`, `vault.unlock_prompt`, `vault.save_login`, `vault.code`, `terminal.read`, `preview.read`, `window.read`, `preview.act` and `tour` are answered immediately on the read loop with the contract's `{"value":""}` (`frame.go`'s `unsupportedServerRequests`) — their params are never unmarshaled into an event or a log line. Each one also surfaces as `agentruntime.UnsupportedRequestNotice{Purpose}` (method name only, mapped onto its purpose by that same table), which `handlers.UnsupportedRequestNoticeHandler` turns into a transcript notice naming only the purpose category (e.g. "sudo password", "read terminal output") — never the raw protocol method or params. Any other, unrecognized method is answered `-32601 method not found` on the same read loop and still leaves a notice, with the `unknown` purpose ("an unknown action").
10. **Prober / Test Connection** — `hermesgateway.Probe` (re-exported as `hermes.Probe`) reuses the same dial path and stops after `gateway.ready`; it does not run a turn. A gated serve answers `GET /` with a 302 to its login page, so "needs login" is detected by "the page carries no session token" — **not** by a 401 and **not** by any marker element.
11. **Frontend** — settings render a single Server URL plus the auth block (provider list, sign in / sign out, signed-in user) with bilingual i18n. Providers that do not support password sign-in are listed but disabled with readable copy; OAuth is not implemented.
12. **Remote boundary** — `agentred` answers the device credential RPCs for a serve: list providers, log in (the password is used for that request only), log out, login status, and a connection test through `hermesgateway.Probe` with the daemon's stored login, returning the desktop's result codes (`HERMES_LOGIN_REQUIRED` / `HERMES_LOGIN_EXPIRED` / `HERMES_UNREACHABLE` / …). Chat turns never run on `agentred`, where the runtime is not registered: `chat_svc` refuses a hermes turn pinned to a remote device (`ChatBackendRemoteHermesUnavailable`) instead of silently routing it through the remote pool.

### 2.10 ACP backend (implemented reference)

ACP is the reference for a backend where Agentre is the **protocol client** and the agent process is the server: any external ACP Agent is spawned as a local CLI subprocess and driven over stdio JSON-RPC. Unlike hermes §2.9, Agentre owns the process lifecycle.

1. **Entity/migration** — `TypeACP` owns exactly two launch fields, `ACPCommand` (executable) and `ACPArgs` (argv tail), stored in `config_json`; there is **no migration** because `config_json` already exists. Both reject `\n` / `\r` / NUL to keep probe log lines single-line. No `cli_path`, no provider binding (`ProviderTypeMatch` is false, `RequiresProviderModel` false), no permission-mode / model / routes / sandbox knobs — the ACP agent owns all of that. The `Check` guard rejects acp fields on any other backend type.
2. **Secret boundary** — none. The backend entity carries no keys or tokens; the spawned ACP agent brings its own login state (e.g. its own `~/.gemini`, claude-code config). `BuildACPEnv` passes through only `env_json` entries and injects no gateway variables.
3. **Protocol client** — `runtimes/acp/client.go` owns the version negotiation: `initialize` advertises `protocolVersion: 1` (the highest this build speaks) plus `clientInfo: agentre`, and does **not** declare fs or terminal read/write. If the agent answers a different version, the handshake fails with a readable error (`agent %q requires ACP protocol version %d, but this build supports only v1`) — v2 is explicitly rejected, never silently coerced. When v2 support lands it goes in as an additional version adapter beside the v1 one, all inside this file. The negotiated capabilities (`loadSession` / `promptCapabilities.image` / `mcpCapabilities.http`, agent info, auth methods) are recorded once here and consulted everywhere else.
4. **Runtime** — one long-lived subprocess per chat session, reused across turns through the `CLISessionPool` with an identity fingerprint over command/args/cwd/env plus the MCP server list (a changed MCP manifest evicts the process). First turn: `initialize` → `session/new`, and the returned ACP sessionId is persisted as `RunResult.ProviderSessionID`. Pool miss on a later turn: if the agent negotiated `loadSession`, resume via `session/load` (re-sending the current MCP list); otherwise fall back to `session/new` with a warning — the conversation context does not carry over. `FreshSession` forces `session/new`. Abort sends `session/cancel` with a grace period, then evicts the process, which ends it through the normal close ([Ending the agent process](#ending-the-agent-process)); any pending permission request is answered `cancelled` first (protocol requirement), and the runtime emits a `ToolPermissionResolved{Allowed:false}` for it on the turn's event stream before the terminal event, so its approval card collapses and can no longer be answered. Desktop `chat_svc.Stop` cancels the turn context before it calls `Abort`, so on that path the prompt usually ends with `context canceled` and `Abort` gets `ErrNoActiveTurn`. To cover it, when the prompt fails after the turn context is cancelled, the drain answers pending permissions `cancelled` and emits the same `ToolPermissionResolved{Allowed:false}` before the terminal event. The runtime does not send its own `session/cancel` on this path: the SDK's `Prompt` already sends one when its context ends. This path does not kill the process. If `Abort` already answered the permissions, the drain finds none left and does nothing.
5. **Translator** — a pure function from `SessionUpdate` variants to sealed events (`user_message`/`agent_message` chunk → text deltas, `agent_thought_chunk` → thinking deltas, `tool_call`/`tool_call_update` → ToolCall/ToolResult, `plan` → PlanUpdated, `usage` → UsageUpdate). Unknown update kinds produce no events (the raw-frame sink logs them), so a future protocol addition can never wedge the turn. Tool display names resolve title → kind → `other`; `rawInput` is re-marshaled (the SDK decodes it, so byte-exact passthrough is not reachable).
6. **Image / MCP are negotiated, not assumed** — if the user sends an image and the agent did not negotiate `promptCapabilities.image`, the turn fails with a readable error (`errImageNotNegotiated`); images are never silently dropped. If MCP servers are configured but the agent did not negotiate `mcpCapabilities.http`, the list is not injected, a warning is logged, and the turn runs normally (no user-visible notice). Note that remote dispatch to `agentred` never injects MCP servers in any case — `BackendHasCapability` returns false for remote backends — which is a pre-existing cross-backend fact, not acp-specific.
7. **Reverse approval** — `session/request_permission` is served by the `acpsdk.Client` implementation: the request is surfaced as `ToolPermissionRequest` (RequestID is a synthesized `acp-perm-N` handle because the SDK does not expose the JSON-RPC id) and the turn blocks until the user answers. Options are selected by **kind** (allow_once/allow_always/reject_once/reject_always), never by re-using an optionId; a missing kind answers `cancelled` plus a warning rather than fabricating an id. Deny reasons have no protocol channel back, so they are logged and dropped. Duplicate or unknown request ids are idempotent no-ops.
8. **Prober / Test Connection** — `acp.Probe` spawns the command, completes `initialize`, and stops: no `session/new`, no prompt. The success message names the agent, the protocol line (`ACP v1`), the three negotiated capabilities (`image` / `mcp-http` / `loadSession`), and the agent's advertised auth methods.
9. **Remote boundary** — dispatchable to `agentred` like any local CLI subprocess: dispatch sends it to a device whose facts say the profile's `acpCommand` resolves there (`ACPResolvable`, reported per ACP profile by `devicefacts`), `chat_svc` resolves it without touching providers/gateways, and the daemon registers the runtime via its blank import. The MCP-injection caveat above is the only behavioral difference from local. `acpCommand` / `acpArgs` are profile settings: there is deliberately **no per-device override** for them (unlike a CLI path, acp has no "known CLI" whose path could differ per machine).

   There are two dispatch shapes, and they deliberately do not share the launch-body path:

   - **Direct desktop call** — the desktop sends the full profile: the `EngineProfile` message on `runtime.run` carries `acp_command = 14` / `acp_args = 15`, and `protowire.RunBackendFromProto` rebuilds the turn's backend view on the daemon (a missing mapping surfaces as `backend has no acpCommand configured` on the remote box).
   - **Account / browser dispatch** — sends only a stub `{type, sync_id}` (plus `engine_profile_sync_id`). The daemon resolves the whole `syncwire.EngineProfileConfig` for that sync ID from the engine profiles in its device-credential `GET /v1/engine/snapshot` response and applies it (as one unit) in `RuntimeHandlers.Run` before runtime selection. `acp_args` is arbitrary argv and may contain credentials, so it must **never** be placed in a browser dispatch-plan response or copied through a browser API — the browser only names the profile; the daemon already holds the config. An absent snapshot entry leaves a directly-supplied config untouched, so the two paths coexist. See `internal/daemon/enginesnapshot` (`Manager.ResolveEngineProfile`) and the daemon-side `EngineProfileForSyncID` dep.
10. **Messages while a turn runs** — the ACP v1 protocol cannot add to a running prompt, so every message is held: `after_turn` waits for the turn to end, `now` sends `session/cancel` and goes out as the next turn (`runtimes/acp/steer.go`).
11. **Not declared** — permission-mode switching, ask-user (single-select Q&A — distinct from tool permission), exec approval, fork-session, compact, skills, subagent events, autonomous turns: the ACP v1 protocol has no channel for these, so they honestly report `ErrUnsupported`.
12. **`agrctl acp` — the reverse direction (Agentre as the driven ACP agent)** — the same `agrctl` companion CLI can run as an ACP v1 agent itself (`internal/cli/acpcmd`, `agrctl acp --agent <name>`), so an `acp` backend whose `acpCommand` is the installed `agrctl` and `acpArgs` is `["acp", "--agent", "<name>"]` drives another agent configured in this desktop. It advertises `loadSession: false` and `promptCapabilities.image: true` (without the latter the Agentre client never sends images), creates one Agentre session per ACP `session/new` via `POST /ctl/v1/sessions`, and for each `session/prompt` opens that session's SSE stream (`GET /ctl/v1/stream`) **before** dispatching `POST /ctl/v1/send` — the ordering is what prevents losing the first chunk. It consumes the desktop `chat_svc` fan-out events (`NewFanoutEmitter` wrapped outside the coalescing emitter) and translates `chunk` → `agent_message_chunk`, `thinking` → `agent_thought_chunk`, `tool_use` → `tool_call`, `tool_result` → `tool_call_update`; `done` / `error` / `aborted` end the turn (`end_turn` / error / `cancelled`). `session/cancel` posts `/ctl/v1/stop` and returns `cancelled` immediately. **Not translated**: `ask_user_question` / `tool_permission_request` / `plan_update` / `subagent_*` are skipped and never forwarded as ACP `session/request_permission` — approvals and questions stay in the desktop UI; the other event kinds are simply dropped, which must never wedge the turn. The recursion hazard (targeting an `agrctl acp` whose own target uses the same `acp` backend) is **documented only**, not detected in code.

### 2.11 Antigravity backend (implemented reference)

Antigravity reuses the ACP runtime (§2.10) for a CLI that speaks ACP but takes its LLM from an Agentre provider. Everything below the launch is the acp code path. The differences sit in one `backendProfile` (`runtimes/acp/profile.go`), and the package registers a second `Runtime` instance for `TypeAntigravity` next to the generic one.

1. **Entity** — `TypeAntigravity` requires a `gemini` provider and a provider model, and allows `cli_path`. `env_json` may not set `GEMINI_API_KEY` or `GOOGLE_GEMINI_BASE_URL`; both keys are reserved for antigravity only, so a generic acp backend (e.g. `gemini --acp`) can still set `GEMINI_API_KEY` itself.
2. **Launch** — the executing device's CLI path for `antigravity`, or `agy` looked up on `PATH`. The CLI path is a device setting (`device_cli_paths`, per runtime type and device) applied at turn time on both execution paths, the same as for every CLI backend: desktop `chat_svc` (`withDeviceCLIOverlay`) copies the executing device's override — this machine's for a local turn, the target device's for a remote one — into the backend view it hands the runtime (on the wire, `RuntimeRunRequest.cli_path`), so a LAN-paired `agentred` without an account snapshot still launches from it; an `agentred` that holds an account snapshot replaces it with its own device's authoritative override before selecting the runtime. If the resolved path does not exist, the turn fails with `agy executable not found: <path>` (never the generic acp `acpCommand` hint). The argv is always `acp`.
3. **Env** — `agentruntime.BuildAntigravityEnv` writes `GEMINI_API_KEY` = the session gateway token, `GOOGLE_GEMINI_BASE_URL` = the gateway root (no `/v1`; agy appends `/v1beta/models/...` itself) and `AGY_CLI_DISABLE_AUTO_UPDATE=1`, then `env_json`, then the agrctl credentials and session marker. If there is no gateway URL or token, the turn fails before agy is started. An env map can only add variables, so the Google credential variables that would override the gateway token are removed from the inherited environment through `cliprocess.Options.UnsetEnv` (`agentruntime.AntigravityClearedEnv()`): `GEMINI_API_KEY`, `GOOGLE_API_KEY`, `GOOGLE_APPLICATION_CREDENTIALS`, `GOOGLE_CLOUD_PROJECT`, `GOOGLE_CLOUD_LOCATION`, `GOOGLE_CLOUD_QUOTA_PROJECT`, `GOOGLE_GENAI_USE_VERTEXAI`, `AGY_ADC_AUTH`. Only the inherited copies are removed; the values Agentre writes still apply.
4. **Gateway token and model** — desktop `chat_svc` and `agentred` sign the session gateway token for the effective provider and model, as they do for claudecode/codex. agy sends it as `X-Goog-Api-Key`, and the gateway's Gemini route rewrites the path model to the token's target. `RunResult.Model` reports `RunRequest.EffectiveModelID()`. agy's own model, thinking-level and mode pickers are not surfaced.
5. **Handshake** — after `initialize`, the runtime calls `authenticate {"methodId":"gemini-api-key"}` before any `session/new` / `session/load`. Without this call, agy answers `session/new` with `-32000 Authentication required`. agy does not validate the key; the gateway does. If agy does not advertise `gemini-api-key`, the turn fails without calling `authenticate` and the error lists the methods it does offer. If `authenticate` returns an error, the turn fails with agy's message. Both errors carry the stderr tail, and `session/new` is never sent. The generic acp profile never calls `authenticate`.
6. **Pool key** — the session pool key is `SessionPoolKey(TypeAntigravity, id)`, so an antigravity session can never evict or reuse a generic acp process with the same session id. The launch identity includes the env, gateway token included. That token stays the same for the whole session, so a changed token means the old process holds a dead credential and is restarted.
7. **Capabilities** — interrupt, tool approval, image input, context-window reporting and session resume all behave as described in §2.10. agy 1.5.16 offers only `allow_once` / `reject_once`, so "always allow" never appears.
   Upstream errors are not a separate failure: the Gemini route returns the upstream status and body unchanged, agy retries and then reports the error in its reply text and ends the turn with `end_turn`, and Agentre shows that reply as is.
8. **Registration** — the acp package's `init()` registers both types, so the existing blank imports register antigravity in desktop `chat_svc` and in `agentred` (`internal/daemon/runtime_imports.go`; `runtime_imports_test.go` pins `TypeAntigravity`).

---

## 3. Extra considerations for remote execution (`agentred`)

The desktop can dispatch a single chat to a LAN `agentred` to run:

```
desktop UI → internal/app → chat_svc → remote.Runtime
           → binary Protobuf RPC over WebSocket (`RPC_METHOD_RUNTIME_RUN`)
           → daemon/handlers/RuntimeHandlers
           → agentruntime.RuntimeFor(backendType) — runs your newly written *Runtime
```

To make this path work:

1. The Runtime does not depend on desktop-only services (chat_repo / GUI / system tray). State that needs to be returned goes through `RunResult` fields; do not call the repo directly.
2. New sentinel errors are added in sync to `wire.ErrCode*` — otherwise `errors.Is(err, agentruntime.ErrXxx)` will fail on the client.
3. New Event types are added in sync to the `wire.Event*` codec — the `runtime.event` notification is dispatched by the sealed Event tag.
4. Test the remote path: bring up a pair of in-memory `client.Client` ↔ `daemon.handlers.RuntimeHandlers` and verify the cross-process semantics of capability negotiation / Run / Abort / Steer.
5. **Forward channel (`AutonomousTurnSource`)**: if the daemon-side runtime implements it, the daemon starts a per-session fanout (`startAutonomousFanout`, deduped) that forwards each turn over three notifications — `runtime.autonomousTurn.started` (`AutonomousTurnStartedFrame`, whose `Queued` names the messages the turn answers) → `runtime.autonomousTurn.event` (reuses `EventFrame`) → `runtime.autonomousTurn.done` (reuses `RunResultDoneFrame`). The client `remote.Runtime` reconstructs them into `agentruntime.AutonomousTurn`s on a session-keyed `autoSessions` map **independent of the per-Run `sessions` map** (autonomous turns arrive *after* `runResultDone`), and tears them down on connection close. `remote.Runtime` therefore always satisfies `AutonomousTurnSource`: a daemon-side runtime that opens no turns still uses the channel when the daemon itself runs held messages as the next turn (`replayLeftoverSteers`, trigger `steer`).
6. **Messages sent while a turn runs** need nothing per runtime: `remote.Runtime` implements every interface of [§2.4 A](#a-steerer-and-its-companions--messages-sent-while-a-turn-runs) except `SteerDrainer`, because the `agentred` that runs the session delivers what is held there. The wire fields are listed in [architecture.md](architecture.md#remote-execution-remote-chat).

---

## 4. The mandatory TDD / BDD test checklist

**In the Red phase, write, run, and see the test fail first, then implement.** Do not write implementation code without a failing test — this is the hard rule of [develop.md](develop.md#tdd--bdd-workflow).

| Test | Location | What it verifies |
| --- | --- | --- |
| Entity Check table-driven | `*_test.go` alongside kinds.go | name / type / env_json reserved keys / model_routes alias / cli_path permissibility / kind-specific fields |
| Capabilities matrix | `runtimes/<name>/runtime_test.go` | the declared cap=true ↔ the corresponding interface implemented (type assert) |
| Usage declaration | `runtimes/usagetest/registry_test.go` (add the blank import) | the new runtime declares its usage reporting; a pending lane shows up as a skipped case with its reason |
| Usage reporting | `runtimes/<name>/usage_test.go`, through `usagetest.Run` | real backend output for a normal, a cache-hit, a tool-calling and an interrupted turn: each call exactly once, five buckets right, repeated frames not counted twice |
| Translator pure function | `runtimes/<name>/translator_test.go` | every backend event kind + boundaries (empty input / partial fields / error frame) |
| Run integration | `runtimes/<name>/runtime_test.go` | event batch ordering, SteerConsumed merging, Abort unlocking, RunResult terminal state, ctx cancel behavior |
| Messages sent while a turn runs | `runtimes/<name>/steer_test.go`, through `steertest.Run` and `steertest.RunUsage` | the shared contract of [§2.4 A](#a-steerer-and-its-companions--messages-sent-while-a-turn-runs), for every mode the runtime declares, and usage booked exactly once per call |
| ToolPermissionSink | `runtimes/<name>/control_test.go` | all three states Allow / Deny / alwaysAllowSession are written back to wire; DenyReason passed through to the LLM; the Resolved frame returns all fields |
| AskAnswerSink | `runtimes/<name>/control_test.go` | OtherAnswerLabel replaced with OtherText; Skipped goes through deny rather than an empty map; the waiter cache is looked up by RequestID |
| PermissionModeSetter | `runtimes/<name>/control_test.go` | the active-switch wire frame shape + the passive PermissionModeChanged emit; `LaunchPermissionMode` returned via RunResult |
| Plan/Subagent events | `runtimes/<name>/translator_test.go` | PlanText preserves the trailing newline + Steps merging; Subagent Started/Progress/Done all-three-states fields complete |
| Prober | `engine_profile_svc/prober_test.go` | provider missing / network error / normal tool loop all translate to an appropriate reply/err |
| Wire round-trip | `runtimes/remote/wire/wire_test.go` | the new Event / new sentinel codec is symmetric |
| Daemon registry | `daemon/runtime_imports_test.go` | the new backend appears in `RegisteredRuntimes()` |
| Frontend changed-file derivation | `frontend/src/components/agentre/chat-context-sidebar/__tests__/derive.test.ts` | mutating tool blocks use the generated `toolName` / `toolInput` shape and surface every edited path in the Files view |
| Service create/update/delete | `engine_profile_svc/engine_profile_test.go` | mockgen mock repo, verifying validation + persisted fields of the engine profile |
| Device facts | `internal/pkg/agentruntime/devicefacts/{runtime_test.go, login_test.go}` (CLI runtimes) | the new runtime is reported found / missing / too old, and its login probe never reads a credential's value |
| Dispatch | `pkg/syncwire/dispatch/dispatch_test.go` | a desktop-only or CLI-less runtime gets the right reason code on each device kind |
| Wire profile fields | `runtimes/remote/protowire/run_test.go` | a setting the daemon needs survives the `EngineProfile` round trip |

repo unit tests always use `testutils.Database(t)` + sqlmock, **never start a real SQLite** — see [testing.md](testing.md) §test stack.

---

## 5. Common pitfalls / anti-patterns (do not repeat them)

1. **Do not stuff business logic into `internal/app/`**. Wails bindings only do `parse → svc.Xxx().Method(ctx, ...) → return`, otherwise `go test` will not cover it.
2. **Do not start a goroutine / read env / open files in the runtime `init()`**. The daemon process triggers the side effect at bootstrap, and unit tests cannot control it. `init()` does only `RegisterRuntime`.
3. **Do not switch on backendType in chat_svc**. When a new backend appears, extract an interface and let the runtime declare its own capability — see the capability matrix. `if backend.Type == "claudecode" { ... }` is a smell.
4. **Do not normalize repeatedly**. env / model_routes are normalized once in entity.Check; the service / runtime must not do it a second time.
5. **Do not make the translator stateful**. State aggregation is done in the `Run` drain loop; the translator must be able to run independently in tests with table-driven assertions.
6. **Do not hard-code process-wide resources into `New()`**. Use a `SetXxx` injector (see `claudecode.Runtime.SetHookLocations`), wire it up at both startup paths — the desktop's `internal/bootstrap` and `agentred`'s `internal/daemon/daemon.go` — and swap in a fake in unit tests.
7. **Do not invent your own error to express `ErrNoActiveTurn` / `ErrUnsupported`**. These sentinels are transparent across processes; an invented string would leave chat_svc unable to translate it.
8. **Do not let the runtime reverse-depend on repository / chat_svc**. The daemon process did not bootstrap the repo — one call would nil-panic. State is returned via `RunResult`.
9. **Do not ignore ctx**. After the ctx received by `Run` is canceled, it must unblock all I/O — this is the prerequisite for chat_svc to implement the "Stop" button (claudecode via control_request, codex via turn/interrupt, builtin via canceling turnCtx).
10. **Do not do a drive-by refactor in the same commit that adds a capability**. The diff only touches the producer + its tests. When you see unrelated dirty data, flag it first — see [AGENTS.md](../AGENTS.md#high-priority-constraints-mandatory-non-negotiable) and [develop.md](develop.md#fix-discipline-hard-constraint).

---

## 6. Pre-commit self-check checklist

- [ ] Row in `pkg/syncwire/engineruntime`, `engine-runtimes.gen.ts` regenerated, and `agentre-server`'s own lists updated
- [ ] New `BackendType` constant + `BackendKind` implementation + registered in `backendKinds`; type-specific settings on `EngineProfile` (`Backend` embeds it), and in `syncwire.EngineProfileConfig`
- [ ] The runtime is visible to dispatch: its catalog row says whether it has a CLI or is desktop-only; anything else is handled in `pkg/syncwire/dispatch`
- [ ] The migration file for new fields is appended to the end of `migrationList()`, the DDL uses native SQL, and the default value lets existing rows pass Check
- [ ] The new runtime package's `init()` only calls `RegisterRuntime`, with no side effects
- [ ] The Capabilities declaration matches the actually implemented sub-interfaces (the matrix test passes)
- [ ] `DeliveryProfile` declares only what the engine really does, and `steertest.Run` and `steertest.RunUsage` pass against a fake peer
- [ ] The reverse channels are implemented: `SubmitToolPermission` allow/deny/alwaysAllowSession + DenyReason passed through to the LLM; `SubmitAnswer` handles the OtherText sentinel + Skipped going through deny; `SetPermissionMode` writes the backend via wire; `PermissionModeChanged` returns to chat_svc via emit
- [ ] The runtime internally caches the AskUserQuestion waiter (looking up questions by RequestID), and SubmitAnswer does not error when it receives nil questions
- [ ] When reusing the ToolPermission channel for ExitPlanMode, the ToolName string is exactly `"ExitPlanMode"` (do not invent a new tool name)
- [ ] PlanUpdated's Text field preserves the trailing newline, only using TrimSpace to judge emptiness; Steps merge into the same PlanBlock without repeated landing
- [ ] The Translator is a pure function, with table-driven tests covering the happy path + at least one boundary/error
- [ ] `UsageReporting()` is declared for both lanes; a reported lane passes `usagetest.Run`, and anything else states its reason
- [ ] `RunRequest.Cwd` is preferred when non-empty; `ForkAnchor` goes through fork when non-empty; `ctx` cancel can unblock
- [ ] `RunResult` is **not** read before the events channel is closed; new fields (ProviderSessionID / Usage / Model / LaunchPermissionMode / ContextWindow / UserAnchor) are filled according to backend capability
- [ ] Per-turn model: resolve provider targets through the effective LLM config; runtimes supporting native session choices consume `RunRequest.CLIModelMode` / `CLIModel` and expose `CLIModelSetter`. `RunResult.Model` reports the **actually running** model undecorated; the composer compatibility gate stays aligned with `ProviderTypeMatch`. Fixed-choice deviations are compared after resolving CLI aliases and persisted as notices.
- [ ] Remote: the `runtime_imports.go` blank import has been added; the new Event / sentinel has the wire codec + round-trip test added
- [ ] The Wails type's new fields have stable json tags; `make generate` has regenerated `frontend/wailsjs/`
- [ ] The Prober has been registered in `proberRegistry`; the CLI-kind backend's env wiring is in `agentruntime/clienv.go` and shared with the chat path
- [ ] Key flows are logged: `logger.Ctx(ctx)`, message uses the lowercase `package.Method:` prefix, fields use `zap.Xxx` (see [observability.md](observability.md))
- [ ] `make check` (lint + test) all passes; the new package's service/repository layer coverage ≥80%

---

## 7. Skill-pack / plugin injection (`CapSkills`)

`CapSkills` is a launch-time, per-agent plugin override. `RunRequest.EnabledPlugins` is sparse: listed values force a plugin on or off, while unlisted plugins inherit the user's CLI configuration. The current owning seams are:

- catalog and discovery: `internal/pkg/agentskill`;
- persistence and composition: `internal/service/skill_svc` and `chat_svc/turn_skills.go`;
- Claude Code launch rendering: `runtimes/claudecode/skills.go`;
- Codex launch rendering: `runtimes/codex/session.go`;
- remote transport: `RunRequest.EnabledPlugins` in the runtime wire.

CLI plugin behavior is version-dependent. Verify discovery output and launch-override semantics against the supported CLI version before changing these seams; do not preserve a version-specific experiment or plugin count here as a timeless contract.
