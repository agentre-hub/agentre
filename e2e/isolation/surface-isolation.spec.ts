import { expect, test, type Page } from "@playwright/test";

import { startProbeServer } from "./probe-server";

const innerFrame = (page: Page) =>
  page.frameLocator("iframe").frameLocator("#agentre-sandbox-inner");

async function open(
  page: Page,
  probeOrigin: string,
  extra: Record<string, string> = {},
  beforeTouching?: Promise<unknown>,
) {
  const query = new URLSearchParams({ profile: "surface", probe: probeOrigin, ...extra });
  await page.goto(`/?${query}`);
  await beforeTouching;
  await expect(page.getByTestId("host-ready")).toHaveText("ready");
  return innerFrame(page);
}

async function replies(page: Page): Promise<Record<string, string>> {
  return JSON.parse(
    (await innerFrame(page).locator("#surface-replies").textContent()) ?? "{}",
  );
}

test("Given a hostile UI plugin that may load blob: scripts, when it probes the boundaries, then only its own bundled code runs and every other boundary holds", async ({
  page,
  context,
}) => {
  const probe = await startProbeServer();
  const popups: string[] = [];
  context.on("page", (p) => popups.push(p.url()));
  try {
    const inner = await open(page, probe.origin);
    const startURL = page.url();

    // The bundled engine runs inside the plugin's own nested srcdoc frame, still without network.
    await expect
      .poll(async () => inner.locator("#nested-result").textContent())
      .toBe(JSON.stringify({ ran: true, fetchBlocked: true, externalScriptBlocked: true }));
    await expect(inner.locator("#worker-result")).toHaveText("blocked");

    await expect
      .poll(async () => {
        const raw = await inner.locator("#probe-results").textContent();
        return raw && raw !== "pending" ? JSON.parse(raw) : {};
      })
      .toMatchObject({
        done: true,
        fetchBlocked: true,
        xhrBlocked: true,
        wsBlocked: true,
        imgError: true,
        scriptError: true,
        cssError: true,
        localStorageBlocked: true,
        cookieBlocked: true,
        indexedDBBlocked: true,
        parentDomBlocked: true,
        topDomBlocked: true,
        topNavBlocked: true,
        popupBlocked: true,
      });
    await inner.locator("#raw-form-submit-btn").click();
    await page.waitForTimeout(300);
    expect(page.url()).toBe(startURL);
    expect(popups).toEqual([]);
    expect(probe.hits).toEqual([]);
  } finally {
    await probe.close();
  }
});

test("Given a UI plugin with one declared domain, when it fetches, then only that domain answers", async ({
  page,
  context,
}) => {
  const reached: string[] = [];
  await context.route("https://*.example.test/**", (route) => {
    reached.push(new URL(route.request().url()).hostname);
    return route.fulfill({
      headers: { "access-control-allow-origin": "*" },
      body: "answered",
    });
  });
  const inner = await open(page, "http://127.0.0.1:9", {
    domain: "https://declared.example.test",
  });
  await expect(inner.locator("#domain-result")).toHaveText("answered,blocked");
  expect(reached).toEqual(["declared.example.test"]);
});

test("Given a UI plugin, when it loads an image from a site it never declared, then it shows only with the remote-images action, and scripts and styles stay blocked", async ({
  page,
  context,
}) => {
  const reached: string[] = [];
  await context.route("https://images.example.test/**", (route) => {
    reached.push(new URL(route.request().url()).pathname);
    return route.fulfill({
      contentType: "image/svg+xml",
      body: '<svg xmlns="http://www.w3.org/2000/svg" width="8" height="8"/>',
    });
  });
  const undeclared = await open(page, "http://127.0.0.1:9");
  await expect(undeclared.locator("#image-result")).toHaveText("blocked,blocked,blocked");
  expect(reached).toEqual([]);

  const declared = await open(page, "http://127.0.0.1:9", { remoteImages: "1" });
  await expect(declared.locator("#image-result")).toHaveText("loaded,blocked,blocked");
  expect(reached).toEqual(["/a.svg"]);
});

test("Given a UI plugin, when it sends without a click, forges the click or sends twice from one click, then the host receives exactly one message", async ({
  page,
}) => {
  // Playwright evaluates in WebKit with a simulated user gesture, so touching the page before these
  // sends are answered would grant the very activation they must lack. Only listen until then.
  const answered = page.waitForEvent("console", (m) => m.text() === "sends without a click answered");
  const inner = await open(page, "http://127.0.0.1:9", {}, answered);
  await expect
    .poll(() => replies(page))
    .toEqual({
      unsolicited: "user_activation_required",
      forged: "user_activation_required",
      "raw-unsolicited-1": "method_not_found",
    });
  await expect(page.getByTestId("host-messages")).toHaveText("[]");

  await inner.locator("#surface-send-btn").click();
  await expect(page.getByTestId("host-messages")).toHaveText('["first"]');
  await expect
    .poll(() => replies(page))
    .toMatchObject({ "click-1": "ok", "click-2": "send_in_progress" });
  await expect(page.getByRole("status")).toHaveText("Sent");
});

test("Given a browser without navigator.userActivation, when the user clicks send, then the send is refused", async ({
  page,
}) => {
  await page.addInitScript(() => {
    Object.defineProperty(Navigator.prototype, "userActivation", {
      configurable: true,
      get: () => undefined,
    });
  });
  const inner = await open(page, "http://127.0.0.1:9");
  await inner.locator("#surface-send-btn").click();
  await expect
    .poll(() => replies(page))
    .toMatchObject({ "click-1": "user_activation_required" });
  await expect(page.getByTestId("host-messages")).toHaveText("[]");
});

test("Given a UI plugin in a transformed row, when it is expanded and collapsed from the keyboard, then it fills the window without reloading and focus returns to the control", async ({
  page,
}) => {
  const inner = await open(page, "http://127.0.0.1:9");
  await expect(inner.locator("#display-mode")).toHaveText("inline");
  const token = await inner.locator("#boot-token").textContent();
  const iframe = page.locator("iframe");
  const rowHeight = async () => (await page.getByTestId("row").boundingBox())?.height ?? 0;
  const collapse = page.getByRole("button", { name: "Collapse" });

  await inner.locator("#surface-expand-btn").focus();
  await expect.poll(async () => (await iframe.boundingBox())?.height ?? 0).toBeGreaterThan(200);

  for (const leave of ["button", "escape on button", "escape in page"]) {
    const before = await rowHeight();
    await page.keyboard.press("Enter");
    await expect(inner.locator("#display-mode")).toHaveText("fullscreen");
    await expect(collapse).toBeFocused();
    const dialog = await page.getByRole("dialog").boundingBox();
    expect(dialog).toMatchObject({ x: 0, y: 0, ...page.viewportSize() });
    await expect.poll(async () => (await iframe.boundingBox())?.height ?? 0).toBeGreaterThan(3000);
    expect(await rowHeight()).toBe(before);

    if (leave === "button") {
      await page.keyboard.press("Enter");
    } else if (leave === "escape on button") {
      await page.keyboard.press("Escape");
    } else {
      await inner.locator("#surface-expand-btn").focus();
      await page.keyboard.press("Escape");
    }
    await expect(collapse).toHaveCount(0);
    await expect(inner.locator("#display-mode")).toHaveText("inline");
    // Shorter again: the page's height follows its content back down.
    await expect.poll(async () => (await iframe.boundingBox())?.height ?? 0).toBeLessThan(2000);
  }
  await expect(inner.locator("#boot-token")).toHaveText(token!);
});

test("Given a UI plugin between two host controls, when the user tabs forwards and backwards, then every plugin control is reachable and focus is never trapped", async ({
  page,
  browserName,
}) => {
  const inner = await open(page, "http://127.0.0.1:9");
  // Safari's default Tab order skips buttons; holding Option includes them.
  const tab = browserName === "webkit" ? "Alt+Tab" : "Tab";
  const back = browserName === "webkit" ? "Alt+Shift+Tab" : "Shift+Tab";
  const isFocused = (name: string) =>
    page
      .getByRole("button", { name, exact: true })
      .evaluate((el) => el === document.activeElement);

  const walk = async (key: string, end: string) => {
    let reachedExpand = false;
    for (let step = 0; step < 20; step++) {
      await page.keyboard.press(key);
      await page.waitForTimeout(50);
      reachedExpand ||= await inner
        .locator("#surface-expand-btn")
        .evaluate((el) => document.hasFocus() && el === document.activeElement);
      if (await isFocused(end)) return reachedExpand;
    }
    throw new Error(`focus never reached ${end}`);
  };

  await page.getByRole("button", { name: "Before", exact: true }).focus();
  expect(await walk(tab, "After")).toBe(true);
  expect(await walk(back, "Before")).toBe(true);
});

/** The colour actually painted at a point, so an opaque canvas under the frame cannot hide. */
async function paintedAt(page: Page, x: number, y: number): Promise<string> {
  const png = await page.screenshot({ clip: { x, y, width: 1, height: 1 } });
  return page.evaluate(async (data) => {
    const image = new Image();
    image.src = `data:image/png;base64,${data}`;
    await image.decode();
    const canvas = document.createElement("canvas");
    canvas.width = canvas.height = 1;
    const context = canvas.getContext("2d")!;
    context.drawImage(image, 0, 0);
    return context.getImageData(0, 0, 1, 1).data.join();
  }, png.toString("base64"));
}

for (const first of ["light", "dark"] as const) {
  test(`Given a UI plugin page that paints nothing, when the host starts ${first} and then switches live, then the host's own background shows through the frame`, async ({
    page,
  }) => {
    await page.goto(`/?${new URLSearchParams({ profile: "surface", page: "blank", scheme: first })}`);
    await expect(page.getByTestId("host-ready")).toHaveText("ready");
    const frame = page.locator("iframe");
    await expect.poll(async () => (await frame.boundingBox())?.height).toBe(200);
    const box = (await frame.boundingBox())!;

    const seen = new Set<string>();
    for (const scheme of [first, first === "dark" ? "light" : "dark", first]) {
      await page.evaluate(
        (dark) => document.documentElement.classList.toggle("dark", dark),
        scheme === "dark",
      );
      const host = await paintedAt(page, 5, 5);
      seen.add(host);
      await expect
        .poll(() => paintedAt(page, box.x + box.width / 2, box.y + box.height / 2), {
          message: `inside the frame while the host is ${scheme}`,
        })
        .toBe(host);
    }
    expect(seen.size).toBe(2);
  });
}
