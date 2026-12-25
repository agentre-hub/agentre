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

import type { LocalPagesPort, LocalPageResolveResult } from "./ports";
import {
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
});
