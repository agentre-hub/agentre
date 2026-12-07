import assert from "node:assert/strict";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { after, describe, it } from "node:test";

import { forkedSessionFrom, sessionForkState } from "./fork-oracle.mjs";

// 一次性的临时库：表结构只抄 oracle 读的那几列（真表由迁移建，这里不复制）。
const root = mkdtempSync(join(tmpdir(), "fork-oracle-"));
after(() => rmSync(root, { recursive: true, force: true }));

function fixtureDatabase() {
  const path = join(root, `agentre-${Math.random().toString(36).slice(2)}.db`);
  const db = new DatabaseSync(path);
  db.exec(`CREATE TABLE chat_sessions (
    id INTEGER PRIMARY KEY,
    title TEXT NOT NULL DEFAULT '',
    provider_session_id TEXT NOT NULL DEFAULT '',
    forked_from_session_id INTEGER NOT NULL DEFAULT 0,
    forked_from_message_id INTEGER NOT NULL DEFAULT 0,
    pending_fork_provider_session_id TEXT NOT NULL DEFAULT '',
    pending_fork_anchor TEXT NOT NULL DEFAULT ''
  )`);
  db.prepare(
    `INSERT INTO chat_sessions
       (id, title, provider_session_id, forked_from_session_id, forked_from_message_id,
        pending_fork_provider_session_id, pending_fork_anchor)
     VALUES (?, ?, ?, ?, ?, ?, ?)`,
  ).run(1, "source", "e2e-fake-1", 0, 0, "", "");
  db.prepare(
    `INSERT INTO chat_sessions
       (id, title, provider_session_id, forked_from_session_id, forked_from_message_id,
        pending_fork_provider_session_id, pending_fork_anchor)
     VALUES (?, ?, ?, ?, ?, ?, ?)`,
  ).run(2, "source · 分支", "", 1, 10, "e2e-fake-1", "");
  db.prepare(
    `INSERT INTO chat_sessions
       (id, title, provider_session_id, forked_from_session_id, forked_from_message_id,
        pending_fork_provider_session_id, pending_fork_anchor)
     VALUES (?, ?, ?, ?, ?, ?, ?)`,
  ).run(3, "other", "e2e-fake-3", 0, 0, "", "");
  db.close();
  return path;
}

describe("fork oracle", () => {
  it("reads the fork provenance of one session by id", () => {
    const path = fixtureDatabase();
    assert.deepEqual({ ...sessionForkState(path, 2) }, {
      id: 2,
      title: "source · 分支",
      provider_session_id: "",
      forked_from_session_id: 1,
      forked_from_message_id: 10,
      pending_fork_provider_session_id: "e2e-fake-1",
      pending_fork_anchor: "",
    });
  });

  it("returns undefined for an unknown session", () => {
    const path = fixtureDatabase();
    assert.equal(sessionForkState(path, 404), undefined);
  });

  it("finds the branch of a source session and nothing for a source that was never forked", () => {
    const path = fixtureDatabase();
    assert.equal(forkedSessionFrom(path, 1)?.id, 2);
    assert.equal(forkedSessionFrom(path, 2), undefined);
  });
});
