# Session Lifecycle

This doc owns the rules for creating and reusing `chat_sessions`. Read it before adding a feature that starts agent work from outside the normal chat composer, such as issues, hooks, or remote dispatch.

## Creation Boundary

`chat_svc` is the only service boundary that creates or reuses `chat_sessions`.

- Use `chat_svc.EnsureSession(ctx, req)` for domain-driven session creation.
- Keep the Wails binding thin: parse request -> call the owning service -> return.
- Other domains such as `issue_svc` and `hook_svc` must not call `chat_repo.Session().Create` directly.
- Repositories stay persistence-only; they do not decide whether a session should exist.

New domain-driven creation paths should use `EnsureSession`.

## Known Session Purposes

### Normal Chat

Normal chat creation still happens through `chat_svc.Send` with `SessionID=0`. The first user message creates the session, persists the user and assistant rows, and starts the runtime turn.

### Sidebar Visibility For Out-Of-Band Sessions

The left sidebar reads from `chat-agents-store`, a snapshot loaded by the `ListChatAgents` RPC. For normal chat it stays fresh because `ChatPanel` calls `onSidebarShouldReload` → `reloadSidebarSources()` on new-session / turn-done / steer.

Sessions created **outside** a `ChatPanel` bypass that path: they will not appear in the sidebar list — and, having no row, cannot show a running indicator — until some unrelated reload happens.

The single reusable entry point is `reloadSidebarSources()` in `frontend/src/stores/sidebar-reload.ts`: it reloads `chat-agents-store`, every session-index scope that has already been opened, and the project tree when it has been loaded. Any frontend event handler that learns of a new out-of-band session should call it so the session enters the list and the agent's run-light turns on.

Any future out-of-band session-creation path — a remote daemon creating a session, issue/hook dispatch — should reuse `reloadSidebarSources` from its frontend event handler instead of re-implementing the reload, so the sidebar stays correct without each producer hand-rolling it.

### Issue And Hook Dispatch

Issue and hook features that need to start agent work should call `chat_svc.EnsureSession` instead of writing `chat_sessions` themselves. Add a new `SessionPurpose` only when the identity and reuse key are different from an existing purpose.

For example, a future issue dispatch can define a purpose whose reuse key is `(issue_id, agent_id)` if redispatch should continue the same agent thread, or create a fresh normal chat if each dispatch must be isolated. That decision belongs in `chat_svc`, with the issue service only passing intent.

## Engine Profile And Device Pinning

A session runs with one engine profile on one device, both fixed at its first turn (spec `docs/specs/2026-11-25-decouple-member-engine-device.md`, decision 10). Dispatch itself is owned by [architecture.md](architecture.md#engine-profiles-devices-and-dispatch).

- **First turn.** `chat_svc.planTurn` takes the profile from `SendRequest.EngineProfileID` (the composer's "use this instead"; it must be active) or else the agent's effective profile, and asks `dispatch_svc.Plan` for a device, passing `SendRequest.ExecDevice` as the manual choice; a manual device that cannot run falls back to the automatic result. A session whose device column is already set keeps that device. When no device passes, `Send` fails with `*NoEligibleDeviceError`, which carries every device's reason code. A session started from an issue passes the issue's `issues.engine_profile_id` / `issues.device_fingerprint` through the same two fields.
- **Pin.** `chat_svc.pinTurn` writes the device first (`chat_repo.Session().UpdateExecDaemon`: `exec_device_id` + `exec_device_fingerprint`; this machine stays empty) and then the profile (`chat_repo.Session().UpdateEngineProfile` → `chat_sessions.engine_profile_id`). In the other order a half-finished write would leave a row with a profile and no device, read as a local session. A failed write is only logged; the next turn is still unpinned and dispatches again. Both columns are outside `sessionUpdateWhitelist`.
- **Later turns do not dispatch.** `chat_svc/sessionengine.Pinned` builds the turn from the pinned profile read through `EngineProfileRepo.FindAnyStatus`, so edits to the profile's model or effort reach the session's later turns, and a deleted profile keeps serving the sessions pinned to it with its last settings (new sessions can no longer choose it). The device is `exec_device_fingerprint`; a session never changes device. The read-only readers (session header, tool-approval and question delivery, ctl details, the session summary for account peers) go through `sessionengine.ForSession`, which falls back to the agent's effective profile for a session that has not run its first turn yet.
- **Another desktop.** A first turn dispatched to another desktop carries the device, the profile (`engine_profile_sync_id`, since local IDs differ between machines) and the session-level overrides. The receiving desktop re-checks dispatch for itself and either runs exactly that profile pinned to itself or returns the reason to the initiator; it never picks again.
- **Upgraded sessions.** Migration `202611280101` moved every session pinned to a legacy backend onto the engine profile that backend was merged into, and `202611290201` copied that backend's device into `exec_device_fingerprint` where the column was still empty, so those sessions continue on the same device with the same settings.

## Remote Execution

Remote execution does not move desktop session creation to `agentred`.

The desktop app owns the local database and creates/reuses the `chat_sessions` row through `chat_svc`. When a turn starts, the session's pinned device (see above) decides whether execution is local or proxied through `remote.Runtime` to an `agentred` daemon. The remote daemon executes the turn and reports runtime state; it does not own the desktop session lifecycle. It does, however, own a daemon-side session identity row and the durable transcript of that turn: `agentred` persists it to its own SQLite store in the same message-row + block-row shape as the desktop and numbers the frames it serves with a monotonic per-conversation `seq` that is never reused (a frame position patched in place takes a new number, so the numbers a pull returns may skip — see the cursor exceptions below), so the record survives a dropped connection even though session identity, sidebar state, read state, and issue linkage stay authoritative on the desktop. The transcript remains available for catch-up until the owning session is deleted. `runtime.session.delete` removes the daemon-side session row together with its complete transcript (block rows, frame-number ledger, message rows), and closes the backend session. A LAN-paired caller's deletion is scoped by its authenticated peer fingerprint — naming another peer's conversation is an account-level capability that pairing alone never grants — so a paired peer cannot delete a conversation recorded under someone else. A caller authenticated with the daemon's own account (the server) that names no initiator deletes by `conversation_id`, whichever peer recorded it (`handlers.SessionDeleteHandlers.deleteScope`), matching how the session list already answers such a caller by account.

A session's push target on `agentred` is the connection that started it — identified by (device fingerprint, conversation id) — not "any connection from that device": a desktop can hold several authenticated connections at once (the one running the session, plus others such as a device-status heartbeat), and only the owning connection receives that session's notifications. If that connection dies, `agentred` does not clean up the session or its subprocess; it keeps persisting the transcript and suspends pushing until a same-fingerprint connection explicitly takes the session back over via the `runtime.session.attach` RPC.

To make this recoverable, `chat_sessions` carries three columns describing execution position: `exec_device_id` (the paired daemon), `exec_device_fingerprint` (that daemon's instance identity), and `event_cursor` (the last `agentred` `seq` the desktop has consumed). The cursor is only valid for the daemon instance that issued it — reinstalling, migrating, or wiping a daemon's data directory changes its fingerprint, and a cursor recorded against the old fingerprint is treated as invalid rather than replayed against the new instance's frame numbering, so the session is instead treated as unrecoverable. On reconnect, for each session it still holds locally, `remote.Runtime` re-attaches ownership, validates and re-syncs the cursor, pulls the frames numbered after it, and queries pending decisions, replaying everything through the same handlers used for live traffic (`internal/daemon/handlers/session_catchup.go`).

The cursor otherwise only ever moves forward one consumed frame at a time, with three exceptions. The first two are cases where it points at a position the daemon can no longer serve. If attach hands back a high-water mark *below* the recorded cursor, that daemon's frame numbering went backwards (its database was restored or truncated while its instance identity survived), and catch-up restarts from zero, invalidating the stored cursor too; without the reset every later frame would be dropped as a duplicate and the session would freeze with no error. If an incremental pull reports an `oldestSeq` *above* `cursor + 1`, that range of the daemon's transcript is missing some other way (its database was pruned by hand, or by a future cleanup pass — `agentred` itself no longer reclaims anything); before that page is replayed the cursor is reset to `oldestSeq - 1`, the missing tail is accepted as gone, and a warning is logged. The third is a pulled page whose numbers skip: the frame-number ledger keeps only the newest `seq` of each frame position and never reuses a number, so a position patched in place while the desktop was away leaves a permanent hole at its old `seq`. Catch-up and gap-fill replay therefore deliver a pulled page in `seq` order, step the cursor over any number the page skips, and leave it at the page's last frame. This loses nothing, because a pull lists every current frame after the cursor in order — a number missing from the page belongs to no current frame. That holds because `agentred` reads the transcript and numbers it for a pull under the same per-conversation lock that every number allocation takes (`frameNumberingLocks` in `internal/daemon/daemon.go`): a frame cannot be numbered between the pull's read and its numbering, where it would fall inside the page without appearing in it. Live notifications keep the contiguity check, because a single frame cannot prove that the number before it is gone: one that arrives more than one past the cursor is not delivered and triggers a pull from the cursor instead. On both paths a frame at or below the cursor is dropped as a duplicate.

Catching up after an app restart starts from the same three columns rather than from in-process state, because there is no in-process state left: `chat_svc.CatchUpRemoteSessions` runs at startup, reads every session carrying an `exec_device_id`, groups them by paired daemon, and per daemon asks the session-listing RPC for the lifecycle state, waiting-for-input flag and frame high-water mark of each. That answer decides who needs work — a session that is idle and already at the daemon's high-water mark costs no further round trip, one that is still running is re-attached even when it has produced nothing yet (attach is what claims the push stream), and one the daemon reports as interrupted has its pre-crash history pulled without an attach and is then closed as interrupted rather than as a disconnect.

Startup cleanup of stale `running` / `waiting` rows is split along the same line. `bootstrap.ResetStaleActiveSessions` deliberately skips rows carrying an `exec_device_id` and a daemon fingerprint: their executor is a process on another machine that does not die with the desktop app, and before the daemon answers there is no way to tell a still-running remote turn from an orphan — flipping it to `error` posts a false failure that nothing later overwrites, because a session that produced nothing while the desktop was offline is never replayed over. Those rows are ended afterwards by `chat_svc`, and only the ones the daemon's own listing reports as neither running nor waiting for input; if the daemon is unreachable at startup, all of its sessions are ended, since nothing else can settle the question.

Right after that reset, startup also settles the `agrctl send --wait` subagent cards (`origin=agrctl`) the dead desktop process left behind: `app.Startup` calls `chat_svc.SettleOrphanedAgrctlCards`, which asks `MessageRepo.ListOpenAgrctlCards` for the `running` / `waiting` ones and writes each as `canceled` through `MessageRepo.PatchSubagentState` and the same `handlers.ApplyAgrctlInfo` write rule used at runtime, so the single-run snapshot `runs[0].status` follows. Nothing in-process survives a restart — the `agrctl` process that carried the call and the child session it drove both died with the app — so without this step the card would stay `running` forever and the background-tasks panel, which reads only stored status, would keep listing it. The query uses the same local-execution predicate as `ResetActiveSessions` (no `exec_device_id`, or no daemon fingerprint): a card whose parent session executes on `agentred` is owned by the daemon and caught up by `CatchUpRemoteSessions`, and native (non-`agrctl`) background cards keep their existing behaviour.

Replayed content has no live turn to flow into after a restart, so `remote.Runtime` synthesizes one: notifications that belong to no in-flight turn are delivered on the session's existing autonomous-turn channel with the trigger `catchup`, and `chat_svc.driveAutonomousTurn` persists them as an assistant message with no user row — the same path that already materializes CLI-initiated turns. Each replayed turn boundary (`runtime.runResultDone`) closes one synthesized turn, so a replayed range covering several daemon-side turns lands as several messages rather than one merged blob. A synthesized turn opens lazily: its assistant row is created, the session set to `running` and `StreamAutonomousStarted` emitted only when the first frame that adds a block to that turn arrives. The frames `agentred` sends after a parent turn has ended, when it rewrites an `agrctl send` card in the parent's message, are written back to that earlier message instead — after the final save of its turn when that turn is still finalizing on the desktop — so a catch-up turn made only of them creates no row and leaves the session status alone. CLI-initiated turns, a browser-started turn that carries its user-message marker, and a catch-up that adopts the local assistant row dispatched before a disconnect still open at once.

## Provider Session Mapping

When a runtime has its own provider-side session identity, the AgentRE `chat_sessions` row remains the UI/history source of truth and stores only the provider mapping in `ProviderSessionID`. A runtime must not replace AgentRE message history with provider history during ordinary resume.

The OpenClaw backend uses the deterministic key `agentre:<engineProfileID>:<chatSessionID>` (the engine profile the session is pinned to) when `ProviderSessionID` is empty, returns that key through `RunResult.ProviderSessionID`, and reuses the persisted value on later turns. Reconnect reconciles the active Gateway run; it does not import or overwrite chat history.

## Memory Snapshot

A session carries the agent memory it could see at its **first turn**, frozen for its whole life (spec `docs/specs/2026-11-11-agent-memory.md`, decision 11). `chat_svc.buildRunRequest` takes it through `sessionMemorySnapshot` and appends it after the agent's own prompt in `RunRequest.SystemPrompt`.

- **Stored on the row.** `chat_sessions.memory_snapshot` holds the rendered paragraph and `memory_snapshot_taken` marks that the first turn has happened. Both are written once by `chat_repo.SaveMemorySnapshot` (guarded on `memory_snapshot_taken = false`, so a stale entity cannot overwrite an earlier snapshot; the caller then uses the stored one) and are outside `sessionUpdateWhitelist`. They are local only and never synced.
- **An empty snapshot is still a snapshot.** If the agent's memory toggle is off, or the turn's runtime gets `MemoryLevelNone`, the first turn freezes an empty text; switching the toggle on mid-session does not change that session. Sessions that already had messages before the upgrade were marked taken-and-empty by migration `202611110104`.
- **Every later turn reuses it** — next turns, process and app restarts, regenerate, edit-and-resend and rollback, since all of those stay in the same session row.
- **Tier.** `chat_svc.MemoryTier(caps, backendType)` decides from the selected runtime: `CapMemory` (declared by claudecode / codex / piagent, and reported by a remote `agentred` only when its bundled `agrctl` knows the memory commands) → full paragraph with the fixed lines; builtin → summaries only; anything else → nothing.
- **Subagent sessions** (`purpose = subagent_call`) take their own snapshot at their own first turn, from the called agent's identity.
- **Remote execution.** The desktop takes the snapshot for the sessions it starts; it reaches `agentred` inside `SystemPrompt` and `agentred` stores nothing. The fixed lines follow the UI language the frontend reports (`App.SetUILanguage`, key `ui.language`).
- **Claude Code native memory** is a separate, machine-local switch: `RunRequest.DisableNativeAutoMemory` is set only for local Claude Code turns, never for remote ones.

## Adding A New Session Purpose

When adding a new feature that creates sessions:

1. Add a failing service test for the intended reuse key and error path.
2. Add the smallest `SessionPurpose` and request fields needed by `chat_svc.EnsureSession`.
3. Keep the feature service dependent on a narrow gateway/interface rather than on `chat_repo`.
4. Emit a domain event if the creating service stores the returned `SessionID` and the frontend needs to update live state.
5. If the session is created outside a `ChatPanel` (remote dispatch, issue/hook), have the frontend event handler call `reloadSidebarSources()` so the new row appears in the sidebar and can show run state.
6. Document the new purpose in this file.
