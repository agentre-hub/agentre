import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const wails = vi.hoisted(() => ({ OpenApp: vi.fn() }));
const listeners = vi.hoisted(
  () => new Set<(payload: { openId?: string } | undefined) => void>(),
);
vi.mock("../../../../../wailsjs/go/app/App", () => wails);
vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: (
    event: string,
    cb: (payload: { openId?: string } | undefined) => void,
  ) => {
    if (event !== "apps:entry-opened") return () => {};
    listeners.add(cb);
    return () => listeners.delete(cb);
  },
}));

import type { AppView } from "@agentre-hub/agentre-ui";

import { createDesktopAppOpener } from "../desktop-app-opener";

let seq = 0;
/** 每条用例换一个应用：打开的记录按应用留在进程里。 */
function newApp(device = "sha256:mac", remote = false): AppView {
  const id = `app-${++seq}`;
  return {
    id: remote ? `${device}::${id}` : id,
    name: "App",
    kind: "program",
    state: "running",
    deviceFingerprint: device,
    source: { type: "directory" },
  };
}
const rawId = (app: AppView) => app.id.split("::").at(-1);
const reached = (openId: string) =>
  [...listeners].forEach((listener) => listener({ openId }));

describe("createDesktopAppOpener", () => {
  const openUrl = vi.fn();
  const opener = createDesktopAppOpener(openUrl);
  const modes = () => wails.OpenApp.mock.calls.map((call) => call[2]);

  beforeEach(() => {
    vi.useFakeTimers();
    listeners.clear();
    openUrl.mockClear();
    wails.OpenApp.mockReset();
    let n = 0;
    wails.OpenApp.mockImplementation(async (_id, _fp, mode: string) => ({
      url: `http://${mode}.localhost:1/${++n}`,
      openId: `o${n}`,
    }));
  });
  afterEach(() => void vi.useRealTimers());

  it("Given an app on another device, When embedded, Then its own id and device are used and only its own arrival is reported", async () => {
    const app = newApp("sha256:build", true);
    const result = await opener.openApp(app);
    expect(wails.OpenApp).toHaveBeenCalledWith(
      rawId(app),
      "sha256:build",
      "embed",
    );
    if (result.kind !== "page") throw new Error("not a page");
    expect(result.url).toBe("http://embed.localhost:1/1");
    const arrived = vi.fn();
    const off = result.onArrived!(arrived);
    reached("someone-else");
    expect(arrived).not.toHaveBeenCalled();
    reached("o1");
    expect(arrived).toHaveBeenCalledOnce();
    off();
    expect(listeners.size).toBe(0);
  });

  it("Given a computer that cannot embed, Then it says so; other failures carry a code and never the raw text", async () => {
    wails.OpenApp.mockRejectedValueOnce(
      new Error("agentre-app:app_cannot_embed nope"),
    );
    await expect(opener.openApp(newApp())).resolves.toEqual({
      kind: "cannot_embed",
    });
    wails.OpenApp.mockRejectedValueOnce(
      new Error("agentre-app:app_device_offline dial tcp 10.0.0.5"),
    );
    const failed = await opener.openApp(newApp()).catch((e: unknown) => e);
    expect(failed).toMatchObject({ code: "device_offline" });
    expect((failed as Error).message).not.toContain("10.0.0.5");
  });

  it("Given the browser never arrived, When Open is pressed again after 10 seconds, Then 127.0.0.1 is used; nothing opens by itself", async () => {
    const app = newApp();
    await opener.openExternal(app);
    expect(modes()).toEqual(["browser"]);
    vi.advanceTimersByTime(60_000);
    expect(openUrl).toHaveBeenCalledTimes(1);

    await opener.openExternal(app);
    expect(modes()).toEqual(["browser", "browser_loopback"]);
    expect(openUrl).toHaveBeenLastCalledWith(
      "http://browser_loopback.localhost:1/2",
    );
  });

  it("Given Open is pressed again within 10 seconds, Then the same way is used, and the wait still counts from the first press", async () => {
    const app = newApp();
    await opener.openExternal(app);
    vi.advanceTimersByTime(9_999);
    await opener.openExternal(app);
    vi.advanceTimersByTime(1);
    await opener.openExternal(app);
    expect(modes()).toEqual(["browser", "browser", "browser_loopback"]);
  });

  it("Given the browser arrived, even late, Then the next press uses the normal way again", async () => {
    const app = newApp();
    await opener.openExternal(app);
    vi.advanceTimersByTime(20_000);
    reached("o1");
    await opener.openExternal(app);
    vi.advanceTimersByTime(20_000);
    await opener.openExternal(app);
    reached("o3");
    await opener.openExternal(app);
    expect(modes()).toEqual([
      "browser",
      "browser",
      "browser_loopback",
      "browser",
    ]);
  });

  it("Given one app did not arrive, Then another app still opens the normal way", async () => {
    await opener.openExternal(newApp());
    vi.advanceTimersByTime(20_000);
    await opener.openExternal(newApp());
    expect(modes()).toEqual(["browser", "browser"]);
  });

  it("Given an address that is not http(s), Then nothing is opened", async () => {
    wails.OpenApp.mockResolvedValue({ url: "javascript:alert(1)" });
    await expect(opener.openExternal(newApp())).rejects.toThrow();
    expect(openUrl).not.toHaveBeenCalled();
  });
});
