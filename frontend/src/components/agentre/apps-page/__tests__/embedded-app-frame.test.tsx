import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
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

const wailsMocks = vi.hoisted(() => ({
  OpenApp: vi.fn(),
}));

const entryOpened = vi.hoisted(
  () => new Set<(payload: { openId: string }) => void>(),
);

const toastError = vi.hoisted(() => vi.fn());

vi.mock("sonner", () => ({ toast: { error: toastError } }));
vi.mock("../../../../../wailsjs/go/app/App", () => wailsMocks);
vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: (event: string, cb: (payload: { openId: string }) => void) => {
    if (event !== "apps:entry-opened") return () => {};
    entryOpened.add(cb);
    return () => entryOpened.delete(cb);
  },
}));

import {
  PROGRAM_APP_IFRAME_SANDBOX,
  type AppView,
} from "@agentre-hub/agentre-ui";

import { EmbeddedAppFrame } from "../embedded-app-frame";

function makeApp(overrides: Partial<AppView> = {}): AppView {
  return {
    id: "notes-app",
    name: "Notes App",
    kind: "program",
    state: "running",
    deviceFingerprint: "sha256:local-fp",
    deviceName: "This Mac",
    deviceOnline: true,
    source: { type: "directory", directory: "/Users/me/notes" },
    ...overrides,
  };
}

beforeAll(() => {
  // happy-dom 默认真去加载 iframe 的 src：测试不碰网络。
  const happyDOM = (
    window as unknown as {
      happyDOM?: { settings?: { disableIframePageLoading?: boolean } };
    }
  ).happyDOM;
  if (happyDOM?.settings) {
    happyDOM.settings.disableIframePageLoading = true;
  }
});

beforeEach(() => {
  vi.clearAllMocks();
});

describe("EmbeddedAppFrame", () => {
  it("Given a running program app, When mounted, Then it calls OpenApp and renders a sandboxed iframe to the returned address", async () => {
    wailsMocks.OpenApp.mockResolvedValue({
      kind: "program",
      url: "http://127.0.0.1:43120/app/",
      isRemote: false,
    });
    const onOpenExternal = vi.fn();

    render(
      <EmbeddedAppFrame app={makeApp()} onOpenExternal={onOpenExternal} />,
    );

    expect(wailsMocks.OpenApp).toHaveBeenCalledWith(
      "notes-app",
      "sha256:local-fp",
      "embed",
    );

    const frame = await screen.findByTitle("Notes App");
    expect(frame.tagName).toBe("IFRAME");
    expect(frame).toHaveAttribute("src", "http://127.0.0.1:43120/app/");
    expect(frame).toHaveAttribute("sandbox", PROGRAM_APP_IFRAME_SANDBOX);
    expect(PROGRAM_APP_IFRAME_SANDBOX).toContain("allow-scripts");
    expect(PROGRAM_APP_IFRAME_SANDBOX).toContain("allow-forms");
    expect(PROGRAM_APP_IFRAME_SANDBOX).toContain("allow-same-origin");
    expect(PROGRAM_APP_IFRAME_SANDBOX).toContain("allow-popups");

    // 内嵌框的地址只能用一次、浏览器里也打不开：交给浏览器的要另取。
    wailsMocks.OpenApp.mockResolvedValue({
      kind: "program",
      url: "http://app-1.localhost:43120/__agentre/open?ticket=b",
    });
    const openBtn = screen.getByRole("button", { name: /浏览器|browser/i });
    await userEvent.click(openBtn);
    expect(wailsMocks.OpenApp).toHaveBeenLastCalledWith(
      "notes-app",
      "sha256:local-fp",
      "browser",
    );
    expect(onOpenExternal).toHaveBeenCalledWith(
      "http://app-1.localhost:43120/__agentre/open?ticket=b",
    );
    expect(screen.getByTitle("Notes App")).toBe(frame);
  });

  it("Given OpenApp fails with an agentre-app error, When rendered, Then it shows a localized message without raw prefix and supports Retry", async () => {
    wailsMocks.OpenApp.mockRejectedValueOnce(
      new Error("agentre-app:app_device_offline dial tcp 10.0.0.5:7456 failed"),
    ).mockResolvedValueOnce({
      kind: "program",
      url: "http://127.0.0.1:52001/",
      isRemote: true,
    });

    render(<EmbeddedAppFrame app={makeApp()} onOpenExternal={vi.fn()} />);

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).not.toContain("agentre-app:");
    expect(alert.textContent).not.toContain("10.0.0.5");

    await userEvent.click(screen.getByRole("button", { name: /重试|retry/i }));
    const frame = await screen.findByTitle("Notes App");
    expect(frame).toHaveAttribute("src", "http://127.0.0.1:52001/");
  });

  it("Given OpenApp returns a non-http(s) URL, When rendered, Then it refuses to mount the iframe and shows an alert", async () => {
    wailsMocks.OpenApp.mockResolvedValue({
      kind: "program",
      url: "javascript:alert(1)",
    });

    render(<EmbeddedAppFrame app={makeApp()} onOpenExternal={vi.fn()} />);

    await screen.findByRole("alert");
    expect(screen.queryByTitle("Notes App")).toBeNull();
  });

  it("Given reload is clicked, When iframe is already loaded, Then OpenApp is re-invoked", async () => {
    wailsMocks.OpenApp.mockResolvedValue({
      kind: "program",
      url: "http://127.0.0.1:43120/",
    });

    render(<EmbeddedAppFrame app={makeApp()} onOpenExternal={vi.fn()} />);
    await screen.findByTitle("Notes App");
    expect(wailsMocks.OpenApp).toHaveBeenCalledTimes(1);

    await userEvent.click(
      screen.getByRole("button", { name: /重新加载|reload/i }),
    );
    await waitFor(() => expect(wailsMocks.OpenApp).toHaveBeenCalledTimes(2));
  });

  it("Given a remote program app with a composite id, When mounted, Then OpenApp receives the decoded raw id and deviceFingerprint", async () => {
    wailsMocks.OpenApp.mockResolvedValue({
      kind: "program",
      url: "http://127.0.0.1:52002/",
      isRemote: true,
    });

    render(
      <EmbeddedAppFrame
        app={makeApp({
          id: "sha256:dev-remote::notes-app",
          deviceFingerprint: "sha256:dev-remote",
        })}
        onOpenExternal={vi.fn()}
      />,
    );

    expect(wailsMocks.OpenApp).toHaveBeenCalledWith(
      "notes-app",
      "sha256:dev-remote",
      "embed",
    );
    expect(await screen.findByTitle("Notes App")).toHaveAttribute(
      "src",
      "http://127.0.0.1:52002/",
    );
  });
});

describe("EmbeddedAppFrame when the window cannot show the app", () => {
  const cannotEmbed = /没法在窗口里显示|can't show the app inside/i;

  function opens(url: string, openId: string) {
    return { kind: "program", url, openId };
  }

  function entryReached(openId: string) {
    act(() => entryOpened.forEach((cb) => cb({ openId })));
  }

  // happy-dom 不加载 iframe，也就没有 contentWindow。
  function windowOf(frame: HTMLIFrameElement): Window {
    const contentWindow = {} as Window;
    Object.defineProperty(frame, "contentWindow", { value: contentWindow });
    return contentWindow;
  }

  function sessionRequired(
    source: Window | null,
    origin = "http://a.localhost:1",
  ) {
    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          data: { type: "agentre:app-session-required" },
          origin,
          source,
        }),
      );
    });
  }

  async function mountFrame(onOpenExternal = vi.fn()) {
    render(
      <EmbeddedAppFrame app={makeApp()} onOpenExternal={onOpenExternal} />,
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    return screen.getByTitle<HTMLIFrameElement>("Notes App");
  }

  beforeEach(() => {
    vi.useFakeTimers();
    entryOpened.clear();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("Given the entry is reached in time, When the app itself loads slowly, Then no fallback appears", async () => {
    wailsMocks.OpenApp.mockResolvedValue(opens("http://a.localhost:1/", "o1"));
    const frame = await mountFrame();
    act(() => vi.advanceTimersByTime(9_000));
    entryReached("o1");
    act(() => vi.advanceTimersByTime(60_000));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(frame).toBeVisible();
  });

  it("Given nothing reaches the entry within 10 seconds, Then Open in browser is offered, and a late arrival restores the same frame", async () => {
    wailsMocks.OpenApp.mockResolvedValue(opens("http://a.localhost:1/", "o1"));
    const onOpenExternal = vi.fn();
    const frame = await mountFrame(onOpenExternal);
    act(() => vi.advanceTimersByTime(9_999));
    expect(screen.queryByRole("alert")).toBeNull();
    entryReached("someone-else");
    act(() => vi.advanceTimersByTime(1));
    expect(screen.getByRole("alert")).toHaveTextContent(cannotEmbed);
    expect(frame).not.toBeVisible();

    wailsMocks.OpenApp.mockResolvedValue(opens("http://b.localhost:1/", "o2"));
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /浏览器|browser/i }));
    });
    expect(onOpenExternal).toHaveBeenCalledWith("http://b.localhost:1/");

    entryReached("o1");
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByTitle("Notes App")).toBe(frame);
    expect(frame).toBeVisible();
  });

  it("Given this computer cannot embed, When opened, Then Open in browser is offered right away", async () => {
    wailsMocks.OpenApp.mockRejectedValueOnce(
      new Error("agentre-app:app_cannot_embed nope"),
    );
    const onOpenExternal = vi.fn();
    render(
      <EmbeddedAppFrame app={makeApp()} onOpenExternal={onOpenExternal} />,
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(screen.getByRole("alert")).toHaveTextContent(cannotEmbed);
    wailsMocks.OpenApp.mockResolvedValue(opens("http://127.0.0.1:1/", "o2"));
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /浏览器|browser/i }));
    });
    expect(onOpenExternal).toHaveBeenCalledWith("http://127.0.0.1:1/");
  });

  it("Given the session ended, When the frame says so, Then a new address is fetched once; failing again falls back", async () => {
    wailsMocks.OpenApp.mockResolvedValueOnce(
      opens("http://a.localhost:1/", "o1"),
    ).mockResolvedValue(opens("http://b.localhost:1/", "o2"));
    const frame = await mountFrame();
    entryReached("o1");
    sessionRequired(window);
    sessionRequired(null);
    expect(wailsMocks.OpenApp).toHaveBeenCalledTimes(1);

    sessionRequired(windowOf(frame));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(wailsMocks.OpenApp).toHaveBeenCalledTimes(2);
    const next = screen.getByTitle<HTMLIFrameElement>("Notes App");
    expect(next).toHaveAttribute("src", "http://b.localhost:1/");
    entryReached("o2");

    sessionRequired(windowOf(next), "http://b.localhost:1");
    expect(wailsMocks.OpenApp).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("alert")).toHaveTextContent(cannotEmbed);
  });

  it("Given opening in the browser fails, Then a localized message is shown and the frame stays", async () => {
    wailsMocks.OpenApp.mockResolvedValueOnce(
      opens("http://a.localhost:1/", "o1"),
    ).mockRejectedValue(new Error("agentre-app:app_not_running raw detail"));
    const onOpenExternal = vi.fn();
    const frame = await mountFrame(onOpenExternal);
    entryReached("o1");
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /浏览器|browser/i }));
    });
    expect(onOpenExternal).not.toHaveBeenCalled();
    expect(toastError).toHaveBeenCalledTimes(1);
    expect(toastError.mock.calls[0][0]).not.toContain("raw detail");
    expect(screen.getByTitle("Notes App")).toBe(frame);
  });

  it("Given the browser did not arrive within 10 seconds, When Open is pressed again, Then it goes through 127.0.0.1", async () => {
    wailsMocks.OpenApp.mockRejectedValueOnce(
      new Error("agentre-app:app_cannot_embed nope"),
    ).mockResolvedValue(opens("http://a.localhost:1/", "b1"));
    const onOpenExternal = vi.fn();
    render(
      <EmbeddedAppFrame
        app={makeApp({ id: "never-arrives" })}
        onOpenExternal={onOpenExternal}
      />,
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    const press = () =>
      act(async () => {
        fireEvent.click(
          screen.getByRole("button", { name: /浏览器|browser/i }),
        );
      });
    await press();
    act(() => vi.advanceTimersByTime(10_000));
    expect(onOpenExternal).toHaveBeenCalledTimes(1);
    await press();
    expect(wailsMocks.OpenApp.mock.calls.map((call) => call[2])).toEqual([
      "embed",
      "browser",
      "browser_loopback",
    ]);
    expect(onOpenExternal).toHaveBeenCalledTimes(2);
  });
});
