import { expect, test, type Page } from "@playwright/test";

import { runningSessionCount, userMessageCountContaining } from "../fixtures/db";

const runID = process.env.AGENTRE_E2E_RUN_ID;
if (!runID) throw new Error("surfaces E2E spec must be started by e2e/run-e2e.mjs");

const FIRST_MESSAGE = `Plan my quota ${runID}`;
const PLUGIN_NAME = "卡片与流程图";
const CARD_TITLE = `Quota ${runID}`;
const CARD =
  `<card title="${CARD_TITLE}"><slider name="qty" label="Units" min="0" max="10" step="1" default="2" />` +
  `<calc name="total" value="{qty*25}" /><stat label="Total cost" value="{total}" />` +
  `<button primary submit>Confirm plan</button></card>`;

/** The plugin's own page: the host's frame, then the sandboxed one inside it. */
const surface = (page: Page) =>
  page
    .frameLocator('iframe[title="Interactive content"]')
    .frameLocator('iframe[title="Interactive content"]');

/** The markup as plain text; the user's own message always shows it once. */
const markup = (page: Page) => page.getByRole("main").getByText(`<card title="${CARD_TITLE}">`);

async function send(page: Page, text: string) {
  const editor = page.locator(".ProseMirror:visible").last();
  await editor.click();
  await editor.fill(text);
  await page.getByRole("main").locator('button[type="submit"]:visible').last().click();
}

async function turnFinished(page: Page) {
  await expect(page.getByTestId("tab-running-dot")).toHaveCount(0);
  await expect.poll(() => runningSessionCount()).toBe(0);
}

/**
 * The first load races the app's own hidden window, and the Wails dev proxy answers 502 for a few
 * of the ~1000 modules when Vite resets connections (wails#4556); a page missing a module never
 * starts, so load it again.
 */
async function openApp(page: Page) {
  await expect(async () => {
    await page.goto("/");
    await expect(page.getByTestId("nav-plugins")).toBeVisible({ timeout: 10_000 });
  }).toPass({ timeout: 45_000 });
}

async function openConversation(page: Page) {
  await openApp(page);
  await page.getByText(FIRST_MESSAGE, { exact: true }).first().click();
  await expect(surface(page).getByText(CARD_TITLE)).toBeVisible();
}

/** Opens the plugin's page and returns its enable switch. */
async function openPlugin(page: Page) {
  await page.getByTestId("nav-plugins").click();
  await page.getByRole("button", { name: PLUGIN_NAME }).first().click();
  return page.getByRole("switch", { name: `Enable ${PLUGIN_NAME}` });
}

async function setPluginEnabled(page: Page, enabled: boolean) {
  const toggle = await openPlugin(page);
  await expect(toggle).toBeChecked({ checked: !enabled });
  await toggle.click();
  await expect(toggle).toBeChecked({ checked: enabled });
  await page.getByTestId("nav-chat").click();
}

test.describe.serial("content shown by a UI plugin", () => {
  test("Given a first launch without network or account, when an agent replies with the bundled plugin's tag, then the enabled plugin draws it and its control recalculates", async ({
    page,
  }) => {
    test.setTimeout(120_000);
    await openApp(page);
    await expect(await openPlugin(page)).toBeChecked();
    await expect(page.getByText("Renders <card> in replies")).toBeVisible();

    await page.getByTestId("nav-chat").click();
    await page.getByTestId("new-chat-button").click();
    await page.getByTestId("new-agent-chat-item").click();
    await page.locator('[data-testid^="agent-picker-item-"]').first().click();
    // The first message names the conversation, so the markup itself stays out of its title.
    await send(page, FIRST_MESSAGE);
    await turnFinished(page);
    await send(page, `e2e-raw:${CARD}`);
    await turnFinished(page);

    const card = surface(page);
    await expect(card.getByText(CARD_TITLE)).toBeVisible();
    await expect(markup(page)).toHaveCount(1);
    await expect(card.getByText("50", { exact: true })).toBeVisible();

    const slider = card.getByRole("slider", { name: "Units" });
    const track = (await slider.boundingBox())!;
    await page.mouse.move(track.x + track.width * 0.2, track.y + track.height / 2);
    await page.mouse.down();
    await page.mouse.move(track.x + track.width - 1, track.y + track.height / 2, { steps: 5 });
    await page.mouse.up();
    await expect(card.getByText("250", { exact: true })).toBeVisible();
    await expect(card.getByText("50", { exact: true })).toHaveCount(0);

    // Unsent values stay on this device, so a reload brings back the dragged value.
    await page.reload();
    await expect(card.getByText("250", { exact: true })).toBeVisible();
  });

  test("Given the drawn content, when its submit button is pressed, then the user message is sent without the composer and the content is frozen, also after a reload", async ({
    page,
  }) => {
    await openConversation(page);
    const card = surface(page);
    const submit = card.getByRole("button", { name: "Confirm plan" });
    const slider = card.getByRole("slider", { name: "Units" });
    await slider.press("End");
    await expect(card.getByText("250", { exact: true })).toBeVisible();
    const before = userMessageCountContaining("Units");
    await submit.click();

    // The runtime echoes what it received, which only a sent message reaches.
    await expect(page.getByRole("main").getByText(/e2e-fake-reply: [^]*Units/)).toBeVisible();
    await turnFinished(page);
    expect(userMessageCountContaining("Units")).toBe(before + 1);
    await expectFrozen();

    await page.reload();
    await openConversation(page);
    await expectFrozen();

    async function expectFrozen() {
      await expect(card.getByText("250", { exact: true })).toBeVisible();
      await expect(slider).toHaveCount(0);
      await expect(submit).toBeDisabled();
    }
  });

  test("Given the drawn content, when the plugin is turned off and on again, then the reply shows its original text and is drawn again", async ({
    page,
  }) => {
    await openConversation(page);
    const card = surface(page);
    await expect(markup(page)).toHaveCount(1);

    await setPluginEnabled(page, false);
    await expect(markup(page)).toHaveCount(2);
    await expect(page.locator('iframe[title="Interactive content"]')).toHaveCount(0);

    await setPluginEnabled(page, true);
    await expect(card.getByText(CARD_TITLE)).toBeVisible();
    await expect(card.getByText("250", { exact: true })).toBeVisible();
    await expect(markup(page)).toHaveCount(1);
  });
});
