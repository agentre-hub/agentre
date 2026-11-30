# Architecture

Agentre's code organization, layering conventions, remote execution architecture, and persistence layout. Read this before writing new code.

## Project layout

```text
main.go                        (wails bootstrap; GUI-only — no CLI subcommands)
cmd/agentred/                  (headless daemon binary: run, pair/login, status, service management, and local client commands)
cmd/agrctl/                    (companion CLI binary: `claudecode` hook shim, `acp`, the top-level control verbs and login/logout/whoami)
internal/
  app/                         (Wails bindings — one file per domain: app.go / agent.go / chat.go / project.go / …,
                                methods only do parse → svc.Xxx().Method(ctx, …) → return)
  bootstrap/                   (startup order: dataDir → cago memory config → logger → SQLite → migrations)
  desktop/                     (Wails desktop lifecycle shared by main.go and the E2E entrypoint; channelidentity/)
  cli/{acpcmd,claudecodecmd,ctlcmd}/ (subcommand implementations, compiled into the agrctl binary)
  daemon/                      (agentred-side daemon: authentication, connection/relay transport, method registration,
                                handlers, persistence, sessions, engine snapshots, provider leases,
                                device-facts reports, and remote workspaces.
                                The RPC engine itself is no longer here — see pkg/wire/protorpc below)
  service/<domain>_svc/        (business logic; interface + singleton accessor + private implementation)
  repository/<domain>_repo/    (data access; interface + Register/accessor, uniformly going through db.Ctx(ctx))
    mock_<domain>_repo/        (mockgen output, injected into service unit tests)
  model/entity/<domain>_entity/(rich domain entity; GORM tag + business methods)
  pkg/                         (single-responsibility cross-cutting packages for runtimes, protocols, CLI processes,
                                logging, credentials, filesystems, notifications, and other shared infrastructure)
  peer/                        (desktop-side peer RPC: inbound method registration and the outbound session client)
  guard/                       (repository-wide guard tests)
  buildinfo/                   (CommitID ldflag target)
migrations/                    (gormigrate sequential migrations, filename prefix YYYYMMDDNNNN)
pkg/                           (externally reusable packages: agentred, claudecode, codex, piagent, and the shared
                                wire module, consumed by agentre-server too — see pkg/wire/README.md for the
                                subpackage map, the dependency direction and the "add an RPC method" checklist:
                                wire/proto the .proto schema + buf config it is generated from, wire/agentrewire
                                the generated messages, wire/protorpc the RPC engine, wire/wirecall
                                the one place method IDs pair with message types, wire/relayenvelope the relay
                                channel envelope, wire/wirelimits the payload budget, wire/rpcerror the error shape.
                                pkg/syncwire is a second shared module — the desktop <-> server workspace-sync
                                HTTP/JSON contract (version 0.1.0, shared header/code/healthz field) plus the
                                device-facts, engine-snapshot and lease types and the shared dispatch function
                                (syncwire/dispatch); two protocols, two modules)
frontend/                      (React 19 + TS + Vite + Tailwind; wailsjs/ is wails-generated, gitignored)
  packages/agentre-ui/         (@agentre-hub/agentre-ui —— the shared frontend layer, also consumed by agentre-server;
                                design tokens + transcript renderer + data contract. See below and frontend.md)
  packages/agentre-wire/       (@agentre-hub/agentre-wire —— the wire protocol's TS side: Protobuf messages from pkg/wire/proto;
                                legacy domain codecs + golden samples from remote/wire. See frontend.md)
e2e/                           (independent hermetic Wails app/composition + one Playwright runner/config;
                                formal agentre/agentred dependency graphs do not import it)
```

The `App` struct lives in `internal/app/app.go` (lifecycle + common methods), with domain methods spread across sibling files (`agent.go`, `chat.go`, …). **Keep these bindings thin — logic inside `App` is unreachable from `go test`; always put business logic in `service/`.**

## The shared frontend package (`@agentre-hub/agentre-ui`)

`frontend/packages/agentre-ui` is the React presentation layer shared by the desktop app and `agentre-server`: primitives and tokens, host-neutral view contracts, and rendering/interaction semantics for product concepts used by both hosts. The desktop consumes it through a Vite alias to the package **source**; `agentre-server` installs it as a dependency and consumes the built `dist/`.

**It is a leaf layer, the frontend counterpart of `internal/pkg/`.** Every layer may import it; it imports no host code — no `@/` alias, no `wailsjs/`, no zustand store. That direction is not a convention held by review: `packages/agentre-ui/src/boundary.test.ts` scans the package sources as text and fails on any of them, because a host coupling still *resolves* on the desktop (the alias is there) and only breaks when the server builds.

Host state, navigation, Wails calls, and transport stay outside the package. A shared feature receives a narrow prop, port, or feature-owned context instead. The transcript subsystem illustrates the pattern with two seams:

- **`TranscriptPorts`** — actions with a side effect (answer a permission, resolve a plan action, open a path). A plain object of functions; the desktop wires it to Wails in `src/components/agentre/transcript-ports-desktop.ts`, the server wires it to relay RPC. Missing **optional** ports mean "this host lacks the capability", and the component hides the affordance rather than rendering a dead control.
- **`TranscriptLiveState`** — reactive reads of the host's in-flight stream, plus the optimistic write that pairs with them. Separate from ports because `useIsStreamActive` must be a **hook**: hanging it off the ports constant would return the value at call time with nothing to re-render when the stream ends. Unlike ports it has a working default, since "this host has no live streams" is a legitimate shape rather than a wiring gap.

Consumption rules, the entry points, and the i18n namespace are [`frontend.md`](frontend.md)'s.

`frontend/packages/agentre-wire` is the second shared package and deliberately a separate one: it carries the host-neutral wire contracts, codecs and golden samples, so protocol code stays out of `agentre-ui`, whose React / tiptap peer dependencies have nothing to do with binary frames. New WebSocket contracts have their single source in the Go protocol module (`pkg/wire/proto/`, whose README owns the schema) and generate both TypeScript and Go from there; the existing remote-runtime JSON contracts continue to generate TypeScript from their owning Go `wire.go` until their own Protobuf migration. Its rules live in [`frontend.md`](frontend.md#shared-wire-package-agentre-hubagentre-wire).

## Engine profiles, devices and dispatch

An agent says *who* works and *with which engine*; *where* a session runs is decided at its first turn and pinned on the session (spec `docs/specs/2026-11-25-decouple-member-engine-device.md`). The data falls into three kinds that are kept apart: **intent** the user edits and the account syncs (engine profiles, device preferences, CLI paths), **facts** each device reports about itself (read-only, never in `sync_objects`), and the **decision** made at the first turn (columns on `chat_sessions`).

- **Engine profiles** — `engine_profiles`, entity `agent_backend_entity.EngineProfile`, repository `agent_backend_repo.EngineProfile()`, service `agent_backend_svc.EngineProfileSvc`, bindings `internal/app/engine_profile.go`, sync kind `engine_profile`. A profile holds the runtime type (fixed at creation), model source, effort, permission settings, env and the type-specific settings in `config_json` (shape `syncwire.AgentBackendConfig`); it names no device and no CLI path. At most one active profile is the account default (`is_account_default`, a partial unique index). `EngineProfile.AsBackend` turns a profile into the `agent_backend_entity.AgentBackend` view that runtimes, validation and probes consume; `AgentBackend` is not a table row. How to add a runtime type is [agent-backend.md](agent-backend.md)'s.
- **Which profile an agent uses** — `agents.engine_profile_id` (`0` = follow the department), else the department chain's `departments.default_engine_profile_id` (`0` = follow the parent), else the account default. A reference to a deleted profile falls through to the next level, and a department cycle visits each department once. `dispatch.ResolveEngine` owns the rule and returns the source with the profile; `department_svc` feeds it, reading level by level for one agent (`ResolveEngine`, reached through `agent_svc.EffectiveEngine`) and from one read of all departments and profiles for a batch (`EffectiveEngines` and `Load`, through `dispatch.AccountEngines`). `EngineProfileSvc.Delete` refuses the account default and moves referencing agents and departments back to following. An agent's "where to run" constraint (`agents.exec_constraint_json`: any device, devices with labels, or listed devices) only filters; its skill grants live on the agent together with the runtime type they were granted for (`skill_grants_json` / `skill_grants_runtime`).
- **Device preferences** — `device_pref_svc` / `device_pref_repo` / `internal/app/device_pref.go`: `device_prefs` (labels and position in the account device order, sync kind `device_pref`), `device_cli_paths` (CLI path override per runtime type and device, sync kind `device_cli_path`), `projects.default_device_fingerprint`, and `llm_providers.reach_mode` / `reach_devices_json` (which devices can reach a provider). Only an explicit `any` means every device; `devices` with an empty or unreadable list, and an empty or unknown mode, mean no device. `LLMProvider.Reach` returns the stored value unchanged, so sync and export never widen it. The device order is `sort_order`, then the fingerprint (byte order); devices without a row come last. `dispatch.OrderDevices` owns it, and both `device_pref_svc.ListDevices` and dispatch use it. "This computer always first" is local to each desktop (`app_settings` key `device.local_first`, on by default). Only desktops and agentreds take part in dispatch; `cli` and `web` devices never appear in a device list.
- **Device facts** — collected by `internal/pkg/agentruntime/devicefacts`, which desktop and agentred share: per known runtime the path, version and minimum version, the Claude Code / Codex native login state and method, whether each ACP profile's command resolves, whether each Hermes / OpenClaw profile has a credential on this device and how its last connection went, installed skill packs, and local project paths (only a desktop reports paths; agentred reports none). The report (`syncwire.DeviceFactsReport`) never carries a credential, token or env value. `devicefacts.Reporter` sends the whole report on relay connect, when the periodic check (`ChangeCheckInterval`) finds a change, and on Refresh; each device posts its own report to `syncwire.PathDeviceFacts` (`/v1/devices/facts`) — agentred through `internal/daemon/devicefactsreport`, the desktop through `device_facts_svc` (its HTTP calls live in `server_svc`). The desktop's `device_facts_svc` keeps the facts of every device in memory: its own probe, paired agentreds read over `RPC_METHOD_DEVICE_FACTS`, and the other devices' last reports from the server's `GET /v1/devices/facts`. Refresh re-probes the chosen device: this computer in place, a paired agentred over its pairing connection, and an account-only device (another desktop, or an account agentred this desktop has not paired) over the account relay — desktops answer `RPC_METHOD_DEVICE_FACTS` too (`internal/peer`). The browser console is a caller too: its 「刷新」 sends the same method with `refresh` over the relay through `rpcMethods.deviceFacts` in `@agentre-hub/agentre-wire`, and both kinds of host answer it (`wireinbound.Contract()`). Reads never make a network call; an unreachable server or device keeps the last value and its report time. Nothing is stored in SQLite. A paired agentred's system is not a fact: its `health.ping` reply carries `HealthPingResponse.os` (GOOS/GOARCH, the form a desktop reports to the server as its platform), which the watcher records in `remote_device_svc`'s in-memory cache (`DeviceView.DaemonOS`) so the device page shows it while this desktop is not logged in. The device page edits project paths through the same rows as project settings: this computer's through `projects.path`, a paired agentred's through this desktop's `project_locations` (`ProjectLocationList` / `ProjectLocationUpsert` / `ProjectLocationRemove`), including adding a path for a project that has none there.
- **Dispatch** — `pkg/syncwire/dispatch` holds the rules the desktop and `agentre-server` share, with no host types: the two above, provider availability, and `Evaluate`, the pure function both hosts call. For every device it returns an eligibility and a reason code; devices are ordered manual choice › project default › account order (this computer first when the switch is on), and the first one that passes is chosen. `CheckProvider` decides whether a device can use a provider: it exists, it is enabled, and the device is in its reach, each with its own reason code. The purpose (`syncwire.LeasePurpose*`) is an argument: `test` and `discover` skip the enabled check, anything else does not. `Evaluate` applies it to every provider of the profile (`EngineProfile.ProviderKeys`: the main provider, then the model-route providers by tier name), and a direct run attaches a lease only for providers that pass it (`chat_svc/direct_run_lease.go`); the provider and engine-profile connection tests on the desktop use it with the purpose `test`. A profile without a main provider uses the CLI's own login, so no provider is checked, not even in its routes. The desktop's `dispatch_svc` assembles the input from local sources (own fingerprint, account devices and the paired table, device preferences, device facts, the effective profile and the agent's constraint, the profile's providers, project paths and default device) and answers the new-session plan, member availability, per-profile availability (`EngineProfileAvailability`), manual-device validation, and the device and cwd a session's terminal and workspace-file commands run in (bindings in `internal/app/dispatch.go`). Reason codes stay codes until a host renders them. The codes and the native-login values are defined once, in Go (`dispatch.ReasonCode`, `syncwire.NativeLogin*`); `agentre-ui`'s `src/engine/dispatch-vocabulary.gen.ts` is generated from them.
- **Pinning** — a session's first turn pins the device and the engine profile it was dispatched to; later turns do not dispatch. The rules are [session-lifecycle.md](session-lifecycle.md#engine-profile-and-device-pinning)'s.

## Sync contract version

`pkg/syncwire/version.go` is the single declaration of the desktop ↔ server **sync contract version** — deliberately separate from `pkg/wire`'s protocol version and never derived from it. The first release is `ContractVersion = "0.1.0"`; both sides must be byte-identical, an empty version never matches, and nothing trims whitespace, parses semver or understands a `v` prefix.

- Every gated request sends `X-Agentre-Sync-Version: 0.1.0`: `POST /v1/sync/push`, `GET /v1/sync/pull`, `POST /v1/sync/local-paths`, both avatar calls, and `POST /v1/devices/facts` (including the retry after a `401` refresh). Health, login, `/v1/auth/me`, the device list, device-facts reads and the relay are not gated. `server_svc.serverClient.doGated` is the one place that adds the header.
- The server checks before reading the body. A mismatch is **only** HTTP `426` with business code `30506`; the body's `data` is `syncwire.VersionMismatch` (`server_version`, `client_version`). A proxy's own `426`, or a body that cannot be read, is an ordinary error.
- A mismatch pauses every gated request without touching the network. It is not an outage and not a logout: the desktop stays signed in, the token is not refreshed again and the outbound queue is untouched. The state lives on the `serverClient` for that one server connection, and signing out (or signing in again) replaces that client, so a late `426`/healthz answer from the old connection cannot change the new one.
- Login checks `/v1/healthz`'s `data.sync_version` before requesting a device code; `CheckURL` does the same, so the login dialog reports both versions and `两端需要使用同一版本` (or "the server did not report a version") before any browser opens. `data.version` is the product version and is never used for this check.
- Recovery has one driver: the existing sync retry rhythm (`sync_svc`'s poll with its backoff, and the user's "retry now") asks healthz first. Equal clears the pause and that round runs normally; still different or missing stays paused with the latest versions; an unreachable server, a non-200 answer or a 200 that is not a healthz response is a network error that keeps the last known versions. Local edits and account-channel signals never ask healthz while paused: edits are only queued. Local-path and device-facts reports do not ask either; the path report does not back off for a mismatch, and facts are not collected for upload until the versions match. Reports run one at a time (read paths → send → save), so an older list cannot overwrite a newer one.
- A pause can last until someone installs another version, so **no user change may be lost in an interrupted round**:
  - A row or page that hits a mismatch is not deferred, rejected or skipped, and the cursor stays before it. Avatars are normally best-effort, but a mismatch stops the push before the agent is sent, or the pull before the agent row or the cursor is saved.
  - A rebase (unknown cursor, or another server or account) has two parts. `beginRebase` works only on this computer: it forgets the old versions, saves a pending marker and resets the cursor. `finishRebase` pulls from the saved cursor and then queues the rows the server does not know. After an interruption the next round first uploads the queued edits and then only finishes the second part. Forgetting the versions again, or pulling first, would overwrite those edits with the server's copy. A marker left by another account starts a full rebase, because the versions it cleared are shared.
  - When the full snapshot for a device that was offline too long is interrupted, rows it already replaced go to "Changes that didn't sync" with the user's own content. Rows it has not reached stay queued.
  - Rows that already landed are still announced to the UI, and a row that lost a natural-key merge is still recorded.

## Remote execution (remote chat)

The desktop app can dispatch a single chat to an `agentred` daemon on the LAN for execution:

```
UI
  → internal/app Wails binding
  → chat_svc
  → internal/daemon/client (binary Protobuf RPC client)
  → agentred (RPC engine: pkg/wire/protorpc; method handlers + persistence: internal/daemon/{handlers,repository})
  → claude-code / codex subprocess
```

- Tool approval / ask-user-question are still rendered by the desktop UI.
- A dropped daemon connection no longer aborts the chat: the desktop client backs off and reconnects, then replays missed notifications from a cursor; an error is only injected into the turn once reconnection is abandoned (`internal/pkg/agentruntime/runtimes/remote/reconnect.go`). See [`session-lifecycle.md`](session-lifecycle.md#remote-execution) for session ownership and cursor semantics.
- `agentred` keeps its own SQLite store (`agentred.db` in its own data directory, schema in `internal/daemon/migrations`, access in `internal/daemon/repository`), holding the transcript in the **same shape as the desktop**: message rows + block rows + a frame-number ledger (`chat_messages` / `chat_message_blocks` / `chat_frame_seqs`, whose DDL is copied verbatim from the desktop's own baseline `migrations/202612010105_sessions.go` so both hosts run the same `transcript_entity` / `transcript_repo` code). The same content has no second storage form; the frames a peer receives are projected from the block rows on demand and numbered through the ledger (`transcript_repo.NumberFrames`), which allocates a monotonic `seq` per conversation, never reuses a number, and hands the same content back the same number across a host restart. A frame position patched in place gets a new number and the ledger keeps only the newest, so the numbers a peer pulls can skip; the desktop's replay of pulled pages accounts for that (see [`session-lifecycle.md`](session-lifecycle.md#remote-execution)). A dead connection therefore suspends pushing without losing the record: the peer reconnects and pulls the stretch it missed. The transcript is a permanent archive — rows go away only with their session, so the local database grows without bound and cleanup is left to a future pass; the database's path and size are reported by `agentred status` and `/local/status`; the LAN `health.ping` reports only the size, since the absolute path usually carries the host's OS user name.
- Reopening the desktop app catches up on what ran while it was closed: `chat_svc.CatchUpRemoteSessions` reads the execution-position columns on `chat_sessions`, asks each paired daemon which of those sessions it is still running, and replays the frames it pulls back into synthesized turns. Details — push-target ownership, cursor validity and the startup cleanup split — are in [`session-lifecycle.md`](session-lifecycle.md#remote-execution).
- pairing / device status go through `internal/pkg/remotefs` + `remote_device_svc`.
- A logged-in daemon exposes authenticated `engine.test`, `engine.discover`, and `engine.scan` RPCs for account engine settings. An account provider's key comes from a lease (below), a provider added on the box with `agentred llm add` brings its own; the receipts contain neither API keys nor CLI paths, and a missing lease is reported as `rpcerror.ErrProviderLeaseUnavailable` rather than as an unconfigured provider. `engine.scan` maps a locally found CLI to `recognized` and an absent CLI to `unchecked`. A logged-out daemon rejects all three methods, while its paired-desktop `llm.*` RPCs remain available.
- Account-mode handshakes (`auth.account`) on `agentred` are verified online, not locally: the daemon posts the presented opaque credential to the account server's `POST /v1/credentials/introspect` with its own device token and accepts only an answer naming its own account, taking the peer fingerprint from that answer (`internal/daemon/auth/introspect.go`). A success is cached for 60 seconds (keyed by the credential's SHA-256, never past its reported expiry); failures are not cached. An unreachable server rejects with `-32007`; a `401` on the daemon's own token triggers one single-flighted refresh and retry, and a refused refresh rejects as not ready (`-32001`). The daemon keeps no verification keys or revocation list, and `agentred login` learns its account from `GET /v1/auth/me`.
- Automatic direct connections are handed out by that same handshake. When the verified credential is a `desktop` device token and the LAN server has direct addresses another machine can reach (`LANServer.DirectURLs()` minus loopback, link-local, unspecified and `localhost` hosts, whether the listen host is wildcard or explicit; filtered in `Daemon.directEndpoint`), the `auth.account` response also carries those `wss://` addresses, the certificate they present (`CertificatePEM()`) and a local direct credential issued for that desktop; relay tickets, server-issued credentials, other device kinds and a daemon with no direct address get none of the three. Credentials live in `state.json` under `directCredentials`, keyed by the desktop fingerprint the server named and recording the issuing account. A repeat handshake reuses the credential on file and sends the current addresses and certificate (`internal/daemon/auth/auth.go`). The desktop later pins that certificate and presents the credential on `auth.direct`, which the daemon checks locally (constant-time, no account-server call). It accepts only a credential issued under the account it is logged into now, and sets the connection's identity exactly as `auth.account` does, so session fan-out and account-level operations treat both handshakes alike. Anything else rejects with `-32001`. `State.Logout` keeps only machine-local fields, so logging out drops every issued credential, and since `agentred login` refuses while logged in, switching accounts drops them too.
- `agentred` holds the device-local credentials of the account's Hermes and OpenClaw engine profiles: `state.json`'s `backendCredentials` (OpenClaw Gateway tokens keyed by the profile's `sync_id`, Hermes refresh tokens keyed by normalized serve URL, the locally generated OpenClaw identity seed) plus the non-secret `hermesIdentities`. Any authenticated connection — the same gate as starting a conversation, so account-authenticated peers and paired desktops — can query credential status, save or clear an OpenClaw token, list Hermes auth providers, log in or out of Hermes, and test a connection (`wireinbound.RegisterPeripheralMethods` → `handlers.BackendCredentialHandlers`); unauthenticated connections get `-32001`. Tokens and passwords only travel in requests, one-time ones (the password, a draft token) are never stored, and responses and logs carry no credential. They belong to the account's profiles, so `State.Logout` drops them. The Hermes and OpenClaw runtimes are not registered on `agentred`.
- A logged-in `agentred` is a narrow engine-snapshot consumer, not a `sync_objects` client. Login success, every successful relay connection/reconnection, and account-channel `sync_version` signals pull `syncwire.PathEngineSnapshot` (`GET /v1/engine/snapshot`) with the daemon's device credential (`internal/daemon/enginesnapshot`). The snapshot carries provider **metadata** (no key), the account's engine profiles and this device's per-runtime CLI paths. Each successful pull atomically replaces `state.json`'s `llmProviders` map, whose entries have no key field; the profiles and CLI paths stay in daemon memory, so absolute paths and arbitrary argv never enter `state.json`. Providers added on the box with `agentred llm add` live in `localLlmProviders` with their key and are not touched by a pull. A failed pull retains the previous snapshot and is isolated from running rounds. Because the profiles live in memory, the manager keeps one extra in-memory map: the last copy of a profile that a later snapshot no longer carries (`ResolvePinnedEngineProfile`). It is reachable **only** through a session already pinned to its sync id, never appears in `Engines()` (device facts never report a deleted profile), and a new session cannot choose it (a stub for an unpinned session resolves against the current snapshot only); if the profile comes back, the current snapshot governs again. Every read of the snapshot (`ResolveEngineProfile`, `ResolvePinnedEngineProfile`, `ResolveCLIPath`, `Engines`) is also gated on the snapshot still belonging to the account the daemon is logged into now (`State.AccountKey`: the server address plus the account id, because an id is only that server's user number), so a logout or a re-claim to another account stops using the previous account's current profiles, last copies and CLI paths at once, and the next account's first pull keeps none of them. If the account changes while a pull is in flight, its answer is dropped and nothing is written.
- `runtime.run` carries the turn's `engine_profile` plus the executing device's `cli_path`; a request without an engine profile is refused, and `RuntimeHandlers.Run` refuses builtin and OpenClaw outright. A desktop sends the **full** profile, which always has a name (`AgentBackend.Check` rejects an empty one); a profile without a name is a **stub**, and any settings in it are ignored. Nothing else decides: not the caller's identity or connection, and not other fields, because the session-level `reasoning_effort` run parameter also arrives with continuations. An account-side dispatch (console, agrctl in account mode) sends a stub naming only the type and sync ID — continuing a session, and the console's compact, send only the type — and the daemon fills the whole profile from the account snapshot, which is why the browser API never receives or sends `acp_args` (or any other profile body). A profile the snapshot does not mention keeps what the wire carried (desktop payloads).
- **A session pins the engine profile it was started with, and a stub turn never falls back to runtime defaults.** The first turn writes the profile's sync id to `daemon_sessions.engine_profile_sync_id` (only that id: settings, env and argv never enter SQLite, `state.json` or logs). The first non-empty value wins — a later upsert can neither change nor clear it (`session_repo.Upsert`'s `ON CONFLICT` clause). A stub turn resolves, in order: the session's pinned id, else the id in the request; when both exist and differ it is refused as invalid parameters (a session never changes its profile), and so is a resolved profile whose runtime type differs from the request's. Resolution itself is the current account snapshot, then — only for a session already pinned to it — the in-memory last copy of a profile deleted from the account, and otherwise a refusal (`rpcerror.CodeRuntimeEngineProfileUnavailable`, `wire.ErrEngineProfileUnavailable`). It is never filled with defaults: a read-only Codex session would otherwise continue under Codex's own `workspace-write`. The pinned id is read through the run peer, so a caller cannot use — or learn about — a session it cannot access; a conversation that exists under another peer is refused like an unresolvable profile, and a failed session read fails the turn as an internal error instead of looking unpinned. A full profile does not read the session row. The refusal happens before any side effect (no session row, no lease kept, no gateway token, no CLI process) and is logged once at warn level with the conversation id, the profile sync id and a short reason word — never the settings. The goal RPCs use the same resolver, so a `GoalRequest` without settings follows the same rules; compact is a `runtime.run` flag and is covered by it; steer replay re-runs the already resolved `RunRequest`, and autonomous turns continue the live session process, so neither re-resolves. Pi's three calls per generation (register, prepare, start) share the resolution cached on the generation owner as long as they send the same kind of request, so a snapshot that arrives or removes the profile between them cannot change the turn halfway. After an agentred restart the in-memory last copy is gone: a session pinned to a deleted profile is refused until the profile comes back, which is what the desktop error text says (「这台设备上没有这个会话的引擎配置，请从桌面端继续」), and agrctl says the same in English. A desktop's full profile keeps running on a daemon that is not logged in, and with attached leases, exactly as sent. When the snapshot exists, its CLI path for the runtime type replaces the wire's `cli_path` (no override means `PATH`).
- **Provider keys on `agentred` are leased, never stored** (`internal/daemon/leases`). When a turn's gateway forwarding, a provider test or a model discovery needs an account provider's key, the daemon requests a lease from `syncwire.PathProviderLease` (`POST /v1/engine/leases`) with its device credential, keeps it in memory, renews it on use once a third of its lifetime remains, and starts empty after a restart. The account channel's `lease_revoked` signal (`syncwire.AccountSignalLeaseRevoked`) drops cached leases at once. A desktop dispatching over a direct (LAN) connection attaches `provider_leases` to `runtime.run` (`remote.WithProviderLeases`); the daemon prefers them and keeps them, in memory only, for as long as that session's process lives on the box (`RuntimeHandlers.holdRunLeases`): a Claude Code session's background tasks, subagents and autonomous turns keep calling the provider through the gateway after the turn's result, so its leases go when the CLI process ends (its autonomous-turn source closes — evicted, closed, killed). A runtime with no process outliving the turn drops them when the turn ends. Either way a lease never outlives its own `expires_at`, the next turn's lease for the same provider replaces it, and `lease_revoked` drops it. Each attached lease records the paired desktop that attached it (`leases.Lease.AttachedBy`); `auth.revoke` of that pairing, or that desktop pairing again (its old device token replaced), drops every lease it attached, whichever session holds it (`Manager.RevokeAttachedBy`). The desktop's 「解除配对」 therefore calls the agentred's `auth.revoke` for its own fingerprint over the existing connection before deleting the row (LAN-paired rows only, capped at 10s; relay-only and account-direct rows only clear the local token and trust), and still deletes locally when the agentred is unreachable or refuses, telling the user (`remote_device_svc.Remove`; `DeviceView.RevokesOnRemove` picks the confirm wording). Without a valid lease the turn, test or discovery fails with the lease-unavailable error.

## agrctl as an account peer

`agrctl` is a slim client, not a host: it imports no service, repository, bootstrap, `internal/app`, Wails or cago package (guarded by `internal/guard/production_dependencies_test.go`). Each command picks one executor (`internal/cli/ctlcmd/executor.go`, shown by `agrctl whoami`):

1. the Agentre session, when the session-injected `AGENTRE_CTL_ENDPOINT` / `AGENTRE_CTL_TOKEN` are present;
2. the local desktop, when `--desktop` is given — through the handshake file only (`ctlclient.ResolveDesktop`), failing with "desktop is not running" (exit 1) instead of falling back;
3. the account server, when `AGENTRE_TOKEN` holds a personal token (server `AGENTRE_SERVER_URL`, else the login's server, else the default) or agrctl is logged in;
4. otherwise the local desktop, as before.

`agrctl login` runs the RFC 8628 Device Flow against the server (`ctlclient.AuthorizeDevice` / `PollDeviceToken`) as device kind `cli` with a fingerprint of its own (`devicefp.FromSeed`, a fresh seed per login), learns its account from `GET /v1/auth/me` and stores the login in `internal/pkg/agrctlcred`. The account executor (`ctlclient.Account`) sends resource requests to `POST /v1/ctl/resources` (the same protojson `Ctl*` contract as the desktop's `/ctl/v1/resources`). A personal token is used as-is; the login's access token is refreshed through `POST /v1/oauth/token/refresh` when it is about to expire or a request gets `401`. Refresh tokens are single-use and a replay revokes the whole chain, so every refresh runs under a cross-process lock file and re-reads the stored pair before spending it; the rotated pair is saved before it is used. A refusal from the server (`invalid_grant` / `invalid_client`, `401` / `403`) keeps the file but clears both tokens, so the account stays the executor and every command says to run `agrctl login` again; an unreachable server leaves the login intact. `agrctl logout` revokes its own device (`POST /v1/oauth/token/revoke` with its `device_id`) and deletes the file even when the server cannot be reached.

`agrctl send` starts a new session through the same shared dispatch as the desktop UI, in both executors: the desktop runs `dispatch_svc`, the account executor asks the server for a plan (`GET /v1/workspace/dispatch-target`, `internal/pkg/ctlaccount`). `--device <name|fingerprint>` (`本机` / `local` = this desktop) picks the device and `--engine <name|id>` runs this one session on another engine profile; both apply to new sessions only and are a usage error with `--session`. Without them the session runs on the first eligible device with the agent's effective profile. An unknown or non-dispatchable device is a usage error (exit 2) listing the dispatchable devices; a device that fails dispatch reports its reason, and when no device passes every device's reason is listed (exit 1). `--model` / `--cli-model` / `--effort` / `--permission-mode` are validated against the final profile. The resource that names a profile is `engine` (`list` / `get` / `create` / `update` / `delete engine`); `list agents` shows each agent's effective profile in an `ENGINE` column and `get agent` adds whether it follows its department (`CtlAgent.engine_id` / `engine_follows`); `get device` lists the runtimes, endpoints and project paths the device reported, with `reportedAt` and each native login's `nativeLoginMethod`.

With the login (not a personal token), a caller that is not a person at a terminal (agrctl's existing TTY + agent-CLI-marker rule) may read but is refused writes and sending / stopping / answering, with a hint to issue a personal token. This is a client-side guard rail only; the security boundary is the personal token's scope, which the server and agentred check. Memory is not offered by the account executor. This supersedes the 2026-09-22 resource-management design's "out-of-session calls only on the desktop host" and "no `agrctl login` / personal tokens / server as backend"; its terminal rule still decides approval on the desktop.

## Layering conventions (cago framework style)

- **Entity (rich model)** — validation around a single entity (`Check(ctx)`), state checks (`IsActive()`), and field serialization (`GetXxx/SetXxx`) methods all live on the entity. The service only coordinates across entities and orchestrates external dependencies. **Do not cram all the rules into the service.**
- **Repository** — consumer-defined pattern: `type XxxRepo interface { ... }` + `func Xxx() XxxRepo` + `RegisterXxx(impl)`. Queries uniformly use `db.Ctx(ctx).…`. Transactions:

  ```go
  db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
      ctx = db.WithContextDB(ctx, tx)
      // … all repo calls inside the transaction transparently go through tx
  })
  ```

- **Service** — interface + singleton + private implementation; the service depends only on the repository interface (dependency inversion), which makes mockgen unit testing easy. Use `gogo.Go(func() error { … })` for background tasks, and **do not pass the request ctx into the goroutine.**
- **Error / i18n** — error codes are defined in `internal/pkg/code/code.go`, allocated in domain-specific `iota + base` ranges beginning at 10000 (`OperationFailed = iota + 10000`, `LLMProviderNotFound = iota + 11000`, …), with copy in `zh_cn.go` / `en.go`. **`i18n.NewError(ctx, code.Xxx)` is the constructor in use**; there is no HTTP-status variant because application errors cross the Wails frontend boundary rather than an HTTP app API.
- **Wails binding layer** — methods in `internal/app/*.go` only do: parse → call `svc.Xxx().Method(ctx, …)` → return. **Do not stuff business logic into the App struct**, otherwise go test will not cover it. Open a new file for each new domain.
- **Entity over hardcoding** — use persisted fields (type/status/icon/color/config) as the source of truth, avoiding hardcoded default values in the service that bypass the entity.

## Dependency direction (verifiable invariants)

Dependencies flow **one way**: `internal/app → service → repository → model/entity`. Production code under `internal/pkg` is the cross-cutting leaf: every layer may import it, and it may use shared model/entity types, but it must never reverse-import `service` or `repository`. Generator/guard tests may inspect an owning higher layer when an import-free AST check is not practical; the current exception is the wire TypeScript generator's chat view-vocabulary guard. These invariants are mechanically checked:

```bash
VERIFY_TREE="${VERIFY_TREE:-$(git write-tree)}"   # staged proposal; set VERIFY_TREE=HEAD for a committed-tree audit

# production internal/pkg must never reverse-import service / repository → expect 0
git grep -l 'agentre/internal/\(service\|repository\)' "$VERIFY_TREE" -- internal/pkg \
  | grep -v '_test\.go$' | wc -l

# a service must not hand-assemble queries; only two shapes are legitimate:
#   db.Ctx(ctx).Transaction(...)                       — a transaction spanning repo calls
#   db.WithContextDB(context.Background(), db.Ctx(ctx)) — carrying the handle onto a detached ctx
# anything else is a service bypassing its own repo → currently 0
git grep -n 'db\.Ctx(ctx)' "$VERIFY_TREE" -- 'internal/service/*' | grep -v 'Transaction\|WithContextDB' | wc -l

# the frontend/backend boundary is Wails-only: no HTTP-style app API  → expect 0
git grep -n 'http.HandleFunc\|gin\.' "$VERIFY_TREE" -- 'internal/app/*' | wc -l
```

**One sanctioned exception, and it is not a violation:** `internal/app/app.go` imports `agent_repo` in order to *wire* dependencies (`subagent_svc.Default().RegisterDeps(agent_repo.Agent(), …)`). `internal/app` is this project's **composition root** — assembling concrete implementations there is exactly what makes DIP and mock-injection possible. What the rule forbids is the binding layer **querying** through a repo or `db.Ctx` to serve a request; wiring at startup is not that.

## Extension recipes

Adding something of a kind that already exists? Follow the existing one rather than inventing a shape — and the fastest way to learn a recipe is to find the most recent addition of that kind and read its commit.

**A new business domain** — the full vertical, in dependency order:

1. `internal/model/entity/<domain>_entity/` — the rich entity: GORM tags, `Check(ctx)`, state predicates, field (de)serialization.
2. `migrations/YYYYMMDDNNNN_<domain>.go` — native SQL DDL, appended to the **end** of `migrationList()`.
3. `internal/repository/<domain>_repo/` — `type XxxRepo interface` + `func Xxx() XxxRepo` + `RegisterXxx(impl)`, all queries through `db.Ctx(ctx)`. Add the `//go:generate mockgen` line.
4. `internal/service/<domain>_svc/` — interface + singleton accessor + private implementation, depending only on the repo **interface**.
5. `internal/app/<domain>.go` — **one file per domain**, methods only parse → `svc.Xxx().Method(ctx, …)` → return.
6. `make generate` to refresh the Wails bindings, then the frontend consumes `frontend/wailsjs/`.

Tests come first at each layer, per [testing.md](testing.md) — repo through sqlmock, service through a mockgen mock, and no unit test for the binding.

**A new agent backend** (claude-code / codex / pi / builtin style) — entity, migration, runtime, translator, capability matrix, daemon import, frontend gating. That recipe has its own document: [agent-backend.md](agent-backend.md).

**A new cross-cutting concern** — a new single-responsibility package under `internal/pkg/<concern>`, self-contained, importing no service or repository. If it needs one, it is not cross-cutting and belongs in a domain.

**A new externally reusable CLI wrapper** — `pkg/<name>/`, maintained independently of the app's layering (this is where `claudecode` / `codex` / `piagent` live).

## Storage and paths

All desktop persistence is centralized in **AppDataDir**, which is `<platform config root>/<channel data dir name>`:

| Platform | AppDataDir (stable channel)                             |
| ------- | ------------------------------------------------------- |
| macOS   | `~/Library/Application Support/agentre/`                |
| Windows | `%LOCALAPPDATA%\agentre\`                               |
| Linux   | `~/.config/agentre/`                                    |

The channel is a build-time identity, not a run mode. `internal/pkg/paths` reads it from the linker flag `-X github.com/agentre-hub/agentre/internal/pkg/paths.buildChannel=<stable|beta|nightly|dev>`; a build without the flag is **Dev**, so a bare `wails dev` or `go run` lands in `agentre-dev/`, and only an explicit `stable` build touches `agentre/`. `make dev|build|run|install` (and `make agrctl`) take `CHANNEL=stable|beta|nightly|dev`, default `dev`, inject the flag into the app and its bundled `agrctl`, and fail before building on any other value. Beta and Nightly use `agentre-beta/` and `agentre-nightly/`. Any other flag value makes `paths.AppDataDir` fail with the bad value and the allowed values, so `bootstrap.Init` refuses to start instead of reading some channel's data. `AGENTRE_DATA_DIR` has highest precedence and only replaces the data directory; it changes no other part of the channel identity.

`paths.Channel.Identity()` is the single table of per-channel names — display name (window title, bundle / product name), macOS bundle id, data dir name, keychain service, release asset prefix (empty for Dev, which is never published) and Linux command — so the four channels can be installed and run side by side. Build tooling never repeats that table: `scripts/channel-identity.sh <channel> get|wails-json|macos-bundle`, shared by `make build` and CI, reads it through `go run ./internal/desktop/channelidentity`, sets `wails.json` `info.productName` for the duration of a build (the Windows NSIS product name, install dir and uninstall key) and renames/re-identifies/re-signs the macOS bundle to `<display name>.app`. On Windows every channel's executable is `Agentre.exe`, so `internal/desktop` sets the WebView2 user data path to `<config root>/<data dir name>/WebView2` from the identity (not from `AGENTRE_DATA_DIR`). `wails dev` on macOS renders its bundle from `build/darwin/Info.dev.plist` (checked in as `Agentre Dev`, `com.agentrehub.agentre.dev`); `make dev` rewrites that file's bundle name and id to the `CHANNEL` identity (`channel-identity.sh <channel> dev-plist`) for the session and restores it on exit, because the bundle id also keys the macOS WKWebView storage. `paths.IsDevMode()` (the `devserver` variable Wails dev injects) only drives Wails dev mechanics — skipping the single-instance lock and the dev asset-proxy retry — and decides neither the data dir nor the window title.

```text
<AppDataDir>/
  agentre.db          ← SQLite business database (gorm + gormigrate)
  agentre.db-wal      ← WAL journal, created next to the database (see Database and migrations)
  agentre.db-shm      ← WAL shared-memory index, same
  logs/
    agentre.log       ← full log (info+, dropped to debug+ when Debug Logging is enabled)
    error.log         ← error+ only
  agrctl-credentials.json ← agrctl's account login (mode 0600, atomic writes; internal/pkg/agrctlcred)
```

- **Business data** → SQLite, via `internal/repository/*_repo`.
- **Secrets** → the OS keychain through `internal/pkg/keychain`; secret values are not modeled as Wails DTO or general `env_json` fields. LLM provider API keys sit in the slot `keychain.LLMProviderAPIKeyAccount(providerKey)` and are read and written only by `llm_provider_repo`; there is no `llm_providers.api_key` column at all (the API key exists only in memory and in the keychain), and saving a provider fails rather than falling back to plaintext when the keychain is unavailable. Engine-profile credentials use the `internal/pkg/backendcred` slots: an OpenClaw Gateway token under `backendcred.OpenClawTokenAccount(<profile sync_id>)`, a Hermes refresh token under `backendcred.HermesAccount(<normalized serve URL>)`, plus the per-device OpenClaw identity seed; OpenClaw stores only non-sensitive Gateway configuration in SQLite. On `agentred` the `backendcred` slots live in `state.json` instead, and account provider keys are never written to disk (see the leases in [Remote execution](#remote-execution-remote-chat)).
- **No agent subprocess receives a real provider key.** CLI backends, Pi included, get the session gateway token and gateway URL (Pi's provider config refers only to `AGENTRE_GATEWAY_TOKEN`); `internal/pkg/httpgateway` swaps the real key in when it forwards.
- **cago runtime config** → in-memory source (`configs.WithSource(...)`), **not persisted to `config.json`**.
- **Frontend experience preferences (theme, window size, etc.)** → browser localStorage. Existing keys include `agentre.theme`, `agentre.windowSize`, `agentre.lastPath`.
- **agentred** uses a separate directory `agentred`, which can be overridden with `AGENTRED_DATA_DIR`.

Environment variables:

- `AGENTRE_ENV` — `dev` / `test` / `pre` / `prod`, defaults to `dev`.
- `AGENTRE_TOKEN` / `AGENTRE_SERVER_URL` — read by `agrctl` only: a personal token that selects the account executor, and the account server it (and `agrctl login` without `--server`) uses.

Debug logging no longer goes through an environment variable: it is controlled by the "Settings → Version & Updates → Debug Logging" toggle, persisted as `logger.debug_enabled` in the `app_settings` table; toggling it hot-reloads the logger (takes effect immediately, no restart needed), and on startup it is restored from the persisted value.

## Database and migrations

- Driver: pure-Go SQLite (`github.com/glebarez/sqlite`, no CGO required), registered to cago's `db` component via the anonymous import `_ "github.com/cago-frame/cago/database/db/sqlite"`.
- Initialization is handled uniformly by `internal/bootstrap.Init`: register the `db.Database()` component → convert the database to WAL journal mode once (`convertToWAL`) → call `migrations.RunMigrations(db.Default())`. At runtime, get the database via `db.Ctx(ctx)`, and use `db.WithContextDB(ctx, tx)` for transactions spanning functions.
- Connection settings live in `bootstrap.sqliteDSN`: `_txlock=immediate` (every transaction opens with `BEGIN IMMEDIATE`, so a write-lock conflict goes through the busy handler instead of failing instantly the way a deferred transaction's write upgrade does) and `_pragma=synchronous(NORMAL)`. Do not add `busy_timeout` — the driver hardcodes `5000` on every connection already.
- **Journal mode is WAL**, converted once at startup outside the DSN (a `_pragma` runs on *every* connection, and a first conversion that loses the race would then break connection setup itself). The conversion is persistent, so it is a no-op afterwards; when it fails it only logs a warning and startup continues on the current mode, retrying next launch. WAL puts `agentre.db-wal` / `agentre.db-shm` next to the database — the operational consequences of that are in [debugging.md](./debugging.md#common-mistakes).

Adding a migration:

1. Create `YYYYMMDDNNNN_xxx.go` under `migrations/`, exporting `migrationYYYYMMDDNNNN() *gormigrate.Migration`.
2. Append it to the **end** of `migrationList()` in `migrations/migrations.go`. **Do not modify existing migrations**; add a patch migration when a fix is needed.
3. Prefer raw SQL for DDL (`tx.Exec(…)`), and do not rely on the implicit behavior of `AutoMigrate`.
4. `RunMigrations` runs the whole chain (every migration plus its `migrations` ledger row) in **one transaction** (`gormigrate` `UseTransaction`), so a failed startup leaves the schema, the data and the ledger untouched. SQLite DDL is transactional; do not wrap a migration in its own transaction on top of that.

The **first-release baseline** is the one-time exception to “append only”: the pre-release chain of 36 migrations was merged into seven dated `2026120101xx` files, one per domain — engine (providers, models, engine profiles), organization (departments, members, memories), devices (paired agentreds, device preferences, CLI path overrides, port forwards), projects and board, sessions (sessions, messages, blocks, frame numbers, pending deletes, dispatch records, issue links, work directories), account and sync, and app (settings, hooks). They carry **new ids** on purpose: a database created before the first release has none of them in its ledger, so the very first statement (`CREATE TABLE llm_providers`) fails and startup stops without touching the old tables, rows or ledger. The baseline has no `IF NOT EXISTS`, no `AutoMigrate`, no `ALTER` chain and no backfill: it creates the final schema and the fresh-install rows (CEO assistant, five built-in labels, the two proxy settings, the `server_state` row) directly. From the first release on, migrations are append-only again.

`agentred`'s own store (`internal/daemon/migrations`, opened and migrated by `daemon.New`) got the same one-time merge: its pre-release chain of six migrations became **two** dated files — `202612010101` sessions and transcript (`daemon_sessions`, `chat_messages`, `chat_message_blocks`, `chat_frame_seqs`) and `202612010102` port forwards (`port_forwards`). The same rules hold: new ids, so the very first statement (`CREATE TABLE daemon_sessions`) fails on a pre-release database and leaves its tables, rows and ledger unchanged; no `IF NOT EXISTS`, no `ALTER` chain, no backfill; and `RunMigrations` still runs the whole chain and its `migrations` rows in one transaction. The three transcript tables and `port_forwards` are copied column for column from the desktop's baseline and kept in step by `internal/daemon/migrations/transcript_parity_test.go` and `port_forward_parity_test.go`.

## Device fingerprints: one concept, four roles, one name per role

A device fingerprint is a machine's stable identity — a `sha256:<hex>` string derived from the daemon's instance UUID (`internal/daemon/identity.DaemonFingerprint`). Every fingerprint column in every table of this workspace draws from that one value space: they are compared byte for byte against each other and against `devices.fingerprint` on the server, which is why the server pins them all to `utf8mb4_0900_bin` (byte-exact **and** NO PAD).

One value space, but four genuinely different **roles**. Mixing two of them is a real bug, not a style issue — both sides are `string`, so neither the compiler nor the database will stop you:

| Role | Question it answers | Canonical column name |
| --- | --- | --- |
| **Carrier** | Which machine does this thing run on / belong to? | `device_fingerprint` |
| **Initiator** | Which end handed this work over? | `peer_fingerprint` |
| **Last writer** | Which machine made the most recent change? | `origin_fingerprint` |
| **Authorizing client** | Which machine is asking to be authorized? | `client_fingerprint` |

The carrier / initiator distinction is the one that bites. They are different columns on the same table in `agent_session_saves`: a conversation dispatched from the web console is *initiated* by the browser's relay identity and *carried* by an `agentred` box, and the browser is not in the account's device list at all.

**Rule for new tables and new columns: use only the four names above.** Do not introduce another word for a role that already has one.

Existing columns keep their names — several roles picked up extra aliases before the vocabulary was settled, and renaming them would reach across a published wire format for no behavioural gain. The aliases you will meet, all of which mean *carrier* except the last: `agentred_fingerprint`, `daemon_fingerprint`, `machine_fingerprint` (a read-only projection on the server's session index), and `sync_origin_fingerprint` (*last writer*, the desktop-side counterpart of the server's `origin_fingerprint`). Treat every one of them as frozen: read them, do not copy them into anything new.

When one of these values crosses a repository boundary, name the role in the local declaration rather than trusting the column name that arrives with it — the same value is called `device_fingerprint` in the desktop's `project_locations`, `agentred_fingerprint` in the server's `sync_objects`, and `sync_origin_fingerprint` again on the way back down.

## Generated / self-managed files

| Path                                | Producer                                 | Regenerate                  |
| ----------------------------------- | ---------------------------------------- | --------------------------- |
| `frontend/wailsjs/**`               | Wails (from `App` bindings + Go structs) | `make generate`             |
| `build/windows/installer/wails_tools.nsh` | Wails Windows installer tooling | Windows `wails build -nsis` |
| `frontend/packages/agentre-ui/src/engine/dispatch-vocabulary.gen.ts` | `pkg/syncwire/dispatch/vocabulary_test.go` | `(cd pkg/syncwire && DISPATCH_TS_WRITE=1 go test ./dispatch -run TestWriteDispatchVocabularyTS)` |
| `internal/**/mock_*/`, `internal/**/mocks/`, co-located `mock_*_test.go` | `mockgen` | `make mock` |
| `frontend/dist/`                    | Vite (embedded via `//go:embed`)         | `wails build`               |
| `<AppDataDir>/agentre.db`           | gorm + gormigrate                        | migrations run on startup   |
| `<AppDataDir>/logs/*.log`           | cago logger                              | rolled at runtime           |

Lockfiles —— never hand-edit; use `go mod tidy` / `pnpm add|remove|install`. `frontend/wailsjs/` is gitignored.
