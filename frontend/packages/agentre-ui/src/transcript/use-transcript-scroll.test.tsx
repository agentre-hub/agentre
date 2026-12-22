/**
 * use-transcript-scroll.test.tsx —— 转录滚动几何与效果组的包内用例。
 *
 * 这些行为原本长在桌面宿主的 chat-panel.tsx 里,搬进包时逐字保留语义;宿主那边
 * chat-panel.test.tsx 仍以整面板为口径盯着同一批场景(等价基线)。这里只用一个
 * 最小宿主壳(Harness)把 hook 单独钉住,不牵扯 Wails / store / 路由。
 */

import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import * as React from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  COLLAPSED_RESTORE_GUARD_MS,
  COLLAPSED_RESTORE_POLL_MS,
  __resetChatPanelScrollStateForTesting,
  computeTopVisibleAnchor,
  isCollapsedBelowGuard,
  isTranscriptAtBottom,
  loadTranscriptScrollState,
  readScrollMetrics,
  saveTranscriptScrollState,
} from "./chat-panel-scroll-state";
import type { TurnMessage } from "./transcript-turns";
import { useTranscriptScroll } from "./use-transcript-scroll";

afterEach(() => {
  __resetChatPanelScrollStateForTesting();
});

// ─── 纯几何 ────────────────────────────────────────────────────────────────

describe("readScrollMetrics / isTranscriptAtBottom / isCollapsedBelowGuard", () => {
  function metricsEl(
    clientHeight: number,
    scrollHeight: number,
    scrollTop: number,
  ): HTMLElement {
    return { clientHeight, scrollHeight, scrollTop } as unknown as HTMLElement;
  }

  it("Given a scroller, Then maxScrollTop is the non-negative slack between content and viewport", () => {
    expect(readScrollMetrics(metricsEl(480, 4_000, 300))).toEqual({
      clientHeight: 480,
      maxScrollTop: 3_520,
      scrollHeight: 4_000,
      scrollTop: 300,
    });
    // 内容比视口还矮(虚拟化高度塌陷时会这样)→ 不允许出负数
    expect(readScrollMetrics(metricsEl(480, 200, 0)).maxScrollTop).toBe(0);
  });

  it("Given the distance to the bottom, Then 32px is the inclusive at-bottom tolerance", () => {
    expect(
      isTranscriptAtBottom(readScrollMetrics(metricsEl(480, 4_000, 3_488))),
    ).toBe(true);
    expect(
      isTranscriptAtBottom(readScrollMetrics(metricsEl(480, 4_000, 3_487))),
    ).toBe(false);
  });

  it("Given a collapsed-restore guard, Then a below-guard height counts only until the deadline passes", () => {
    const guard = {
      atBottom: true,
      key: "tab",
      minMaxScrollTop: 7_880,
      scrollTop: 7_912,
      until: Date.now() + 10_000,
    };
    const collapsed = readScrollMetrics(metricsEl(480, 1_096, 896));
    const recovered = readScrollMetrics(metricsEl(480, 8_392, 896));
    expect(isCollapsedBelowGuard(collapsed, guard)).toBe(true);
    expect(isCollapsedBelowGuard(recovered, guard)).toBe(false);
    expect(
      isCollapsedBelowGuard(collapsed, { ...guard, until: Date.now() - 1 }),
    ).toBe(false);
  });
});

describe("computeTopVisibleAnchor", () => {
  function fakeRow(id: string, top: number, bottom: number): HTMLElement {
    return {
      getAttribute: (name: string) => (name === "data-message-id" ? id : null),
      getBoundingClientRect: () => ({ top, bottom }) as DOMRect,
    } as unknown as HTMLElement;
  }
  function fakeContainer(top: number, rows: HTMLElement[]): HTMLElement {
    return {
      getBoundingClientRect: () => ({ top }) as DOMRect,
      querySelectorAll: () => rows as unknown as NodeListOf<HTMLElement>,
    } as unknown as HTMLElement;
  }

  it("Given rows straddling the viewport top, Then it anchors to the first row whose bottom crosses the top and records the overscroll px", () => {
    const el = fakeContainer(100, [
      fakeRow("1", 0, 50), // 完全在视口上方 (bottom 50 ≤ 100) → 跳过
      fakeRow("2", 60, 140), // 第一条底边越过视口顶 → 命中
      fakeRow("3", 140, 300),
    ]);
    expect(computeTopVisibleAnchor(el)).toEqual({
      anchorId: 2,
      anchorOffset: 40,
    });
  });

  it("Given the top-visible row starts below the viewport top, Then anchorOffset clamps to 0", () => {
    const el = fakeContainer(100, [fakeRow("7", 120, 300)]);
    expect(computeTopVisibleAnchor(el)).toEqual({
      anchorId: 7,
      anchorOffset: 0,
    });
  });

  it("Given rows carry data-row-key, Then the anchor includes the row key for row-precise restore", () => {
    // 行级虚拟化下一条长消息会拆成多行;只记 anchorId 的话,恢复会塌到消息首行,
    // 偏差可达整条消息的高度。data-row-key 让恢复端精确钉回同一行。
    const row = {
      getAttribute: (name: string) =>
        name === "data-message-id"
          ? "1"
          : name === "data-row-key"
            ? "message:1:tool:tool:toolu-120"
            : null,
      getBoundingClientRect: () => ({ top: 60, bottom: 140 }) as DOMRect,
    } as unknown as HTMLElement;
    expect(computeTopVisibleAnchor(fakeContainer(100, [row]))).toEqual({
      anchorId: 1,
      anchorOffset: 40,
      anchorRowKey: "message:1:tool:tool:toolu-120",
    });
  });

  it("Given no message rows, Then it returns null", () => {
    expect(computeTopVisibleAnchor(fakeContainer(100, []))).toBeNull();
  });

  it("Given every row sits entirely above the viewport top, Then it returns null", () => {
    const el = fakeContainer(100, [fakeRow("1", 0, 40), fakeRow("2", 40, 90)]);
    expect(computeTopVisibleAnchor(el)).toBeNull();
  });
});

// ─── hook ─────────────────────────────────────────────────────────────────

const CLIENT_HEIGHT = 480;

// user/assistant 交替 —— countTurnsAfterMessage 按 user 开轮计数。
// 常量而非每次现造:effect 依赖里有 messages,新数组身份会让效果每渲染都重跑。
const MESSAGES: TurnMessage[] = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10].map((id) => ({
  blocks: [],
  id,
  role: id % 2 === 1 ? "user" : "assistant",
}));

type HarnessProps = {
  active?: boolean;
  liveRevision?: unknown;
  messages?: TurnMessage[];
  /** 每次 Harness 函数体执行都调一次,用来数宿主的渲染次数。 */
  onRender?: () => void;
  sessionId?: number;
  tabKey?: string;
  /** 挂一个自己订阅流式内容的子组件(宿主不随流式重渲染的那种接法)。 */
  withLiveChild?: boolean;
};

// 流式内容的订阅方是宿主下面的一个子组件:它自己随增量重渲染,在 layout effect 里
// 告诉 hook「新内容已经进了 DOM」—— 宿主(持有 hook 的整块面板)一次都不重渲染。
let bumpLive: () => void = () => {};

function LiveChild({ onCommit }: { onCommit: () => void }) {
  const [rev, setRev] = React.useState(0);
  React.useLayoutEffect(() => {
    bumpLive = () => setRev((r) => r + 1);
  }, []);
  React.useLayoutEffect(() => {
    onCommit();
  }, [rev, onCommit]);
  return <div data-live-rev={rev} />;
}

function Harness(props: HarnessProps) {
  props.onRender?.();
  const messages = props.messages ?? MESSAGES;
  const {
    followBottom,
    followLiveContent,
    onScroll,
    scrollToBottom,
    setScrollElement,
    showBackToBottom,
    turnsBelow,
  } = useTranscriptScroll({
    active: props.active ?? true,
    liveRevision: props.liveRevision,
    messages,
    sessionId: props.sessionId ?? 42,
    tabKey: props.tabKey,
  });
  return (
    <section data-testid="scroller" onScroll={onScroll} ref={setScrollElement}>
      {messages.map((m) => (
        <article data-message-id={m.id} key={m.id} />
      ))}
      {props.withLiveChild ? <LiveChild onCommit={followLiveContent} /> : null}
      {/* 「发送」那条强制跟随的入口:宿主在 send/compact/重跑/编辑 里调它。 */}
      <button data-testid="force-follow" onClick={followBottom} type="button">
        force-follow
      </button>
      {showBackToBottom ? (
        <button onClick={scrollToBottom} type="button">
          back-to-bottom · {turnsBelow}
        </button>
      ) : null}
    </section>
  );
}

function scroller(
  container: HTMLElement,
  scrollHeight: () => number = () => 4_000,
  clientHeight: () => number = () => CLIENT_HEIGHT,
): HTMLElement {
  const el = container.querySelector("section");
  if (!el) throw new Error("scroller not found");
  Object.defineProperty(el, "clientHeight", {
    configurable: true,
    get: clientHeight,
  });
  Object.defineProperty(el, "scrollHeight", {
    configurable: true,
    get: scrollHeight,
  });
  // happy-dom 不排版,所有 rect 都是 0 —— 顶部锚点算法会因此认为每行都在视口
  // 上方。给容器与消息行铺一套确定的几何:容器占 [0, 480),第 n 行占 [100n, 100n+100)
  // —— 于是视口顶那条是 id 1,视口下沿那条是 id 5(id 6 的顶边 500 已越过 480)。
  el.getBoundingClientRect = () =>
    ({ bottom: CLIENT_HEIGHT, top: 0 }) as DOMRect;
  el.querySelectorAll<HTMLElement>("[data-message-id]").forEach((row, i) => {
    row.getBoundingClientRect = () =>
      ({ bottom: i * 100 + 100, top: i * 100 }) as DOMRect;
  });
  return el as HTMLElement;
}

function pill(): HTMLElement {
  return screen.getByRole("button", { name: /back-to-bottom/ });
}

function queryPill(): HTMLElement | null {
  return screen.queryByRole("button", { name: /back-to-bottom/ });
}

describe("useTranscriptScroll", () => {
  it("Given the user scrolls up, Then it saves an anchored snapshot, raises the back-to-bottom pill and counts the turns below", () => {
    const view = render(<Harness tabKey="tab-a" />);
    const el = scroller(view.container);

    act(() => {
      el.scrollTop = 3_520;
      fireEvent.scroll(el);
    });
    expect(queryPill()).toBeNull();

    act(() => {
      el.scrollTop = 300;
      fireEvent.scroll(el);
    });

    expect(loadTranscriptScrollState("tab-a")).toEqual({
      anchorId: 1,
      anchorOffset: 0,
      atBottom: false,
      scrollTop: 300,
    });
    expect(pill().textContent).toContain("back-to-bottom · 2");
  });

  it("Given the pill is up, When it is clicked, Then it returns to the real bottom and stands down", () => {
    const view = render(<Harness tabKey="tab-b" />);
    const el = scroller(view.container);

    act(() => {
      el.scrollTop = 3_520;
      fireEvent.scroll(el);
    });
    act(() => {
      el.scrollTop = 300;
      fireEvent.scroll(el);
    });
    fireEvent.click(pill());

    expect(el.scrollTop).toBe(3_520);
    expect(queryPill()).toBeNull();
    expect(loadTranscriptScrollState("tab-b")).toEqual({
      atBottom: true,
      scrollTop: 3_520,
    });
  });

  it("Given a send forces follow, Then the pill stands down without a scroll event", () => {
    const view = render(<Harness tabKey="tab-send" />);
    const el = scroller(view.container);
    act(() => {
      el.scrollTop = 3_520;
      fireEvent.scroll(el);
    });
    act(() => {
      el.scrollTop = 300;
      fireEvent.scroll(el);
    });
    expect(pill()).toBeTruthy();

    fireEvent.click(screen.getByTestId("force-follow"));
    expect(queryPill()).toBeNull();
  });

  it("Given content grew past the at-bottom tolerance, When a streaming increment lands, Then the follow intent survives and it pins to the freshly measured bottom", () => {
    // 位置式 atBottom 在流式增长快过滚动时会掉出 32px 容差;跟随意图必须免疫 ——
    // 否则整轮转录区冻结、最新输出沉到折叠线下(回归 bug)。这里刻意让最后一次滚动
    // 落在「非贴底且是往下滚」上:位置说不贴底,意图必须仍为真。
    let height = 4_000;
    const view = render(<Harness liveRevision={0} tabKey="tab-follow" />);
    const el = scroller(view.container, () => height);

    act(() => {
      el.scrollTop = 3_520; // 贴底
      fireEvent.scroll(el);
    });
    act(() => {
      height = 9_000; // 流式内容把底部推远
      el.scrollTop = 4_000; // 往下滚了一点,但离底还有 4_520px
      fireEvent.scroll(el);
    });
    // 跟随意图还在 + 存档说刚才贴着底 + 底部被新内容推远 → 这次滚动事件就把它钉回
    // 真实底部(意图驱动;位置说不贴底不作数)。
    expect(loadTranscriptScrollState("tab-follow")?.atBottom).toBe(true);
    expect(el.scrollTop).toBe(8_520);

    act(() => {
      height = 13_000; // 又一段流式增量
      view.rerender(<Harness liveRevision={1} tabKey="tab-follow" />);
    });

    expect(el.scrollTop).toBe(12_520);
  });

  it("Given the user scrolled up, When a streaming increment lands, Then it does not yank the view back to the bottom", () => {
    let height = 4_000;
    const view = render(<Harness liveRevision={0} tabKey="tab-nofollow" />);
    const el = scroller(view.container, () => height);

    act(() => {
      el.scrollTop = 3_520;
      fireEvent.scroll(el);
    });
    act(() => {
      el.scrollTop = 300;
      fireEvent.scroll(el);
    });

    act(() => {
      height = 9_000;
      view.rerender(<Harness liveRevision={1} tabKey="tab-nofollow" />);
    });

    expect(el.scrollTop).toBe(300);
  });

  // 贴底跟随每个流式增量都会存一次快照;药丸状态与视口下沿边界此时都没变。照样
  // setState 会让宿主(整个 ChatPanel)每帧多跑一遍函数体再被 React 丢弃。
  it("Given the view follows the bottom, When streaming increments land, Then the host renders once per increment because the snapshot state did not change", () => {
    let height = 4_000;
    let renders = 0;
    const onRender = () => {
      renders += 1;
    };
    const view = render(
      <Harness liveRevision={0} onRender={onRender} tabKey="tab-quiet" />,
    );
    const el = scroller(view.container, () => height);
    act(() => {
      el.scrollTop = 3_520;
      fireEvent.scroll(el);
    });

    for (let rev = 1; rev <= 3; rev++) {
      renders = 0;
      act(() => {
        height += 1_000;
        view.rerender(
          <Harness liveRevision={rev} onRender={onRender} tabKey="tab-quiet" />,
        );
      });
      expect(el.scrollTop).toBe(height - CLIENT_HEIGHT);
      expect(renders).toBe(1);
    }
    expect(queryPill()).toBeNull();
  });

  // 宿主不随流式重渲染时(只有订阅流的子组件重渲染),liveRevision 不会变;跟随要靠
  // 那个子组件在提交后调 followLiveContent —— 每个增量都得钉到真实底部。
  it("Given the host does not re-render on streaming, When the live child commits increments and calls followLiveContent, Then each increment pins to the real bottom", () => {
    let height = 4_000;
    let renders = 0;
    const onRender = () => {
      renders += 1;
    };
    const view = render(
      <Harness onRender={onRender} tabKey="tab-live-child" withLiveChild />,
    );
    const el = scroller(view.container, () => height);
    act(() => {
      el.scrollTop = 3_520;
      fireEvent.scroll(el);
    });

    for (let i = 1; i <= 3; i++) {
      renders = 0;
      act(() => {
        height += 1_000;
        bumpLive();
      });
      expect(el.scrollTop).toBe(height - CLIENT_HEIGHT);
      expect(renders).toBe(0);
    }
    expect(queryPill()).toBeNull();
  });

  it("Given the user scrolled up, When the live child commits an increment, Then followLiveContent does not yank the view back to the bottom", () => {
    let height = 4_000;
    const view = render(<Harness tabKey="tab-live-child-up" withLiveChild />);
    const el = scroller(view.container, () => height);
    act(() => {
      el.scrollTop = 3_520;
      fireEvent.scroll(el);
    });
    act(() => {
      el.scrollTop = 300;
      fireEvent.scroll(el);
    });

    act(() => {
      height = 9_000;
      bumpLive();
    });

    expect(el.scrollTop).toBe(300);
    expect(queryPill()).not.toBeNull();
  });

  // 锚点恢复挂起(锚点消息还没进可见集)时,流式增量也是一次重试的时机 —— 与 liveRevision
  // 变化时同一条路。
  it("Given an anchor restore is still pending, When the live child commits an increment, Then followLiveContent retries the restore", () => {
    saveTranscriptScrollState("tab-live-anchor", {
      anchorId: 3,
      anchorOffset: 0,
      atBottom: false,
      scrollTop: 300,
    });
    const anchors: number[] = [];
    let anchorReady = false;
    function AnchorHarness() {
      const { followLiveContent, setScrollElement } = useTranscriptScroll({
        active: true,
        messages: MESSAGES,
        scrollToAnchor: (id) => {
          anchors.push(id);
          return anchorReady;
        },
        sessionId: 42,
        tabKey: "tab-live-anchor",
      });
      return (
        <section data-testid="scroller" ref={setScrollElement}>
          <LiveChild onCommit={followLiveContent} />
        </section>
      );
    }
    render(<AnchorHarness />);
    const tries = anchors.length;
    expect(tries).toBeGreaterThan(0);

    anchorReady = true;
    act(() => {
      bumpLive();
    });

    expect(anchors.length).toBe(tries + 1);
  });

  it("Given a tab resumes while the virtualized height is collapsed, Then it stays visible, ignores the collapsed scroll and restores once the height recovers", async () => {
    let height = 8_392;
    const view = render(<Harness tabKey="tab-collapse" />);
    const el = scroller(view.container, () => height);

    act(() => {
      el.scrollTop = 7_912;
      fireEvent.scroll(el);
    });
    expect(loadTranscriptScrollState("tab-collapse")).toEqual({
      atBottom: true,
      scrollTop: 7_912,
    });

    view.rerender(<Harness active={false} tabKey="tab-collapse" />);
    act(() => {
      height = 1_096;
      el.scrollTop = 0;
    });
    view.rerender(<Harness tabKey="tab-collapse" />);

    expect(el.style.visibility).toBe("");

    // 塌陷高度上的滚动事件不许覆盖存好的位置。
    act(() => {
      el.scrollTop = 896;
      fireEvent.scroll(el);
    });
    expect(loadTranscriptScrollState("tab-collapse")).toEqual({
      atBottom: true,
      scrollTop: 7_912,
    });

    act(() => {
      height = 8_392;
    });
    await waitFor(() => {
      expect(el.scrollTop).toBe(7_912);
    });
    expect(el.style.visibility).toBe("");
  });

  it("Given the content really got shorter while the tab was hidden, When the tab resumes, Then the transcript is visible at once and user scrolls are saved again after the guard deadline", async () => {
    // 高度变矮未必是塌陷:隐藏期间压缩折叠了旧消息,内容就是短了、不会再长回来。
    // 这时候把转录区藏起来等「恢复」,用户看到的是整整 COLLAPSED_RESTORE_GUARD_MS 的白屏。
    vi.useFakeTimers();
    let height = 8_392;
    const view = render(<Harness tabKey="tab-real-shrink" />);
    const el = scroller(view.container, () => height);

    act(() => {
      el.scrollTop = 7_912;
      fireEvent.scroll(el);
    });

    vi.stubGlobal("requestAnimationFrame", () => 1);
    vi.stubGlobal("cancelAnimationFrame", () => {});

    view.rerender(<Harness active={false} tabKey="tab-real-shrink" />);
    act(() => {
      height = 2_480;
      el.scrollTop = 2_000;
    });
    view.rerender(<Harness tabKey="tab-real-shrink" />);

    expect(el.style.visibility).toBe("");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(COLLAPSED_RESTORE_GUARD_MS + 100);
    });
    act(() => {
      el.scrollTop = 1_000;
      fireEvent.scroll(el);
    });

    expect(el.style.visibility).toBe("");
    expect(loadTranscriptScrollState("tab-real-shrink")).toMatchObject({
      atBottom: false,
      scrollTop: 1_000,
    });
    vi.clearAllTimers();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("Given a bottom-pinned tab whose viewport grew while hidden, When it resumes, Then it pins to the new bottom at once and honours a scroll up well before the guard deadline", () => {
    // 隐藏期间放大窗口 / 收起底部工具窗:内容没变,只是视口高了 300,maxScrollTop 随之
    // 少 300。那不是塌陷 —— 判成塌陷的话,接下来 3 秒里用户的上滚全被当噪声丢掉。
    vi.useFakeTimers();
    vi.stubGlobal("requestAnimationFrame", () => 1);
    vi.stubGlobal("cancelAnimationFrame", () => {});
    try {
      let viewport = CLIENT_HEIGHT;
      const view = render(<Harness tabKey="tab-viewport-grew" />);
      const el = scroller(
        view.container,
        () => 8_392,
        () => viewport,
      );
      act(() => {
        el.scrollTop = 7_912;
        fireEvent.scroll(el);
      });

      view.rerender(<Harness active={false} tabKey="tab-viewport-grew" />);
      viewport = CLIENT_HEIGHT + 300;
      view.rerender(<Harness tabKey="tab-viewport-grew" />);

      expect(el.style.visibility).toBe("");
      expect(el.scrollTop).toBe(7_612);
      expect(loadTranscriptScrollState("tab-viewport-grew")).toEqual({
        atBottom: true,
        scrollTop: 7_612,
      });

      act(() => {
        vi.advanceTimersByTime(COLLAPSED_RESTORE_POLL_MS);
      });
      act(() => {
        el.scrollTop = 7_000;
        fireEvent.scroll(el);
      });
      expect(queryPill()).not.toBeNull();
      expect(loadTranscriptScrollState("tab-viewport-grew")).toMatchObject({
        atBottom: false,
        scrollTop: 7_000,
      });
    } finally {
      vi.clearAllTimers();
      vi.useRealTimers();
      vi.unstubAllGlobals();
    }
  });

  it("Given a tab resumes with the virtualized height still intact, Then it never suppresses paint at all", () => {
    // 实测(隔离桌面端 CDP 采样):隐藏的面板行虽然卸载,spacer 仍保持虚拟器总高,
    // 于是切回来的那一刻销账条件**已经满足**。此时还把转录区设成 hidden,就只能
    // 等 rAF 或用户滚动来销账 —— WKWebView 里 rAF 会整段停摆,用户看到的是整整
    // 3 秒空屏(COLLAPSED_RESTORE_GUARD_MS 兜底定时器到点才恢复)。
    const height = 8_392;
    const view = render(<Harness tabKey="tab-intact" />);
    const el = scroller(view.container, () => height);

    act(() => {
      el.scrollTop = 7_912;
      fireEvent.scroll(el);
    });

    view.rerender(<Harness active={false} tabKey="tab-intact" />);
    view.rerender(<Harness tabKey="tab-intact" />);

    expect(el.style.visibility).toBe("");
    expect(height).toBe(8_392);
  });

  it("Given the height is collapsed and requestAnimationFrame never fires, When the height recovers, Then the position is restored without waiting out the whole deadline", async () => {
    // 销账不能只挂在 rAF 上:rAF 停摆时位置会一直等到 3s 期限也恢复不了。
    // 定时器要按固定节拍复查销账条件,而不只是到点兜底。
    vi.useFakeTimers();
    let height = 8_392;
    const view = render(<Harness tabKey="tab-raf-poll" />);
    const el = scroller(view.container, () => height);

    act(() => {
      el.scrollTop = 7_912;
      fireEvent.scroll(el);
    });

    vi.stubGlobal("requestAnimationFrame", () => 1);
    vi.stubGlobal("cancelAnimationFrame", () => {});

    view.rerender(<Harness active={false} tabKey="tab-raf-poll" />);
    act(() => {
      height = 200;
      el.scrollTop = 0;
    });
    view.rerender(<Harness tabKey="tab-raf-poll" />);

    act(() => {
      height = 8_392;
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(COLLAPSED_RESTORE_GUARD_MS / 10);
    });

    expect(el.scrollTop).toBe(7_912);
    vi.clearAllTimers();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("Given a saved non-bottom snapshot with an anchor, When the panel remounts, Then it hands the anchor to the transcript instead of restoring raw pixels", () => {
    const view = render(<Harness tabKey="tab-anchor" />);
    const el = scroller(view.container);
    act(() => {
      el.scrollTop = 3_520;
      fireEvent.scroll(el);
    });
    act(() => {
      el.scrollTop = 300;
      fireEvent.scroll(el);
    });
    view.unmount();

    const anchors: Array<[number, number, string | undefined]> = [];
    function AnchorHarness() {
      const { setScrollElement } = useTranscriptScroll({
        active: true,
        messages: MESSAGES,
        scrollToAnchor: (id, offset, rowKey) => {
          anchors.push([id, offset, rowKey]);
          return true;
        },
        sessionId: 42,
        tabKey: "tab-anchor",
      });
      return <section data-testid="scroller" ref={setScrollElement} />;
    }
    render(<AnchorHarness />);

    expect(anchors).toEqual([[1, 0, undefined]]);
  });

  // 打开会话的那一跳:结构性 follow 按**估值**总高钉底,随后虚拟器逐行复测把总高
  // 顶上去,而虚拟器自己的 anchorTo:"end" 会在复测里把 scrollTop 主动往前推几十像素。
  // 真机实测(sess-3710,179 条消息):钉到 17191 → 总高涨到 18426 → 唯一那次滚动事件
  // 报 scrollTop=17252(= 存档 +61)。位置式判据「scrollTop 还在存档 ±32 内」因此落空,
  // 内容增长被误读成用户上滚 —— 转录区停在离底 700px 的地方,药丸浮出。
  it("Given the transcript pinned to the estimated bottom, When measurement grows the list and the virtualizer has nudged scrollTop past the saved pixel, Then the scroll event re-pins to the real bottom instead of raising the pill", () => {
    let scrollHeight = 4_000;
    const view = render(<Harness messages={[...MESSAGES]} tabKey="tab-grow" />);
    const el = scroller(view.container, () => scrollHeight);
    // 首屏消息到位 → 结构性 follow 钉到当时的底部(估值总高)。
    act(() => {
      view.rerender(<Harness messages={[...MESSAGES]} tabKey="tab-grow" />);
    });
    expect(el.scrollTop).toBe(3_520);

    // 逐行复测:总高长高 1000px,同一批测量里虚拟器把 scrollTop 往前推 61px。
    scrollHeight = 5_000;
    act(() => {
      el.scrollTop = 3_581;
      fireEvent.scroll(el);
    });

    expect(el.scrollTop).toBe(4_520);
    expect(queryPill()).toBeNull();
  });

  // 同一段窗口里用户真的上滚了:跟随意图解除,内容再长高也不许把他拽回底部。
  it("Given the content grew but the user scrolled up in the same window, Then it keeps the reading position and raises the pill", () => {
    let scrollHeight = 4_000;
    const view = render(
      <Harness messages={[...MESSAGES]} tabKey="tab-grow-up" />,
    );
    const el = scroller(view.container, () => scrollHeight);
    act(() => {
      view.rerender(<Harness messages={[...MESSAGES]} tabKey="tab-grow-up" />);
    });
    expect(el.scrollTop).toBe(3_520);

    scrollHeight = 5_000;
    act(() => {
      el.scrollTop = 1_200;
      fireEvent.scroll(el);
    });

    expect(el.scrollTop).toBe(1_200);
    expect(queryPill()).not.toBeNull();
  });

  it("Given a tab resumes with intact height, When mounted rows subsequently re-measure shorter by more than 32px before the first rAF, Then it never suppresses paint", () => {
    // 实测复现：Tab A 离开前高度 6072（scrollTop=5518），切到 Tab B 关掉右侧工具窗使
    // 正文变宽，切回 Tab A 首帧 spacer 仍为 6072（未塌陷），但下一帧行重测后真实高度
    // 缩为 5073（maxScrollTop=4519 < 5518-32）。若首帧未立刻销账而留着 3s 守卫，
    // vsync 相位下 ResizeObserver 先于 rAF 跑完，rAF 会把合法变矮误判为塌陷并锁死
    // visibility:hidden 整整 3 秒。
    const frames: FrameRequestCallback[] = [];
    vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => {
      frames.push(cb);
      return frames.length;
    });
    vi.stubGlobal("cancelAnimationFrame", () => {});
    vi.useFakeTimers();
    try {
      let height = 6_072;
      const view = render(<Harness tabKey="tab-remeasure-shrink" />);
      const el = scroller(view.container, () => height);

      act(() => {
        el.scrollTop = 5_592;
        fireEvent.scroll(el);
      });

      view.rerender(<Harness active={false} tabKey="tab-remeasure-shrink" />);
      view.rerender(<Harness active tabKey="tab-remeasure-shrink" />);
      expect(el.style.visibility).toBe("");

      // 模拟切回后行挂载被 ResizeObserver 实测变矮（变宽/活动块折叠/短回复 < 估值）
      height = 5_073;
      act(() => {
        for (const cb of frames.splice(0)) cb(16);
        vi.advanceTimersByTime(200);
      });

      expect(el.style.visibility).toBe("");
    } finally {
      vi.clearAllTimers();
      vi.useRealTimers();
      vi.unstubAllGlobals();
    }
  });

  it("Given a different tab key, When the same session opens in another tab, Then the old tab position is not restored", () => {
    const first = render(<Harness tabKey="tab-1" />);
    const el = scroller(first.container);
    act(() => {
      el.scrollTop = 3_520;
      fireEvent.scroll(el);
    });
    act(() => {
      el.scrollTop = 1_240;
      fireEvent.scroll(el);
    });
    first.unmount();

    const second = render(<Harness tabKey="tab-2" />);
    expect(scroller(second.container).scrollTop).toBe(0);
  });
});
