import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { spawn } from "node:child_process";
import { createServer } from "node:http";
import { chmodSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";

import {
  LOCAL_APP_ID,
  LOCAL_PLUGIN_KEY,
  LOCAL_PLUGIN_SECRET_KEY,
  writeLocalAppFixture,
  writeLocalPluginFixture,
} from "./plugin-fixtures.mjs";

function nextLine(stream) {
  return new Promise((resolve, reject) => {
    let buf = "";
    const onData = (chunk) => {
      buf += chunk.toString("utf8");
      const idx = buf.indexOf("\n");
      if (idx >= 0) {
        cleanup();
        resolve(buf.slice(0, idx));
      }
    };
    const onErr = (err) => {
      cleanup();
      reject(err);
    };
    const onEnd = () => {
      cleanup();
      reject(new Error("stream ended before newline"));
    };
    const cleanup = () => {
      stream.off("data", onData);
      stream.off("error", onErr);
      stream.off("end", onEnd);
    };
    stream.on("data", onData);
    stream.once("error", onErr);
    stream.once("end", onEnd);
  });
}

test("Given the local MCP plugin fixture, when spawned over stdio with a secret, then tools/list exposes read and write tools and write_note proves the secret without printing it", async (t) => {
  const root = mkdtempSync(join(tmpdir(), "agentre-plugin-fixture-"));
  if (process.platform !== "win32") chmodSync(root, 0o700);
  t.after(() => rmSync(root, { recursive: true, force: true }));

  const dir = writeLocalPluginFixture(root);
  assert.equal(LOCAL_PLUGIN_KEY, "e2e-mcp-plugin");
  assert.equal(LOCAL_PLUGIN_SECRET_KEY, "E2E_API_TOKEN");
  // pluginspec 拒绝 mcp.json 里的绝对路径 command，必须使用裸命令名。
  const mcpDoc = JSON.parse(readFileSync(join(dir, "mcp.json"), "utf8"));
  assert.equal(mcpDoc.mcpServers.main.command, "node");

  const secretValue = "super-secret-token-for-unit-test";
  const expectedSha = createHash("sha256").update(secretValue).digest("hex").slice(0, 16);

  const child = spawn(process.execPath, [join(dir, "server.mjs")], {
    env: { ...process.env, [LOCAL_PLUGIN_SECRET_KEY]: secretValue },
    stdio: ["pipe", "pipe", "pipe"],
  });
  t.after(() => {
    try {
      child.kill("SIGKILL");
    } catch {}
  });

  const rpc = async (msg) => {
    const linePromise = nextLine(child.stdout);
    child.stdin.write(`${JSON.stringify(msg)}\n`);
    return JSON.parse(await linePromise);
  };

  const init = await rpc({
    jsonrpc: "2.0",
    id: 1,
    method: "initialize",
    params: { protocolVersion: "2025-03-26", capabilities: {}, clientInfo: { name: "test", version: "1" } },
  });
  assert.equal(init.result.serverInfo.name, LOCAL_PLUGIN_KEY);

  const listed = await rpc({ jsonrpc: "2.0", id: 2, method: "tools/list", params: {} });
  const tools = listed.result.tools;
  assert.equal(tools.length, 2);
  assert.equal(tools.find((tl) => tl.name === "read_status")?.annotations?.readOnlyHint, true);
  assert.equal(tools.find((tl) => tl.name === "write_note")?.annotations?.readOnlyHint, false);

  const called = await rpc({
    jsonrpc: "2.0",
    id: 3,
    method: "tools/call",
    params: { name: "write_note", arguments: { note: "hello" } },
  });
  const text = called.result.content[0].text;
  assert.equal(called.result.isError, false);
  assert.equal(text.includes(secretValue), false, "tool output must never print the secret value");
  assert.match(text, new RegExp(`note=hello;secret_len=${secretValue.length};secret_sha=${expectedSha}`));
});

test("Given the local program app fixture, when started against a mock ctl server, then GET / renders UI and POST /api/ask forwards bearer token to /ctl/v1/send", async (t) => {
  const root = mkdtempSync(join(tmpdir(), "agentre-app-fixture-"));
  if (process.platform !== "win32") chmodSync(root, 0o700);
  t.after(() => rmSync(root, { recursive: true, force: true }));

  const dir = writeLocalAppFixture(root);
  assert.equal(LOCAL_APP_ID, "e2e-agent-app");

  let gotAuth = "";
  let gotBody = null;
  const ctlServer = createServer((req, res) => {
    gotAuth = req.headers.authorization ?? "";
    const chunks = [];
    req.on("data", (c) => chunks.push(c));
    req.on("end", () => {
      gotBody = JSON.parse(Buffer.concat(chunks).toString("utf8"));
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(
        JSON.stringify({
          conversationId: "conv-e2e-1",
          status: "idle",
          text: `e2e-fake-reply: ${gotBody.text}`,
        }),
      );
    });
  });
  await new Promise((resolve) => ctlServer.listen(0, "127.0.0.1", resolve));
  t.after(() => ctlServer.close());
  const ctlPort = ctlServer.address().port;

  // 分配临时端口给应用子进程。
  const probe = createServer();
  await new Promise((resolve) => probe.listen(0, "127.0.0.1", resolve));
  const appPort = probe.address().port;
  await new Promise((resolve) => probe.close(resolve));

  const child = spawn(process.execPath, [join(dir, "server.mjs")], {
    env: {
      ...process.env,
      PORT: String(appPort),
      AGENTRE_CTL_ENDPOINT: `http://127.0.0.1:${ctlPort}`,
      AGENTRE_CTL_TOKEN: "agx_test_token",
    },
    stdio: ["ignore", "pipe", "pipe"],
  });
  t.after(() => {
    try {
      child.kill("SIGKILL");
    } catch {}
  });

  const baseURL = `http://127.0.0.1:${appPort}`;
  const deadline = Date.now() + 5000;
  let html = "";
  while (Date.now() < deadline) {
    try {
      const resp = await fetch(`${baseURL}/`);
      if (resp.ok) {
        html = await resp.text();
        break;
      }
    } catch {}
    await new Promise((r) => setTimeout(r, 50));
  }
  assert.match(html, /E2E Agent App/);

  const askResp = await fetch(`${baseURL}/api/ask`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ agentId: 1, text: "hello-from-app" }),
  });
  assert.equal(askResp.status, 200);
  const payload = await askResp.json();
  assert.equal(gotAuth, "Bearer agx_test_token");
  assert.deepEqual(gotBody, { agentId: 1, text: "hello-from-app", wait: true });
  assert.equal(payload.text, "e2e-fake-reply: hello-from-app");
  assert.equal(payload.conversationId, "conv-e2e-1");
});
