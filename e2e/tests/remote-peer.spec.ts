import { expect, test, type Page } from "@playwright/test";

import {
  assistantMessageCountContaining,
  pinnedSessionByPrompt,
  remoteSessionByPrompt,
  runningSessionCount,
  seededLocalAgentName,
} from "../fixtures/db";

const runID = process.env.AGENTRE_E2E_RUN_ID;
if (!runID) throw new Error("remote peer smoke must be started by the E2E runner");
const SUCCESS_PROMPT = `remote-peer-stream-${runID}`;
const FAILURE_PROMPT = `remote-peer-disconnect-${runID}`;
const RECOVERY_PROMPT = `remote-peer-recover-${runID}`;
const SUCCESS_REPLY = `remote-peer-reply: ${SUCCESS_PROMPT}`;
const RECOVERY_REPLY = `remote-peer-reply: ${RECOVERY_PROMPT}`;
const REMOTE_AGENT = "E2E Remote Agent";
const REMOTE_DEVICE = "E2E Remote Agentred";

/** 在新建对话页里点 Agent 芯片换成点名的那个。 */
async function pickAgent(page: Page, name: string) {
  await page.getByRole("button", { name: /^Agent: / }).click();
  await page.getByRole("option", { name: new RegExp(name) }).click();
  await expect(
    page.getByRole("button", { name: `Agent: ${name}` }),
  ).toBeVisible();
  // 选择列表收完（含退场动画）之后，焦点在输入框里，能接着写。
  await expect(page.getByRole("listbox")).toHaveCount(0);
  await expect(page.locator(".ProseMirror")).toBeFocused();
}

async function createRemoteChat(page: Page) {
  await page.getByTestId("new-chat-button").click();
  await pickAgent(page, REMOTE_AGENT);
  await expect(page.locator('[role="tab"][data-active="true"]')).toBeVisible();
}

async function send(page: Page, text: string) {
  const editor = page.locator(".ProseMirror");
  await expect(editor).toBeVisible();
  await editor.click();
  await editor.pressSequentially(text);
  await page.getByRole("main").locator('button[type="submit"]').click();
}

function remoteControl() {
  const url = process.env.AGENTRE_E2E_REMOTE_PEER_CONTROL_URL;
  const token = process.env.AGENTRE_E2E_CONTROL_TOKEN;
  if (!url || !token) throw new Error("remote fake control is not configured");
  return { url, token };
}

async function configureNextFault(fault: "disconnect" | "recoverable-disconnect" | "protocol") {
  const { url, token } = remoteControl();
  const response = await fetch(`${url}/fault`, {
    method: "POST",
    headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
    body: JSON.stringify({ fault }),
  });
  if (!response.ok) throw new Error(`remote fake fault control returned HTTP ${response.status}`);
}

async function remoteRequests(): Promise<Array<{
  connectionId: number;
  method: string;
  params?: Record<string, unknown>;
}>> {
  const { url, token } = remoteControl();
  const response = await fetch(`${url}/snapshot`, {
    headers: { authorization: `Bearer ${token}` },
  });
  if (!response.ok) throw new Error(`remote fake recorder returned HTTP ${response.status}`);
  return ((await response.json()) as { requests: Array<{ connectionId: number; method: string; params?: Record<string, unknown> }> }).requests;
}

/** 远端 peer 的帧高水位（它自己那份转录的最高 seq）。
 *
 *  **键是 conversation id，不是桌面端的会话 id**：peer 按线上的 conversation id 建会话
 *  表，那个自增 id 它从来不知道。原先这里按 `sessionId` 查，而 peer 的 snapshot 吐的是
 *  `conversationId` —— 查表永远落空、恒返回 undefined，这条断言自那次重写起就不可能通过
 *  （症状是 15 秒后报 "Received: undefined"，看不出是键写错了）。
 *
 *  所以查不到就**当场抛**，把 peer 实际持有的 id 一并打出来：字段名再漂一次，症状是
 *  一句“对表键不对”，而不是一次看不懂的超时。 */
async function remoteHighWater(conversationID: string): Promise<number> {
  const { url, token } = remoteControl();
  const response = await fetch(`${url}/snapshot`, {
    headers: { authorization: `Bearer ${token}` },
  });
  if (!response.ok) throw new Error(`remote fake recorder returned HTTP ${response.status}`);
  const snapshot = (await response.json()) as {
    sessions: Array<{ conversationId: string; latestSeq: number }>;
  };
  const found = snapshot.sessions.find((session) => session.conversationId === conversationID);
  if (!found) {
    throw new Error(
      `远端 peer 没有 ${conversationID} 这条对话的日志；它手上的是 ` +
        JSON.stringify(snapshot.sessions.map((session) => session.conversationId)),
    );
  }
  return found.latestSeq;
}

test.describe.serial("remote peer smoke", () => {
  test("Given a paired loopback remote target, when its agent streams a reply, then real desktop transport persists reply and remote execution identity", async ({ page }) => {
    await page.goto("/");
    await createRemoteChat(page);
    await send(page, SUCCESS_PROMPT);

    await expect(page.getByText(SUCCESS_REPLY)).toBeVisible();
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
    await expect.poll(() => runningSessionCount()).toBe(0);
    await expect.poll(() => assistantMessageCountContaining(SUCCESS_REPLY)).toBe(1);
    const session = await expect.poll(() => remoteSessionByPrompt(SUCCESS_PROMPT)).not.toBeUndefined();
    void session;
    expect(remoteSessionByPrompt(SUCCESS_PROMPT)).toMatchObject({
      agent_status: "idle",
      provider_session_id: expect.stringContaining("e2e-remote-session-"),
      exec_device_fingerprint: process.env.AGENTRE_E2E_REMOTE_DAEMON_FINGERPRINT,
      event_cursor: expect.any(Number),
    });
    expect(remoteSessionByPrompt(SUCCESS_PROMPT)!.exec_device_id).toBeGreaterThan(0);
    expect(remoteSessionByPrompt(SUCCESS_PROMPT)!.event_cursor).toBeGreaterThan(0);

    await expect.poll(async () => (await remoteRequests()).some((request) => request.method === "health.ping")).toBe(true);
    const requests = await remoteRequests();
    for (const method of ["auth.connect", "health.ping", "runtime.capabilities", "runtime.session.list", "runtime.run"]) {
      expect(requests.some((request) => request.method === method)).toBe(true);
    }
    const authenticatedConnections = new Set(
      requests.filter((request) => request.method === "auth.connect").map((request) => request.connectionId),
    );
    expect(authenticatedConnections.size).toBeGreaterThanOrEqual(2);
    for (const auth of requests.filter((request) => request.method === "auth.connect")) {
      expect(Object.values(auth.params ?? {})).toContain("[REDACTED]");
    }
    expect(JSON.stringify(requests)).not.toContain("e2e-peer-token-");
  });

  test("Given an agent free to run on any device, when the new-session device chip picks the paired agentred, then the first turn runs on that device and the session is pinned to it", async ({ page }) => {
    const prompt = `remote-peer-device-chip-${runID}`;
    await page.goto("/");
    await page.getByTestId("new-chat-button").click();
    // 本机成员（CEO）没有「在哪跑」约束：本机与已配对的假 agentred 都能跑它。
    await pickAgent(page, seededLocalAgentName());
    await expect(page.locator('[role="tab"][data-active="true"]')).toBeVisible();

    const chip = page.getByTestId("new-session-device-chip");
    await expect(chip).toBeVisible();
    // 自动结果：本机优先。
    await expect(chip).toHaveAccessibleName(/^Where this session runs: This computer/);
    await chip.click();
    const picker = page.getByTestId("new-session-device-picker");
    const remoteOption = picker.getByRole("radio", { name: new RegExp(REMOTE_DEVICE) });
    await expect(remoteOption).toBeEnabled();
    await remoteOption.click();
    await expect(chip).toHaveAccessibleName(`Where this session runs: ${REMOTE_DEVICE}`);

    await send(page, prompt);

    await expect(page.getByText(`remote-peer-reply: ${prompt}`)).toBeVisible();
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
    await expect.poll(() => runningSessionCount()).toBe(0);
    await expect.poll(() => pinnedSessionByPrompt(prompt)?.agent_status).toBe("idle");
    // 钉住：会话行记着那台 agentred，不是本机（空指纹）。
    expect(pinnedSessionByPrompt(prompt)?.exec_device_fingerprint).toBe(
      process.env.AGENTRE_E2E_REMOTE_DAEMON_FINGERPRINT,
    );
    expect(pinnedSessionByPrompt(prompt)?.engine_profile_id).toBeGreaterThan(0);
    const run = (await remoteRequests()).find(
      (request) => request.method === "runtime.run" && request.params?.user_text === prompt,
    );
    expect(run, "the turn must reach the chosen device").toBeDefined();
  });

  test("Given a mid-stream peer disconnect, when the real reconnect path cannot resume that generation, then UI and SQLite reach a visible terminal state instead of running forever", async ({ page }) => {
    await configureNextFault("disconnect");
    await page.goto("/");
    await createRemoteChat(page);
    await send(page, FAILURE_PROMPT);

    await expect(page.getByText(/interrupted|中断/i).last()).toBeVisible();
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0, { timeout: 30_000 });
    await expect.poll(() => runningSessionCount(), { timeout: 30_000 }).toBe(0);
    await expect.poll(() => remoteSessionByPrompt(FAILURE_PROMPT)?.agent_status, { timeout: 30_000 }).toBe("error");
    expect(remoteSessionByPrompt(FAILURE_PROMPT)?.error_text).not.toBe("");
  });

  test("Given a recoverable mid-stream disconnect, when the peer finishes the turn while offline, then desktop reconnects, attaches, pulls, and persists one complete idle reply", async ({ page }) => {
    await configureNextFault("recoverable-disconnect");
    await page.goto("/");
    await createRemoteChat(page);
    await send(page, RECOVERY_PROMPT);

    await expect(page.getByText(RECOVERY_REPLY)).toBeVisible({ timeout: 30_000 });
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0, { timeout: 30_000 });
    await expect.poll(() => runningSessionCount(), { timeout: 30_000 }).toBe(0);
    await expect.poll(() => assistantMessageCountContaining(RECOVERY_REPLY), { timeout: 30_000 }).toBe(1);
    const session = await expect.poll(() => remoteSessionByPrompt(RECOVERY_PROMPT), { timeout: 30_000 }).not.toBeUndefined();
    void session;
    const recovered = remoteSessionByPrompt(RECOVERY_PROMPT)!;
    expect(recovered.agent_status).toBe("idle");
    expect(recovered.error_text).toBe("");
    // 对表用 conversation id：桌面端的 event_cursor 追到 peer 那份转录的最高 seq
    // 就算「一条不漏地拉完了」。两边都是各自库里那个值，不是同一个字段被读了两遍。
    await expect.poll(() => remoteHighWater(recovered.conversation_id)).toBe(recovered.event_cursor);

    const requests = await remoteRequests();
    const run = requests.find((request) => request.method === "runtime.run" && request.params?.user_text === RECOVERY_PROMPT);
    expect(run).toBeDefined();
    const reconnectRequests = requests.filter((request) => request.connectionId !== run!.connectionId);
    for (const method of ["auth.connect", "runtime.session.list", "runtime.session.attach", "runtime.session.pull"]) {
      expect(reconnectRequests.some((request) => request.method === method)).toBe(true);
    }
  });

  test("Given an unknown remote event followed by the protocol terminal result, when the desktop decodes the stream, then it surfaces the failure and does not remain running", async ({ page }) => {
    const prompt = `remote-peer-protocol-${runID}`;
    await configureNextFault("protocol");
    await page.goto("/");
    await createRemoteChat(page);
    await send(page, prompt);

    // 失败卡标题是分类后的事实句，后端原文只在默认折叠的「详情」里。
    const errorCard = page.getByTestId("turn-error-card").last();
    await expect(errorCard.getByText(/this turn did not finish|这一轮没有完成/i)).toBeVisible();
    await errorCard.getByRole("button", { name: /details|详情/i }).click();
    await expect(errorCard.getByText(/e2e remote protocol failure/i)).toBeVisible();
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
    await expect.poll(() => runningSessionCount()).toBe(0);
    await expect.poll(() => remoteSessionByPrompt(prompt)?.agent_status).toBe("error");
    expect(remoteSessionByPrompt(prompt)?.error_text).toContain("e2e remote protocol failure");
  });
});
