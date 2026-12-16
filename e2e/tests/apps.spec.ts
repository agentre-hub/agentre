import { expect, test } from "@playwright/test";

import { seededLocalAgentID, seededLocalAgentName } from "../fixtures/db";

const runID = process.env.AGENTRE_E2E_RUN_ID;
const appDir = process.env.AGENTRE_E2E_APP_DIR;
if (!runID || !appDir) {
  throw new Error("apps E2E spec must be started by e2e/run-e2e.mjs");
}

const APP_NAME = "E2E Agent App";

test.describe.serial("program app using agent", () => {
  test("Given a local program app that requests agent access, when registered, started, opened and approved, then the app receives the fake runtime reply and the session is listed under the app", async ({
    page,
  }) => {
    const agentID = seededLocalAgentID();
    const agentName = seededLocalAgentName();
    const appPrompt = `app-agent-hello-${runID}`;

    await page.goto("/");
    await expect(page.getByTestId("nav-apps")).toBeVisible();
    await page.getByTestId("nav-apps").click();
    await expect(page.getByText("No apps yet")).toBeVisible();

    // 1. 从「应用」页登记本地目录程序应用。
    await page.getByRole("button", { name: "Add" }).click();
    await page.getByRole("menuitem", { name: "Register local directory" }).click();
    const registerDialog = page.getByRole("dialog");
    await expect(registerDialog).toBeVisible();
    await registerDialog.getByLabel("Directory path").fill(appDir);
    await registerDialog.getByRole("button", { name: "Register" }).click();
    await expect(registerDialog).toBeHidden();

    // 2. 登记后会进入详情页（若已自动启动则先停再点 Start，显式覆盖启动流程）。
    await expect(page.getByRole("heading", { name: APP_NAME }).first()).toBeVisible();
    const runningBadge = page.getByText("Running", { exact: true }).first();
    const startButton = page.getByRole("button", { name: "Start" }).first();
    await expect(runningBadge.or(startButton)).toBeVisible({ timeout: 30_000 });
    if (await runningBadge.isVisible()) {
      await page.getByRole("button", { name: "More actions" }).click();
      await page.getByRole("menuitem", { name: "Stop" }).click();
      await expect(startButton).toBeVisible({ timeout: 20_000 });
    }
    await startButton.click();
    await expect(runningBadge).toBeVisible({ timeout: 30_000 });

    // 3. 打开「界面」(App) 页签里的内嵌 iframe，向 agent 发起请求。
    const appFrame = page.frameLocator(`iframe[title="${APP_NAME}"]`);
    await expect(appFrame.locator("#app-title")).toHaveText(APP_NAME, { timeout: 20_000 });
    await appFrame.locator("#agent-id").fill(String(agentID));
    await appFrame.locator("#agent-prompt").fill(appPrompt);
    await appFrame.locator("#ask-agent-btn").click();
    await expect(appFrame.locator("#app-status")).toHaveText("requesting");

    // 4. 弹出使用 agent 授权框 → 勾选测试 agent → 允许。
    const accessDialog = page.getByRole("dialog");
    await expect(accessDialog).toBeVisible({ timeout: 20_000 });
    await expect(accessDialog).toContainText(`Allow "${APP_NAME}" to use agents?`);
    const agentRow = accessDialog.locator("label", { hasText: agentName }).first();
    await expect(agentRow).toBeVisible();
    await agentRow.getByRole("checkbox").click();
    await accessDialog.getByRole("button", { name: "Allow" }).click();
    await expect(accessDialog).toBeHidden();

    // 5. 应用界面收到 fake runtime 的完整回复。
    await expect(appFrame.locator("#app-status")).toHaveText("done", { timeout: 30_000 });
    await expect(appFrame.locator("#app-reply")).toContainText(`e2e-fake-reply: ${appPrompt}`);

    // 6. 切到应用的「设置」页签，确认该会话已登记在应用名下。
    await page.getByRole("tab", { name: "Settings" }).click();
    await expect(page.getByText("Sessions started by this app")).toBeVisible();
    await expect(page.getByRole("button", { name: new RegExp(appPrompt) })).toBeVisible({
      timeout: 15_000,
    });

    // 7. 停止应用，避免后续串行用例带着多余子进程运行。
    await page.getByRole("button", { name: "More actions" }).click();
    await page.getByRole("menuitem", { name: "Stop" }).click();
    await expect(page.getByText("Stopped", { exact: true }).first()).toBeVisible({
      timeout: 20_000,
    });
  });
});
