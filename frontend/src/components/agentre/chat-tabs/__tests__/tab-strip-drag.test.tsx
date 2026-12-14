import * as React from "react";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { TabStrip } from "../tab-strip";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";

// 数每个 Tab 本体渲染了几次：拖拽全程直接写 DOM transform，Tab 本体（连同它的
// 右键菜单）在拖拽期间零重渲染。
const tabRenders = vi.hoisted(() => ({ count: 0 }));
vi.mock("../tab", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../tab")>();
  const CountingTab = React.forwardRef<
    HTMLDivElement,
    React.ComponentProps<typeof actual.Tab>
  >(function CountingTab(props, ref) {
    tabRenders.count += 1;
    return React.createElement(actual.Tab, { ...props, ref });
  });
  return { ...actual, Tab: CountingTab };
});

function rect(left: number, width: number): DOMRect {
  return {
    x: left,
    y: 0,
    left,
    right: left + width,
    top: 0,
    bottom: 38,
    width,
    height: 38,
    toJSON: () => ({}),
  } as DOMRect;
}

/**
 * 为 happy-dom 里的 Tab 条与各 Tab 外壳注入真实像素几何，验证单轴直接 DOM 拖拽。
 * 默认所有 Tab 同宽 136px，与真机统一下限一致。
 */
function mockStripLayout(widths: number[], scrollerWidth = 800, pl = 20) {
  const tabs = screen.getAllByRole("tab");
  const shells = tabs.map((t) => t.parentElement as HTMLElement);
  const scroller = shells[0].parentElement as HTMLElement;

  scroller.getBoundingClientRect = vi.fn(() => rect(0, scrollerWidth));
  let x = pl;
  shells.forEach((shell, i) => {
    const w = widths[i] ?? 136;
    const r = rect(x, w);
    shell.getBoundingClientRect = vi.fn(() => r);
    x += w;
  });
  return { scroller, shells };
}

function mockReducedMotion(reduced: boolean) {
  vi.spyOn(window, "matchMedia").mockImplementation(
    (query: string) =>
      ({
        matches: reduced && query === "(prefers-reduced-motion: reduce)",
        media: query,
        addEventListener: () => {},
        removeEventListener: () => {},
      }) as unknown as MediaQueryList,
  );
}

function meta(title: string) {
  return {
    agentId: 1,
    agentName: "Agent",
    agentColor: "agent-1",
    title,
    lastMessageAt: 0,
  };
}

function hoverCard() {
  return document.querySelector('[data-slot="tab-hover-card"]');
}

describe("TabStrip 拖拽排序", () => {
  beforeEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    useSessionMetaStore.getState().__reset();
    tabRenders.count = 0;
  });

  afterEach(() => {
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  it("Given 一排 Tab, When 按下横向拖动并松手, Then 仅横向平移、相邻格平滑让位、拖拽期 Tab 本体零重渲染且松手落位", () => {
    mockReducedMotion(true);
    for (const sid of [1, 2, 3]) {
      useChatTabsStore.getState().openSessionInNewTab(sid);
    }
    const ids = useChatTabsStore.getState().tabs.map((t) => t.id);
    useChatTabsStore.getState().setActive(ids[0]);
    render(<TabStrip />);
    const { scroller, shells } = mockStripLayout([136, 136, 136]);
    const firstTab = screen.getAllByRole("tab")[0];
    tabRenders.count = 0;

    // 按下并右拖 75px（超过第二个 tab 136px 的中点 68px），同时纵向偏移 30px
    fireEvent.pointerDown(firstTab, {
      button: 0,
      pointerId: 1,
      clientX: 50,
      clientY: 20,
    });
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 125, clientY: 50 });

    // 拖拽期：被拖 Tab 只横向平移、不缩放、置顶标记；相邻第二格向左让位 136px；条上挂拖拽态压住兄弟 hover
    expect(scroller).toHaveAttribute("data-dragging-tabs", "true");
    expect(shells[0]).toHaveAttribute("data-dragging", "true");
    expect(shells[0].style.transform).toBe("translate3d(75px, 0px, 0)");
    expect(shells[1].style.transform).toBe("translate3d(-136px, 0px, 0)");
    expect(shells[2].style.transform).toBe("");
    // 关键性能守卫：整个拖拽过程 Tab 本体 0 次重渲染！
    expect(tabRenders.count).toBe(0);

    // 继续右拖到 210px（跨过第三个 tab 中点 204px）
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 260, clientY: 60 });
    expect(shells[2].style.transform).toBe("translate3d(-136px, 0px, 0)");
    expect(tabRenders.count).toBe(0);

    // 松手（减少动态效果模式直接落位提交）
    fireEvent.pointerUp(window, { pointerId: 1, clientX: 260, clientY: 60 });

    expect(scroller).not.toHaveAttribute("data-dragging-tabs");
    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual([
      ids[1],
      ids[2],
      ids[0],
    ]);
  });

  it("Given 拖着非活动 Tab 排序, When 松手后浏览器派发尾随 click, Then 抑制这次误点、不切换活动 Tab", () => {
    mockReducedMotion(true);
    for (const sid of [1, 2]) {
      useChatTabsStore.getState().openSessionInNewTab(sid);
    }
    const ids = useChatTabsStore.getState().tabs.map((t) => t.id);
    useChatTabsStore.getState().setActive(ids[0]);
    render(<TabStrip />);
    mockStripLayout([136, 136]);
    const secondTab = screen.getAllByRole("tab")[1];

    fireEvent.pointerDown(secondTab, {
      button: 0,
      pointerId: 1,
      clientX: 220,
      clientY: 20,
    });
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 120, clientY: 20 });
    fireEvent.pointerUp(window, { pointerId: 1, clientX: 120, clientY: 20 });
    fireEvent.click(secondTab);

    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual([
      ids[1],
      ids[0],
    ]);
    expect(useChatTabsStore.getState().activeTabId).toBe(ids[0]);
  });

  it("Given 指针移动不足 4px 阈值, When 松手并点击, Then 不触发拖拽且正常切换活动 Tab", () => {
    for (const sid of [1, 2]) {
      useChatTabsStore.getState().openSessionInNewTab(sid);
    }
    const ids = useChatTabsStore.getState().tabs.map((t) => t.id);
    useChatTabsStore.getState().setActive(ids[0]);
    render(<TabStrip />);
    const { scroller } = mockStripLayout([136, 136]);
    const secondTab = screen.getAllByRole("tab")[1];

    fireEvent.pointerDown(secondTab, {
      button: 0,
      pointerId: 1,
      clientX: 220,
      clientY: 20,
    });
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 222, clientY: 20 });
    expect(scroller).not.toHaveAttribute("data-dragging-tabs");
    fireEvent.pointerUp(window, { pointerId: 1, clientX: 222, clientY: 20 });
    fireEvent.click(secondTab);

    expect(useChatTabsStore.getState().activeTabId).toBe(ids[1]);
    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual(ids);
  });

  it("Given 开启动效, When 松手, Then 被拖 Tab 以 150ms ease-out 滑向落点并在过渡结束后同步提交且清零 transform", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    mockReducedMotion(false);
    for (const sid of [1, 2]) {
      useChatTabsStore.getState().openSessionInNewTab(sid);
    }
    const ids = useChatTabsStore.getState().tabs.map((t) => t.id);
    useChatTabsStore.getState().setActive(ids[0]);
    render(<TabStrip />);
    const { shells } = mockStripLayout([136, 136]);
    const firstTab = screen.getAllByRole("tab")[0];

    fireEvent.pointerDown(firstTab, {
      button: 0,
      pointerId: 1,
      clientX: 40,
      clientY: 20,
    });
    // 拖 90px（越过第二格中点 68px，但未到最终落点 136px）
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 130, clientY: 20 });
    fireEvent.pointerUp(window, { pointerId: 1, clientX: 130, clientY: 20 });

    // 松手后先滑到目标偏移 136px
    expect(shells[0].style.transition).toBe("transform 150ms ease-out");
    expect(shells[0].style.transform).toBe("translate3d(136px, 0px, 0)");

    // 兜底定时器 / transitionend 后同步提交并清空行内 transform
    act(() => vi.advanceTimersByTime(200));
    expect(shells[0].style.transform).toBe("");
    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual([
      ids[1],
      ids[0],
    ]);
  });

  it("Given 正在拖 Tab, When 按 Escape, Then 取消排序、恢复所有位置且不调 moveTab", () => {
    for (const sid of [1, 2]) {
      useChatTabsStore.getState().openSessionInNewTab(sid);
    }
    const ids = useChatTabsStore.getState().tabs.map((t) => t.id);
    render(<TabStrip />);
    const { scroller, shells } = mockStripLayout([136, 136]);
    const firstTab = screen.getAllByRole("tab")[0];

    fireEvent.pointerDown(firstTab, {
      button: 0,
      pointerId: 1,
      clientX: 50,
      clientY: 20,
    });
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 160, clientY: 20 });
    expect(scroller).toHaveAttribute("data-dragging-tabs", "true");

    fireEvent.keyDown(window, { key: "Escape" });

    expect(scroller).not.toHaveAttribute("data-dragging-tabs");
    expect(shells[0].style.transform).toBe("");
    expect(shells[1].style.transform).toBe("");
    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual(ids);
  });

  it("Given 正在拖 Tab, When 指针扫过其他 Tab, Then 悬停卡不弹出；放下之后悬停照常弹出", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    mockReducedMotion(true);
    useSessionMetaStore.getState().setMeta(1, meta("First"));
    useSessionMetaStore.getState().setMeta(2, meta("Second"));
    for (const sid of [1, 2]) {
      useChatTabsStore.getState().openSessionInNewTab(sid);
    }
    render(<TabStrip />);
    mockStripLayout([136, 136]);
    const [first, second] = screen.getAllByRole("tab");

    fireEvent.pointerDown(first, {
      button: 0,
      pointerId: 1,
      clientX: 40,
      clientY: 20,
    });
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 80, clientY: 20 });

    fireEvent.pointerOver(second);
    fireEvent.pointerMove(second);
    act(() => vi.advanceTimersByTime(1000));
    expect(hoverCard()).toBeNull();

    fireEvent.pointerUp(window, { pointerId: 1, clientX: 80, clientY: 20 });
    fireEvent.pointerOut(second);
    fireEvent.pointerOver(first);
    fireEvent.pointerMove(first);
    act(() => vi.advanceTimersByTime(1000));
    expect(hoverCard()).not.toBeNull();
  });

  it("Given 键盘聚焦在 Tab 外壳, When 按空格拿起并用方向键移动, Then 实时排序；按 Escape 撤销回原位", () => {
    for (const sid of [1, 2, 3]) {
      useChatTabsStore.getState().openSessionInNewTab(sid);
    }
    const ids = useChatTabsStore.getState().tabs.map((t) => t.id);
    render(<TabStrip />);
    const shell = screen.getAllByRole("tab")[0].parentElement as HTMLElement;

    fireEvent.keyDown(shell, { key: " ", code: "Space" });
    expect(shell).toHaveAttribute("aria-pressed", "true");

    fireEvent.keyDown(shell, { key: "ArrowRight", code: "ArrowRight" });
    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual([
      ids[1],
      ids[0],
      ids[2],
    ]);

    fireEvent.keyDown(shell, { key: "Escape", code: "Escape" });
    expect(shell).not.toHaveAttribute("aria-pressed", "true");
    expect(useChatTabsStore.getState().tabs.map((t) => t.id)).toEqual(ids);
  });

  it("Given 鼠标右键点击或点关闭按钮, When pointerDown, Then 不进入拖拽态", () => {
    for (const sid of [1, 2]) {
      useChatTabsStore.getState().openSessionInNewTab(sid);
    }
    render(<TabStrip />);
    const { scroller } = mockStripLayout([136, 136]);
    const [first] = screen.getAllByRole("tab");

    fireEvent.pointerDown(first, {
      button: 2,
      pointerId: 1,
      clientX: 40,
      clientY: 20,
    });
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 120, clientY: 20 });
    expect(scroller).not.toHaveAttribute("data-dragging-tabs");

    const closeBtn = first.querySelector("button") as HTMLElement;
    fireEvent.pointerDown(closeBtn, {
      button: 0,
      pointerId: 2,
      clientX: 100,
      clientY: 20,
    });
    fireEvent.pointerMove(window, { pointerId: 2, clientX: 160, clientY: 20 });
    expect(scroller).not.toHaveAttribute("data-dragging-tabs");
  });

  it("Given 正在拖 Tab, When 拿起并连续移动, Then 不改 document.body.style.cursor 且 pointermove 零布局读取（不读 scrollWidth / clientWidth / getBoundingClientRect）", () => {
    mockReducedMotion(true);
    for (const sid of [1, 2, 3]) {
      useChatTabsStore.getState().openSessionInNewTab(sid);
    }
    render(<TabStrip />);
    const { scroller } = mockStripLayout([136, 136, 136]);

    let scrollWidthReads = 0;
    let clientWidthReads = 0;
    Object.defineProperty(scroller, "scrollWidth", {
      configurable: true,
      get: () => {
        scrollWidthReads += 1;
        return 800;
      },
    });
    Object.defineProperty(scroller, "clientWidth", {
      configurable: true,
      get: () => {
        clientWidthReads += 1;
        return 400;
      },
    });

    const firstTab = screen.getAllByRole("tab")[0];
    document.body.style.cursor = "";

    fireEvent.pointerDown(firstTab, {
      button: 0,
      pointerId: 1,
      clientX: 40,
      clientY: 20,
    });
    // 第一下越过阈值激活拖拽（允许在 pickup 时一次性批量读布局）
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 60, clientY: 20 });
    expect(scroller).toHaveAttribute("data-dragging-tabs", "true");
    // 不得污染 body.style.cursor（会触发整棵 DOM + 隐藏 ChatPanel 全量继承样式重算）
    expect(document.body.style.cursor).toBe("");

    // 激活后清零计数：后续所有 pointermove 严禁读 scrollWidth / clientWidth / getBoundingClientRect
    scrollWidthReads = 0;
    clientWidthReads = 0;
    const bcrSpy = vi.spyOn(scroller, "getBoundingClientRect");
    bcrSpy.mockClear();

    for (let x = 80; x <= 260; x += 20) {
      fireEvent.pointerMove(window, { pointerId: 1, clientX: x, clientY: 20 });
    }
    expect(scrollWidthReads).toBe(0);
    expect(clientWidthReads).toBe(0);
    expect(bcrSpy).not.toHaveBeenCalled();

    fireEvent.pointerUp(window, { pointerId: 1, clientX: 260, clientY: 20 });
    expect(document.body.style.cursor).toBe("");
  });

  it("Given TabStrip 与 Tab, When 渲染, Then 仅被拖项开启 will-change-transform 且 Tab 禁止文本选中", () => {
    for (const sid of [1, 2]) {
      useChatTabsStore.getState().openSessionInNewTab(sid);
    }
    render(<TabStrip />);
    const scroller = screen.getAllByRole("tab")[0].parentElement!
      .parentElement as HTMLElement;
    const tab = screen.getAllByRole("tab")[0];

    expect(scroller.className).not.toContain(
      "[&[data-dragging-tabs=true]>[data-tab-id]]:will-change-transform",
    );
    expect(scroller.className).toContain(
      "[&[data-dragging-tabs=true]>[data-dragging=true]]:will-change-transform",
    );
    expect(tab).toHaveClass("select-none");
  });

  it("Given 悬停卡已打开, When 在 Tab 上按下鼠标（未达到拖拽阈值）, Then 悬停卡立刻卸载以免拖拽首帧残留布局查询", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    useSessionMetaStore.getState().setMeta(1, meta("First"));
    useChatTabsStore.getState().openSessionInNewTab(1);
    render(<TabStrip />);
    mockStripLayout([136]);
    const [first] = screen.getAllByRole("tab");

    fireEvent.pointerOver(first);
    fireEvent.pointerMove(first);
    act(() => vi.advanceTimersByTime(1000));
    expect(hoverCard()).not.toBeNull();

    fireEvent.pointerDown(first, {
      button: 0,
      pointerId: 1,
      clientX: 40,
      clientY: 20,
    });
    expect(hoverCard()).toBeNull();
  });
});
