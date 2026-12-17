import { expect, test, type Page } from "@playwright/test";

import { runningSessionCount, userMessageCountContaining } from "../fixtures/db";

const runID = process.env.AGENTRE_E2E_RUN_ID;
if (!runID) throw new Error("cards E2E spec must be started by e2e/run-e2e.mjs");

async function createChat(page: Page) {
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

test.describe.serial("interactive chat cards", () => {
  test("Given an assistant reply with an interactive card, when the slider moves via keyboard and submit is clicked, then computed text updates, a user message is sent, and the card stays frozen after reload", async ({
    page,
  }) => {
    const cardTitle = `Quota Planner ${runID}`;

    await page.goto("/");
    await expect(page.getByTestId("new-chat-button")).toBeVisible();
    await createChat(page);

    await send(page, `e2e-card:${cardTitle}`);
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
    await expect.poll(() => runningSessionCount()).toBe(0);

    const card = page.locator(".hc", { hasText: cardTitle }).first();
    await expect(card).toBeVisible();
    await expect(card).toContainText("50");

    // 键盘拖动滑块：默认 2，向右按 3 次到 5，算式 total = qty * 25 实时更新为 125。
    const slider = card.locator('input[type="range"]');
    await expect(slider).toBeVisible();
    await expect(slider).toBeEnabled();
    await slider.focus();
    await page.keyboard.press("ArrowRight");
    await page.keyboard.press("ArrowRight");
    await page.keyboard.press("ArrowRight");

    await expect(slider).toHaveAttribute("aria-valuetext", "5 units");
    await expect(card).toContainText("125");

    // 点击提交按钮：发出一条用户消息，卡片定格且不可再操作。
    const submitBtn = card.getByRole("button", { name: "Confirm Plan" });
    await expect(submitBtn).toBeEnabled();
    await submitBtn.click();

    await expect(card).toContainText("Sent");
    await expect(card.locator('input[type="range"]')).toHaveCount(0);
    await expect(card.getByRole("button", { name: "Confirm Plan" })).toBeDisabled();
    await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
    await expect.poll(() => runningSessionCount()).toBe(0);
    await expect.poll(() => userMessageCountContaining("5")).toBeGreaterThanOrEqual(1);

    // 刷新页面后卡片仍保持定格。
    await page.reload();
    const reloadedCard = page.locator(".hc", { hasText: cardTitle }).first();
    await expect(reloadedCard).toBeVisible();
    await expect(reloadedCard).toContainText("Sent");
    await expect(reloadedCard).toContainText("125");
    await expect(reloadedCard.locator('input[type="range"]')).toHaveCount(0);
    await expect(reloadedCard.getByRole("button", { name: "Confirm Plan" })).toBeDisabled();
  });
});
