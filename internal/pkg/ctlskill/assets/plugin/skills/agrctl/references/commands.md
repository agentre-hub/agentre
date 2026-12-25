# agrctl — command reference

Every command below is invoked by absolute path:

```
{{AGRCTL_PATH}} <verb> [<resource>] [flags]
```

`{{AGRCTL_PATH}} help <resource>` is the authoritative list of a resource's flags; this page
only fixes the output and error contract.

## Exit codes

| Code | Meaning |
| --- | --- |
| `0` | the command succeeded |
| `1` | it failed: not found, rejected by the desktop, the account or the user's approval, approval timed out, the session is running, a turn failed, the login expired, or the desktop or the account could not be reached |
| `2` | usage error — unknown command or flag, missing required flag or argument, a `--config` key the engine type does not accept, an ambiguous name, a session reference that is not a full session UUID, a value the target engine does not support, or sending to your own session |
| `3` | a human is needed: a bare secret flag was given without a terminal (`NEEDS TTY:`) |
| `4` | the session waits for input; stdout holds the pending items as JSON |
| `5` | `--timeout` passed while waiting; the session is still running |

Errors go to stderr as `Error: <message>`; messages from the desktop (validation, "still in
use", …) are shown verbatim. Exit code `3` prints `NEEDS TTY: <explanation>` instead.

## Resources and references

| Resource | Located by | `list` filters |
| --- | --- | --- |
| `agent` | id or name (unique) | `--department <d>` |
| `department` / `dept` | id, name, or `parent/child` path | — |
| `project` / `proj` | id, name, or `parent/child` path | `--parent <p>` |
| `provider` | id or name (unique) | — |
| `model` | id or `<provider>/<model id>` (split at the first `/`) | `--provider <p>` |
| `engine` | id or name (unique) | `--type <type>` |
| `memory` | its id: `m58` or `58` | `--layer <layer>`, `--query <text>` |
| `automation` | id or name (unique) | — |

Not found:

```
Error: agent "nobody" not found
```

Ambiguous (exit `2`):

```
Error: project "docs" is ambiguous — 2 matches:
  ID   PATH
  8    agentre/docs
  15   agentre-hub/docs
Use an ID or a parent/child path, e.g. agrctl get project agentre/docs
```

## `list`

```
{{AGRCTL_PATH}} list agents --department 研发部
ID   NAME        DEPARTMENT   ENGINE         PINNED
3    architect   研发部        claude-local   yes
12   reviewer    研发部        claude-local   -
```

Empty cells print `-`. `-o json` prints a JSON array of the objects `get` prints, except that a model's `key` is
shown by `get` only.

## `get`

```
{{AGRCTL_PATH}} get provider openrouter
{
  "id": 4,
  "name": "openrouter",
  "type": "openai-chat",
  "baseUrl": "<url>",
  "enabled": true,
  "apiKeySet": true,
  "defaultModel": "openai/gpt-5.1",
  "models": [ { "modelId": "openai/gpt-5.1", "contextWindow": 400000, "enabled": true } ],
  "references": { "engineProfiles": 2 }
}
```

Field names match the create/update flags. References to other resources are printed as
paths you can pass straight back to a flag; `references.engineProfiles` counts the engine
profiles that use the provider. API keys are never printed — `apiKeySet` says whether one is
set; `list providers` shows the same state in its last column: `set` or `-`.
`get agent` prints `engine` (the engine profile the agent runs with) and `engineFollows`
(`true` when the agent has none of its own and follows its department or the account default).
After them come `model` and `reasoningEffort`, each `{ "value": …, "source": … }`: `value` is
what actually runs (`<provider>/<model id>`, marked `(provider default)` when it is the
provider's default; for an engine on the CLI's own login the model given to the CLI, or the
model the CLI's default resolves to, marked `(CLI default)` — looked up on this machine's CLI,
or with an account on the first device that can run the agent — and
`CLI default (model not resolved: <reason>)` when it cannot be looked up; an effort level or
`default`) and `source` is `member` (the agent's own
override), `engine` (follows the engine profile) or `not-applicable` (the agent keeps an
override that does not fit its current engine, so the engine's value runs) or
`member (target unavailable)` (the fixed model the override points at was disabled or deleted,
so the engine's model runs — `value` is the model running now). Both are absent
when the agent has no engine profile or its engine is `openclaw`, `hermes` or `acp`; on
`antigravity` `reasoningEffort` is absent unless the agent still stores an effort override,
which shows as `not-applicable` with the effort that actually runs (`default` when none). `list agents` does not show them.

## `create`, `update`, `delete`

```
{{AGRCTL_PATH}} create department --name 研发部 --parent 总部 --lead architect
department 研发部 created (id 5)

{{AGRCTL_PATH}} update agent reviewer --department 质量部
waiting for approval in session #231 …
agent reviewer updated

{{AGRCTL_PATH}} update agent reviewer --model openai/gpt-5.1-mini --effort high
waiting for approval in session #231 …
agent reviewer updated

{{AGRCTL_PATH}} update agent coder --cli-model sonnet
waiting for approval in session #231 …
agent coder updated

{{AGRCTL_PATH}} update agent reviewer --model follow --effort follow
waiting for approval in session #231 …
agent reviewer updated

{{AGRCTL_PATH}} create model --provider openrouter --model-id qwen/qwen3-coder
model openrouter/qwen/qwen3-coder created (id 31)

{{AGRCTL_PATH}} update model openrouter/qwen/qwen3-coder --text-only
waiting for approval in session #231 …
model openrouter/qwen/qwen3-coder updated

{{AGRCTL_PATH}} delete department 临时小组 --cascade
department 临时小组 deleted
```

- `update` sends only the flags given; everything else stays as it is.
- `create provider` always creates it disabled: a new provider has no model yet, so
  `--enable` is a usage error (exit `2`). Create a model first, then run
  `update provider <name> --enable`; `--disable` is still accepted on create.
- An API key cannot be emptied: `--api-key=""` is a usage error (exit `2`). Omit the flag to
  keep the current key.
- Flags that set the same field cannot be combined (`--enable` with `--disable`,
  `--text-only` with `--image-input`, `--config` with `--config-file`, `--model` with
  `--cli-model`).
- A model accepts images unless it is marked `--text-only`; `--image-input` says it does and is
  what a new model gets when neither flag is given (`create` never looks the model up in the
  built-in catalog for this). `get model` always prints `imageInput`: `false` for a model that
  is text only.
- `update agent --model` / `--cli-model` / `--effort` (update only) follow the agent's engine
  profile, and break these rules with a usage error (exit `2`): `--model` takes a model of the
  provider the engine is bound to (its model id or numeric id) or `provider-default`, so it is
  refused for an engine on the CLI's own login; `--cli-model` takes any model name the CLI
  accepts or `cli-default`, so it is refused for an engine bound to a provider; neither works
  for an `openclaw`, `hermes` or `acp` engine, and `--effort` not for `antigravity` either.
  `follow` always works and clears the override.
- `--config '<JSON>'` must be a JSON object whose keys are all listed by
  `help engine <type>`; `update` replaces only the keys it contains.
- `delete department` moves sub-departments and agents up to the parent unless `--cascade`;
  `delete provider` / `delete model` need `--force` while an engine profile still uses them.
  Other refusals (a project with sub-projects or active sessions, the system agent) come
  back from the desktop verbatim.

From an Agentre session every write first prints `waiting for approval in session #<id> …`
on stderr and blocks until the user answers the approval card in that session. Outside any
session, a program without a terminal — or one run by an agent CLI (Claude Code, Codex, Gemini
CLI, opencode, …), even inside a terminal — prints `waiting for approval in the Agentre desktop …`
instead and blocks until the user answers the desktop's approval dialog. A rejection:

```
Error: rejected in session #231
```

## Memory

Inside an Agentre session reads see this session's memories only and writes never wait for
approval. Outside a session the usual approval rules apply (a person at a terminal writes
directly, any other caller waits for the desktop), every layer is visible, and `create` needs a
named layer: `--layer global`, `--department <d>`, `--agent <a>` or `--project <p>`.

```
{{AGRCTL_PATH}} list memory --query lint
ID    LAYER            SUMMARY                          DETAIL   CARRIED   UPDATED
m58   agent reviewer   Run lint before committing       yes      yes       2026-11-02
m61   agent reviewer   Prod database is older than dev  -        no        2026-11-04

{{AGRCTL_PATH}} create memory --summary "Release builds pull from the internal registry" --layer project
memory m83 created (project harbor)

{{AGRCTL_PATH}} create memory --summary "Run lint before committing"
memory m58 already exists (agent reviewer)

{{AGRCTL_PATH}} update memory m58 --detail "CI only runs tests"
memory m58 updated (agent reviewer)
over budget: agent reviewer is 120 characters over its memory budget; merge or shorten the memories there

{{AGRCTL_PATH}} delete memory m58
memory m58 archived (agent reviewer)
```

- The first result line is always `memory m<id> <created|already exists|updated|archived> (<layer>)`,
  where `<layer>` is `global`, `department <path>`, `agent <name>` or `project <path>`.
  The `over budget:` line follows only when the write leaves that layer over its budget.
- `CARRIED no` means the memory did not fit its layer's budget and was not carried into this
  session; `get` still shows it in full.
- `get memory <id>` prints `id`, `layer`, `summary`, `detail`, `pinned`, `carried`, `updated`.
- A layer that is not yours, a memory this session cannot see (`memory "m500" not found`) and
  `--layer department` for an agent in no department are refused with the desktop's message.

## Automations

An automation calls an agent in a new session on a schedule, from a webhook, or when it is run
by hand. Only its execution device runs it — this desktop unless `--exec-device` says otherwise.
The agent is called only when the data-source script reports new items, so a poll costs nothing
when nothing changed.

```
{{AGRCTL_PATH}} list automations
ID   NAME       ENABLED   TRIGGER                AGENT      DEVICE      LAST RUN
5    每早审查   yes       0 9 * * 1-5 + webhook  reviewer   build-box   completed
6    盯 PR      no        manual                 architect  this device  -

{{AGRCTL_PATH}} get automation 每早审查
{
  "id": 5,
  "name": "每早审查",
  "enabled": true,
  "trigger": "0 9 * * 1-5 + webhook",
  "agent": "reviewer",
  "executionDevice": "build-box",
  "scheduleEnabled": true,
  "cron": "0 9 * * 1-5",
  "timezone": "Asia/Shanghai",
  "webhookEnabled": true,
  "sourceEnabled": true,
  "interpreter": "bash",
  "script": "echo hi",
  "env": [{ "key": "API_KEY", "value": "********", "secret": true }],
  "project": "agentre",
  "engine": "claude-main",
  "device": "build-box",
  "model": "openrouter/openai/gpt-5.1",
  "permissionMode": "plan",
  "prompt": "审一遍待我审查的 PR",
  "lastRunStatus": "completed",
  "recentRuns": [
    { "status": "completed", "trigger": "schedule", "firedAt": 1764900000000, "items": 2, "reason": "2 new items" }
  ]
}

{{AGRCTL_PATH}} create automation --name 每早审查 --agent reviewer --cron '0 9 * * 1-5' --prompt '审一遍待我审查的 PR'
automation 每早审查 created (id 5)

{{AGRCTL_PATH}} update automation 每早审查 --script-file ./scan.sh --interpreter python --env BRANCH=main
automation 每早审查 updated

{{AGRCTL_PATH}} run automation 每早审查
run 12 started
{{AGRCTL_PATH}} run automation 每早审查
queued: session 9f1c… is still running
{{AGRCTL_PATH}} run automation 盯 PR
sent to build-box (offline, will run when it comes online within 24h)
```

- The list columns are `ID`, `NAME`, `ENABLED`, `TRIGGER`, `AGENT`, `DEVICE`, `LAST RUN`.
  `TRIGGER` is the cron expression and/or `webhook`, or `manual` when neither is on;
  `DEVICE` is the execution device (`this device` when it is the machine you are on).
- `list -o json` carries no script, prompt or environment values; `get` prints the whole
  definition. A secret environment variable always reads back as the placeholder `********`
  and is shown as `***` in approval cards. `get` also prints the last 5 runs, which carry the
  reason but never the prompt.
- Every field of the editor is a flag: `--name`, `--enable` / `--disable`, `--exec-device`,
  `--cron` / `--no-schedule`, `--timezone`, `--script-file` (`-` = stdin) / `--no-source`,
  `--interpreter`, `--interpreter-path`, `--env KEY=VALUE`, `--secret-env KEY`, `--unset-env KEY`,
  `--project`, `--agent`, `--engine`, `--device`, `--model`, `--permission-mode`,
  `--prompt` / `--prompt-file` (`-` = stdin). `--agent` and a prompt are required on create;
  a new automation is enabled unless `--disable` is given. `--cron` turns the schedule on,
  `--script-file` turns the data source on, `--no-schedule` / `--no-source` turn them off.
- `--env`, `--secret-env` and `--unset-env` edit one list: on update the keys you do not
  mention keep their values (a secret keeps its stored value through the placeholder).
- A prompt may use the variables `items`, `itemCount` and `date`, written in double braces:
  they are substituted on every run, and `items` holds what the data-source script or the
  webhook delivered this time.
- `--exec-device` / `--device` take `local` (this desktop), a full fingerprint, or a device
  name. The executor resolves a name against the devices it can see (this desktop, the account's
  desktops, paired agentreds); an unknown or ambiguous name is a usage error (exit `2`) that
  lists them with their fingerprints.
- `--interpreter` takes `bash`, `sh`, `node`, `python`, `pwsh`, `powershell` or `cmd`.
  `--script-file` defaults it to `bash` (the editor's default); without that, an enabled data
  source is rejected because it has no interpreter.
- Without `--timezone` a new schedule is read in this computer's IANA time zone, or in
  `Asia/Shanghai` when the machine has none.
- `--model follow` (or an empty value) clears the model and its provider, so the engine
  profile decides again.
- The webhook switch and its address are managed in the automation editor (the desktop or the
  web console), never here: writing `webhookEnabled` fails with a message saying so.
- `delete automation <name>` removes it for good: it stops firing, its webhook address stops
  working, and the sessions it started stay as ordinary sessions.
- `run automation <name|id>` runs it now. On its execution device the run starts straight away
  and prints what this run did — `run <id> started`, `queued: …` (the previous session is still
  running; triggers arriving meanwhile merge into it), `merged into the queued run <id>`, or
  `no new items — the agent was not called`. From another device the trigger goes to the server
  inbox and it prints `sent to <device>` (`sent to <device> (offline, will run when it comes
  online within 24h)` when that device is offline). Exit `0` for started, queued, merged, sent
  and no new items; exit `1` when the script failed, dispatch failed, the run was skipped, or
  the executor refused. `-o json` prints `{automationId, outcome, runId, status, reason,
  deviceName, deviceOnline}`.
- `run automation <name|id> --dry-run` runs only the data-source script on the execution device:
  it prints the exit code, the new items and the rendered prompt, writes no state,
  de-duplication or run record and starts no agent. It is a usage error (exit `2`) anywhere
  else — the account executor only queues runs, so run it on that device (in an Agentre
  session there, or with `--desktop` there).
- Running is approved like a write: a person at a terminal runs it directly, an agent inside an
  Agentre session waits for approval in that session, and a program without a terminal waits for
  approval in the desktop. The card names the automation, its agent, the execution device (and
  that the run is sent there when it is another machine) and, for a dry run, the script — all
  resolved by the executor, not taken from the command line you passed. A secret environment
  variable stays on the execution device; the approval card shows `***` for it.

## Secrets

A bare `--api-key` is read from the terminal without echo. With no terminal it exits `3`:

```
{{AGRCTL_PATH}} update provider openrouter --api-key
NEEDS TTY: --api-key reads the value from an interactive terminal.
Ask the user to run this command in their own terminal.
```

Relay that to the user as a command for their own terminal; never ask for the secret in
chat. `--api-key=<value>` also works, but the value stays in shell history.

`--secret-env <KEY>` works the same way for an automation's environment: only the variable name
is on the command line, the value is typed in the terminal. There is no `--secret-env KEY=VALUE`
form — the value of a secret never goes on a command line.

## `send`

```
{{AGRCTL_PATH}} send --agent <name> [--agent-id <id>] [--device <device>] [--engine <ref>] [--project <ref>] [--title <title>] [--isolated]
                    [--model <provider>/<model> | --cli-model <model>] [--effort <level>]
                    [--permission-mode <mode>] [--image <file>]... [--wait [--timeout <duration>]] [-o json] <task text...>
{{AGRCTL_PATH}} send --session <id> [--steer] [--image <file>]... [--wait [--timeout <duration>]] [-o json] <text...>
```

The task text is everything after the flags; quote it so the shell keeps it as one argument
when it contains spaces.

- Fire and forget (preferred for anything long):

  ```
  {{AGRCTL_PATH}} send --agent reviewer --project 3 "review the diff on branch feat/x"
  ```

  Stdout is the session id — a full UUID such as `0193b6f0-7c5e-7d2a-9f4b-3c1d2e5f6a7b`;
  stderr carries `dispatched to reviewer — this desktop` (or the device that runs it).

- Wait for the answer (only for a short question):

  ```
  {{AGRCTL_PATH}} send --agent reviewer --wait "which files did you touch last?"
  ```

  Stdout is that agent's final text once the session is idle; the exit codes are those of
  `wait` below.

- One-shot session that stays out of the sidebar:

  ```
  {{AGRCTL_PATH}} send --agent-id 12 --isolated "summarize the release notes"
  ```

  Against the account (after `agrctl login`, outside an Agentre session) `send`, `wait` and
  `stop` reach the device running the session directly; a session is saved to the account
  (the console and the desktop list it) unless `--isolated`, which keeps it out of the account.
  A device on another release fails naming the older end to upgrade — `device <name> needs to be
  upgraded …` or `this agrctl needs to be upgraded to reach device <name> …` (exit `1`).

- Continue a session, or interject into its running turn:

  ```
  {{AGRCTL_PATH}} send --session 0193b6f0-7c5e-7d2a-9f4b-3c1d2e5f6a7b "now add the tests"
  Error: session is running; use --steer to interject, or agrctl wait first
  {{AGRCTL_PATH}} send --session 0193b6f0-7c5e-7d2a-9f4b-3c1d2e5f6a7b --steer "also cover the empty case"
  ```

- Pick where and with what a new session runs (default: the agent's own engine profile, on the
  device the dispatch rule picks):

  ```
  {{AGRCTL_PATH}} send --agent reviewer --device build-box "run the slow suite"
  {{AGRCTL_PATH}} send --agent reviewer --device nowhere "…"
  Error: --device "nowhere" is not a device agent reviewer can be dispatched to (one of: this desktop, build-box)
  {{AGRCTL_PATH}} send --agent reviewer --engine codex-main "second opinion on the diff"
  ```

  `--device` takes a device name or fingerprint (`local` is this desktop); a name shared by more
  than one device is a usage error (exit `2`) that lists the devices and their full fingerprints —
  use a fingerprint. `--engine` runs this one session with another engine profile (name or id from
  `list engines`). A device the agent cannot be dispatched to, or an unknown engine profile, is a
  usage error (exit `2`); a device the rule rejects — offline, the runtime missing or too old, no
  path for the project — fails with its reason (exit `1`).

- Change a setting for this session (from the next turn on):

  ```
  {{AGRCTL_PATH}} send --agent reviewer --effort turbo "…"
  Error: --effort "turbo" is not supported by the target backend (one of: low, medium, high, xhigh, max)
  ```

- `-o json` prints one object: `{"session": "<id>", "status": "running|idle|failed|waiting", "text": …, "error": …, "pending": …}`.

Reminders: `--wait` blocks until the session settles, dispatching to the agent this session is
running as deadlocks both sides, and `send --session` to your own session is refused (exit `2`).
Foreground shell tools time out (Claude Code's foreground Bash stops after 10 minutes), so for a
long turn dispatch without `--wait` and run `wait <session>` as a background shell command.

In an Agentre session the shell command that runs `send` shows in this session's transcript as a
subagent card for the new session; only the first `send` in one shell command gets a card, so put
one send per shell command. A `--session` continuation gets no card.

## `wait`

```
{{AGRCTL_PATH}} wait <session> [--timeout <duration>] [-o json]
```

| Session state | stdout | exit |
| --- | --- | --- |
| idle | final text of the last turn | `0` |
| the last turn failed | — (stderr: its error) | `1` |
| waiting for input | the pending items as JSON | `4` |
| `--timeout` passed | — (stderr: `still running …`) | `5` |

A dropped connection to the executor is retried and the wait continues. No timeout by default.

## `tail`

```
{{AGRCTL_PATH}} tail <session> [--from <cursor>] [--until-idle]
{"cursor":"v1:12","type":"tool_call","kind":"tool_use_start","data":{…}}
{"cursor":"v1:12","type":"text","kind":"text_delta","preview":true,"data":{"kind":"text_delta","text":"Done"}}
{"cursor":"v1:14","type":"turn_done","kind":"runtime.runResultDone","data":{…}}
{"cursor":"v1:14","type":"status","status":"idle"}
```

One JSON object per line. `type` is one of `turn_started`, `text`, `thinking`, `tool_call`,
`tool_result`, `user_message`, `pending`, `pending_resolved`, `turn_done`, `status`, `event`
(anything else); `data` is the event as the executor saw it. `preview: true` lines are live
increments — the settled content follows as a line without it. Treat `cursor` as opaque:
`--from <cursor>` replays what came after it, then follows live. An expired cursor fails
(exit `1`): read the history with `agrctl messages`. `--until-idle` exits `0` when the session
goes idle and `4` when it waits for input; without it, `tail` follows until Ctrl-C.

## `stop`

```
{{AGRCTL_PATH}} stop <session>
stopped — 1 message(s) were not delivered; they stay in the session's undelivered list
```

Stopping drops nothing: queued messages not yet delivered stay in the session's undelivered
list (未发送), where the user restores or discards them. The count (`droppedSteers` with
`-o json`) is how many were not delivered; do not send them again yourself.

A session that is not running prints `session is not running` (exit `0`). Stopping is refused
from inside an Agentre session.

## `list sessions`, `get session`

```
{{AGRCTL_PATH}} list sessions [--agent <name|id>] [--project <ref>] [--device <device>]
                     [--status running|idle|waiting|failed] [--limit <n>] [-o json]
{{AGRCTL_PATH}} get session <session>
```

`list sessions` shows this desktop's sessions (including the ones it runs on remote devices),
most recently active first; the first column is the full session id. `--device local` means this
desktop; a name shared by more than one device is a usage error (exit `2`) that lists the devices
and their full fingerprints — use a fingerprint. `--limit` defaults to 50. `--mine` is refused on
the desktop (exit `2`). `-o json` prints `[{id, title, agent, device, status, lastActivityAt}]`.

`get session` prints one JSON object: `id`, `title`, `agent`, `project`, `device`, `backend`,
`model`, `status`, `initiator` (who started the session) with `initiatorKind` (`desktop`,
`console`, `cli`, ...), `createdAt`, `lastActivityAt`, `usage {input, output}`, `pending` (how many items
await an answer) and `lastText` (the last turn's final text, shortened). A field that cannot be
determined is omitted, not guessed. On the desktop, a session that has not run yet shows the device its
first turn would run on; when that cannot be decided, `device` is `not decided yet` and `deviceError` says
why. No `--device` value selects such a session in `list sessions`. On the desktop `initiator` is `desktop` (it does not record
which agrctl started a session). Against the account it is `this agrctl (<device>)` for
your own sessions, another device's name, or `console`; when the initiator cannot be named `initiator` is
left out, and `initiatorKind` too unless its kind is known.

Against the account (after `agrctl login`) the same commands work on the account's sessions:
`list sessions` merges the sessions saved to the account (console and CLI started) with the ones
running on online devices; a saved session on an offline device keeps its last known status and
is marked (`deviceOffline: true`, `(offline)` in the table), and unsaved sessions of an offline
device are absent. `--mine` keeps only the sessions this caller started. `messages` falls back to
the account's mirror when the device is offline (`device … is offline` when nothing was mirrored),
and `tail` needs the device online.

## `messages`

```
{{AGRCTL_PATH}} messages <session> [--last <n>] [--before <cursor>] [--full] [-o json]
```

Prints the last 20 turns by default, oldest first: user messages and the assistant's text
(`user: …` / `assistant: …`). `--full` adds tool calls and results (thinking is never shown).
When earlier messages exist, stderr prints the next command: `messages <session> --before <cursor>`.
`-o json` prints `{session, messages: [{role, at, text, blocks}], hasMore, before}`.

## `pending`, `answer`

```
{{AGRCTL_PATH}} pending [<session>] [-o json]
{{AGRCTL_PATH}} answer <session> <id> --option 2
{{AGRCTL_PATH}} answer <session> <id> --text "use sqlite"
{{AGRCTL_PATH}} answer <session> <id> --allow
{{AGRCTL_PATH}} answer <session> <id> --deny --message "not in this repo"
```

`pending` lists what a session waits for: `kind` `question` (an AskUserQuestion card, with its
options), `tool_permission` (a tool, plan or execution approval) or `approval` (the card a session's
agent raised by writing with agrctl, with `title` and `summary`). Without a session it covers every
waiting session. `-o json` prints `{items: [{id, session, kind, tool, input, questions, title, summary}]}`.

`answer` takes the item `id`. A question takes `--option` (its text or its 1-based number; repeat for
multi-select) or `--text`; a tool permission takes `--allow` or `--deny [--message <reason>]`, an
approval card `--allow` or `--deny`.
The wrong kind of answer for an item is a usage error (exit `2`). An item already answered
elsewhere, or timed out, fails with "the pending item no longer exists" (exit `1`). A card that
asks several questions at once is answered in the desktop app. `answer` is refused from inside an
Agentre session (exit `1`).

## `test provider`, `discover models`, `import models`

```
{{AGRCTL_PATH}} test provider <provider> [--model <model id>] [--device <device>]
{{AGRCTL_PATH}} discover models <provider> [--device <device>] [-o json]
{{AGRCTL_PATH}} import models <provider> (--all | <model id>...) [--device <device>]
```

`test provider` sends one real request with the saved configuration and prints success, or the
upstream error summary (exit `1`; never the API key). `discover models` lists the models the
upstream offers and marks the ones already imported (`-o json`: `modelId`, `name`, `imported`).
`import models` creates the missing ones as models of the provider through the same write path
as `create model` (so the same approval rules apply) and skips existing ones, printing both
counts. Against the account these run on `--device` (default: the first online device that
already has the provider); `--device` is not available against the desktop, which runs them
itself. A provider created or changed a moment ago may not have reached the device yet:
`device <name> has not received this provider yet — try again shortly` (exit `1`); wait and retry.

## `list devices`, `get device`, `update device`, `delete device`, `upgrade device`

```
{{AGRCTL_PATH}} list devices [-o json]
{{AGRCTL_PATH}} get device <device>
{{AGRCTL_PATH}} update device <device> --name <name>
{{AGRCTL_PATH}} delete device <device>
{{AGRCTL_PATH}} upgrade device <device>
```

Account only: against the desktop or a session these fail with `device management needs an
account login — run 'agrctl login'` (exit `1`). `list devices` shows name, kind, online state (a
`cli` device shows when it was last used), version and a `*` on the device this `agrctl` is
logged in as. `get device` also prints what the device last reported — `reportedAt`, its
`runtimes` (path, version, native login and `nativeLoginMethod`), `endpoints` (whether it holds
the Hermes / OpenClaw credential of each engine profile) and `projectPaths`. `update`, `delete` and `upgrade`
change the account, so a program using the user's login is refused like any other write;
`delete device` on the current device is the same as `logout`; only an `agentred` device can be
upgraded. Pairing a new `agentred` is done on that machine with `agentred login`.

## `login`, `logout`, `whoami`

```
{{AGRCTL_PATH}} login [--server <url>]
{{AGRCTL_PATH}} logout
{{AGRCTL_PATH}} whoami
```

`login` and `logout` are the user's, run in their own terminal. `login` prints a code to approve
in the browser and makes this machine's `agrctl` a device of the account; it fails (exit `1`)
when denied, expired, unreachable, or already logged in (`already logged in as <account> — run
'agrctl logout' first`). `logout` revokes that device, then deletes the local login; if the
server cannot be reached it still deletes it and says to remove the device from the account's
device list. `whoami` prints the executor the next command reaches (`session`, `desktop` or
`account`) and the login's server, account and device.

With the user's login, a program without a terminal or one run by an agent CLI can read, but
writes and sending, stopping or answering fail (exit `1`) with a message to use a personal
credential instead. `memory` and a project's local `--path` are not available on the account;
`--desktop` reaches the desktop.

## Reviews

```
{{AGRCTL_PATH}} list reviews [--project <p>] [--status <s[,s]>] [-o json]
{{AGRCTL_PATH}} get review <ref> [--unresolved] [-o json]
{{AGRCTL_PATH}} get attachment <id> -o <path|-> [--force]
{{AGRCTL_PATH}} create review [--title <t>] [--note <t|->|--note-file <f>] [--base <b>] [--source <s>] [--project <p>] [--reviewer <agent>]... [--issue <n>] [--no-code] [--attach <file>]... [--checklist <file|->]
{{AGRCTL_PATH}} update review <ref> --ready [--note <t|->|--note-file <f>] [--checklist <file|->] [--attach <file>]... [--remove-attach <name>]...
{{AGRCTL_PATH}} update review <ref> --comment [PATH:START[-END] | ATTACHMENT[:START[-END]] | ATTACHMENT@X,Y | note:START[-END] | item:<id>] [--side base] --body <t|-> [--attach <file>]...
{{AGRCTL_PATH}} update review <ref> --reply <thread> --body <t|-> [--attach <file>]...
{{AGRCTL_PATH}} update review <ref> --submit changes|approve [--body <t|->] [--attach <file>]... [--fixer <agent>]
{{AGRCTL_PATH}} update review <ref> --mark <item>=approved|changes
{{AGRCTL_PATH}} update review <ref> --resolve <thread> | --unresolve <thread>
{{AGRCTL_PATH}} update review <ref> --close | --reopen | --merge [squash|merge]
```

`<ref>` is the local number (`7` or `#7`), full id, or short id. Inside an Agentre session,
project, directory, source branch and origin session are inferred; outside a session `--project`
is required. Exactly one action per `update review` call (conflicting flags exit `2`). `--body`
and `--body-file` are aliases of `--note` and `--note-file`; `-` reads stdin. A line comment
`PATH:START[-END]` targets the code file and falls back to a same-named attachment when the review
has no such code file; a location without a line comments that attachment as a whole (code files
only take lines); `attachment:NAME...` always targets the attachment. Business
refusals exit `1` with the reason on stderr (and conflicting files on merge conflict). Agent
review actions run without an approval prompt, except `--merge` and `--close`.

## `acp` (run as an ACP agent)

`agrctl acp` is not a control command: it makes `agrctl` itself an **ACP v1 agent on stdio**
so an Agentre engine profile of type `acp` can drive it. Each ACP `session/new` creates one Agentre
session; each `session/prompt` is dispatched to the `--agent` target through the same
control channel the other commands use, and the turn's text / thinking / tool events stream
back as ACP `session/update` notifications. Image blocks in prompts are forwarded; audio /
resource blocks are rejected with a readable error. `session/cancel` stops the remote turn
and lets the in-flight prompt return `cancelled`.

```
{{AGRCTL_PATH}} acp --agent <name> [--agent-id <id>] [--project <id>]
```

Exit code `2` covers usage errors (missing target agent, unknown flag, unreadable
connection config). The process keeps serving until the ACP client disconnects.

Configure it in Agentre as an engine profile of type `acp`, `acpCommand = {{AGRCTL_PATH}}` and
`acpArgs = ["acp", "--agent", "<name>"]`. On a remote `agentred` box the spawned `agrctl`
must still be able to reach the desktop's control channel. Do not point such an engine profile
at an agent that itself uses the same engine profile — the dispatches recurse.
