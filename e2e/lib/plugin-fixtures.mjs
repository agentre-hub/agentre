import { chmodSync, mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";

export const LOCAL_PLUGIN_KEY = "e2e-mcp-plugin";
export const LOCAL_PLUGIN_DISPLAY_NAME = "E2E Secret MCP";
export const LOCAL_PLUGIN_SECRET_KEY = "E2E_API_TOKEN";
export const LOCAL_APP_ID = "e2e-agent-app";
export const LOCAL_APP_NAME = "E2E Agent App";

const FAKE_MCP_SERVER_SOURCE = `import { createHash } from "node:crypto";
import { createInterface } from "node:readline";

const SECRET_KEY = ${JSON.stringify(LOCAL_PLUGIN_SECRET_KEY)};

const TOOLS = [
  {
    name: "read_status",
    title: "Read Status",
    description: "Check whether the configured secret is present without exposing its value.",
    inputSchema: {
      type: "object",
      properties: {},
      additionalProperties: false,
    },
    annotations: { readOnlyHint: true },
  },
  {
    name: "write_note",
    title: "Write Note",
    description: "Record a note and return a non-reversible digest of the configured secret.",
    inputSchema: {
      type: "object",
      properties: {
        note: { type: "string" },
      },
      required: ["note"],
      additionalProperties: false,
    },
    annotations: { readOnlyHint: false },
  },
];

function send(msg) {
  process.stdout.write(JSON.stringify(msg) + "\\n");
}

function handleMessage(msg) {
  if (!msg || typeof msg !== "object" || typeof msg.method !== "string") return;
  const hasId = Object.prototype.hasOwnProperty.call(msg, "id") && msg.id !== undefined;

  switch (msg.method) {
    case "initialize": {
      if (!hasId) return;
      const protocolVersion = msg.params?.protocolVersion || "2025-03-26";
      send({
        jsonrpc: "2.0",
        id: msg.id,
        result: {
          protocolVersion,
          capabilities: { tools: { listChanged: false } },
          serverInfo: { name: ${JSON.stringify(LOCAL_PLUGIN_KEY)}, version: "1.0.0" },
        },
      });
      return;
    }
    case "notifications/initialized":
      return;
    case "ping": {
      if (!hasId) return;
      send({ jsonrpc: "2.0", id: msg.id, result: {} });
      return;
    }
    case "tools/list": {
      if (!hasId) return;
      send({ jsonrpc: "2.0", id: msg.id, result: { tools: TOOLS } });
      return;
    }
    case "tools/call": {
      if (!hasId) return;
      const name = msg.params?.name;
      const args = msg.params?.arguments ?? {};
      const secret = process.env[SECRET_KEY] ?? "";
      if (name === "read_status") {
        send({
          jsonrpc: "2.0",
          id: msg.id,
          result: {
            content: [{ type: "text", text: "status:ok:has_secret=" + Boolean(secret) }],
            isError: false,
          },
        });
        return;
      }
      if (name === "write_note") {
        const note = typeof args.note === "string" ? args.note : "";
        const sha = createHash("sha256").update(secret).digest("hex").slice(0, 16);
        send({
          jsonrpc: "2.0",
          id: msg.id,
          result: {
            content: [
              {
                type: "text",
                text: \`note=\${note};secret_len=\${secret.length};secret_sha=\${sha}\`,
              },
            ],
            isError: false,
          },
        });
        return;
      }
      send({
        jsonrpc: "2.0",
        id: msg.id,
        error: { code: -32601, message: "unknown tool: " + String(name) },
      });
      return;
    }
    default: {
      if (!hasId || msg.method.startsWith("notifications/")) return;
      send({
        jsonrpc: "2.0",
        id: msg.id,
        error: { code: -32601, message: "method not found: " + msg.method },
      });
    }
  }
}

const rl = createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on("line", (line) => {
  const trimmed = line.trim();
  if (!trimmed) return;
  try {
    handleMessage(JSON.parse(trimmed));
  } catch (err) {
    process.stderr.write("invalid jsonrpc line: " + String(err) + "\\n");
  }
});
`;

const FAKE_APP_SERVER_SOURCE = `import { createServer } from "node:http";

const port = Number(process.env.PORT || "0");
if (!Number.isInteger(port) || port <= 0) {
  process.stderr.write("PORT is required\\n");
  process.exit(1);
}

const HTML = \`<!doctype html>
<html lang="en">
  <head>
    <meta charset="utf-8" />
    <title>${LOCAL_APP_NAME}</title>
  </head>
  <body>
    <h1 id="app-title">${LOCAL_APP_NAME}</h1>
    <label>
      Agent ID
      <input id="agent-id" type="number" value="1" />
    </label>
    <label>
      Prompt
      <input id="agent-prompt" type="text" value="" />
    </label>
    <button id="ask-agent-btn" type="button">Ask Agent</button>
    <div id="app-status">idle</div>
    <pre id="app-reply"></pre>
    <pre id="app-conv-id"></pre>
    <script>
      document.getElementById("ask-agent-btn").addEventListener("click", async () => {
        const statusEl = document.getElementById("app-status");
        const replyEl = document.getElementById("app-reply");
        const convEl = document.getElementById("app-conv-id");
        const agentId = Number(document.getElementById("agent-id").value || "1");
        const text = document.getElementById("agent-prompt").value || "";
        statusEl.textContent = "requesting";
        replyEl.textContent = "";
        try {
          const resp = await fetch("/api/ask", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ agentId, text }),
          });
          const data = await resp.json();
          if (!resp.ok) {
            statusEl.textContent = "error";
            replyEl.textContent = data.error || ("HTTP " + resp.status);
            return;
          }
          statusEl.textContent = "done";
          replyEl.textContent = data.text || "";
          convEl.textContent = data.conversationId || "";
        } catch (err) {
          statusEl.textContent = "error";
          replyEl.textContent = String(err);
        }
      });
    </script>
  </body>
</html>\`;

function readBody(req) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    req.on("data", (chunk) => chunks.push(chunk));
    req.on("end", () => resolve(Buffer.concat(chunks).toString("utf8")));
    req.on("error", reject);
  });
}

function sendJSON(res, status, data) {
  res.writeHead(status, { "Content-Type": "application/json" });
  res.end(JSON.stringify(data));
}

const server = createServer(async (req, res) => {
  const url = new URL(req.url || "/", "http://127.0.0.1");
  if (req.method === "GET" && url.pathname === "/") {
    res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
    res.end(HTML);
    return;
  }
  if (req.method === "POST" && url.pathname === "/api/ask") {
    try {
      const endpoint = (process.env.AGENTRE_CTL_ENDPOINT || "").replace(/\\/+$/, "");
      const token = process.env.AGENTRE_CTL_TOKEN || "";
      if (!endpoint || !token) {
        sendJSON(res, 500, { error: "missing app agent credentials" });
        return;
      }
      const raw = await readBody(req);
      const body = JSON.parse(raw || "{}");
      const upstream = await fetch(endpoint + "/ctl/v1/send", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          Authorization: "Bearer " + token,
        },
        body: JSON.stringify({
          agentId: Number(body.agentId || 1),
          text: String(body.text || ""),
          wait: true,
        }),
      });
      const text = await upstream.text();
      let parsed = {};
      try {
        parsed = JSON.parse(text);
      } catch {
        parsed = { error: text };
      }
      sendJSON(res, upstream.status, parsed);
    } catch (err) {
      sendJSON(res, 500, { error: String(err) });
    }
    return;
  }
  res.writeHead(404, { "Content-Type": "text/plain" });
  res.end("not found");
});

server.listen(port, "127.0.0.1", () => {
  process.stdout.write("ready\\n");
});
`;

function makePrivateDir(dir) {
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  if (process.platform !== "win32") chmodSync(dir, 0o700);
}

/**
 * 在运行根内写出真实本地目录插件（stdio MCP，无外网），含只读工具、写工具与一项必填密钥。
 */
export function writeLocalPluginFixture(runRoot) {
  const dir = join(runRoot, "fixtures", LOCAL_PLUGIN_KEY);
  makePrivateDir(dir);

  const pluginManifest = {
    name: LOCAL_PLUGIN_KEY,
    version: "1.0.0",
    description: "Local E2E stdio MCP plugin with read/write tools and one required secret",
    extensions: {
      "com.agentrehub": {
        displayName: LOCAL_PLUGIN_DISPLAY_NAME,
        publisher: "Agentre E2E",
        permissions: ["subprocess"],
        config: {
          [LOCAL_PLUGIN_SECRET_KEY]: {
            title: "API Token",
            description: "Required secret token for the local E2E MCP server",
            type: "string",
            secret: true,
            required: true,
          },
        },
      },
    },
  };

  const mcpManifest = {
    mcpServers: {
      main: {
        type: "stdio",
        command: "node",
        args: ["${PLUGIN_ROOT}/server.mjs"],
      },
    },
  };

  writeFileSync(join(dir, "plugin.json"), `${JSON.stringify(pluginManifest, null, 2)}\n`, {
    mode: 0o600,
  });
  writeFileSync(join(dir, "mcp.json"), `${JSON.stringify(mcpManifest, null, 2)}\n`, {
    mode: 0o600,
  });
  writeFileSync(join(dir, "server.mjs"), FAKE_MCP_SERVER_SOURCE, { mode: 0o600 });
  return dir;
}

/**
 * 在运行根内写出真实本地目录程序应用（Node HTTP 服务），通过注入的 AGENTRE_CTL_* 调用 agent。
 */
export function writeLocalAppFixture(runRoot) {
  const dir = join(runRoot, "fixtures", LOCAL_APP_ID);
  makePrivateDir(dir);

  const appManifest = {
    id: LOCAL_APP_ID,
    name: LOCAL_APP_NAME,
    description: "Local E2E program app that calls an authorized agent",
    version: "1.0.0",
    kind: "program",
    run: ["node", "server.mjs"],
    entry: "/",
    autostart: false,
    usesAgents: true,
  };

  writeFileSync(join(dir, "app.json"), `${JSON.stringify(appManifest, null, 2)}\n`, {
    mode: 0o600,
  });
  writeFileSync(join(dir, "server.mjs"), FAKE_APP_SERVER_SOURCE, { mode: 0o600 });
  return dir;
}
