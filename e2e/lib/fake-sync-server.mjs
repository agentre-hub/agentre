import { randomBytes } from "node:crypto";
import { createServer } from "node:http";

// 与 pkg/syncwire/version.go 的契约**逐字相同**：这里没有 Go 的 import 通道，e2e
// 假服务器只扮演线上对端，所以这几个字面量由 fake-sync-server.test.mjs 钉住（版本号
// 直接对照 version.go 的 ContractVersion）。
const CONTRACT_VERSION = "0.7.0";
const CONTRACT_HEADER = "x-agentre-sync-version";
const CODE_VERSION_MISMATCH = 30506;

// 受同步契约版本约束的请求；健康检查、登录、设备清单、设备情况读取与中继都不在此列。
function isGatedRequest(method, path) {
  if (path === "/v1/sync/push") return method === "POST";
  if (path === "/v1/sync/pull") return method === "GET";
  if (path === "/v1/sync/local-paths") return method === "POST";
  if (path === "/v1/sync/avatars") return method === "GET" || method === "POST";
  if (path === "/v1/devices/facts") return method === "POST";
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
          const items = Array.isArray(body.items) ? body.items : [];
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
          json(response, 200, { items: queued });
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
              version: nextVersion++,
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
