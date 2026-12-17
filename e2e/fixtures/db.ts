import { realpathSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { inflateRawSync, inflateSync } from "node:zlib";

export const e2eDataDir = () => {
  const value = process.env.AGENTRE_DATA_DIR;
  if (!value) throw new Error("SQLite oracle must be started by the E2E runner");
  return value;
};

const databasePath = () => join(e2eDataDir(), "agentre.db");

function query<T>(sql: string, ...params: Array<string | number>): T[] {
  const db = new DatabaseSync(databasePath(), { readOnly: true });
  try {
    db.exec("PRAGMA busy_timeout = 5000");
    return db.prepare(sql).all(...params) as T[];
  } finally {
    db.close();
  }
}

function queryCount(sql: string, ...params: Array<string | number>): number {
  return query<{ n: number }>(sql, ...params)[0].n;
}

export function mainDatabaseFileFromPragma(): string {
  const mainRows = query<{ name: string; file: string }>("PRAGMA database_list").filter(
    (row) => row.name === "main",
  );
  if (mainRows.length !== 1 || !mainRows[0].file) {
    throw new Error("SQLite oracle must expose exactly one main database file");
  }
  return realpathSync(resolve(mainRows[0].file));
}

export type DesktopProject = {
  id: number;
  name: string;
  path: string;
  sync_id: string;
  sync_version: number;
  local_path_missing: number;
  status: number;
};

export function projectByName(name: string): DesktopProject | undefined {
  return query<DesktopProject>(
    "SELECT id, name, path, sync_id, sync_version, local_path_missing, status FROM projects WHERE name = ? AND status = 1",
    name,
  )[0];
}

export function outboundQueueCountForSyncID(syncID: string): number {
  return queryCount(
    "SELECT COUNT(*) AS n FROM sync_outbound_queue WHERE entity_sync_id = ?",
    syncID,
  );
}

export function runningSessionCount(): number {
  return queryCount("SELECT COUNT(*) AS n FROM chat_sessions WHERE agent_status = 'running'");
}

export function seededLocalAgentID(): number {
  const row = query<{ id: number }>(
    `SELECT a.id
       FROM agents a
       JOIN engine_profiles p ON p.id = a.engine_profile_id
      WHERE p.name = 'E2E Local Backend' AND a.status = 1 AND p.status = 1
   ORDER BY a.id
      LIMIT 1`,
  )[0];
  if (!row) throw new Error("E2E composition must seed the local agent");
  return row.id;
}

export function seededLocalAgentName(): string {
  const row = query<{ name: string }>(
    `SELECT a.name
       FROM agents a
       JOIN engine_profiles p ON p.id = a.engine_profile_id
      WHERE p.name = 'E2E Local Backend' AND a.status = 1 AND p.status = 1
   ORDER BY a.id
      LIMIT 1`,
  )[0];
  if (!row) throw new Error("E2E composition must seed the local agent");
  return row.name;
}

/** 扫描 SQLite 全部用户表的每一行每一列（含压缩块解压），确认密钥值未落盘到任何行。 */
export function databaseContainsSecret(secret: string): { table: string; column: string } | null {
  if (!secret) throw new Error("secret needle must be non-empty");
  const db = new DatabaseSync(databasePath(), { readOnly: true });
  try {
    db.exec("PRAGMA busy_timeout = 5000");
    const tables = db
      .prepare("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'")
      .all() as Array<{ name: string }>;
    for (const { name } of tables) {
      const quoted = `"${name.replaceAll('"', '""')}"`;
      const rows = db.prepare(`SELECT * FROM ${quoted}`).all() as Array<Record<string, unknown>>;
      for (const row of rows) {
        for (const [column, value] of Object.entries(row)) {
          if (typeof value === "string" && value.includes(secret)) {
            return { table: name, column };
          }
          if (value instanceof Uint8Array) {
            const buf = Buffer.from(value);
            if (buf.toString("utf8").includes(secret)) {
              return { table: name, column };
            }
            for (const inflate of [inflateRawSync, inflateSync]) {
              try {
                if (inflate(buf).toString("utf8").includes(secret)) {
                  return { table: name, column };
                }
              } catch {
                // 非压缩二进制字段忽略解压错误。
              }
            }
          }
        }
      }
    }
    return null;
  } finally {
    db.close();
  }
}

/** 按名字找一份活的引擎配置的 id（E2E composition seed 的那几份）。 */
export function engineProfileIDByName(name: string): number {
  const row = query<{ id: number }>(
    "SELECT id FROM engine_profiles WHERE name = ? AND status = 1",
    name,
  )[0];
  if (!row) throw new Error(`E2E composition must seed engine profile ${name}`);
  return row.id;
}

export type PinnedSession = {
  id: number;
  agent_status: string;
  engine_profile_id: number;
  exec_device_fingerprint: string;
};

/** 会话钉住的引擎配置与执行设备（首轮派发写进会话行）。 */
export function pinnedSessionByPrompt(prompt: string): PinnedSession | undefined {
  return query<PinnedSession>(
    `SELECT s.id, s.agent_status, s.engine_profile_id, s.exec_device_fingerprint
       FROM chat_sessions s
       JOIN chat_messages m ON m.session_id = s.id AND m.role = 'user'
       JOIN chat_message_blocks b ON b.message_id = m.id
      WHERE b.codec = 0 AND b.data LIKE '%' || ? || '%'
   ORDER BY s.id DESC
      LIMIT 1`,
    prompt,
  )[0];
}

export type LocalSession = {
  id: number;
  agent_status: string;
  provider_session_id: string;
  project_id: number;
};

export function sessionByPrompt(prompt: string): LocalSession | undefined {
  return query<LocalSession>(
    `SELECT s.id, s.agent_status, s.provider_session_id, s.project_id
       FROM chat_sessions s
       JOIN chat_messages m ON m.session_id = s.id AND m.role = 'user'
       JOIN chat_message_blocks b ON b.message_id = m.id
      WHERE b.codec = 0 AND b.data LIKE '%' || ? || '%'
   ORDER BY s.id DESC
      LIMIT 1`,
    prompt,
  )[0];
}

export function sessionMessageCounts(sessionID: number): { user: number; assistant: number } {
  const counts = query<{ role: string; n: number }>(
    `SELECT role, COUNT(*) AS n
       FROM chat_messages
      WHERE session_id = ? AND role IN ('user', 'assistant')
   GROUP BY role`,
    sessionID,
  );
  return {
    user: counts.find((row) => row.role === "user")?.n ?? 0,
    assistant: counts.find((row) => row.role === "assistant")?.n ?? 0,
  };
}

// 正文按「一块一行」存在 chat_message_blocks（迁移 202608270002 同时删掉了
// chat_messages.blocks_json 那一列），所以按内容找消息要连到块表上。
//
// 只看 codec = 0 的块：超过 4 KiB 的块以 deflate 存储（chat_entity.EncodeBlockData），
// 压缩字节里搜不到明文。E2E 的提示词与假回复都远小于阈值，恒为原样存储；真撞上一个
// 大块时这里宁可漏计也不要给出一个看着对的错数。
// COUNT(DISTINCT m.id)：一条消息有多个块，逐块匹配会把同一条消息数成好几条。
const MESSAGE_BLOCK_MATCH = `SELECT COUNT(DISTINCT m.id) AS n
     FROM chat_messages m
     JOIN chat_message_blocks b ON b.message_id = m.id
    WHERE m.role = ? AND b.codec = 0 AND b.data LIKE '%' || ? || '%'`;

export function userMessageCountContaining(text: string): number {
  return queryCount(MESSAGE_BLOCK_MATCH, "user", text);
}

export function assistantMessageCountContaining(text: string): number {
  return queryCount(MESSAGE_BLOCK_MATCH, "assistant", text);
}

// 落库的 agrctl 绑定 overlay(subagent_state 块,JSON 里带 "kind":"<kind>" 与 origin agrctl)
// 所在的助手消息数。前台绑定是 agrctl_send,后台保留 local_bash,不带 --wait 的异步 send 是
// agrctl_async。
export function agrctlOverlayCountOfKind(kind: string): number {
  return queryCount(
    `${MESSAGE_BLOCK_MATCH} AND b.data LIKE '%"origin":"agrctl"%'`,
    "assistant",
    `"kind":"${kind}"`,
  );
}

export function errorSessionCountContaining(errorText: string): number {
  return queryCount(
    "SELECT COUNT(DISTINCT s.id) AS n FROM chat_sessions s JOIN chat_messages m ON m.session_id = s.id WHERE s.agent_status = 'error' AND m.role = 'assistant' AND m.error_text LIKE '%' || ? || '%'",
    errorText,
  );
}

export type RemoteSession = {
  id: number;
  /** 这条对话的**全局身份**（chat_sessions.conversation_id，uuid 字符串）。
   *  它是与远端假 peer 对表时唯一对得上的键：peer 的会话表按线上的 conversation id
   *  建键，它从来不知道桌面端那个自增的 id。 */
  conversation_id: string;
  agent_status: string;
  provider_session_id: string;
  exec_device_id: number;
  exec_device_fingerprint: string;
  event_cursor: number;
  error_text: string;
};

export function remoteSessionByPrompt(prompt: string): RemoteSession | undefined {
  return query<RemoteSession>(
    `SELECT s.id, s.conversation_id, s.agent_status, s.provider_session_id,
            s.exec_device_id, s.exec_device_fingerprint, s.event_cursor,
            COALESCE(a.error_text, '') AS error_text
       FROM chat_sessions s
       JOIN chat_messages u ON u.session_id = s.id AND u.role = 'user'
       JOIN chat_message_blocks ub ON ub.message_id = u.id
  LEFT JOIN chat_messages a ON a.session_id = s.id AND a.role = 'assistant'
      WHERE ub.codec = 0 AND ub.data LIKE '%' || ? || '%'
   ORDER BY s.id DESC, a.id DESC
      LIMIT 1`,
    prompt,
  )[0];
}

export type DesktopReview = {
  id: number;
  sync_id: string;
  title: string;
  review_status: string;
  round: number;
  head_sha: string;
  merged_sha: string;
  merge_method: string;
  issue_id: number;
  origin_conversation: string;
};

export function reviewByTitle(title: string): DesktopReview | undefined {
  return query<DesktopReview>(
    `SELECT id, sync_id, title, review_status, "round", head_sha, merged_sha, merge_method,
            issue_id, origin_conversation
       FROM reviews
      WHERE title = ? AND status = 1
   ORDER BY id DESC
      LIMIT 1`,
    title,
  )[0];
}

export type DesktopIssue = {
  id: number;
  sync_id: string;
  title: string;
  stage: string;
};

export function issueByTitle(title: string): DesktopIssue | undefined {
  return query<DesktopIssue>(
    `SELECT id, sync_id, title, stage
       FROM issues
      WHERE title = ? AND status = 1
   ORDER BY id DESC
      LIMIT 1`,
    title,
  )[0];
}

/** 返回某条会话里所有明文用户消息块（codec = 0），用于校验审阅退回/合并/整理消息是否送达对话。 */
export function sessionUserMessageTexts(sessionID: number): string[] {
  return query<{ data: string }>(
    `SELECT CAST(b.data AS TEXT) AS data
       FROM chat_messages m
       JOIN chat_message_blocks b ON b.message_id = m.id
      WHERE m.session_id = ? AND m.role = 'user' AND b.codec = 0
   ORDER BY m.id ASC, b.id ASC`,
    sessionID,
  ).map((r) => r.data);
}

