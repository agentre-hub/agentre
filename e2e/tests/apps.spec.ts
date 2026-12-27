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
    request,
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

    // 内嵌框走本机入口：交给它的地址只能用一次；没有会话的请求一律 403，会话主机名贴到标签页也一样。
    const ticketURL = new URL(
      (await page.locator(`iframe[title="${APP_NAME}"]`).getAttribute("src")) ?? "",
    );
    const sessionURL = new URL(
      await appFrame.locator("#app-title").evaluate(() => window.location.href),
    );
    expect(ticketURL.searchParams.get("ticket")).toBeTruthy();
    expect(sessionURL.hostname).toMatch(/^[0-9a-f]{40}\.localhost$/);
    expect(sessionURL.search).toBe("");
    // Node 不一定解析得了 *.localhost：直接连环回地址，主机名放进 Host。
    const statusOf = async (host: string, path: string) =>
      (
        await request.get(`http://127.0.0.1:${ticketURL.port}${path}`, { headers: { Host: host } })
      ).status();
    expect(await statusOf(ticketURL.host, ticketURL.pathname + ticketURL.search)).toBe(403);
    expect(await statusOf(ticketURL.host, "/")).toBe(403);
    expect(await statusOf(`127.0.0.1:${ticketURL.port}`, "/")).toBe(403);
    expect(await statusOf(sessionURL.host, "/")).toBe(403);
    const tab = await page.context().newPage();
    expect((await tab.goto(sessionURL.href))?.status()).toBe(403);
    await tab.close();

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
    const startedSession = page.getByRole("button", { name: new RegExp(appPrompt) });
    await expect(startedSession).toBeVisible({ timeout: 15_000 });

    // 7. 打开这条会话，把应用放到对话右侧：换成浮动、最大化都不重新加载；移除只是不显示。
    await startedSession.click();
    const strip = page.getByRole("toolbar", { name: "Tool windows" });
    await strip.getByRole("button", { name: "Add app" }).click();
    await page
      .getByRole("dialog", { name: "Add app" })
      .getByRole("button", { name: new RegExp(APP_NAME) })
      .click();
    const panelFrame = page.frameLocator(`iframe[title^="${APP_NAME} · "]`);
    await expect(panelFrame.locator("#app-title")).toHaveText(APP_NAME, { timeout: 20_000 });
    await panelFrame.locator("#agent-prompt").fill("still here");
    const appIcon = strip.getByRole("button", { name: APP_NAME });
    for (const [role, item] of [
      ["menuitemradio", "Float"],
      ["menuitem", "Maximize"],
    ] as const) {
      await appIcon.click({ button: "right" });
      await page.getByRole(role, { name: item }).click();
      await expect(panelFrame.locator("#agent-prompt")).toHaveValue("still here");
    }
    await appIcon.click({ button: "right" });
    await page.getByRole("menuitem", { name: "Remove from side" }).click();
    await expect(appIcon).toBeHidden();
    await page.getByTestId("nav-apps").click();
    await page.getByText(APP_NAME, { exact: true }).first().click();

    // 8. 停止应用，避免后续串行用例带着多余子进程运行。
    await page.getByRole("button", { name: "More actions" }).click();
    await page.getByRole("menuitem", { name: "Stop" }).click();
    await expect(page.getByText("Stopped", { exact: true }).first()).toBeVisible({
      timeout: 20_000,
    });
    // 停止后入口一起关掉。
    await expect
      .poll(() => statusOf(sessionURL.host, "/").catch(() => "closed"), { timeout: 10_000 })
      .toBe("closed");
  });
});
