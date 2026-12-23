import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import test from "node:test";

import { startFakeSyncServer } from "./fake-sync-server.mjs";

// 桌面端发出的同步契约版本只在 pkg/syncwire/version.go 一处；假服务器必须与它逐字相同，
// 否则每个受版本约束的请求都会被 426 拒掉（契约升级时漏改过一次，同步冒烟用例因此全红）。
const goContractVersion = (() => {
  const source = readFileSync(new URL("../../pkg/syncwire/version.go", import.meta.url), "utf8");
  const match = /ContractVersion\s*=\s*"([^"]+)"/.exec(source);
  assert.ok(match, "pkg/syncwire/version.go no longer declares ContractVersion");
  return match[1];
})();
// 假服务器切过去用来制造「版本不符」的另一个版本；任何不等于当前契约的值都行。
const otherContractVersion = "9.9.9";

const controlToken = "runner-control-token";
const identity = {
  userId: 7001,
  deviceId: 7101,
  fingerprint: "e2e-device-fingerprint",
  refreshToken: "e2e-refresh-token",
};

async function control(server, path, init = {}) {
  return fetch(`${server.url}/__control${path}`, {
    ...init,
    headers: {
      authorization: `Bearer ${controlToken}`,
      "content-type": "application/json",
      ...init.headers,
    },
  });
}

async function api(server, path, init = {}) {
  return fetch(`${server.url}${path}`, {
    ...init,
    headers: {
      authorization: `Bearer ${server.accessToken}`,
      "content-type": "application/json",
      "X-Agentre-Sync-Version": goContractVersion,
      ...init.headers,
    },
  });
}

test("Given a loopback fake, when refresh, multi-item push, pull, and local-path calls arrive, then it records identity/cursors and acknowledges every incidental item", async (t) => {
  const server = await startFakeSyncServer({ controlToken, identity });
  t.after(() => server.close());

  const refresh = await fetch(`${server.url}/v1/oauth/token/refresh`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ refresh_token: identity.refreshToken }),
  });
  assert.equal(refresh.status, 200);
  const refreshBody = await refresh.json();
  assert.equal(refreshBody.data.access_token, server.accessToken);
  assert.ok(refreshBody.data.refresh_token);

  const pushed = [
    {
      kind: "engine_profile",
      sync_id: "incidental-backend",
      base_version: 0,
      updated_at: 11,
      deleted_at: 0,
      payload: { name: "incidental" },
    },
    {
      kind: "project",
      sync_id: "project-local",
      base_version: 0,
      updated_at: 12,
      deleted_at: 0,
      payload: { name: "sync-smoke-local", sort_order: 0, default_device_fingerprint: "" },
    },
  ];
  const push = await api(server, "/v1/sync/push", {
    method: "POST",
    body: JSON.stringify({ items: pushed }),
  });
  assert.equal(push.status, 200);
  const pushBody = await push.json();
  assert.equal(pushBody.data.results.length, pushed.length);
  assert.deepEqual(
    pushBody.data.results.map(({ kind, sync_id, status }) => ({ kind, sync_id, status })),
    pushed.map(({ kind, sync_id }) => ({ kind, sync_id, status: "accepted" })),
  );

  const remote = {
    kind: "project",
    sync_id: "project-remote",
    payload: {
      name: "sync-smoke-remote",
      icon: "folder",
      color: "agent-2",
      description: "from peer",
      sort_order: 3,
      default_device_fingerprint: "",
    },
    origin_fingerprint: "fp-peer-7202",
  };
  const queued = await control(server, "/pull-items", {
    method: "POST",
    body: JSON.stringify({ items: [remote] }),
  });
  assert.equal(queued.status, 200);
  const queuedBody = await queued.json();
  assert.ok(queuedBody.items[0].version > 0);

  const pull = await api(server, "/v1/sync/pull?cursor=0&limit=200");
  assert.equal(pull.status, 200);
  const pullBody = await pull.json();
  assert.equal(pullBody.data.items[0].sync_id, remote.sync_id);
  assert.equal(pullBody.data.items[0].origin_fingerprint, remote.origin_fingerprint);
  assert.equal(pullBody.data.next_cursor, queuedBody.items[0].version);

  const localPaths = await api(server, "/v1/sync/local-paths", {
    method: "POST",
    body: JSON.stringify({ items: [{ project_sync_id: "project-local", path: "/tmp/local" }] }),
  });
  assert.equal(localPaths.status, 200);

  const recorded = await control(server, "/requests");
  assert.equal(recorded.status, 200);
  const requests = (await recorded.json()).requests;
  const recordedPush = requests.find((request) => request.path === "/v1/sync/push");
  assert.deepEqual(recordedPush.identity, {
    userId: identity.userId,
    deviceId: identity.deviceId,
    fingerprint: identity.fingerprint,
  });
  assert.equal(recordedPush.body.items.length, 2);
  assert.equal(
    requests.find((request) => request.path === "/v1/sync/pull").query.cursor,
    "0",
  );
});

test("Given runner control authorization and configured protocol faults, when an unknown caller or sync client acts, then control is denied and every matching request fails until the fault is changed or cleared", async (t) => {
  const server = await startFakeSyncServer({ controlToken, identity });
  t.after(() => server.close());

  const denied = await fetch(`${server.url}/__control/requests`);
  assert.equal(denied.status, 401);

  const configure = (faults) =>
    control(server, "/faults", { method: "POST", body: JSON.stringify(faults) });
  const push = () =>
    api(server, "/v1/sync/push", {
      method: "POST",
      body: JSON.stringify({ items: [{ kind: "project", sync_id: "queued" }] }),
    });

  // 客户端试几次由它自己决定（401 会刷新凭据再试，30 秒轮询也会再推），故障不能被用完。
  await configure({ push401: true });
  for (let attempt = 0; attempt < 4; attempt += 1) {
    assert.equal((await push()).status, 401, `push ${attempt}`);
  }

  await configure({ invalidPush: true });
  for (let attempt = 0; attempt < 4; attempt += 1) {
    const invalid = await push();
    assert.equal(invalid.status, 200, `push ${attempt}`);
    await assert.rejects(() => invalid.json(), SyntaxError);
  }

  await configure({ invalidPull: true });
  assert.equal((await (await push()).json()).data.results[0].status, "accepted");
  for (let attempt = 0; attempt < 4; attempt += 1) {
    const invalid = await api(server, "/v1/sync/pull?cursor=0");
    assert.equal(invalid.status, 200, `pull ${attempt}`);
    await assert.rejects(() => invalid.json(), SyntaxError);
  }

  await configure({});
  assert.equal((await (await api(server, "/v1/sync/pull?cursor=0")).json()).code, 0);
});


test("Given the desktop's sync contract in pkg/syncwire, when the fake starts, then it speaks exactly that version", async (t) => {
  const server = await startFakeSyncServer({ controlToken, identity });
  t.after(() => server.close());

  const health = await fetch(`${server.url}/v1/healthz`);
  assert.equal((await health.json()).data.sync_version, goContractVersion);
});

test("Given the fake speaks the current sync contract, when healthz, a gated request, and a version switch are exercised, then the version is reported and a mismatched request is rejected before its body is read", async (t) => {
  const server = await startFakeSyncServer({ controlToken, identity });
  t.after(() => server.close());

  const health = await fetch(`${server.url}/v1/healthz`);
  assert.equal(health.status, 200);
  assert.equal((await health.json()).data.sync_version, goContractVersion);

  const switched = await control(server, "/sync-version", {
    method: "POST",
    body: JSON.stringify({ version: otherContractVersion }),
  });
  assert.equal(switched.status, 200);
  assert.equal((await switched.json()).syncVersion, otherContractVersion);

  // 版本不符时必须在读请求体之前拒绝：这份请求体甚至不是 JSON。
  const gated = await api(server, "/v1/sync/push", {
    method: "POST",
    body: "{not-json",
  });
  assert.equal(gated.status, 426);
  const rejected = await gated.json();
  assert.equal(rejected.code, 30506);
  assert.equal(rejected.data.server_version, otherContractVersion);
  assert.equal(rejected.data.client_version, goContractVersion);
  assert.equal((await fetch(`${server.url}/v1/healthz`)).status, 200);

  // 切回一致之后同一个端点恢复读取请求体（坏 JSON 得到 400，而不是 426）。
  await control(server, "/sync-version", {
    method: "POST",
    body: JSON.stringify({ version: goContractVersion }),
  });
  const readable = await api(server, "/v1/sync/push", {
    method: "POST",
    body: "{not-json",
  });
  assert.equal(readable.status, 400);
});

test("Given a gated request without the contract header, when it arrives, then the fake refuses it with 426 and the missing client version", async (t) => {
  const server = await startFakeSyncServer({ controlToken, identity });
  t.after(() => server.close());

  const response = await fetch(`${server.url}/v1/sync/pull?cursor=0`, {
    headers: { authorization: `Bearer ${server.accessToken}` },
  });
  assert.equal(response.status, 426);
  const body = await response.json();
  assert.equal(body.code, 30506);
  assert.equal(body.data.server_version, goContractVersion);
  assert.equal(body.data.client_version, "");
});

// 起一个登记了两个界面插件的假服务器：两个都接管 <quill>。
async function serverWithPlugins(t) {
  const server = await startFakeSyncServer({ controlToken, identity });
  t.after(() => server.close());
  const entry = (name) => `<!doctype html><title>${name}</title>`;
  const registered = await control(server, "/plugin-sources", {
    method: "POST",
    body: JSON.stringify({
      plugins: ["alpha", "beta"].map((key) => ({
        key,
        name: key.toUpperCase(),
        version: "1.0.0",
        source: { type: "git", url: `https://git.example/${key}.git`, commit: "a".repeat(40) },
        manifest: {
          ui: { api: 1, entry: { path: "index.html" }, claims: [{ placement: "tag", name: "quill" }] },
        },
        files: { "index.html": Buffer.from(entry(key)).toString("base64") },
      })),
    }),
  });
  assert.equal(registered.status, 200);
  const post = async (path, body) => {
    const response = await api(server, path, { method: "POST", body: JSON.stringify(body) });
    return { status: response.status, ...(await response.json()) };
  };
  const preview = (key) =>
    post("/v1/plugins/preview", { key, source: { type: "git", url: `https://git.example/${key}.git` } });
  const install = async (key, extra = {}) => {
    const { data } = await preview(key);
    const files = [data.manifest.ui.entry];
    return post("/v1/plugins/install", { key, source: data.source, files, ...extra });
  };
  return { server, post, preview, install, entry };
}

test("Given a registered UI plugin, when the desktop previews and installs it, then the definition arrives by pull, is listed, and its files are served by hash", async (t) => {
  const { server, preview, install, entry } = await serverWithPlugins(t);
  const sha256 = createHash("sha256").update(entry("alpha")).digest("hex");

  const seen = await preview("alpha");
  assert.equal(seen.data.source.commit, "a".repeat(40));
  assert.deepEqual(seen.data.manifest.ui.entry, {
    path: "index.html",
    sha256,
    size: Buffer.byteLength(entry("alpha")),
  });
  assert.equal((await api(server, `/v1/plugins/files/${sha256}`)).status, 404, "nothing references it yet");

  const { data } = await install("alpha");
  assert.ok(data.sync_id);
  assert.equal(data.payload.enabled, true);
  const pulled = (await (await api(server, "/v1/sync/pull?cursor=0")).json()).data.items;
  assert.deepEqual(
    pulled.map((item) => [item.kind, item.sync_id, item.version, item.payload]),
    [["plugin", data.sync_id, data.version, data.payload]],
  );
  const listed = (await (await api(server, "/v1/plugins/ui")).json()).data.plugins;
  assert.deepEqual(
    listed.map((plugin) => [plugin.sync_id, plugin.key, plugin.ui.entry.sha256]),
    [[data.sync_id, "alpha", sha256]],
  );
  const file = await api(server, `/v1/plugins/files/${sha256}`);
  assert.equal(file.status, 200);
  assert.equal(await file.text(), entry("alpha"));
});

test("Given two plugins claiming the same content, when installing or enabling hits the other one, then nothing changes until it is confirmed", async (t) => {
  const { server, post, install } = await serverWithPlugins(t);
  const alpha = (await install("alpha")).data;
  const refused = (await install("beta")).data;
  assert.deepEqual(refused, {
    conflicts: [{ sync_id: alpha.sync_id, name: "ALPHA", claims: [{ placement: "tag", name: "quill" }] }],
  });

  const beta = (await install("beta", { replace_sync_ids: [alpha.sync_id] })).data;
  const listedKeys = async () =>
    (await (await api(server, "/v1/plugins/ui")).json()).data.plugins.map((plugin) => plugin.key);
  assert.deepEqual(await listedKeys(), ["beta"]);

  const enable = (extra = {}) => post("/v1/plugins/enable", { sync_id: alpha.sync_id, ...extra });
  assert.equal((await enable()).data.conflicts[0].sync_id, beta.sync_id);
  assert.ok((await enable({ replace_sync_ids: [beta.sync_id] })).data.version > beta.version);
  assert.deepEqual(await listedKeys(), ["alpha"]);
});

test("Given a source or file list the server cannot honour, when previewing or installing, then it answers the contract's business code and installs nothing", async (t) => {
  const { server, post, install } = await serverWithPlugins(t);
  const unknown = await post("/v1/plugins/preview", {
    source: { type: "git", url: "https://git.example/unknown.git" },
  });
  assert.deepEqual([unknown.status, unknown.code], [400, 31604]);
  const stale = await install("alpha", { files: [] });
  assert.deepEqual([stale.status, stale.code], [400, 31608]);
  assert.equal((await post("/v1/plugins/enable", { sync_id: "missing" })).code, 30801);
  assert.deepEqual((await (await api(server, "/v1/sync/pull?cursor=0")).json()).data.items, []);
  const old = await api(server, "/v1/plugins/ui", { headers: { "X-Agentre-Sync-Version": otherContractVersion } });
  assert.equal(old.status, 426);
});

test("Given an installed UI plugin, when the desktop pushes that it was disabled or removed, then the list and its files follow", async (t) => {
  const { server, install } = await serverWithPlugins(t);
  const { data } = await install("alpha");
  const push = (item) =>
    api(server, "/v1/sync/push", {
      method: "POST",
      body: JSON.stringify({ items: [{ kind: "plugin", sync_id: data.sync_id, base_version: data.version, ...item }] }),
    });
  const listed = async () => (await (await api(server, "/v1/plugins/ui")).json()).data.plugins.length;
  const fileStatus = async () =>
    (await api(server, `/v1/plugins/files/${data.payload.manifest.ui.entry.sha256}`)).status;

  await push({ deleted_at: 0, payload: { ...data.payload, enabled: false } });
  assert.deepEqual([await listed(), await fileStatus()], [0, 200]);
  await push({ deleted_at: 0, payload: { ...data.payload, enabled: true } });
  assert.equal(await listed(), 0, "a push cannot enable a UI plugin");
  await push({ deleted_at: 12, payload: null });
  assert.equal(await fileStatus(), 404);
});

test("Given a model catalog set by the control side, when a client reads it, then it is versioned, conditional and absent by default", async (t) => {
  const server = await startFakeSyncServer({ controlToken, identity });
  t.after(() => server.close());
  const golden = readFileSync(
    new URL("../../pkg/syncwire/syncwiretest/testdata/model_catalog.json", import.meta.url),
    "utf8",
  );

  assert.equal((await api(server, "/v1/model-catalog")).status, 404);

  await control(server, "/model-catalog", { method: "POST", body: golden });
  const full = await (await api(server, "/v1/model-catalog")).json();
  assert.deepEqual(full.data, JSON.parse(golden));
  const same = await (await api(server, `/v1/model-catalog?revision=${full.data.revision}`)).json();
  assert.deepEqual(same.data, { revision: full.data.revision, unchanged: true });

  const mismatched = await api(server, "/v1/model-catalog", {
    headers: { "X-Agentre-Sync-Version": otherContractVersion },
  });
  assert.equal(mismatched.status, 426);
});

test("Given account usage set by the control side, when a desktop reads it, then it answers by range and month, not enabled is explicit, and nothing is served by default", async (t) => {
  const server = await startFakeSyncServer({ controlToken, identity });
  t.after(() => server.close());
  const golden = (name) =>
    JSON.parse(
      readFileSync(new URL(`../../pkg/syncwire/syncwiretest/testdata/${name}.json`, import.meta.url), "utf8"),
    );
  const read = async (path) => {
    const response = await api(server, path);
    return { status: response.status, data: (await response.json()).data };
  };

  assert.equal((await read("/v1/usage/overview?range=30d")).status, 404);

  const overview = golden("usage_overview");
  const bill = golden("usage_bill");
  await control(server, "/usage", {
    method: "POST",
    body: JSON.stringify({ overview, bills: { "": bill, "2026-11": golden("usage_not_enabled") } }),
  });
  assert.deepEqual((await read("/v1/usage/overview?range=30d")).data, overview);
  assert.deepEqual((await read("/v1/usage/bill")).data, bill);
  assert.deepEqual((await read("/v1/usage/bill?month=2026-11")).data, { status: "not_enabled" });
  assert.equal((await read("/v1/usage/bill?month=2026-01")).status, 404);
  for (const path of ["/v1/usage/overview", "/v1/usage/overview?range=1y", "/v1/usage/bill?month=12"]) {
    assert.equal((await read(path)).status, 400, path);
  }

  const mismatched = await api(server, "/v1/usage/bill", {
    headers: { "X-Agentre-Sync-Version": otherContractVersion },
  });
  assert.equal(mismatched.status, 426);
});
