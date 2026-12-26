import "@testing-library/jest-dom/vitest";

import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  afterEach,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from "vitest";

import { ContentShownContext } from "../tool-window/keep-alive/frame-slots";

import type { LocalPagesPort, LocalPageResolveResult } from "./ports";
import {
  WEB_PREVIEW_LIST_POLL_MS,
  WEB_PREVIEW_LOAD_TIMEOUT_MS,
  WebPreviewWindow,
} from "./web-preview-window";

const queryFrame = (name: string) =>
  document.querySelector<HTMLIFrameElement>(`iframe[title="${name}"]`);
const getFrame = (name: string) => {
  const el = queryFrame(name);
  if (!el) throw new Error(`no iframe titled ${name}`);
  return el;
};
const findFrame = (name: string) => waitFor(() => getFrame(name));

beforeAll(() => {
  const win = window as unknown as {
    happyDOM?: { settings: { disableIframePageLoading: boolean } };
  };
  if (win.happyDOM) {
    win.happyDOM.settings.disableIframePageLoading = true;
  }
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

beforeEach(() => {
  vi.clearAllMocks();
});

function createPort(
  overrides: {
    list?: LocalPagesPort["list"];
    resolve?: LocalPagesPort["resolve"];
  } = {},
): LocalPagesPort {
  return {
    list:
      overrides.list ??
      vi.fn().mockResolvedValue([
        { port: 3000, command: "npm run dev" },
        { port: 8080, command: "go run ." },
      ]),
    resolve:
      overrides.resolve ??
      vi.fn(
        async (url: string): Promise<LocalPageResolveResult> => ({
          ok: true,
          url,
          forwarded: false,
        }),
      ),
  };
}

describe("WebPreviewWindow", () => {
  it("Given listening pages from LocalPagesPort.list, Then renders tabs and loads resolved URL directly without preflight", async () => {
    const port = createPort({
      resolve: vi.fn(
        async (): Promise<LocalPageResolveResult> => ({
          ok: true,
          url: "https://pf-3000.example.com/",
          forwarded: true,
        }),
      ),
    });

    render(<WebPreviewWindow port={port} deviceName="build-box" />);

    const tablist = await screen.findByRole("tablist");
    expect(
      within(tablist)
        .getAllByRole("tab")
        .map((t) => t.textContent),
    ).toEqual([":3000 npm run dev", ":8080 go run ."]);

    const frame = await findFrame(":3000 npm run dev");
    expect(frame).toHaveAttribute("src", "https://pf-3000.example.com/");
    expect(
      screen.getByText("build-box · via port forward"),
    ).toBeInTheDocument();
  });

  it("Given empty list, Then shows empty state without calling resolve", async () => {
    const port = createPort({ list: vi.fn().mockResolvedValue([]) });
    render(<WebPreviewWindow port={port} />);

    expect(
      await screen.findByText(/No listening ports yet/),
    ).toBeInTheDocument();
    expect(port.resolve).not.toHaveBeenCalled();
  });

  it("Given resolve returns offline, Then shows device offline with Retry and does not leak raw error", async () => {
    const resolve = vi
      .fn<LocalPagesPort["resolve"]>()
      .mockResolvedValueOnce({ ok: false, kind: "offline" })
      .mockResolvedValueOnce({ ok: true, url: "http://localhost:3000/" });
    const port = createPort({
      list: vi.fn().mockResolvedValue([{ port: 3000, command: "vite" }]),
      resolve,
    });

    render(<WebPreviewWindow port={port} />);

    expect(await screen.findByText(/Device is offline/i)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await findFrame(":3000 vite")).toHaveAttribute(
      "src",
      "http://localhost:3000/",
    );
  });

  it("Given resolve returns not_same_site, Then does not embed and offers Open in new tab", async () => {
    const onOpenExternal = vi.fn();
    const port = createPort({
      list: vi.fn().mockResolvedValue([{ port: 3000, command: "vite" }]),
      resolve: vi.fn().mockResolvedValue({
        ok: false,
        kind: "not_same_site",
        openUrl: "http://192.168.1.5:8080/",
      }),
    });

    render(<WebPreviewWindow port={port} onOpenExternal={onOpenExternal} />);

    expect(await screen.findByText(/different site/i)).toBeInTheDocument();
    expect(queryFrame(":3000 vite")).toBeNull();
    const buttons = screen.getAllByRole("button", { name: "Open in new tab" });
    await userEvent.click(buttons[buttons.length - 1]);
    expect(onOpenExternal).toHaveBeenCalledWith("http://192.168.1.5:8080/");
  });

  it("Given iframe load times out, Then offers Open in new tab via EmbeddedPage", async () => {
    vi.useFakeTimers();
    const onOpenExternal = vi.fn();
    const port = createPort({
      list: vi.fn().mockResolvedValue([{ port: 3000, command: "vite" }]),
    });

    render(<WebPreviewWindow port={port} onOpenExternal={onOpenExternal} />);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(getFrame(":3000 vite")).toBeInTheDocument();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(WEB_PREVIEW_LOAD_TIMEOUT_MS + 100);
    });

    expect(screen.getByText(/did not load/i)).toBeInTheDocument();
    const openBtns = screen.getAllByRole("button", { name: "Open in new tab" });
    expect(openBtns.length).toBeGreaterThan(0);
  });

  describe("宿主不接管标签时，端口清单跟着会话变", () => {
    const flush = (ms = 0) =>
      act(async () => {
        await vi.advanceTimersByTimeAsync(ms);
      });
    const tabs = () => screen.queryAllByRole("tab").map((t) => t.textContent);

    it("Given 打开时没有端口, When 之后启动了开发服务, Then 标签自动出现；When 它停了, Then 说明端口已不在", async () => {
      vi.useFakeTimers();
      const list = vi.fn<LocalPagesPort["list"]>().mockResolvedValue([]);
      render(<WebPreviewWindow port={createPort({ list })} />);
      await flush();
      expect(screen.getByText(/No listening ports yet/)).toBeInTheDocument();

      list.mockResolvedValue([{ port: 3000, command: "vite" }]);
      await flush(WEB_PREVIEW_LIST_POLL_MS);
      expect(tabs()).toEqual([":3000 vite"]);
      const frame = getFrame(":3000 vite");

      await flush(WEB_PREVIEW_LIST_POLL_MS);
      expect(getFrame(":3000 vite")).toBe(frame);

      list.mockResolvedValue([]);
      await flush(WEB_PREVIEW_LIST_POLL_MS);
      expect(queryFrame(":3000 vite")).toBeNull();
      expect(
        screen.getByText(/no longer listening|stopped listening/i),
      ).toBeInTheDocument();
    });

    it("Given 设备离线, When 宿主换上连好的端口, Then 不用点重试就列出来", async () => {
      vi.useFakeTimers();
      const offline = createPort({
        list: vi
          .fn()
          .mockRejectedValue(
            Object.assign(new Error("x"), { kind: "offline" }),
          ),
      });
      const { rerender } = render(<WebPreviewWindow port={offline} />);
      await flush();
      expect(screen.getByText(/Device is offline/i)).toBeInTheDocument();

      rerender(<WebPreviewWindow port={createPort()} />);
      await flush();
      expect(tabs()).toEqual([":3000 npm run dev", ":8080 go run ."]);
    });

    it("Given 已有标签, When 后台重列失败, Then 标签与页面都留着", async () => {
      vi.useFakeTimers();
      const list = vi
        .fn<LocalPagesPort["list"]>()
        .mockResolvedValueOnce([{ port: 3000, command: "vite" }])
        .mockRejectedValue(new Error("boom"));
      render(<WebPreviewWindow port={createPort({ list })} />);
      await flush();
      const frame = getFrame(":3000 vite");

      await flush(WEB_PREVIEW_LIST_POLL_MS);
      expect(list).toHaveBeenCalledTimes(2);
      expect(tabs()).toEqual([":3000 vite"]);
      expect(getFrame(":3000 vite")).toBe(frame);
    });

    it("Given 上一次还没答完, When 到了下一次, Then 不叠加请求；When 窗口看不见, Then 停止重列，恢复可见立刻重列", async () => {
      vi.useFakeTimers();
      const list = vi
        .fn<LocalPagesPort["list"]>()
        .mockReturnValueOnce(new Promise(() => {}))
        .mockResolvedValue([]);
      const port = createPort({ list });
      const view = (shown: boolean) => (
        <ContentShownContext.Provider value={shown}>
          <WebPreviewWindow port={port} />
        </ContentShownContext.Provider>
      );
      const { rerender } = render(view(true));
      await flush(WEB_PREVIEW_LIST_POLL_MS * 3);
      expect(list).toHaveBeenCalledTimes(1);

      rerender(view(false));
      await flush(WEB_PREVIEW_LIST_POLL_MS * 3);
      expect(list).toHaveBeenCalledTimes(1);

      rerender(view(true));
      await flush();
      expect(list).toHaveBeenCalledTimes(2);
    });
  });
});
