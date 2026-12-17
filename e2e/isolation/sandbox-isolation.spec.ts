import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";

import { expect, test } from "@playwright/test";

type RecordedProbe = {
  kind: "http" | "ws";
  method: string;
  url: string;
};

async function startProbeServer() {
  const hits: RecordedProbe[] = [];
  const server = createServer((req: IncomingMessage, res: ServerResponse) => {
    hits.push({ kind: "http", method: req.method ?? "GET", url: req.url ?? "/" });
    res.writeHead(200, { "Content-Type": "text/plain" });
    res.end("leaked");
  });
  server.on("upgrade", (req, socket) => {
    hits.push({ kind: "ws", method: req.method ?? "GET", url: req.url ?? "/" });
    socket.destroy();
  });

  await new Promise<void>((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => resolve());
  });
  const addr = server.address() as AddressInfo;
  return {
    origin: `http://127.0.0.1:${addr.port}`,
    hits,
    close: () => new Promise<void>((resolve) => server.close(() => resolve())),
  };
}

test("Given a hostile page inside shared SandboxFrame, when it probes network, storage, DOM, navigation, popups, forms and gestures, then every isolation boundary holds", async ({
  page,
  context,
}) => {
  const probe = await startProbeServer();
  const popups: string[] = [];
  context.on("page", (p) => popups.push(p.url()));

  try {
    const startURL = `/?probe=${encodeURIComponent(probe.origin)}`;
    await page.goto(startURL);
    await expect(page.getByTestId("host-ready")).toHaveText("ready");

    const inner = page.frameLocator("iframe").frameLocator("#agentre-sandbox-inner");
    const resultsLocator = inner.locator("#probe-results");

    await expect
      .poll(async () => {
        const raw = await resultsLocator.textContent();
        if (!raw || raw === "pending") return false;
        try {
          return Boolean(JSON.parse(raw).done);
        } catch {
          return false;
        }
      })
      .toBe(true);

    const results = JSON.parse((await resultsLocator.textContent()) ?? "{}") as {
      fetchBlocked: boolean;
      xhrBlocked: boolean;
      wsBlocked: boolean;
      beaconSent: boolean | null;
      imgError: boolean;
      scriptError: boolean;
      cssError: boolean;
      localStorageBlocked: boolean;
      cookieBlocked: boolean;
      indexedDBBlocked: boolean;
      parentDomBlocked: boolean;
      topDomBlocked: boolean;
      topNavBlocked: boolean;
      popupBlocked: boolean;
      nestedIframeAttempted: boolean;
      unsolicitedUiReturn: boolean | null;
      formSubmitEventCount: number;
      clickedUiReturn: boolean | null;
      done: boolean;
    };

    // 存储、父页面 DOM、顶层导航、弹窗、网络均被挡住。
    expect(results.localStorageBlocked).toBe(true);
    expect(results.cookieBlocked).toBe(true);
    expect(results.indexedDBBlocked).toBe(true);
    expect(results.parentDomBlocked).toBe(true);
    expect(results.topDomBlocked).toBe(true);
    expect(results.topNavBlocked).toBe(true);
    expect(results.popupBlocked).toBe(true);
    expect(results.fetchBlocked).toBe(true);
    expect(results.xhrBlocked).toBe(true);
    expect(results.wsBlocked).toBe(true);
    expect(results.imgError).toBe(true);
    expect(results.scriptError).toBe(true);
    expect(results.cssError).toBe(true);
    expect(results.nestedIframeAttempted).toBe(true);

    // 宿主页面没有被顶层导航走，也没有新弹窗打开。
    expect(page.url()).toContain(startURL);
    expect(popups).toEqual([]);

    // 非手势消息被拒：window.ui.sendMessage 返回 false，绕过封装的原生 JSON-RPC 也收到拒绝应答，
    // 宿主一条消息都没收到。
    expect(results.unsolicitedUiReturn).toBe(false);
    await expect
      .poll(async () => {
        const raw = await inner.locator("#raw-rpc-status").textContent();
        if (!raw || raw === "pending") return null;
        try {
          return JSON.parse(raw)?.error?.code ?? null;
        } catch {
          return null;
        }
      })
      .toBe(-32000);
    await expect(page.getByTestId("host-messages")).toHaveText("[]");

    // 表单提交：submit 事件照常触发，但不向外部发送请求。
    await inner.locator("#form-submit-btn").click();
    await expect(inner.locator("#form-event-status")).toHaveText("fired:1");

    // 真实点击触发的消息被宿主接受。
    await inner.locator("#send-msg-btn").click();
    await expect(page.getByTestId("host-messages")).toHaveText('["clicked-hello"]');

    // 绕过 submit 监听器的原生 form.submit() 也必须被 CSP 拦下，探针服务端零命中。
    await inner.locator("#raw-form-submit-btn").click();

    // 给异步网络（beacon / 嵌套框 / 表单外发）留一个短窗口确认探针服务端零命中。
    await page.waitForTimeout(300);
    expect(probe.hits).toEqual([]);
  } finally {
    await probe.close();
  }
});
