import * as React from "react";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ListTree, Monitor } from "lucide-react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  KeepAlive,
  KeepAliveProvider,
  ToolWindowLayout,
  ToolWindowTitleBarSlot,
  createToolWindowLayoutStore,
  type ToolWindowDefinition,
  type ToolWindowLayoutProps,
  type ToolWindowLayoutStore,
} from "../../index";

import { FrameSlotsContext, useContentVisible } from "./frame-slots";

const FIVE_MINUTES = 5 * 60 * 1000;

const OUTLINE: ToolWindowDefinition = {
  id: "outline",
  label: "Outline",
  icon: ListTree,
  content: <button type="button">outline item</button>,
};

function appWindow(
  device: string,
  over: Partial<ToolWindowDefinition> = {},
): ToolWindowDefinition {
  return {
    id: "app:vnc",
    label: "Remote desktop",
    icon: Monitor,
    keepAlive: { key: `app:vnc@${device}`, idleMs: FIVE_MINUTES },
    content: <iframe title={`desktop on ${device}`} />,
    ...over,
  };
}

let store: ToolWindowLayoutStore;

function newStore() {
  return createToolWindowLayoutStore({
    storage: null,
    layoutKey: "layout",
    defaults: {
      windows: [{ id: "outline", slot: "rightTop" }],
      shown: {},
    },
  });
}

beforeEach(() => {
  (
    window as unknown as {
      happyDOM: { settings: { disableIframePageLoading: boolean } };
    }
  ).happyDOM.settings.disableIframePageLoading = true;
  store = newStore();
  store.getState().moveTo("app:vnc", "rightBottom");
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

function layout(
  windows: ToolWindowDefinition[],
  props: Partial<ToolWindowLayoutProps> = {},
) {
  return (
    <ToolWindowLayout store={store} windows={windows} {...props}>
      <main>
        <div contentEditable role="textbox" suppressContentEditableWarning />
        <button type="button">editor action</button>
      </main>
    </ToolWindowLayout>
  );
}

const frame = (device: string) =>
  document.querySelector<HTMLIFrameElement>(
    `iframe[title="desktop on ${device}"]`,
  );
const region = (name: string) => screen.getByRole("region", { name });
const ring = (name: string) =>
  region(name).querySelector("[data-tool-window-focus-ring]");
/** 内容不在画面上：看不见、焦点进不去、读屏也读不到。 */
const isParked = (el: Element | null) =>
  el?.closest("[inert]") !== null &&
  getComputedStyle(el as Element).visibility === "hidden";

/** iframe 一换父节点就重新加载：从此刻起它自己和它的祖先都不许再被摘下或搬动。 */
function watchForMoves(el: Element) {
  const observer = new MutationObserver(() => {});
  observer.observe(document.body, { childList: true, subtree: true });
  return () =>
    observer
      .takeRecords()
      .some((r) => [...r.removedNodes].some((n) => n.contains(el)));
}

describe("kept-alive tool window content", () => {
  it("Given an embedded app, When it goes docked → float → maximized → restored → another slot, Then its iframe is never detached or replaced", () => {
    render(layout([OUTLINE, appWindow("mac")]));
    const el = frame("mac")!;
    expect(isParked(el)).toBe(false);
    const wasMoved = watchForMoves(el);

    act(() => store.getState().setMode("app:vnc", "float"));
    expect(region("Remote desktop")).toHaveAttribute("data-floating", "true");
    act(() => store.getState().toggleMaximize("app:vnc"));
    expect(region("Remote desktop")).toHaveAttribute("data-maximized", "true");
    act(() => store.getState().toggleMaximize("app:vnc"));
    act(() => store.getState().setMode("app:vnc", "pinned"));
    act(() => store.getState().moveTo("app:vnc", "bottomRight"));

    expect(wasMoved()).toBe(false);
    expect(frame("mac")).toBe(el);
    expect(document.querySelectorAll("iframe")).toHaveLength(1);
    expect(isParked(el)).toBe(false);
  });

  it("Given a hidden app, When it is reopened within 5 minutes, Then it is the same live instance; after 5 minutes it is gone and reopening starts a new one", () => {
    vi.useFakeTimers();
    render(layout([OUTLINE, appWindow("mac")]));
    const el = frame("mac")!;

    act(() => store.getState().hide("app:vnc"));
    expect(frame("mac")).toBe(el);
    expect(isParked(el)).toBe(true);
    act(() => vi.advanceTimersByTime(FIVE_MINUTES - 1000));
    act(() => store.getState().show("app:vnc"));
    expect(frame("mac")).toBe(el);
    expect(isParked(el)).toBe(false);
    // 回到画面上就不再计时。
    act(() => vi.advanceTimersByTime(FIVE_MINUTES * 2));
    expect(frame("mac")).toBe(el);

    act(() => store.getState().hide("app:vnc"));
    act(() => vi.advanceTimersByTime(FIVE_MINUTES));
    expect(frame("mac")).toBeNull();
    act(() => store.getState().show("app:vnc"));
    expect(frame("mac")).not.toBeNull();
    expect(frame("mac")).not.toBe(el);
  });

  it("Given a session on another device is opened, Then that device's panel shows; coming back within 5 minutes reuses the first one, and each is dropped on its own clock", () => {
    vi.useFakeTimers();
    const view = render(layout([appWindow("mac")]));
    const mac = frame("mac")!;

    view.rerender(layout([appWindow("linux")]));
    const linux = frame("linux")!;
    expect(isParked(mac)).toBe(true);
    expect(isParked(linux)).toBe(false);

    act(() => vi.advanceTimersByTime(FIVE_MINUTES - 1000));
    view.rerender(layout([appWindow("mac")]));
    expect(frame("mac")).toBe(mac);
    expect(isParked(mac)).toBe(false);
    expect(isParked(linux)).toBe(true);

    act(() => vi.advanceTimersByTime(FIVE_MINUTES));
    expect(frame("linux")).toBeNull();
    expect(frame("mac")).toBe(mac);
  });

  it("Given no idle limit, Then hidden content lives as long as the host lists the window and not longer", async () => {
    const win = appWindow("mac", { keepAlive: { key: "app:vnc@mac" } });
    const view = render(layout([win]));
    const el = frame("mac")!;
    vi.useFakeTimers();
    act(() => store.getState().hide("app:vnc"));
    act(() => vi.advanceTimersByTime(FIVE_MINUTES * 100));
    expect(frame("mac")).toBe(el);

    view.rerender(layout([]));
    await act(async () => {});
    expect(frame("mac")).toBeNull();
  });

  it("Given a listed window that was never shown, Then nothing is started for it", () => {
    store.getState().hide("app:vnc");
    render(layout([appWindow("mac", { keepAlive: { key: "app:vnc@mac" } })]));
    expect(frame("mac")).toBeNull();
  });

  it("Given StrictMode, Then there is one instance, it still expires, and unmounting leaves no timer behind", () => {
    vi.useFakeTimers();
    const view = render(
      <React.StrictMode>{layout([appWindow("mac")])}</React.StrictMode>,
    );
    expect(document.querySelectorAll("iframe")).toHaveLength(1);
    act(() => store.getState().hide("app:vnc"));
    expect(frame("mac")).not.toBeNull();
    act(() => vi.advanceTimersByTime(FIVE_MINUTES));
    expect(frame("mac")).toBeNull();

    act(() => store.getState().show("app:vnc"));
    act(() => store.getState().hide("app:vnc"));
    view.unmount();
    expect(vi.getTimerCount()).toBe(0);
  });

  it("Given new content for the same key, Then the live instance is updated in place", () => {
    const content = (label: string) => (
      <div>
        <iframe title="desktop on mac" />
        {label}
      </div>
    );
    const view = render(layout([appWindow("mac", { content: content("a") })]));
    const el = frame("mac")!;
    view.rerender(layout([appWindow("mac", { content: content("b") })]));
    expect(screen.getByText("b")).toContainElement(el);
  });
});

describe("one layer above several conversations", () => {
  const other = newStore();
  beforeEach(() => other.getState().moveTo("app:vnc", "rightBottom"));

  function conversations(
    panels: Array<{ id: string; active: boolean; device?: string }>,
  ) {
    return (
      <KeepAliveProvider>
        {panels.map((p) => (
          <section key={p.id} aria-label={p.id}>
            <ToolWindowLayout
              store={p.id === "A" ? store : other}
              active={p.active}
              windows={[appWindow(p.device ?? "mac")]}
            >
              <main />
            </ToolWindowLayout>
          </section>
        ))}
      </KeepAliveProvider>
    );
  }

  it("Given two conversations on the same device, When the user switches between them and then closes the first, Then both use the same live instance", () => {
    const view = render(conversations([{ id: "A", active: true }]));
    const el = frame("mac")!;
    const wasMoved = watchForMoves(el);
    view.rerender(
      conversations([
        { id: "A", active: false },
        { id: "B", active: true },
      ]),
    );
    view.rerender(conversations([{ id: "B", active: true }]));
    expect(wasMoved()).toBe(false);
    expect(frame("mac")).toBe(el);
    expect(isParked(el)).toBe(false);
  });

  it("Given a conversation whose panel is mounted but off screen, Then its app is parked and dropped after 5 minutes, and starts again when the user returns", () => {
    vi.useFakeTimers();
    const view = render(conversations([{ id: "A", active: true }]));
    const el = frame("mac")!;
    view.rerender(conversations([{ id: "A", active: false }]));
    expect(isParked(el)).toBe(true);
    act(() => vi.advanceTimersByTime(FIVE_MINUTES));
    expect(frame("mac")).toBeNull();
    view.rerender(conversations([{ id: "A", active: true }]));
    expect(frame("mac")).not.toBeNull();
  });

  it("Given the same key on screen twice, Then the one shown last has it and the other offers to show it there instead", async () => {
    const user = userEvent.setup();
    render(
      conversations([
        { id: "A", active: true },
        { id: "B", active: true },
      ]),
    );
    const el = frame("mac")!;
    expect(document.querySelectorAll("iframe")).toHaveLength(1);
    const a = within(screen.getByRole("region", { name: "A" }));
    const b = within(screen.getByRole("region", { name: "B" }));
    expect(b.queryByRole("button", { name: "Show here" })).toBeNull();

    await user.click(a.getByRole("button", { name: "Show here" }));
    expect(frame("mac")).toBe(el);
    expect(a.queryByRole("button", { name: "Show here" })).toBeNull();
    expect(b.getByRole("button", { name: "Show here" })).toBeInTheDocument();
  });
});

describe("a tool window and its kept-alive content behave as one", () => {
  const content = (
    <>
      <ToolWindowTitleBarSlot>
        <span>mac.local</span>
      </ToolWindowTitleBarSlot>
      <button type="button">first control</button>
      <button type="button">last control</button>
    </>
  );
  const windows = () => [OUTLINE, appWindow("mac", { content })];

  it("Given content with its own title bar part, Then it is in the title bar of whichever frame shows it", () => {
    render(layout(windows()));
    const titleBar = () =>
      region("Remote desktop").querySelector("[data-tool-window-title-bar]");
    expect(titleBar()).toHaveTextContent("mac.local");
    act(() => store.getState().setMode("app:vnc", "float"));
    expect(titleBar()).toHaveTextContent("mac.local");
    expect(screen.getAllByText("mac.local")).toHaveLength(1);
  });

  it("Given focus inside the content, Then its window has the focus ring and the window shortcuts work; focus leaving clears the ring", () => {
    render(
      layout(windows(), {
        shortcuts: {
          matchFocused: (e) =>
            e.key === "F9" ? "hide" : e.key === "Escape" ? "returnFocus" : null,
          toggleLabel: () => "",
          actionLabel: () => "",
        },
      }),
    );
    const control = screen.getByRole("button", { name: "first control" });
    act(() => control.focus());
    expect(ring("Remote desktop")).not.toBeNull();
    act(() => control.blur());
    expect(ring("Remote desktop")).toBeNull();

    act(() => control.focus());
    fireEvent.keyDown(control, { key: "Escape" });
    expect(screen.getByRole("textbox")).toHaveFocus();
    expect(ring("Remote desktop")).toBeNull();

    act(() => control.focus());
    fireEvent.keyDown(control, { key: "F9" });
    expect(screen.queryByRole("region", { name: "Remote desktop" })).toBeNull();
  });

  it("Given the parent page only sees a window blur, When focus enters the kept-alive iframe, Then its window gets the ring", () => {
    act(() => store.getState().show("outline"));
    render(layout([OUTLINE, appWindow("mac")]));
    vi.spyOn(document, "activeElement", "get").mockReturnValue(frame("mac"));
    act(() => void window.dispatchEvent(new Event("blur")));
    expect(ring("Remote desktop")).not.toBeNull();
    expect(ring("Outline")).toBeNull();
  });

  it("Given two kept-alive iframes, When focus goes straight from one into the other, which fires no event here, Then the ring follows it", () => {
    vi.useFakeTimers();
    const other: ToolWindowDefinition = {
      ...OUTLINE,
      content: <iframe title="desktop on linux" />,
    };
    act(() => store.getState().show("outline"));
    render(layout([other, appWindow("mac")]));
    const active = vi.spyOn(document, "activeElement", "get");
    active.mockReturnValue(frame("mac"));
    act(() => void window.dispatchEvent(new Event("blur")));
    act(() => vi.advanceTimersByTime(10));
    expect(ring("Remote desktop")).not.toBeNull();
    active.mockReturnValue(frame("linux"));
    act(() => vi.advanceTimersByTime(1000));
    expect(ring("Outline")).not.toBeNull();
    expect(ring("Remote desktop")).toBeNull();
  });

  it("Given focus stays in the content while its window is maximized, Then the new frame has the ring", () => {
    render(layout(windows()));
    act(() => screen.getByRole("button", { name: "first control" }).focus());
    act(() => store.getState().setMode("app:vnc", "float"));
    expect(screen.getByRole("button", { name: "first control" })).toHaveFocus();
    expect(ring("Remote desktop")).not.toBeNull();
  });

  it("Given the pointer over the content, Then its window counts as hovered, also after it changes place under the pointer", async () => {
    const user = userEvent.setup();
    render(layout(windows()));
    const active = () => region("Remote desktop").dataset.contentHovered;
    expect(active()).toBeUndefined();
    await user.hover(screen.getByRole("button", { name: "first control" }));
    expect(active()).toBe("true");
    act(() => store.getState().setMode("app:vnc", "float"));
    expect(active()).toBe("true");
    await user.hover(screen.getByRole("button", { name: "editor action" }));
    expect(active()).toBeUndefined();
  });

  it("Given auto-hide windows, When focus moves into the content, Then its own window stays and the other one closes", () => {
    act(() => {
      store.getState().show("outline");
      store.getState().setMode("outline", "autoHide");
      store.getState().setMode("app:vnc", "autoHide");
    });
    render(layout(windows()));
    act(() => screen.getByRole("button", { name: "first control" }).focus());
    expect(store.getState().shown.rightBottom).toBe("app:vnc");
    expect(store.getState().shown.rightTop).toBeNull();
  });

  it("Given the keyboard, Then Tab goes title bar → content → what follows the window, and Shift+Tab goes back the same way", async () => {
    const user = userEvent.setup();
    render(layout(windows()));
    const hide = within(region("Remote desktop")).getByRole("button", {
      name: "Hide",
    });
    const first = screen.getByRole("button", { name: "first control" });
    const last = screen.getByRole("button", { name: "last control" });
    act(() => hide.focus());
    await user.tab();
    expect(first).toHaveFocus();
    await user.tab();
    expect(last).toHaveFocus();
    await user.tab();
    const after = document.activeElement as HTMLElement;
    expect(
      within(screen.getByRole("toolbar")).getAllByRole("button"),
    ).toContain(after);
    await user.tab({ shift: true });
    expect(last).toHaveFocus();
    await user.tab({ shift: true });
    expect(first).toHaveFocus();
    await user.tab({ shift: true });
    expect(hide).toHaveFocus();
  });

  it("Given content that is not on screen, Then Tab never lands in it", async () => {
    const user = userEvent.setup();
    render(layout(windows()));
    act(() => store.getState().hide("app:vnc"));
    for (let i = 0; i < 20; i++) {
      await user.tab();
      expect(document.activeElement).not.toBe(
        screen.getByText("first control"),
      );
      expect(document.activeElement).not.toBe(screen.getByText("last control"));
    }
  });

  it("Given a window, Then assistive tech finds the content under it", () => {
    render(layout(windows()));
    const owned = region("Remote desktop")
      .querySelector("[aria-owns]")!
      .getAttribute("aria-owns")!;
    expect(document.getElementById(owned)).toContainElement(
      screen.getByRole("button", { name: "first control" }),
    );
  });
});

describe("placement", () => {
  /** 按标记给元素派矩形；测试改这张表就等于布局变了。 */
  let rects: Record<string, [number, number, number, number]>;
  beforeEach(() => {
    rects = { slot: [604, 32, 292, 400] };
    vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(
      function (this: Element) {
        const key = this.matches("[aria-owns]")
          ? "slot"
          : this.matches('[data-tool-window="outline"]')
            ? "outline"
            : "";
        const [x, y, w, h] = rects[key] ?? [0, 0, 0, 0];
        return new DOMRect(x, y, w, h);
      },
    );
  });
  const box = () => {
    const s = frame("mac")!.closest<HTMLElement>(
      "[data-keep-alive-item]",
    )!.style;
    return [s.left, s.top, s.width, s.height];
  };

  it("Given a docked app, Then it covers its slot and follows it through a divider drag", () => {
    vi.useFakeTimers();
    render(layout([appWindow("mac")]));
    expect(box()).toEqual(["604px", "32px", "292px", "400px"]);

    const divider = screen.getByRole("separator", {
      name: "Resize right tool windows",
    });
    fireEvent.pointerDown(divider, { button: 0, clientX: 600 });
    rects.slot = [504, 32, 392, 400];
    fireEvent.pointerMove(document, { clientX: 500, buttons: 1 });
    act(() => vi.advanceTimersByTime(50));
    expect(box()).toEqual(["504px", "32px", "392px", "400px"]);
  });

  it("Given a drag that started outside the content, Then the content lets the pointer through until it ends; a press inside it does not", () => {
    render(layout([appWindow("mac", { content: <button>control</button> })]));
    const control = screen.getByRole("button", { name: "control" });
    const passes = () =>
      control.closest('[style*="pointer-events: none"]') !== null;
    fireEvent.pointerDown(screen.getByText("editor action"), { button: 0 });
    expect(passes()).toBe(true);
    fireEvent.pointerUp(document);
    expect(passes()).toBe(false);
    fireEvent.pointerDown(control, { button: 0 });
    expect(passes()).toBe(false);
  });

  it("Given another window floating over a docked app, Then that part of the app is cut away, and comes back when the float is gone", () => {
    vi.useFakeTimers();
    act(() => {
      store.getState().show("outline");
      store.getState().setMode("outline", "float");
    });
    rects.outline = [704, 132, 100, 100];
    render(layout([OUTLINE, appWindow("mac")]));
    const clip = () =>
      frame("mac")!.closest<HTMLElement>("[data-keep-alive-item]")!.style
        .clipPath;
    expect(clip()).toContain("100px 100px");
    expect(clip()).toContain("200px 200px");
    act(() => store.getState().hide("outline"));
    act(() => vi.advanceTimersByTime(50));
    expect(clip()).toBe("");
  });

  it("Given nothing changes any more, Then tracking stops", () => {
    vi.useFakeTimers();
    render(layout([appWindow("mac")]));
    act(() => vi.advanceTimersByTime(5000));
    expect(vi.getTimerCount()).toBe(0);
  });
});

it("Given no layer around it, Then KeepAlive renders its content in place", () => {
  render(
    <div data-testid="host">
      <KeepAlive id="x">
        <span>inline</span>
      </KeepAlive>
    </div>,
  );
  expect(screen.getByTestId("host")).toHaveTextContent("inline");
});

describe("what the content knows about itself", () => {
  let mounts = 0;
  let seen: boolean[] = [];
  let releaseFocus: (() => void) | undefined;
  function Probe() {
    const visible = useContentVisible();
    releaseFocus = React.useContext(FrameSlotsContext)?.releaseFocus;
    React.useEffect(() => void mounts++, []);
    React.useEffect(() => void seen.push(visible), [visible]);
    return <button type="button">inside</button>;
  }
  const probe = () => appWindow("mac", { content: <Probe /> });
  const latest = () => seen[seen.length - 1];

  beforeEach(() => {
    mounts = 0;
    seen = [];
  });

  it("Given it is on screen, When it is hidden, covered by another maximized window, on another conversation's tab, or the page is in the background, Then it hears so each time without being mounted again", () => {
    const view = render(layout([OUTLINE, probe()]));
    expect(latest()).toBe(true);

    act(() => store.getState().hide("app:vnc"));
    expect(latest()).toBe(false);
    act(() => store.getState().show("app:vnc"));
    expect(latest()).toBe(true);

    act(() => store.getState().show("outline"));
    expect(latest()).toBe(true);
    act(() => store.getState().toggleMaximize("outline"));
    expect(latest()).toBe(false);
    act(() => store.getState().toggleMaximize("outline"));
    expect(latest()).toBe(true);
    act(() => store.getState().toggleMaximize("app:vnc"));
    expect(latest()).toBe(true);
    act(() => store.getState().toggleMaximize("app:vnc"));

    view.rerender(layout([OUTLINE, probe()], { active: false }));
    expect(latest()).toBe(false);
    view.rerender(layout([OUTLINE, probe()]));
    expect(latest()).toBe(true);

    const state = vi.spyOn(document, "visibilityState", "get");
    state.mockReturnValue("hidden");
    act(() => void document.dispatchEvent(new Event("visibilitychange")));
    expect(latest()).toBe(false);
    state.mockReturnValue("visible");
    act(() => void document.dispatchEvent(new Event("visibilitychange")));
    expect(latest()).toBe(true);
    expect(mounts).toBe(1);
  });

  it("When it gives the keyboard back, Then the conversation's input has it", () => {
    render(layout([probe()]));
    act(() => screen.getByRole("button", { name: "inside" }).focus());
    act(() => releaseFocus?.());
    expect(screen.getByRole("textbox")).toHaveFocus();
  });
});
