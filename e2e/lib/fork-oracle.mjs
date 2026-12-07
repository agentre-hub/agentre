// 分支对话的只读 SQLite 取证口（spec 2026-12-04-chat-fork-branch）。
//
// `e2e/fixtures/db.ts` 仍是桌面冒烟的主 oracle：会话 id / 消息计数 / provider 会话都从
// 那里拿。这里只补分叉规格要看、别处用不到的五列（来源会话与分叉点、待派生的来源与
// 锚点），让 spec 自己一行 SQL 都不写。只读打开运行清单里的那份库，与邻座的
// fixtures 一样：不写、不建、不改 PRAGMA 之外的任何东西。
import { DatabaseSync } from "node:sqlite";

/**
 * @typedef {object} ForkSessionRow
 * @property {number} id
 * @property {string} title
 * @property {string} provider_session_id
 * @property {number} forked_from_session_id
 * @property {number} forked_from_message_id
 * @property {string} pending_fork_provider_session_id
 * @property {string} pending_fork_anchor
 */

const COLUMNS = [
  "id",
  "title",
  "provider_session_id",
  "forked_from_session_id",
  "forked_from_message_id",
  "pending_fork_provider_session_id",
  "pending_fork_anchor",
].join(", ");

/**
 * @param {string} databasePath
 * @param {string} where
 * @param {...(string | number)} params
 * @returns {ForkSessionRow[]}
 */
function select(databasePath, where, ...params) {
  const db = new DatabaseSync(databasePath, { readOnly: true });
  try {
    db.exec("PRAGMA busy_timeout = 5000");
    return /** @type {ForkSessionRow[]} */ (
      db.prepare(`SELECT ${COLUMNS} FROM chat_sessions WHERE ${where}`).all(...params)
    );
  } finally {
    db.close();
  }
}

/**
 * 按 id 读一条会话（含分叉来源与待派生列）；不存在 → undefined。
 * @param {string} databasePath
 * @param {number} sessionID
 * @returns {ForkSessionRow | undefined}
 */
export function sessionForkState(databasePath, sessionID) {
  return select(databasePath, "id = ?", sessionID)[0];
}

/**
 * 从 sourceSessionID 分叉出来的那条会话；没分叉过 → undefined。
 * @param {string} databasePath
 * @param {number} sourceSessionID
 * @returns {ForkSessionRow | undefined}
 */
export function forkedSessionFrom(databasePath, sourceSessionID) {
  return select(
    databasePath,
    "forked_from_session_id = ? ORDER BY id DESC LIMIT 1",
    sourceSessionID,
  )[0];
}
