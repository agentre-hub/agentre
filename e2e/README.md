# E2E and local verification

This directory owns two distinct workflows:

1. **Automated E2E** — `make e2e` runs the dedicated, hermetic E2E desktop composition, the committed Playwright desktop specs, the Chromium + WebKit isolation probe of the sandbox frames, and the headless agrctl account-peer smoke.
2. **Local real verification** — `make verify-up` launches the formal desktop main with isolated local state; `drive.mjs` records one action at a time. Evidence and verdict rules are owned by [`docs/verification.md`](../docs/verification.md).

Agentre exposes no HTTP application API. Both workflows use the Wails development bridge so Chromium drives the real React → Wails IPC → Go service/repository → SQLite path.

## Automated E2E

```bash
cd e2e && pnpm run setup   # first use: dependencies + Chromium
make e2e                   # canonical local and CI entry
```

Prerequisites are Go, Node 24+, pnpm, the Wails CLI, Chromium, and the platform GUI libraries Wails needs. The run is serial: one runner starts the desktop suites one after another, each with its own app process, run root and SQLite database.

`run-e2e.mjs` performs the complete lifecycle:

1. Runs only the safe automated Node guards (`run-context`, `app-overlay`, `fake-sync`, `current-contract`, `browser`, `fork-oracle`, `plugin-fixtures`, and `desktop-suites`) before launching any process, plus `guard-suite` itself, which fails if a `lib/*.test.mjs` on disk is not registered in the list below. It does not run the formal verification target guard, because that tool derives installed/development roots.
2. Picks the desktop suites (`lib/desktop-suites.mjs`): `signed-in` holds most specs, `signed-out` holds `surfaces.spec.ts`, because whether the desktop has an account at its first launch decides how it gets the bundled plugins. A spec named on the command line runs only the suite that owns it. Steps 3 to 12 run for each suite, and the first failure stops the run.
3. Creates a random private run root with private data, keychain, browser, log, Playwright, manifest, and token paths, plus local directory fixtures for the fake stdio MCP plugin and program app.
4. Before the first suite of a full run, runs the headless agrctl account-peer smoke (`go test ./e2e/accountpeer`, see below) and the headless isolation probe (`isolation/run-isolation.mjs` on Chromium and WebKit). Neither needs a desktop; `accountpeer` temp files live under `<run root>/account-peer-tmp`.
5. Reserves dynamic loopback ports.
6. For the signed-in suite, starts the loopback fake sync HTTP server and loopback fake remote WebSocket peer. The signed-out suite has neither, and its app process gets a proxy setting that leads nowhere, so nothing it shows can come from the network.
7. Starts Vite and the independent app under `e2e/app/`; before bootstrap, the app validates the manifest/token/path contract and attests that the canonical bootstrap `AppDataDir` equals the manifest data directory.
8. After bootstrap and before E2E composition, the app attests that the runtime's canonical data directory still equals the manifest data directory.
9. Runs Playwright with one worker and the suite's specs (accepts optional Playwright CLI spec filters for local iteration); the desktop smoke uses SQLite `PRAGMA database_list` plus unique UI-written rows to prove the read-only oracle opened the manifest's `agentre.db`.
10. After Playwright succeeds in the signed-in suite, checks only the runner-owned file keychain and requires a regular file containing the generated remote device credential.
11. Stops only processes owned by the run.
12. Deletes successful run state; on failure, copies a sanitized per-run directory to `e2e/artifacts/<run-id>/` and removes browser/keychain/token-bearing files.

### Committed coverage

| Spec | Boundary and outcome |
|---|---|
| `tests/desktop.spec.ts` | Real UI/IPC/service/repository/migration path; unique persisted messages and SQLite `PRAGMA database_list` prove the oracle reads the manifest's `agentre.db`; deterministic streamed reply survives reload; runtime failure reaches an error terminal state; a session-token `agrctl send --wait` issued from an open foreground or `run_in_background` Bash call, or one that reaches the desktop before its foreground call is registered (Codex's order) (fake directive `e2e-agrctl-send:<fg|bg|late>:<agentID>:<label>`; `late` posts first and registers the call only after the child's first step; child steps via `e2e-child-steps:<n>`) upgrades that call in place into one subagent card with live nested steps and the final text, persists as `agrctl_send` (foreground) / `local_bash` (background), and renders the same after reload. A send without `--wait` (`e2e-agrctl-send:async:<agentID>:<label>[:<steps>]`, posts `wait:false` and ends the parent turn with the session id) persists as `agrctl_async`, keeps taking the child's steps after the parent turn ended, settles with the child's final text, survives reload, and stops from the background-tasks popover. The real `agrctl` binary (built into the run's private temp directory) run with `--desktop` against the desktop's control channel: `send --device local --engine <profile> --wait` returns the reply and pins the session to this desktop and that engine profile (`chat_sessions.engine_profile_id` / `exec_device_fingerprint`); an unknown `--device` or `--engine` exits `2` with the choices and starts no session. |
| `tests/sync-client.spec.ts` | Desktop sync client against a loopback protocol recorder; push/pull identity, payload, version/cursor and UI/SQLite convergence; rejection/invalid-response queue retention and visible error state. |
| `accountpeer/` (Go, `go test ./e2e/accountpeer`) | Headless agrctl account peer, no desktop: the test builds `cmd/agrctl` into a run-scoped temp dir and runs it with a scrubbed environment and an isolated `AGENTRE_DATA_DIR`/`HOME` against a loopback fake account server (RFC 8628 Device Flow that approves at once, `/v1/ctl/resources`, dispatch plan, devices, saved sessions), the real `relaypeertest` relay and a scripted fake agentred. Chain: `login` (0600 credentials) → async `send --agent` (stdout is the conversation UUID) → `wait` exits 4 with the pending question → `pending -o json` → `answer --option` → `wait` exits 0 with the final text → `messages` shows the user and final text. `send` and `answer` run on a pseudo-terminal because a logged-in account only writes as a person at a terminal. |
| `tests/remote-peer.spec.ts` | Desktop direct remote transport against a loopback binary Protobuf RPC/WebSocket peer; auth/capability/session/run protocol, streamed persistence, reconnect/disconnect terminal state, protocol-error terminal state, and credential redaction. A new session whose agent may run anywhere is moved from this computer to the paired peer through the new-session device chip; the turn reaches the peer (`runtime.run`) and the session is pinned to its fingerprint. |
| `tests/review.spec.ts` | Review module end-to-end: (1) code branch flow — fake agent runs the real built `agrctl` against the desktop control channel to create a review linked to a task, reviewer adds a line comment and requests changes, message reaches the conversation, agent commits and runs `agrctl update review --ready`, round 2 shows the thread outdated, approve + squash merge updates the base branch without touching the work tree or `HEAD`, moves the linked task to `done`, and delivers the merged message; (2) no-code delivery flow — note, checklist, Markdown and PNG via `agrctl`, line comment on Markdown, pin on PNG, checklist item marked needs-changes blocks approve, request changes reaches conversation, round 2 shows both versions in "Since last round" with outdated pin, approve finishes the task; (3) conversation side window — "Organize into review" reaches the session, and a comment written while the agent is running shows Queued and can be withdrawn; (4) base checked out without `origin` refuses merge with reason and keeps the review approved; (5) diff screenshot comparison (unified/split × light/dark with unresolved line marks). |
| `tests/plugins.spec.ts` | Local-directory stdio MCP plugin written to the run root (read tool, write tool, one required secret): Plugins page add local directory → install confirmation → `Needs config` → fill secret → `Ready` → grant test agent → chat fake directive `e2e-plugin-call:<pluginKey>:<tool>:<jsonArgs>` calls the write tool via the real injected `plugin-<key>` MCP gateway → approval card appears → `Allow once` returns the secret-derived digest without printing the secret; `Reject` returns a refusal to the runtime; secret value appears in no SQLite row and no run log file. |
| `tests/apps.spec.ts` | Local-directory program app written to the run root (Node HTTP server calling `/ctl/v1/send` with its injected `AGENTRE_CTL_ENDPOINT` / `AGENTRE_CTL_TOKEN`): register from Apps page → start → open embedded iframe → app asks to use an agent → agent access dialog appears → choose agent and `Allow` → app displays the fake runtime reply and the started session appears under the app's Settings tab. |
| `tests/surfaces.spec.ts` | A plugin that shows content, on a first launch without account or network: the bundled plugin is installed and enabled, and a reply with its tag (fake directive `e2e-raw:<text>`, which makes the runtime answer with exactly that text) is drawn by the real plugin in its real sandbox frames; dragging a control changes the computed result, and the value is still there after a reload. Its submit button sends the user message without the composer, and the content is frozen, also after a reload. Turning the plugin off on its page shows the original text; turning it on draws the content again. |
| `isolation/sandbox-isolation.spec.ts` | Headless Playwright project (Chromium and WebKit, no desktop) serving the shared `SandboxFrame` holding a hostile page against a loopback probe server: asserts fetch/XHR/WebSocket/beacon/img/script/css blocked with zero probe hits, localStorage/cookies/indexedDB unavailable, parent/top DOM access throws, top navigation and popups blocked, nested iframe blocked, outbound form submission blocked while JS `submit` events fire, unsolicited `ui/message` refused and click-triggered message accepted. With one declared domain, only that domain can be fetched, and the page cannot navigate itself there. |
| `isolation/surface-isolation.spec.ts` | The same project for `SurfaceFrame`, which also allows `blob:` scripts. A hostile interface: only its bundled code runs, also inside a nested document; network, external scripts, workers, storage, parent access, navigation, popups and forms are blocked with zero probe hits; only the declared domain answers. With the `remote-images` action an undeclared site's image shows while its script and style stay blocked. An unsolicited send, one with a forged click and a second send are refused and exactly one message arrives; a browser that cannot report clicks refuses every send. Expanding and collapsing by keyboard keeps the page loaded, returns the focus and follows the height; Tab is never trapped; the host's background shows through in both themes and after a live switch. |

### Diff screenshot baselines

`tests/review.spec.ts` compares the pierre diff renderer (`unified` / `split` × `light` / `dark`, with an unresolved line comment) against per-platform baselines under `e2e/tests/review.spec.ts-snapshots/`.

- **Refresh baselines** (run in the target environment whose OS/fonts match where CI runs — GitHub Actions E2E runs on `ubuntu-22.04` Linux):
  ```bash
  cd e2e && node run-e2e.mjs tests/review.spec.ts --grep "screenshots match" --update-snapshots
  ```
- **Missing platform baseline**: if the current platform (`process.platform`) has no checked-in baseline and `--update-snapshots` is not set, the visual comparison test skips with an explicit message instead of failing against another OS's font rendering.

The account-peer smoke needs no desktop and no Playwright; it is the only coverage of agrctl's account mode in this suite.

No external Server, OAuth, MySQL, Redis, daemon process, LAN discovery, relay, or real agent CLI is configured by this suite. Fakes bind only dynamic loopback ports and receive generated test identities and credentials.

### Isolation contract

The independent E2E app is not the production entrypoint. `e2e/preflight` validates, before bootstrap:

- the manifest and matching one-time token exist;
- the run root, data directory, and keychain directory are private and contained by the run root;
- symlink/path escapes, unsafe permissions, and production/development roots are rejected.

Before bootstrap can initialize logs, SQLite, or the file keychain, the E2E app calls the same `bootstrap.AppDataDir` resolver as normal startup and requires its canonical existing path to equal the validated manifest data directory. Immediately after bootstrap and before composition or Wails, it repeats the attestation against `bootstrap.Runtime.DataDir()`.

The runner strips inherited E2E/data/keychain variables before injecting its own values. `AGENTRE_DATA_DIR`, `AGENTRE_KEYCHAIN_DIR`, browser state, ports, fake identities, logs, traces, screenshots, and SQLite all belong to the random run. Formal `agentre` and `agentred` dependency graphs do not import this composition; `internal/guard/production_dependencies_test.go` enforces that separation and the absence of E2E build-tag seams.

The runner never enumerates, stats, opens, or compares SQLite, WAL, or SHM files outside its random run root, so the suite coexists with a running installed Agentre without touching its storage. Its post-Playwright credential check likewise searches only regular files directly inside the run's file-keychain directory and never queries a system keychain or prints the generated token.

### Artifacts and privacy

Local and CI failures print the preserved directory. CI uploads `e2e/artifacts/*/` plus one Playwright HTML report per suite (`playwright-report/<suite>`) under an artifact name containing the workflow run id and attempt.

Artifacts must never contain developer tokens, system-keychain secrets, real account data, sibling-repository configuration, or complete credential-bearing protocol frames. The runner removes the isolated keychain/browser/manifest-overlay files and redacts generated run secrets from text artifacts before preservation. Protocol fakes redact the remote device token in their recorder.

### Focused checks

```bash
cd e2e && pnpm run test:guards
node --test e2e/lib/run-context.test.mjs
node --test e2e/lib/fake-sync-server.test.mjs
node --test e2e/lib/browser.test.mjs
go test ./e2e/preflight ./e2e/composition ./e2e/fakepeer ./e2e/app ./e2e/accountpeer
cd e2e && pnpm exec tsc --noEmit
```

The canonical automated check remains `make e2e`; passing only a focused fake or runner test does not establish the desktop smoke. `make e2e` intentionally reaches only the automated guard set. That set is `AUTOMATED_GUARD_TESTS` in `lib/guard-suite.mjs`, and `lib/guard-suite.test.mjs` keeps it honest: a guard file that exists on disk but is not listed never runs, so the list and `lib/*.test.mjs` must contain each other. The explicit `cd e2e && pnpm run test:guards` command runs that set plus `lib/target.test.mjs` for the separate formal verification tool; those target guards are not reached by `make e2e`. They are safe to run next to a live verification target: they never wipe it, and `prepareDirs` itself now refuses to wipe a target whose recorded app PID is still alive.

### File map

| Path | Role |
|---|---|
| `app/` | Independent Wails main and app metadata; starts hidden and installs E2E composition only after preflight/bootstrap. |
| `preflight/` | Manifest/token/path/permission safety gate. |
| `composition/` | E2E-only dependency composition: the fake runtime and, for the signed-in suite, run-scoped fake identities. A signed-out run (`AGENTRE_E2E_SIGNED_OUT`) that is given an identity is refused. |
| `fakes/` | Deterministic local runtime and login fixtures used only by the independent composition; this desktop's device facts report the replaced claudecode runtime as installed and logged in, so dispatch does not depend on a `claude` CLI on the host. |
| `accountpeer/` | Headless agrctl account-peer smoke: fake account server + relay + scripted fake agentred and the agrctl process driver. |
| `fakepeer/`, `cmd/fake-peer/` | Loopback remote binary Protobuf RPC/WebSocket peer and executable; it answers `device.facts` with an installed, logged-in claudecode so dispatch treats it as able to run the seeded engine profiles. |
| `lib/desktop-suites.mjs` | Which spec runs in which desktop suite, and which suites a command line selects. |
| `lib/run-context.mjs` | Random run allocation, dynamic ports, process ownership, run-scoped evidence, artifact sanitization. |
| `lib/fake-sync-server.mjs` | Loopback sync protocol fake and recorder; speaks the `pkg/syncwire` contract version (healthz `sync_version`, the 426/30506 gate before reading a gated request body, and a control route to switch the version for tests). It also answers the account's plugin preview, install, enable and file calls from sources a test registers through `plugin-sources`. |
| `lib/app-overlay.mjs` | Run-local deterministic directives (`e2e-runtime-fail:`, `e2e-exec-agrctl:`, `e2e-hold:`) for the E2E runtime source. |
| `lib/plugin-fixtures.mjs` | Writes run-scoped local-directory stdio MCP plugin and program app fixtures. |
| `isolation/` | Standalone Chromium + WebKit Playwright project serving the shared `SandboxFrame` and `SurfaceFrame` to probe iframe/CSP/storage/gesture isolation without booting desktop. |
| `playwright.config.ts` | Single serial Playwright configuration; runs the specs of the suite the runner names. |
| `run-e2e.mjs` | Single automated orchestrator. |
| `fixtures/` | Read-only SQLite oracle and fake-sync controls. |
| `tests/` | The seven committed desktop E2E specs. |

## Local real verification

Local verification intentionally does **not** reuse the independent E2E app or its manifest. It launches the formal desktop main and preserves formal product window/runtime behavior.

```bash
make verify-up
export AGENTRE_VERIFY_SCENARIO=<scenario>
node e2e/drive.mjs snapshot
node e2e/drive.mjs click "testid=nav-settings"
node e2e/drive.mjs shot 01-settings
node e2e/drive.mjs sql "select status, count(*) from chat_sessions group by status"
node e2e/drive.mjs logs 40
make verify-down                    # retain isolated state (the next verify-up wipes it unless VERIFY_FLAGS=--keep)
make verify-down VERIFY_FLAGS=--wipe
```

`make verify-up VERIFY_FLAGS=--headed` makes the attached Chromium visible; by default Chromium is headless. Both modes use the established 1440×900 driven viewport so screenshots stay legible and comparable. The formal native window follows normal product behavior and is not hidden by the launcher or driver.

`lib/target.mjs` derives one checkout-scoped data directory, file-keychain directory, browser directory, session file, bridge port, and CDP port. It rejects the installed app root, the development root, arbitrary directories, non-loopback origins, and the ordinary development bridge. A second worktree derives a different target. The launcher never adopts an unrecorded process holding its port: it drives only its own recorded session, and reclaims the port only when every holder is provably this checkout's orphan — this checkout's path on the command line and a working directory inside the checkout — which is the state a killed `wails dev` leaves behind, because the app binary it launched keeps the port while its parent is gone. Anything it cannot prove is refused without a signal being sent, so `make verify-up` no longer needs a `verify-down` inserted between a crash and the restart being verified. Leftover `vite` dev servers are reaped one process at a time under the same ownership check instead of by pattern, so a `vitest` running in this checkout — `vite` is a substring of `vitest` — is never killed along with them.

`verify-up` puts `e2e/shims/` first on the app's `PATH`: its `open` / `xdg-open` log a web link to `webserver.log` instead of opening the developer's own browser, and pass anything else to the system command (Windows is not covered). Approve a desktop login from the server's seeded session, without a browser: `pnpm drive approve <code>` in `agentre-server/e2e`. For an `agentred` started by hand, run `PATH="$PWD/e2e/shims:$PATH" agentred login --server <url>`.

Real Server, daemon, or agent CLI behavior requires the verifier to configure and authorize that real dependency. If it is unavailable, the check fails or remains `not observed`; verification never substitutes an automated fake. Stop retains the isolated database/logs for investigation — the next `verify-up` clears them again unless started with `VERIFY_FLAGS=--keep` — while wipe deletes only directories first validated as this checkout's target.

`drive.mjs` attaches through the recorded CDP session, allows only same-target navigation, restricts the SQLite oracle to `SELECT`/`WITH`/`PRAGMA`/`EXPLAIN`, and writes the action ledger and screenshots under gitignored `e2e/scratch/<scenario>/`. See [`docs/verification.md`](../docs/verification.md) for when this route is warranted, report creation, evidence, authorization, redaction, and honest verdicts.
