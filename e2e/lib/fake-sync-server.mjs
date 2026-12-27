import { createHash, randomBytes } from "node:crypto";
import { createServer } from "node:http";

// 与 pkg/syncwire/version.go 的契约**逐字相同**：这里没有 Go 的 import 通道，e2e
// 假服务器只扮演线上对端，所以这几个字面量由 fake-sync-server.test.mjs 钉住（版本号
// 直接对照 version.go 的 ContractVersion）。
const CONTRACT_VERSION = "0.9.0";
const CONTRACT_HEADER = "x-agentre-sync-version";
const CODE_VERSION_MISMATCH = 30506;
const CODE_OBJECT_NOT_FOUND = 30801;
const CODE_PLUGIN_SOURCE_UNAVAILABLE = 31604;
const CODE_PLUGIN_PREVIEW_STALE = 31608;

// 受同步契约版本约束的请求；健康检查、登录、设备清单、设备情况读取与中继都不在此列。
function isGatedRequest(method, path) {
  if (path === "/v1/sync/push") return method === "POST";
  if (path === "/v1/sync/pull") return method === "GET";
  if (path === "/v1/sync/local-paths") return method === "POST";
  if (path === "/v1/sync/avatars") return method === "GET" || method === "POST";
  if (path === "/v1/devices/facts") return method === "POST";
  if (path.startsWith("/v1/plugins/")) return true;
  if (path === "/v1/model-catalog") return method === "GET";
  if (path === "/v1/usage/overview" || path === "/v1/usage/bill") return method === "GET";
  return false;
}

function json(response, status, body) {
  response.writeHead(status, { "content-type": "application/json" });
  response.end(`${JSON.stringify(body)}\n`);
}

function envelope(data, code = 0, msg = "ok") {
  return { code, msg, data };
}

async function readJSON(request) {
  const chunks = [];
  for await (const chunk of request) chunks.push(chunk);
  if (chunks.length === 0) return {};
  return JSON.parse(Buffer.concat(chunks).toString("utf8"));
}

function bearer(request) {
  const value = request.headers.authorization ?? "";
  return value.startsWith("Bearer ") ? value.slice("Bearer ".length) : "";
}

function publicIdentity(identity) {
  return {
    userId: identity.userId,
    deviceId: identity.deviceId,
    fingerprint: identity.fingerprint,
  };
}

const uiFiles = (ui) => (ui ? [ui.entry, ...(ui.assets ?? [])] : []);

// 账号里的插件与可以安装的来源。来源由控制端登记（假服务器不联网），界面文件的哈希与大小
// 在登记时算好；enqueue 把一行新定义排进同步下行并交回它的版本号。
function createPluginAccount(enqueue) {
  let sources = [];
  const plugins = new Map();
  const bodies = new Map();

  const save = (syncId, payload) => {
    plugins.set(syncId, payload);
    return enqueue([{ kind: "plugin", sync_id: syncId, payload }])[0].version;
  };
  const find = ({ key, source }) =>
    sources.find(
      (candidate) =>
        (!key || candidate.key === key) &&
        candidate.source.type === source?.type &&
        candidate.source.url === source.url &&
        ["path", "commit", "archive", "sha256"].every(
          (field) => !source[field] || candidate.source[field] === source[field],
        ),
    );
  const conflictsOf = (syncId, ui) => {
    const out = [];
    for (const [id, payload] of plugins) {
      if (id === syncId || !payload.enabled) continue;
      const claims = (payload.manifest.ui?.claims ?? []).filter((claim) =>
        (ui?.claims ?? []).some((own) => own.placement === claim.placement && own.name === claim.name),
      );
      if (claims.length > 0) out.push({ sync_id: id, name: payload.name, claims });
    }
    return out;
  };
  // 占用者全部得到同意才停用它们；否则交回占用者，什么都不改。
  const takeOver = (syncId, ui, confirmed = []) => {
    const conflicts = conflictsOf(syncId, ui);
    if (conflicts.some((conflict) => !confirmed.includes(conflict.sync_id))) return conflicts;
    for (const { sync_id: id } of conflicts) save(id, { ...plugins.get(id), enabled: false });
    return [];
  };

  return {
    register(entries) {
      sources = entries.map((entry) => {
        const describe = ({ path }) => {
          const body = Buffer.from(entry.files[path], "base64");
          const sha256 = createHash("sha256").update(body).digest("hex");
          bodies.set(sha256, body);
          return { path, sha256, size: body.length };
        };
        const { ui } = entry.manifest;
        const manifest = {
          ...entry.manifest,
          ui: { ...ui, entry: describe(ui.entry), assets: (ui.assets ?? []).map(describe) },
        };
        return { ...entry, manifest };
      });
    },
    preview(body) {
      const found = find(body);
      if (!found) return { code: CODE_PLUGIN_SOURCE_UNAVAILABLE };
      const { key, name, version, manifest, changes } = found;
      const current = plugins.get(body.sync_id);
      return {
        data: {
          key,
          name,
          version,
          source: { ...body.source, ...found.source },
          manifest,
          changes: current ? (changes ?? []) : [],
          conflicts: current?.enabled === false ? [] : conflictsOf(body.sync_id, manifest.ui),
        },
      };
    },
    install(body) {
      const found = find(body);
      if (!found) return { code: CODE_PLUGIN_SOURCE_UNAVAILABLE };
      const hashes = (files) => files.map((file) => file.sha256).join();
      if (hashes(body.files ?? []) !== hashes(uiFiles(found.manifest.ui))) return { code: CODE_PLUGIN_PREVIEW_STALE };
      const syncId = body.sync_id || `e2e-plugin-${randomBytes(8).toString("hex")}`;
      const current = plugins.get(syncId);
      const enabled = current ? current.enabled : body.disabled !== true;
      const conflicts = enabled ? takeOver(syncId, found.manifest.ui, body.replace_sync_ids) : [];
      if (conflicts.length > 0) return { data: { conflicts } };
      const payload = {
        ...current,
        key: found.key,
        name: found.name,
        version: found.version,
        enabled,
        source: body.source,
        manifest: found.manifest,
        placement: body.placement ?? current?.placement ?? { mode: "session" },
      };
      return { data: { sync_id: syncId, version: save(syncId, payload), payload } };
    },
    enable(body) {
      const current = plugins.get(body.sync_id);
      if (!current) return { code: CODE_OBJECT_NOT_FOUND };
      const conflicts = takeOver(body.sync_id, current.manifest.ui, body.replace_sync_ids);
      if (conflicts.length > 0) return { data: { conflicts } };
      return { data: { version: save(body.sync_id, { ...current, enabled: true }) } };
    },
    list: () => ({
      plugins: [...plugins]
        .filter(([, payload]) => payload.enabled && payload.manifest.ui)
        .map(([syncId, payload]) => ({
          sync_id: syncId,
          key: payload.key,
          name: payload.name,
          version: payload.version,
          ui: payload.manifest.ui,
          config: payload.config,
        })),
    }),
    // 只给出账号里的插件引用着的文件。
    file(sha256) {
      const referenced = [...plugins.values()].some((payload) =>
        uiFiles(payload.manifest.ui).some((file) => file.sha256 === sha256),
      );
      return referenced ? bodies.get(sha256) : undefined;
    },
    // 界面插件的一次上行：来源、版本、清单不动，只能停用不能启用，合并后的结果随下行送回。
    // 不是账号里的界面插件时返回 undefined。
    push(item) {
      const current = item.kind === "plugin" ? plugins.get(item.sync_id) : undefined;
      if (!current) return undefined;
      if (item.deleted_at) {
        plugins.delete(item.sync_id);
        return enqueue([{ kind: "plugin", sync_id: item.sync_id, deleted_at: item.deleted_at, payload: null }])[0]
          .version;
      }
      return save(item.sync_id, {
        ...item.payload,
        name: current.name,
        version: current.version,
        source: current.source,
        manifest: current.manifest,
        enabled: current.enabled && item.payload.enabled,
      });
    },
  };
}

export async function startFakeSyncServer({ controlToken, identity }) {
  if (!controlToken || !identity?.refreshToken) {
    throw new Error("fake sync server requires runner control token and isolated identity");
  }

  const accessToken = `e2e-access-${randomBytes(16).toString("hex")}`;
  let currentRefreshToken = identity.refreshToken;
  let nextRefresh = 1;
  let nextVersion = 1;
  let pullItems = [];
  let syncVersion = CONTRACT_VERSION;
  // 默认没有模型资料(404),应用沿用内置的一份;用例经控制端给一份才下发。
  let modelCatalog = null;
  // 账号用量同样默认没有。形状是 pkg/syncwire/usage.go 的应答：overview 对哪个范围都答同一份，
  // bills 按月份取，键 "" 是不带 month 的那次（本月）。
  let usage = { overview: null, bills: {} };
  // 故障一直有效，直到控制端改掉或清掉，不按次数消耗：客户端发几次请求由它自己决定
  // （401 会刷新凭据再试，30 秒轮询也会再推一次），按次数算会在测试检查之前就用完。
  let faults = { push401: false, invalidPush: false, invalidPull: false };
  const requests = [];

  const enqueue = (items) => {
    const queued = items.map((item) => ({
      project_sync_id: "",
      agentred_fingerprint: "",
      updated_at: Date.now(),
      origin_fingerprint: "",
      // 墓碑是**时刻**不是布尔：时刻在桌面端库、线格式与 server 库三处本来
      // 就都是时刻（规格 2026-08-27-schema-overhaul 决策 20）。
      deleted_at: 0,
      ...item,
      version: nextVersion++,
    }));
    pullItems = [...pullItems, ...queued];
    return queued;
  };
  const pluginAccount = createPluginAccount(enqueue);

  const record = (request, path, url, body) => {
    const entry = {
      method: request.method,
      path,
      query: Object.fromEntries(url.searchParams),
      body: path === "/v1/oauth/token/refresh" ? { refresh_token: "[REDACTED]" } : body,
      identity: bearer(request) === accessToken ? publicIdentity(identity) : null,
    };
    requests.push(entry);
    return entry;
  };

  const server = createServer(async (request, response) => {
    const url = new URL(request.url ?? "/", "http://127.0.0.1");
    const path = url.pathname;

    try {
      if (path.startsWith("/__control/")) {
        if (bearer(request) !== controlToken) {
          json(response, 401, envelope({}, 401, "unauthorized"));
          return;
        }
        if (request.method === "GET" && path === "/__control/requests") {
          json(response, 200, { requests });
          return;
        }
        if (request.method === "POST" && path === "/__control/pull-items") {
          const body = await readJSON(request);
          const queued = enqueue(Array.isArray(body.items) ? body.items : []);
          json(response, 200, { items: queued });
          return;
        }
        if (request.method === "POST" && path === "/__control/plugin-sources") {
          const body = await readJSON(request);
          pluginAccount.register(body.plugins);
          json(response, 200, { registered: body.plugins.length });
          return;
        }
        if (request.method === "POST" && path === "/__control/faults") {
          const body = await readJSON(request);
          faults = {
            push401: body.push401 === true,
            invalidPush: body.invalidPush === true,
            invalidPull: body.invalidPull === true,
          };
          json(response, 200, { faults });
          return;
        }
        if (request.method === "POST" && path === "/__control/sync-version") {
          const body = await readJSON(request);
          syncVersion = String(body.version ?? CONTRACT_VERSION);
          json(response, 200, { syncVersion });
          return;
        }
        if (request.method === "POST" && path === "/__control/model-catalog") {
          modelCatalog = await readJSON(request);
          json(response, 200, { revision: modelCatalog.revision });
          return;
        }
        if (request.method === "POST" && path === "/__control/usage") {
          const body = await readJSON(request);
          usage = { overview: body.overview ?? null, bills: body.bills ?? {} };
          json(response, 200, { months: Object.keys(usage.bills) });
          return;
        }
        json(response, 404, envelope({}, 404, "not found"));
        return;
      }

      if (request.method === "GET" && path === "/v1/healthz") {
        record(request, path, url, undefined);
        json(
          response,
          200,
          envelope({
            status: "ok",
            db_ping: true,
            redis: true,
            version: "e2e-product-version",
            sync_version: syncVersion,
          }),
        );
        return;
      }

      if (isGatedRequest(request.method, path)) {
        const clientVersion = request.headers[CONTRACT_HEADER] ?? "";
        if (clientVersion !== syncVersion) {
          // 在读取请求体之前拒绝：一个版本不对的请求体连解析都不该发生。
          record(request, path, url, null);
          json(
            response,
            426,
            envelope(
              { server_version: syncVersion, client_version: clientVersion },
              CODE_VERSION_MISMATCH,
              "sync contract version mismatch",
            ),
          );
          return;
        }
      }

      const body = request.method === "GET" ? undefined : await readJSON(request);
      record(request, path, url, body);

      if (request.method === "POST" && path === "/v1/oauth/token/refresh") {
        if (body?.refresh_token !== currentRefreshToken) {
          json(response, 401, envelope({}, 401, "refresh rejected"));
          return;
        }
        currentRefreshToken = `e2e-refresh-rotated-${nextRefresh++}-${randomBytes(8).toString("hex")}`;
        json(
          response,
          200,
          envelope({
            access_token: accessToken,
            refresh_token: currentRefreshToken,
            token_type: "Bearer",
            expires_in: 3600,
            refresh_expires_in: 86400,
          }),
        );
        return;
      }

      if (bearer(request) !== accessToken) {
        json(response, 401, envelope({}, 401, "unauthorized"));
        return;
      }

      if (request.method === "POST" && path === "/v1/sync/push") {
        if (faults.push401) {
          json(response, 401, envelope({}, 401, "unauthorized"));
          return;
        }
        if (faults.invalidPush) {
          response.writeHead(200, { "content-type": "application/json" });
          response.end("{invalid-json");
          return;
        }
        const items = Array.isArray(body?.items) ? body.items : [];
        json(
          response,
          200,
          envelope({
            results: items.map((item) => ({
              kind: item.kind,
              sync_id: item.sync_id,
              version: pluginAccount.push(item) ?? nextVersion++,
              status: "accepted",
              reason: "",
            })),
          }),
        );
        return;
      }

      if (request.method === "GET" && path === "/v1/sync/pull") {
        if (faults.invalidPull) {
          response.writeHead(200, { "content-type": "application/json" });
          response.end("{invalid-json");
          return;
        }
        const cursor = Number(url.searchParams.get("cursor") ?? 0);
        const limit = Math.max(1, Number(url.searchParams.get("limit") ?? 200));
        const items = pullItems.filter((item) => item.version > cursor).slice(0, limit);
        const nextCursor = items.length > 0 ? items.at(-1).version : cursor;
        json(
          response,
          200,
          envelope({
            items,
            next_cursor: nextCursor,
            has_more: pullItems.some((item) => item.version > nextCursor),
          }),
        );
        return;
      }

      if (request.method === "POST" && path === "/v1/sync/local-paths") {
        json(response, 200, envelope({}));
        return;
      }

      const pluginAction = /^\/v1\/plugins\/(preview|install|enable)$/.exec(path)?.[1];
      if (request.method === "POST" && pluginAction) {
        const { code = 0, data = {} } = pluginAccount[pluginAction](body);
        json(response, code === 0 ? 200 : 400, envelope(data, code, code === 0 ? "ok" : "plugin request refused"));
        return;
      }

      if (request.method === "GET" && path === "/v1/plugins/ui") {
        json(response, 200, envelope(pluginAccount.list()));
        return;
      }

      if (request.method === "GET" && path.startsWith("/v1/plugins/files/")) {
        const file = pluginAccount.file(path.slice("/v1/plugins/files/".length));
        if (file) {
          response.writeHead(200, { "content-type": "application/octet-stream" });
          response.end(file);
          return;
        }
      }

      if (request.method === "GET" && path === "/v1/model-catalog" && modelCatalog) {
        const unchanged = url.searchParams.get("revision") === modelCatalog.revision;
        json(
          response,
          200,
          envelope(unchanged ? { revision: modelCatalog.revision, unchanged: true } : modelCatalog),
        );
        return;
      }

      if (request.method === "GET" && path === "/v1/usage/overview") {
        if (!["7d", "30d", "all"].includes(url.searchParams.get("range") ?? "")) {
          json(response, 400, envelope({}, 400, "invalid range"));
          return;
        }
        if (usage.overview) {
          json(response, 200, envelope(usage.overview));
          return;
        }
      }

      if (request.method === "GET" && path === "/v1/usage/bill") {
        const month = url.searchParams.get("month") ?? "";
        if (month !== "" && !/^\d{4}-\d{2}$/.test(month)) {
          json(response, 400, envelope({}, 400, "invalid month"));
          return;
        }
        if (usage.bills[month]) {
          json(response, 200, envelope(usage.bills[month]));
          return;
        }
      }

      json(response, 404, envelope({}, 404, "not found"));
    } catch (error) {
      json(response, 400, envelope({}, 400, error instanceof Error ? error.message : String(error)));
    }
  });

  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", resolve);
  });
  const address = server.address();
  if (!address || typeof address === "string") {
    server.close();
    throw new Error("fake sync server did not bind a loopback TCP port");
  }

  return {
    url: `http://127.0.0.1:${address.port}`,
    accessToken,
    snapshot: () => ({ requests, pendingPullItems: pullItems, faults, syncVersion }),
    close: () => new Promise((resolve, reject) => server.close((error) => (error ? reject(error) : resolve()))),
  };
}
