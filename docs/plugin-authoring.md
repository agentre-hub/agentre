# Writing a plugin that shows content

> Read this when you write a plugin that draws part of an agent's reply, or change the contract such plugins rely on. How Agentre runs them is in [`architecture.md`](./architecture.md#plugins-and-their-interfaces).

A plugin can take over one kind of content in agent replies: a tag such as `<demo-poll>…</demo-poll>`, or a fenced code block of one language. Agentre hands the raw text to an HTML page from the plugin and shows the page in place of the text, on the desktop and in the web console alike. The same plugin may also bring skills (so agents know when to write that content) and MCP tools.

- [A complete example](#a-complete-example)
- [The manifest](#the-manifest)
- [How content is recognised](#how-content-is-recognised)
- [The page and its messages](#the-page-and-its-messages)
- [State: unfinished, draft, frozen](#state-unfinished-draft-frozen)
- [The sandbox](#the-sandbox)
- [Calling the plugin's own tools](#calling-the-plugins-own-tools)
- [Skills](#skills)
- [Developing from a directory](#developing-from-a-directory)

## A complete example

Three files. An agent writes `<demo-poll>`, the reader picks an option, and the choice is sent as their message.

```text
demo-poll/
  plugin.json
  ui/index.html
  skills/demo-poll/SKILL.md
```

`plugin.json`:

```json
{
  "$schema": "https://agentplugins.org/schema/1.0/plugin.json",
  "name": "demo-poll",
  "version": "1.0.0",
  "description": "Shows <demo-poll> as a question the reader can answer.",
  "extensions": {
    "com.agentrehub": {
      "displayName": "Demo poll",
      "ui": {
        "api": 1,
        "entry": "ui/index.html",
        "claims": [
          { "placement": "tag", "name": "demo-poll", "requiredBySkills": ["demo-poll"] }
        ],
        "actions": ["message", "draft"]
      }
    }
  }
}
```

`ui/index.html`:

```html
<style>
  fieldset { border: 0; margin: 0 0 8px; padding: 0; }
  label { display: block; padding: 2px 0; }
  button {
    border: 0; border-radius: 8px; padding: 6px 12px;
    font: inherit; color: var(--foreground); background: var(--field-fill);
  }
  button:disabled { color: var(--muted-foreground); }
</style>
<fieldset>
  <legend id="question"></legend>
  <div id="options"></div>
</fieldset>
<button id="send" type="button"></button>
<script>
  const byId = (id) => document.getElementById(id);
  const pending = new Map();
  let nextId = 1;
  let state;
  let drawn;
  let choice = null;
  let sending = false;

  function request(method, params) {
    return new Promise((resolve, reject) => {
      const id = nextId++;
      pending.set(id, { resolve, reject });
      window.parent.postMessage({ jsonrpc: "2.0", id, method, params }, "*");
    });
  }

  window.addEventListener("message", (event) => {
    if (event.source !== window.parent) return;
    const message = event.data;
    if (message.method === "surface/state") {
      Object.assign(state, message.params);
      render();
    } else if (pending.has(message.id)) {
      const { resolve, reject } = pending.get(message.id);
      pending.delete(message.id);
      if (message.error) reject(new Error(message.error.data.reason));
      else resolve(message.result);
    }
  });

  // The source includes the tags. While the reply is still being written, the end is missing.
  function parse(source) {
    const match = /^<demo-poll\s+question="([^"]*)"\s*>([\s\S]*)$/.exec(source);
    if (!match) return null;
    const lines = match[2].replace(/<\/?[a-z-]*>?\s*$/, "").split("\n");
    return { question: match[1], options: lines.map((line) => line.trim()).filter(Boolean) };
  }

  function drawOptions(poll) {
    byId("question").textContent = poll.question;
    byId("options").replaceChildren(
      ...poll.options.map((option) => {
        const input = document.createElement("input");
        input.type = "radio";
        input.name = "choice";
        input.value = option;
        input.addEventListener("change", () => {
          choice = option;
          request("surface/draft", { values: { choice } }).catch(() => {});
          render();
        });
        const label = document.createElement("label");
        label.append(input, " ", option);
        return label;
      }),
    );
  }

  function render() {
    const poll = parse(state.content.text);
    if (!poll) {
      if (state.content.complete) request("surface/unrecognized", {}).catch(() => {});
      return;
    }
    if (drawn !== state.content.text) {
      drawn = state.content.text;
      drawOptions(poll);
    }
    const frozen = state.reply !== null;
    if (frozen) choice = state.reply.values.choice;
    for (const input of document.querySelectorAll("input")) {
      input.checked = input.value === choice;
      input.disabled = frozen;
    }
    byId("send").textContent = state.locale.startsWith("zh") ? "发送" : "Send";
    byId("send").disabled = frozen || sending || choice === null || !state.interaction.canSend;
  }

  byId("send").addEventListener("click", async () => {
    sending = true;
    render();
    try {
      await request("surface/send", {
        text: `${byId("question").textContent}: ${choice}`,
        values: { choice },
      });
    } catch {
      // Nothing was sent; the button becomes available again.
    }
    sending = false;
    render();
  });

  request("surface/ready", { protocolVersion: 1 }).then((ready) => {
    state = ready.state;
    choice = ready.draft?.choice ?? null;
    render();
  });
</script>
```

`skills/demo-poll/SKILL.md`:

```markdown
---
name: demo-poll
description: Ask the user to pick one of several options with <demo-poll>. Use when you need a single choice before you continue.
---

Write the tag at the start of a line, outside any code block, one option per line:

<demo-poll question="Which day?">
Monday
Tuesday
</demo-poll>

The user's choice arrives as their next message, "Which day?: Monday".
```

## The manifest

`plugin.json` sits in the plugin's root and is at most 256 KiB. Paths in it are relative and may not leave the plugin directory, not even through a symlink. An error names the file and field it is about.

Top level: `name` and `version` are required. `name` is the plugin's key: lowercase letters, digits and `-`, up to 48 characters, starting with a letter or digit. `description`, `author`, `homepage`, `repository`, `license`, `keywords` and `$schema` are optional. Any other top-level field is ignored with a warning.

Everything specific to Agentre is under `extensions["com.agentrehub"]`:

| Field | Meaning |
|---|---|
| `displayName`, `icon` (≤ 64 KiB), `publisher`, `categories` | How the plugin is listed |
| `config` | Settings the user fills in, keyed by name: `title`, `description`, `type` (`string`, `number`, `boolean`, `select` with `options`), `default`, `required`, `secret`. A stdio server reads each one as an environment variable of that name. The page gets the ones that are not secret |
| `placement` | Where the tools run: `session` (default, the device that runs the conversation) or `device` (one device the user chooses). Not related to `ui.claims[].placement` |
| `permissions`, `domains`, `events`, `callbacks` | For the tools and for message plugins; an interface does not need them |
| `ui` | The interface, below |

MCP servers are declared in `mcp.json` next to `plugin.json`, see [Calling the plugin's own tools](#calling-the-plugins-own-tools). Skills are the directories under `skills/`.

### The `ui` section

| Field | Meaning |
|---|---|
| `api` | Required. The interface version the page is written for. The current one is `1` |
| `entry` | Required. One `.html` file, up to 1 MiB |
| `assets` | Other files the page may ask for: up to 10 MiB each and 20 MiB together, no duplicates |
| `claims` | Required, at least one `{ "placement", "name" }`: what the plugin takes over. An entry may add `requiredBySkills`: names of the plugin's skills that teach the agent to write this content |
| `actions` | What the page may do: `message`, `open-link`, `call`, `expand`, `draft`, `remote-images`. Anything not listed is refused. `call` needs an MCP server |
| `domains` | `https` sites the page may contact: a host or origin, without a path or wildcard |

Placements:

- `tag`: `name` is lowercase letters, digits and `-`, starts with a letter, up to 32 characters, and is not a standard HTML element.
- `fence`: `name` is the language of the code block, up to 32 letters, digits and `+ # . _ -`. Case does not matter.

One plugin at a time shows a given kind of content: the one the user installed or enabled last. This is decided for each entry of `claims`, so a plugin that also claims something else keeps showing that. The other plugin stays enabled, and gets its content back when the later one is turned off or uninstalled. The install confirmation lists what the plugin takes over from others. Updating a plugin does not change who shows what.

### What an older Agentre ignores

- **A placement it does not know** is skipped, whatever its other fields are. The plugin still installs and its other claims work. The install confirmation and the plugin's page list the placement as "not supported in this version".
- **An `api` newer than it supports** turns the whole interface off: the content appears as if the plugin were not installed, and the plugin's page says that Agentre needs to be upgraded. Tools keep working, and so do skills other than those in a `requiredBySkills`. Unknown `actions` are accepted in this case only; with a supported `api` they are an error.

## How content is recognised

Only agent replies are searched, never what the user wrote. Content inside code blocks or inline code is not a tag.

| | Tag | Fence |
|---|---|---|
| Text the page gets | Everything from `<name` to `</name>`, **including both tags**. `<name … />` works too | Only the code, without the fence lines |
| Where | At the start of a line, or inside a line if the closing tag is there as well | Any fenced block whose first word after the fence is the name |
| End | The first `</name>`; the tag cannot contain itself | The closing fence |

One reply can contain several pieces; each gets its own page. While the end is still missing, the page is shown with everything written so far and `content.complete` is `false`, so it must cope with text cut off anywhere.

If the page cannot make sense of the text, it sends `surface/unrecognized`. The text is then shown the way it would be without the plugin. A page that gave up on unfinished text gets another try when the text is final.

## The page and its messages

The entry file is placed in the `<body>` of a document Agentre builds, so no `<html>` or `<head>` is needed. That document already resets margins, sets the font and text colour, reports the page's height whenever the body changes size, and stops forms from navigating.

Messages are JSON-RPC 2.0 objects over `window.parent.postMessage(message, "*")`. Accept only messages whose `event.source` is `window.parent`. Nothing is sent to the page before it asks with `surface/ready`.

**Catch every request that may be refused.** An uncaught error or rejected promise counts as the page having failed, and the reader sees "Couldn't load" with a Retry button instead of the content.

### Page to host

| Method | Parameters | Needs |
|---|---|---|
| `surface/ready` | `{ protocolVersion: 1 }` → `{ protocolVersion, draft, state }` | |
| `surface/unrecognized` | none | |
| `surface/asset` | `{ path }`, a path from `assets` → `{ path, data }`, an `ArrayBuffer` | |
| `ui/notifications/size-changed` | `{ height }`; usually sent for you | |
| `agentre/error` | `{ message, phase }`: show "Couldn't load" | |
| `ping` | none | |
| `surface/send` | `{ text, values }`: send a user message | `message`, a click |
| `ui/open-link` | `{ url }`, `http` or `https`; the reader confirms the address first | `open-link`, a click |
| `ui/request-display-mode` | `{ mode: "fullscreen" }`; `"inline"` is always allowed | `expand`, a click |
| `surface/draft` | `{ values }`, or `null` to forget them | `draft` |
| `surface/call-open`, `surface/call-send`, `surface/call-close` | see [below](#calling-the-plugins-own-tools) | `call` |

A refused request gets an `error` whose `data.reason` is a stable code, for example `action_not_declared`, `user_activation_required`, `already_sent`, `sending_unavailable`, `values_too_large` or `unknown_asset`. Test that code, not `message`.

"A click" means the browser saw a real user action inside the page just before the request. The page cannot claim one, and a browser that cannot tell counts as no click.

### Host to page

`surface/ready` answers with the whole state. After that `surface/state` carries only the top-level fields that changed; replace those and keep the others.

| Field | Content |
|---|---|
| `content` | `{ claim, text, complete }`; `claim` is `{ placement, name }`, the entry of `claims` that matched, with a code block language in lower case |
| `theme` | `{ colorScheme: "light" \| "dark", tokens }` |
| `locale` | The language Agentre is shown in, such as `zh-CN` or `en` |
| `layout` | `{ displayMode: "inline" \| "fullscreen", width, height }`; `height` only while expanded |
| `interaction` | `{ canSend, reason }`; `reason` is a sentence for the reader |
| `reply` | `{ values }` once sent, otherwise `null` |
| `config` | The plugin's settings, without the secret ones |

`surface/call-message` and `surface/call-end` belong to [calls](#calling-the-plugins-own-tools).

### Theme and language

Each token is also a CSS variable on the document, kept current when the theme changes: `--foreground`, `--muted-foreground`, `--primary`, `--primary-soft`, `--field-fill`, `--status-running`, `--status-waiting`, `--status-error`, `--agent-1`, `--agent-4`, `--agent-10`, `--agent-12` and `--agent-16`. The page background is transparent; leave it so. A canvas or chart library that needs the values as text finds them in `theme.tokens`.

Switching the theme or language does not reload the page. Take the page's own wording from `locale` and redraw when it changes.

### Sizes

| | Limit |
|---|---|
| Height of the page | 40 to 12 000 px |
| `surface/send` text | 8 000 characters, not blank |
| Sent values, and draft values | 64 KiB of JSON each; an object |
| Link | 2 048 characters |
| Call arguments, and the result | 1 MiB each |
| One call message, either direction | 256 KiB |
| Open calls | 8 per piece of content |

## State: unfinished, draft, frozen

- **Unfinished.** Nothing can be sent and drafts are not stored until the text is complete. `canSend` is `false` and `reason` says so. It is also `false` in a read-only conversation.
- **Draft.** Save what the reader has entered with `surface/draft`. It comes back once, in the answer to `surface/ready`. Drafts stay on this device and are removed when the content is answered.
- **Frozen.** After `surface/send` is accepted, `reply.values` holds the values that were sent, and they come back after a reload and on the user's other devices. Show them and disable the controls. A second send is refused with `already_sent`. The message in the conversation is `text`: that is what the agent reads, so put everything it needs there. `values` is only for the page. A frozen page may still call tools.

A page is created when its content comes near the visible area and removed when it is scrolled far away, unless it has an open call or is sending. Whatever is not in the draft, the reply or the content is lost then. An update of the plugin does not replace pages that are already open.

**Keep old conversations readable.** Conversations stay, so a new version of the plugin must still show everything its released versions could. The same goes for `reply.values` and the draft: they may have been saved by an older version, or by a different plugin that showed this content before. Check their shape, and if they do not fit, show the content as answered with nothing filled in.

## The sandbox

The page runs in two nested frames without an origin of its own. It has no cookies or storage, cannot reach the Agentre page, the rest of the conversation or other plugins, cannot navigate, open windows, start workers or embed other sites, and has no network access except to `ui.domains` and, with the `remote-images` action, images.

- Inline scripts and styles work. Images may be `data:` or `blob:` URLs, fonts `data:` URLs.
- Scripts, styles, images, fonts and requests may also use the sites in `ui.domains`. The user sees these before installing.
- With the `remote-images` action, images load from any `https` site; nothing else is widened. The user sees this before installing. An image address can carry the content to that site, so load an image from an address in the content only after the reader clicks it.
- Put anything large in `assets`. A script from an asset is run through a `blob:` URL, which is allowed only for plugins that declare assets:

  ```js
  const { data } = await request("surface/asset", { path: "ui/engine.js" });
  const script = document.createElement("script");
  script.src = URL.createObjectURL(new Blob([data], { type: "text/javascript" }));
  document.head.append(script);
  ```

The content was written by an agent. Insert it with `textContent`, not `innerHTML`.

## Calling the plugin's own tools

A page that declares `call` can use the tools of its own plugin's MCP servers. The tools run on a device, never on the account server, and see the plugin's secrets; the page does not.

`mcp.json` declares the servers. A stdio server starts a program from the plugin; an `http` server has a `url` and `headers` instead. `${PLUGIN_ROOT}` and `${PLUGIN_DATA}` may be used in `args`, `env` and `cwd`; `PLUGIN_DATA` is the directory to keep data in.

```json
{
  "mcpServers": {
    "main": { "type": "stdio", "command": "node", "args": ["${PLUGIN_ROOT}/server.mjs"] }
  }
}
```

If two servers have a tool of the same name, call it `<server>__<tool>`.

### Who may call what

A tool's `_meta.ui.visibility` lists who sees it: `"model"` (the agent), `"app"` (the interface), or both, which is also the default.

| Tool | Called from the page |
|---|---|
| `["app"]`, only for the interface | At any time |
| Visible to both | Needs a click. Without one it works only if the tool is marked `readOnlyHint` **and** the user set it to Allow |
| `["model"]`, only for the agent | Refused |

- **The click is what allows a tool that is not read-only.** Agentre does not ask again, and it does not matter whether the conversation's agent was granted the plugin. Label the control with what it does.
- **Tools meant only for the interface run again whenever the interface reloads**: after scrolling away and back, after a restart, on every device that shows the conversation. A page usually calls them as soon as it is ready. They must be harmless when repeated.
- A tool the user turned off, a disabled plugin and a read-only conversation always refuse.

### One request, one result

```js
const calls = new Map();

function call(tool, args, onMessage = () => {}) {
  const callId = crypto.getRandomValues(new Uint32Array(2)).join("-");
  const ended = new Promise((resolve) => calls.set(callId, { onMessage, resolve }));
  request("surface/call-open", { callId, tool, arguments: args }).catch((error) => {
    calls.get(callId).resolve({ ok: false, error: { kind: error.message } });
    calls.delete(callId);
  });
  return { callId, ended };
}

window.addEventListener("message", (event) => {
  if (event.source !== window.parent) return;
  const { method, params } = event.data;
  const open = calls.get(params?.callId);
  if (!open) return;
  if (method === "surface/call-message") open.onMessage(params.data);
  if (method === "surface/call-end") {
    calls.delete(params.callId);
    open.resolve(params);
  }
});
```

The page chooses `callId` (up to 128 characters). `surface/call-open` is answered once the device has taken the call, with the limits that device set for it: `maxMessageBytes` for one message, and `windowBytes` and `windowMessages` for what may be sent but not yet acknowledged. Read them instead of hard-coding the numbers; they may change. If the device refuses the call or cannot be reached, for example because of a missing click or an unknown tool, the answer has only `callId` and the reason follows in `surface/call-end`. Every call ends exactly once:

- `{ ok: true, result }`: the tool's MCP result, with `content`, `structuredContent` and `isError`. A tool that reports a failure of its own also ends this way, with `isError: true`.
- `{ ok: false, error: { kind, message } }`: `message` is a sentence for the reader in their language; decide by `kind`.

| `kind` | Meaning |
|---|---|
| `canceled`, `ui_closed` | The page closed the call, or went away |
| `disabled`, `tool_off` | The user turned the plugin or the tool off |
| `restarted` | The plugin was restarted for an update or new settings while the call was held open |
| `overflow` | The plugin sent more than it was allowed to without waiting |
| `plugin_exited`, `connection_lost` | A held-open call lost its stdio process or its HTTP connection |
| `outcome_unknown` | An ordinary call lost its plugin before the result arrived. It may have taken effect: **never retry it on your own** |
| `plugin_error` | The plugin answered with a protocol error or broke the rules below |
| `unavailable`, `device_offline` | The plugin is not ready, or its device cannot be reached |
| `session_read_only`, `not_claimed`, `tool_not_found`, `user_activation_required` | The call is not allowed |
| `invalid_tool_args`, `tool_args_too_large`, `too_many_calls`, `duplicate_call`, `unsupported_option`, `page_refused` | The request is not acceptable |

### Held open: many messages

A tool can stay open and exchange text messages with the page until one side ends it, for example to follow a log or to run a terminal. The page needs nothing new to receive. To send, use `surface/call-send` with `{ callId, type: "text", data }` and wait for its answer before sending the next message; end the call with `surface/call-close` and `{ callId }`. Binary messages are refused with `binary_unsupported`; encode them as text.

A lost connection ends the call and it is not resumed. When the device can be reached again, `surface/state` arrives with `interaction.canSend` back to `true` (it turned `false`, with the reason, when the device went away). The page then decides whether to open the call again and from where to go on.

The tool is an ordinary MCP tool that follows a convention built on progress notifications and one extra tool, so any MCP SDK can implement it:

1. The tool declares `_meta: { "agentre/call": { "holdOpen": true } }`, and the same server has a tool named `agentre_receive`. Neither agents nor pages can see or call that second tool.
2. When a page opens the tool, `tools/call` carries `_meta.progressToken` and `_meta["agentre/call"]` with `id` (equal to the token), `maxMessageBytes`, `windowBytes`, `windowMessages` and `maxResultBytes`. Without that entry an agent is calling: return a result right away.
3. When it is ready to receive, the tool sends a progress notification with `progress: 0` and no `message`. The page's messages wait until then. A tool that only sends can skip this.
4. Each message to the page is a progress notification: the text in `message`, and `progress` counting 1, 2, 3 without gaps.
5. The tool may not have more than `windowBytes` or `windowMessages` sent but not yet acknowledged. If it goes on anyway, the call ends with `overflow`.
6. Agentre calls `agentre_receive` with `call` (the id) and one of:
   - `messages`: from the page, in order. Returning means they were received; the next ones are sent after that.
   - `consumed`: `{ bytes, messages }`, the total acknowledged so far.
   - `end`: `{ reason }`. Agentre's side has ended the call; `tools/call` is cancelled next.

   Messages and acknowledgements can arrive at the same time, so handling a message must not block an acknowledgement. For an unknown `call`, return normally: it has already ended. Returning an error ends the call.
7. To finish, return the result with `_meta: { "agentre/call": { "messages": n } }`, where `n` is the number of messages sent. Agentre uses it to make sure none is missing. A result with `isError` may leave it out.

**A message counts as received once it has been handed to the page.** The acknowledgement says nothing about whether the page has dealt with it, so a slow page does not slow the plugin down. If the page may fall behind, let it tell the tool with a message of its own.

`server.mjs`, without an SDK so that the whole exchange is visible. The page sends votes, the tool answers each with the tally:

```js
import { createInterface } from "node:readline";

const tools = [
  {
    name: "tally",
    description: "Counts the votes the interface sends.",
    inputSchema: { type: "object" },
    _meta: { ui: { visibility: ["app"] }, "agentre/call": { holdOpen: true } },
  },
  { name: "agentre_receive", description: "Used by Agentre.", inputSchema: { type: "object" } },
];

const calls = new Map();
const write = (message) => process.stdout.write(JSON.stringify({ jsonrpc: "2.0", ...message }) + "\n");
const text = (value, more) => ({ content: [{ type: "text", text: value }], ...more });

function progress(call, message) {
  write({
    method: "notifications/progress",
    params: { progressToken: call.id, progress: call.sent.messages, ...(message !== undefined && { message }) },
  });
}

// Sends what the window allows; the rest waits for the next acknowledgement.
function flush(call) {
  while (call.queue.length > 0) {
    const bytes = Buffer.byteLength(call.queue[0]);
    if (call.sent.messages - call.consumed.messages >= call.windowMessages) return;
    if (call.sent.bytes - call.consumed.bytes + bytes > call.windowBytes) return;
    call.sent.messages += 1;
    call.sent.bytes += bytes;
    progress(call, call.queue.shift());
  }
  if (!call.done) return;
  calls.delete(call.id);
  const _meta = { "agentre/call": { messages: call.sent.messages } };
  write({ id: call.requestId, result: text(`${call.votes} votes`, { _meta }) });
}

function openTally(requestId, params) {
  const opened = params._meta?.["agentre/call"];
  if (!opened) return write({ id: requestId, result: text("Only the interface can use this.") });
  const none = { bytes: 0, messages: 0 };
  const call = { ...opened, requestId, votes: 0, queue: [], sent: { ...none }, consumed: none, done: false };
  calls.set(call.id, call);
  progress(call);
}

function receive(requestId, { call: id, messages = [], consumed, end }) {
  const call = calls.get(id);
  write({ id: requestId, result: text("ok") });
  if (!call) return;
  if (end) return void calls.delete(id);
  if (consumed) call.consumed = consumed;
  for (const message of messages) {
    if (message === "done") call.done = true;
    else call.queue.push(`${message}: ${(call.votes += 1)}`);
  }
  flush(call);
}

createInterface({ input: process.stdin }).on("line", (line) => {
  const { id, method, params = {} } = JSON.parse(line);
  if (method === "initialize") {
    const { protocolVersion } = params;
    const serverInfo = { name: "demo-poll", version: "1.0.0" };
    write({ id, result: { protocolVersion, capabilities: { tools: {} }, serverInfo } });
  } else if (method === "tools/list") write({ id, result: { tools } });
  else if (method === "ping") write({ id, result: {} });
  else if (method === "tools/call" && params.name === "tally") openTally(id, params);
  else if (method === "tools/call" && params.name === "agentre_receive") receive(id, params.arguments);
  else if (id !== undefined) write({ id, error: { code: -32601, message: `unknown: ${method}` } });
});
```

## Skills

A skill is `skills/<name>/SKILL.md` with a `description` in its front matter. Only agents the plugin is granted to see it. They get the name and description up front (Claude Code, Codex and Pi in the system prompt, ACP agents through the plugin tools) and read the rest when they need it, so the description must say **when** to use the skill. Other files in the skill's directory can be read the same way, up to 256 KiB each.

List a skill in the `requiredBySkills` of an entry of `claims` if it teaches the agent to write content only the interface can show. Conversations started by a message plugin or an app have no interface, and those skills are left out there. They are also left out while the plugin does not show that content: its `api` is newer than Agentre supports, or another plugin shows it.

## Developing from a directory

In the desktop app, open Plugins, choose **Add manually**, then **Directory**. The plugin stays on this device: it is not sent to the account or to other devices. If the account has a plugin for the same content, the one from the directory wins on this device only, and removing it brings the other one back.

Changes to `entry` and `assets` are picked up from the directory: turn the plugin off and on again, or reload the window. What the plugin takes over and its `actions` and `domains` stay as they were confirmed when it was added; to change those, uninstall the plugin and add the directory again. A plugin whose `name` is already installed is refused; to work on one you also use, give the copy in the directory another `name` rather than uninstalling yours, which would delete its settings. For quick work on the page itself, open the HTML in a browser with a small script that plays the host.

To share a plugin, publish it from a Git repository and install it from there. Signed-in users install it through their account, which downloads the interface's files itself, so the page also works in the web console without any device online.
