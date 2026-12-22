import { createHash } from "node:crypto";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";

import { expect, test, type Page } from "@playwright/test";

import {
  databaseContainsSecret,
  e2eDataDir,
  runningSessionCount,
  seededLocalAgentName,
} from "../fixtures/db";

const runID = process.env.AGENTRE_E2E_RUN_ID;
const pluginDir = process.env.AGENTRE_E2E_PLUGIN_DIR;
const logsDir = process.env.AGENTRE_E2E_LOGS_DIR;
if (!runID || !pluginDir || !logsDir) {
  throw new Error("plugins E2E spec must be started by e2e/run-e2e.mjs");
}

const PLUGIN_KEY = "e2e-mcp-plugin";
const PLUGIN_DISPLAY_NAME = "E2E Secret MCP";
const SECRET_VALUE = `e2e-plugin-secret-${runID}`;
const SECRET_SHA = createHash("sha256").update(SECRET_VALUE).digest("hex").slice(0, 16);

function findSecretInDirectory(root: string, needle: string): string | null {
  if (!existsSync(root)) return null;
  for (const entry of readdirSync(root, { withFileTypes: true })) {
    const full = join(root, entry.name);
    if (entry.isDirectory()) {
      const nested = findSecretInDirectory(full, needle);
      if (nested) return nested;
      continue;
    }
    if (!/\.(log|txt|json)$/i.test(entry.name)) continue;
    const text = readFileSync(full, "utf8");
    if (text.includes(needle)) return full;
  }
  return null;
}

async function createChat(page: Page) {
  await page.getByTestId("nav-chat").click();
  await page.getByTestId("new-chat-button").click();
  await page.getByTestId("new-agent-chat-item").click();
  await page.locator('[data-testid^="agent-picker-item-"]').first().click();
  await expect(page.locator('[role="tab"][data-active="true"]')).toBeVisible();
}

async function send(page: Page, text: string) {
  const editor = page.locator(".ProseMirror:visible").last();
  await expect(editor).toBeVisible();
  await editor.click();
  await editor.fill(text);
  await page.getByRole("main").locator('button[type="submit"]:visible').last().click();
}

test.describe.serial("plugin lifecycle and tool gate", () => {
  test("Given a local stdio MCP plugin with a required secret, when installed, configured, granted and invoked through the session MCP gateway, then approval yields the secret-derived result, denial returns a refusal, and the secret never leaks to SQLite or logs", async ({
    page,
  }) => {
    const agentName = seededLocalAgentName();

    await page.goto("/");
    await expect(page.getByTestId("nav-plugins")).toBeVisible();
    await page.getByTestId("nav-plugins").click();
    await expect(page.getByText("No plugins yet")).toBeVisible();

    // 1. 添加本地目录插件 → 检视确认 → 安装。
    await page.getByRole("button", { name: "Add manually" }).click();
    const addDialog = page.getByRole("dialog");
    await expect(addDialog).toBeVisible();
    await addDialog.getByRole("tab", { name: "Directory" }).click();
    await addDialog.getByPlaceholder("/path/to/plugin").fill(pluginDir);
    await addDialog.getByRole("button", { name: "Next" }).click();

    // 安装确认页展示插件名与权限，确认安装。
    await expect(addDialog.getByText(`Install "${PLUGIN_DISPLAY_NAME}"?`)).toBeVisible();
    await addDialog.getByRole("button", { name: "Install" }).click();
    await expect(addDialog).toBeHidden();

    // 2. 安装后因缺少必填密钥处于「缺少配置」态，填入密钥后就绪。
    await expect(page.getByText("Needs config").first()).toBeVisible();
    await expect(page.getByText("Missing required fields: API Token")).toBeVisible();
    await page.getByRole("button", { name: "Fill in" }).first().click();

    const secretDialog = page.getByRole("dialog");
    await expect(secretDialog).toBeVisible();
    await secretDialog.getByLabel("API Token").fill(SECRET_VALUE);
    await secretDialog.getByRole("button", { name: "Save" }).click();
    await expect(secretDialog).toBeHidden();

    // 就绪了但还没授权给任何 agent：状态处直说，点它就到「授权」。
    const nobody = page.getByRole("button", { name: "No agent can use it yet", exact: true });
    await expect(nobody).toBeVisible({ timeout: 30_000 });

    // 3. 授权给测试 agent（CEO 助手）。
    await nobody.click();
    const agentRow = page.locator("label", { hasText: agentName }).first();
    await expect(agentRow).toBeVisible();
    await agentRow.getByRole("checkbox").click();
    await expect(agentRow.getByRole("checkbox")).toHaveAttribute("aria-checked", "true");

    // 4. 打开对话，由 fake runtime 通过真实注入的 plugin-<key> MCP 入口调用写工具 → 出现审批卡 → 允许。
    await createChat(page);
    const allowArgs = JSON.stringify({ note: `allow-${runID}` });
    await send(page, `e2e-plugin-call:${PLUGIN_KEY}:write_note:${allowArgs}`);

    const allowOnceBtn = page.getByRole("button", { name: "Allow", exact: true });
    await expect(allowOnceBtn).toBeVisible({ timeout: 30_000 });
    await expect(page.getByText(PLUGIN_DISPLAY_NAME).first()).toBeVisible();
    await expect(page.getByText("write_note").first()).toBeVisible();
    await allowOnceBtn.click();

    const expectedProof = `note=allow-${runID};secret_len=${SECRET_VALUE.length};secret_sha=${SECRET_SHA}`;
    await expect(page.getByText(`e2e-plugin-result:ok:${expectedProof}`)).toBeVisible({
      timeout: 30_000,
    });
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
    await expect.poll(() => runningSessionCount()).toBe(0);
    await expect(page.getByText(SECRET_VALUE)).toHaveCount(0);

    // 5. 再次调用写工具 → 拒绝 → runtime 收到明确拒绝。
    const denyArgs = JSON.stringify({ note: `deny-${runID}` });
    await send(page, `e2e-plugin-call:${PLUGIN_KEY}:write_note:${denyArgs}`);

    const rejectBtn = page.getByRole("button", { name: "Reject", exact: true });
    await expect(rejectBtn).toBeVisible({ timeout: 30_000 });
    await rejectBtn.click();

    await expect(page.getByText(/e2e-plugin-result:error:/)).toBeVisible({ timeout: 30_000 });
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
    await expect.poll(() => runningSessionCount()).toBe(0);

    // 6. 密钥明文绝不出现在任何 SQLite 行或本轮日志文件中。
    expect(databaseContainsSecret(SECRET_VALUE)).toBeNull();
    expect(findSecretInDirectory(logsDir, SECRET_VALUE)).toBeNull();
    expect(findSecretInDirectory(join(e2eDataDir(), "logs"), SECRET_VALUE)).toBeNull();
  });
});
