import { useLayoutEffect, type ReactNode } from "react";
import { act, render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  SurfaceRegistry,
  TranscriptPortsProvider,
  TranscriptRowView,
  type SurfacePlugin,
  type SurfacesPort,
  type TranscriptPorts,
  type TranscriptRow,
} from "@agentre-hub/agentre-ui";

import { useTranscriptVirtualizer } from "./use-transcript-virtualizer";

// ─── 测试替身：可控 ResizeObserver + 可变 DOM 高度 ───────────────────────────

type ObservedRecord = {
  cb: ResizeObserverCallback;
  observer: ResizeObserver;
  targets: Set<Element>;
};

class ControlledResizeObserver implements ResizeObserver {
  static records = new Set<ObservedRecord>();
  private record: ObservedRecord;

  constructor(cb: ResizeObserverCallback) {
    this.record = { cb, observer: this, targets: new Set() };
    ControlledResizeObserver.records.add(this.record);
  }

  observe(target: Element) {
    this.record.targets.add(target);
  }

  unobserve(target: Element) {
    this.record.targets.delete(target);
  }

  disconnect() {
    this.record.targets.clear();
    ControlledResizeObserver.records.delete(this.record);
  }

  static emit(target: Element, blockSize: number, inlineSize = 800) {
    for (const rec of ControlledResizeObserver.records) {
      if (!rec.targets.has(target)) continue;
      const entry = {
        target,
        borderBoxSize: [{ blockSize, inlineSize }],
        contentBoxSize: [{ blockSize, inlineSize }],
        contentRect: {
          width: inlineSize,
          height: blockSize,
          top: 0,
          left: 0,
          bottom: blockSize,
          right: inlineSize,
          x: 0,
          y: 0,
          toJSON: () => ({}),
        },
        devicePixelContentBoxSize: [{ blockSize, inlineSize }],
      } as unknown as ResizeObserverEntry;
      rec.cb([entry], rec.observer);
    }
  }

  static reset() {
    ControlledResizeObserver.records.clear();
  }
}

function makeRows(count: number): TranscriptRow[] {
  return Array.from({ length: count }, (_, idx) => ({
    autonomous: false,
    isFirstOfMessage: true,
    isLastOfMessage: true,
    item: {
      text: `row-${idx}`,
      type: "text",
      uiStateKey: `message:${idx + 1}:text:0`,
    },
    key: `message:${idx + 1}:text:0`,
    messageId: idx + 1,
  }));
}

function makeScrollElement(width = 800, height = 600): HTMLDivElement {
  const el = document.createElement("div");
  let w = width;
  let h = height;
  let top = 0;
  Object.defineProperty(el, "clientWidth", {
    configurable: true,
    get: () => w,
    set: (v: number) => {
      w = v;
    },
  });
  Object.defineProperty(el, "clientHeight", {
    configurable: true,
    get: () => h,
    set: (v: number) => {
      h = v;
    },
  });
  Object.defineProperty(el, "scrollTop", {
    configurable: true,
    get: () => top,
    set: (v: number) => {
      top = v;
    },
  });
  el.scrollTo = ((arg: ScrollToOptions | number, y?: number) => {
    if (typeof arg === "number") {
      top = y ?? 0;
    } else if (typeof arg.top === "number") {
      top = arg.top;
    }
  }) as HTMLElement["scrollTo"];
  document.body.appendChild(el);
  return el;
}

function setScrollWidth(el: HTMLElement, width: number) {
  Object.defineProperty(el, "clientWidth", {
    configurable: true,
    get: () => width,
  });
}

let restoreRowHeightStubs: (() => void) | null = null;

function stubRowHeights(heightsByKey: Map<string, number>) {
  restoreRowHeightStubs?.();
  const origOffsetHeight = Object.getOwnPropertyDescriptor(
    HTMLElement.prototype,
    "offsetHeight",
  );
  const origGetBoundingClientRect = HTMLElement.prototype.getBoundingClientRect;
  Object.defineProperty(HTMLElement.prototype, "offsetHeight", {
    configurable: true,
    get(this: HTMLElement) {
      const key = this.getAttribute("data-row-key");
      if (key != null) return heightsByKey.get(key) ?? 148;
      return origOffsetHeight?.get?.call(this) ?? 0;
    },
  });
  HTMLElement.prototype.getBoundingClientRect = function (this: HTMLElement) {
    const key = this.getAttribute("data-row-key");
    if (key != null) {
      const h = heightsByKey.get(key) ?? 148;
      return {
        width: 800,
        height: h,
        top: 0,
        left: 0,
        bottom: h,
        right: 800,
        x: 0,
        y: 0,
        toJSON: () => ({}),
      } as DOMRect;
    }
    return origGetBoundingClientRect.call(this);
  };
  restoreRowHeightStubs = () => {
    if (origOffsetHeight) {
      Object.defineProperty(
        HTMLElement.prototype,
        "offsetHeight",
        origOffsetHeight,
      );
    }
    HTMLElement.prototype.getBoundingClientRect = origGetBoundingClientRect;
    restoreRowHeightStubs = null;
  };
}

function Harness({
  rows,
  scrollElement,
  active = true,
  renderRow = (row) => row.key,
}: {
  rows: TranscriptRow[];
  scrollElement: HTMLElement;
  active?: boolean;
  renderRow?: (row: TranscriptRow) => ReactNode;
}) {
  // 保持与 transcript.tsx 完全一致的稳定 ref（virtualizer.measureElement）：
  // 真实组件传的是稳定回调，React 只在挂载/卸载时调一次 ref，re-render 时不会重调。
  const { virtualizer, renderVirtualRows, virtualSpacerSize } =
    useTranscriptVirtualizer({
      rows,
      scrollElement,
      active,
      virtualize: true,
    });

  return (
    <div style={{ height: `${virtualSpacerSize}px`, position: "relative" }}>
      {renderVirtualRows
        ? virtualizer.getVirtualItems().map((item) => {
            const row = rows[item.index];
            if (!row) return null;
            return (
              <div
                key={item.key}
                data-index={item.index}
                data-row-key={row.key}
                data-start={item.start}
                data-size={item.size}
                ref={virtualizer.measureElement}
                style={{ transform: `translateY(${item.start}px)` }}
              >
                {renderRow(row)}
              </div>
            );
          })
        : null}
    </div>
  );
}

function rowStart(container: HTMLElement, rowKey: string): number {
  const el = container.querySelector<HTMLElement>(`[data-row-key="${rowKey}"]`);
  if (!el) throw new Error(`missing row ${rowKey}`);
  return Number(el.getAttribute("data-start"));
}

afterEach(() => {
  restoreRowHeightStubs?.();
  ControlledResizeObserver.reset();
  vi.unstubAllGlobals();
  vi.useRealTimers();
  document.body.innerHTML = "";
});

describe("useTranscriptVirtualizer · 防行高污染与叠行", () => {
  it("Given row 0 was measured at 360px, When ResizeObserver reports 0px (transient display:none / hidden layout), Then row 0 keeps 360px and row 1 does not overlap at 0px", () => {
    vi.stubGlobal("ResizeObserver", ControlledResizeObserver);
    const scrollElement = makeScrollElement();
    const rows = makeRows(4);
    const heights = new Map<string, number>([
      [rows[0].key, 360],
      [rows[1].key, 40],
      [rows[2].key, 120],
      [rows[3].key, 120],
    ]);
    stubRowHeights(heights);

    const { container } = render(
      <Harness rows={rows} scrollElement={scrollElement} />,
    );

    const row0 = container.querySelector<HTMLElement>(
      `[data-row-key="${rows[0].key}"]`,
    )!;
    act(() => {
      ControlledResizeObserver.emit(row0, 360);
    });
    expect(rowStart(container, rows[1].key)).toBe(360);

    // 模拟外层切到 display:none / content-visibility:hidden 时浏览器报 0px
    heights.set(rows[0].key, 0);
    act(() => {
      ControlledResizeObserver.emit(row0, 0, 0);
    });

    expect(rowStart(container, rows[1].key)).toBe(360);
  });

  it("Given row 0 was measured at 180px before hiding a tab, When row 0 grows to 420px while inactive and the tab resumes, Then row 0 re-measures synchronously to 420px so row 1 does not overlap", () => {
    vi.stubGlobal("ResizeObserver", ControlledResizeObserver);
    const scrollElement = makeScrollElement();
    const rows = makeRows(4);
    const heights = new Map<string, number>([
      [rows[0].key, 180],
      [rows[1].key, 40],
      [rows[2].key, 120],
      [rows[3].key, 120],
    ]);
    stubRowHeights(heights);

    const { container, rerender } = render(
      <Harness rows={rows} scrollElement={scrollElement} active />,
    );

    const row0Before = container.querySelector<HTMLElement>(
      `[data-row-key="${rows[0].key}"]`,
    )!;
    act(() => {
      ControlledResizeObserver.emit(row0Before, 180);
    });
    expect(rowStart(container, rows[1].key)).toBe(180);

    // 切走 tab（虚拟行卸载）期间，row 0 流式输出长高到 420px
    rerender(
      <Harness rows={rows} scrollElement={scrollElement} active={false} />,
    );
    heights.set(rows[0].key, 420);

    // 切回 tab：即便 ResizeObserver 尚未异步投递，同步测量也必须读到 420px，
    // 不得因旧缓存或合成 scroll 触发 isScrolling=true 而把 row 1 压在 180px 处。
    rerender(<Harness rows={rows} scrollElement={scrollElement} active />);

    expect(rowStart(container, rows[1].key)).toBe(420);
  });

  it("Given row 0 is 360px and row 1 is 40px, When ResizeObserver fires with a stale data-index pointing to row 0 on a node whose data-row-key is row 1, Then row 0 is not overwritten with 40px", () => {
    vi.stubGlobal("ResizeObserver", ControlledResizeObserver);
    const scrollElement = makeScrollElement();
    const rows = makeRows(4);
    const heights = new Map<string, number>([
      [rows[0].key, 360],
      [rows[1].key, 40],
      [rows[2].key, 120],
      [rows[3].key, 120],
    ]);
    stubRowHeights(heights);

    const { container } = render(
      <Harness rows={rows} scrollElement={scrollElement} />,
    );

    const row0 = container.querySelector<HTMLElement>(
      `[data-row-key="${rows[0].key}"]`,
    )!;
    const row1 = container.querySelector<HTMLElement>(
      `[data-row-key="${rows[1].key}"]`,
    )!;
    act(() => {
      ControlledResizeObserver.emit(row0, 360);
      ControlledResizeObserver.emit(row1, 40);
    });
    expect(rowStart(container, rows[1].key)).toBe(360);

    // 模拟行列表前移/变更期间，row 1 节点上仍带着过期 data-index="0"
    row1.setAttribute("data-index", "0");
    act(() => {
      ControlledResizeObserver.emit(row1, 40);
    });

    expect(rowStart(container, rows[1].key)).toBe(360);
  });

  it("Given cached heights at 900px width, When the scroll container narrows to 480px while inactive and resumes with taller wrapped rows, Then stale width-900px heights are invalidated", () => {
    vi.stubGlobal("ResizeObserver", ControlledResizeObserver);
    const scrollElement = makeScrollElement(900, 600);
    const rows = makeRows(4);
    const heights = new Map<string, number>([
      [rows[0].key, 160],
      [rows[1].key, 40],
      [rows[2].key, 120],
      [rows[3].key, 120],
    ]);
    stubRowHeights(heights);

    const { container, rerender } = render(
      <Harness rows={rows} scrollElement={scrollElement} active />,
    );
    const row0 = container.querySelector<HTMLElement>(
      `[data-row-key="${rows[0].key}"]`,
    )!;
    act(() => {
      ControlledResizeObserver.emit(row0, 160, 900);
    });
    expect(rowStart(container, rows[1].key)).toBe(160);

    // 切走 tab，期间用户打开右侧工具窗导致容器变窄到 480px，折行后 row 0 实际高 340px
    rerender(
      <Harness rows={rows} scrollElement={scrollElement} active={false} />,
    );
    setScrollWidth(scrollElement, 480);
    heights.set(rows[0].key, 340);

    rerender(<Harness rows={rows} scrollElement={scrollElement} active />);
    act(() => {
      ControlledResizeObserver.emit(scrollElement, 600, 480);
    });

    expect(rowStart(container, rows[1].key)).toBe(340);
  });

  it("Given a row mounts while actively scrolling and ResizeObserver does not fire, When scrolling settles after 150ms, Then the mounted row is re-measured so the next row does not overlap", () => {
    vi.useFakeTimers();
    vi.stubGlobal("ResizeObserver", ControlledResizeObserver);
    const scrollElement = makeScrollElement(800, 300);
    const rows = makeRows(20);
    const heights = new Map<string, number>(
      rows.map((r, i) => [r.key, i === 12 ? 320 : 100]),
    );
    stubRowHeights(heights);

    const { container } = render(
      <Harness rows={rows} scrollElement={scrollElement} active />,
    );

    // 快速滚到第 12 行附近：触发 scroll 事件置 isScrolling=true，新挂载的行跳过同步测量
    act(() => {
      scrollElement.scrollTop = 1500;
      scrollElement.dispatchEvent(new Event("scroll"));
    });

    // 滚动停下 150ms 后，虚拟器应兜底复测所有已挂载行，让 row 13 落到 row 12 + 320px 处
    act(() => {
      vi.advanceTimersByTime(160);
    });

    const start12 = rowStart(container, rows[12].key);
    const start13 = rowStart(container, rows[13].key);
    expect(start13 - start12).toBe(320);
  });

  it("Given row 0 was measured at 160px at 900px width and then scrolled off-screen, When the active container narrows to 480px and the user scrolls back to top, Then row 0 measures at its new 340px height instead of reusing stale 160px", () => {
    vi.useFakeTimers();
    vi.stubGlobal("ResizeObserver", ControlledResizeObserver);
    const scrollElement = makeScrollElement(900, 300);
    const rows = makeRows(20);
    const heights = new Map<string, number>(
      rows.map((r, i) => [r.key, i === 0 ? 160 : 120]),
    );
    stubRowHeights(heights);

    const { container } = render(
      <Harness rows={rows} scrollElement={scrollElement} active />,
    );
    expect(rowStart(container, rows[1].key)).toBe(160);

    // 滚到底部附近让 row 0 卸载出 DOM，同时它的 160px 留在缓存里
    act(() => {
      scrollElement.scrollTop = 2000;
      scrollElement.dispatchEvent(new Event("scroll"));
      vi.advanceTimersByTime(160);
    });
    expect(
      container.querySelector(`[data-row-key="${rows[0].key}"]`),
    ).toBeNull();

    // 在活跃态下打开右侧工具窗把容器缩窄到 480px，row 0 折行后变为 340px
    setScrollWidth(scrollElement, 480);
    heights.set(rows[0].key, 340);
    act(() => {
      ControlledResizeObserver.emit(scrollElement, 300, 480);
    });

    // 滚回顶部：row 0 重新挂载后必须以 340px 落位，不得沿用 900px 时的旧 160px
    act(() => {
      scrollElement.scrollTop = 0;
      scrollElement.dispatchEvent(new Event("scroll"));
      vi.advanceTimersByTime(160);
    });

    expect(rowStart(container, rows[1].key)).toBe(340);
  });

  it("Given a tall row (480px) mounts with scrollElement already attached, When initial measure() runs without a follow-up ResizeObserver change, Then row 0 stays measured at 480px instead of collapsing to estimateSize(154px) and permanently overlapping row 1", () => {
    vi.stubGlobal("ResizeObserver", ControlledResizeObserver);
    const scrollElement = makeScrollElement(860, 600);
    const rows = makeRows(4);
    const heights = new Map<string, number>([
      [rows[0].key, 480],
      [rows[1].key, 40],
      [rows[2].key, 120],
      [rows[3].key, 120],
    ]);
    stubRowHeights(heights);

    // 模拟真实会话结束 awaitingTranscript 时挂载 ChatTranscript（scrollElement 已有值）
    const { container } = render(
      <Harness rows={rows} scrollElement={scrollElement} active />,
    );

    // 即使 ResizeObserver 从未再投递（或投递了同样的 480px），row 1 也必须落在 480px
    expect(rowStart(container, rows[1].key)).toBe(480);
  });

  it("Given a tab was scrolled deep (5400px) before hiding and shrank while hidden (e.g. compact_boundary), When it resumes and the browser clamps scrollTop to maxScrollTop (900px), Then virtualizer syncs to the clamped offset so all viewport rows mount", () => {
    vi.stubGlobal("ResizeObserver", ControlledResizeObserver);
    const scrollElement = makeScrollElement(800, 300);
    // 模拟真实浏览器对 scrollTop 的 [0, maxScrollTop] 夹紧行为
    let maxScrollTop = 5700;
    let rawTop = 0;
    Object.defineProperty(scrollElement, "scrollTop", {
      configurable: true,
      get: () => rawTop,
      set: (v: number) => {
        rawTop = Math.max(0, Math.min(v, maxScrollTop));
      },
    });

    const initialRows = makeRows(60);
    const heights = new Map<string, number>(
      initialRows.map((r) => [r.key, 100]),
    );
    stubRowHeights(heights);

    const { container, rerender } = render(
      <Harness rows={initialRows} scrollElement={scrollElement} active />,
    );

    // 滚到 5400px
    act(() => {
      scrollElement.scrollTop = 5400;
      scrollElement.dispatchEvent(new Event("scroll"));
    });

    // 切走 tab
    rerender(
      <Harness
        rows={initialRows}
        scrollElement={scrollElement}
        active={false}
      />,
    );

    // 隐藏期间发生 compact_boundary 折叠：行数变为 40 条每条 30px（总高 1200px，maxScrollTop=900px）
    const shrunkRows = Array.from({ length: 40 }, (_, idx) => ({
      autonomous: false,
      isFirstOfMessage: true,
      isLastOfMessage: true,
      item: {
        text: `shrunk-${idx}`,
        type: "text" as const,
        uiStateKey: `message:${idx + 200}:text:0`,
      },
      key: `message:${idx + 200}:text:0`,
      messageId: idx + 200,
    }));
    for (const r of shrunkRows) heights.set(r.key, 30);
    maxScrollTop = 900;
    scrollElement.scrollTop = 900; // 浏览器在容器缩矮时已自动夹紧到 900

    // 切回 tab：scrollTop 实际被夹在 900px（对应 row 30..39），但若把过期的 5400px
    // 喂给 virtualizer，它只会挂载最后 7 行（row 33..39），视口上半截 row 30..32 空白！
    rerender(
      <Harness rows={shrunkRows} scrollElement={scrollElement} active />,
    );

    expect(
      container.querySelector(`[data-row-key="${shrunkRows[30].key}"]`),
    ).not.toBeNull();
    expect(
      container.querySelector(`[data-row-key="${shrunkRows[31].key}"]`),
    ).not.toBeNull();
  });

  it("Given a tab grew while hidden and the parent scroll hook jumps el.scrollTop to the new bottom on resume, When the restore render commits before any async scroll event fires, Then the bottom rows are mounted immediately", () => {
    vi.stubGlobal("ResizeObserver", ControlledResizeObserver);
    const scrollElement = makeScrollElement(800, 300);
    const initialRows = makeRows(10);
    const grownRows = makeRows(50);
    // 模拟 50 行按 154px 估算高（总高 7700px），切走前停在顶部（scrollTop=0），
    // 隐藏期间新增 40 行后新底部为 7400px。
    const heights = new Map<string, number>(grownRows.map((r) => [r.key, 154]));
    stubRowHeights(heights);

    function ParentWrapper({
      rows,
      active,
      jumpToOnResume,
    }: {
      rows: TranscriptRow[];
      active: boolean;
      jumpToOnResume?: number;
    }) {
      // 模拟 ChatPanel 的 useTranscriptScroll：父级 useLayoutEffect 在子级
      // useTranscriptVirtualizer 之后运行，把 scrollTop 直接跳到新底部（不派发同步 scroll）。
      useLayoutEffect(() => {
        if (active && jumpToOnResume != null) {
          scrollElement.scrollTop = jumpToOnResume;
        }
      }, [active, jumpToOnResume]);
      return (
        <Harness rows={rows} scrollElement={scrollElement} active={active} />
      );
    }

    const { container, rerender } = render(
      <ParentWrapper rows={initialRows} active />,
    );
    expect(
      container.querySelector(`[data-row-key="${initialRows[0].key}"]`),
    ).not.toBeNull();

    // 切走 tab，期间新增 40 行（总高 7700px，新底部 scrollTop=7400px）
    rerender(<ParentWrapper rows={initialRows} active={false} />);
    rerender(<ParentWrapper rows={grownRows} active={false} />);

    // 切回 tab，父级 layout effect 立即把 scrollTop 推到 7400（尚未触发异步 scroll 事件）
    rerender(<ParentWrapper rows={grownRows} active jumpToOnResume={7400} />);

    expect(
      container.querySelector(`[data-row-key="${grownRows[49].key}"]`),
    ).not.toBeNull();
  });
});

describe("useTranscriptVirtualizer · 有未结束插件调用的行不卸下", () => {
  function renderRow(row: TranscriptRow) {
    return (
      <TranscriptRowView
        row={{
          ...row,
          message: { id: row.messageId, role: "assistant" } as NonNullable<
            TranscriptRow["message"]
          >,
        }}
        liveTail=""
        liveBlocks={undefined}
        liveRetry={null}
        showIndicator={false}
        compacting={false}
        reconnecting={false}
      />
    );
  }

  it("Given row 0 holds a plugin page with an open call, When it is scrolled far away, Then it stays mounted at its place until the call ends", async () => {
    vi.stubGlobal("ResizeObserver", ControlledResizeObserver);
    vi.stubGlobal("IntersectionObserver", undefined);
    const scrollElement = makeScrollElement();
    const rows = makeRows(100);
    if (rows[0].item.type === "text") rows[0].item.text = "<poll>a</poll>";
    stubRowHeights(new Map());

    let endCall: () => void = () => {};
    const registry = new SurfaceRegistry<SurfacePlugin>([
      {
        pluginKey: "acme.poll",
        version: "1.0.0",
        entryHash: "poll",
        claims: [{ placement: "tag", name: "poll" }],
        ref: { actions: ["call"], domains: [], assets: {}, config: {} },
      },
    ]);
    const surfaces: SurfacesPort = {
      registry: { getSnapshot: () => registry, subscribe: () => () => {} },
      loadFile: async () => new TextEncoder().encode("<p>poll</p>").buffer,
      openCall: () => ({
        opened: Promise.resolve(null),
        onMessage: () => {},
        onEnd: (listener) => {
          endCall = () => listener({ ok: true, result: null });
        },
        send: () => {},
        close: () => {},
      }),
    };
    const { container } = render(
      <TranscriptPortsProvider ports={{ surfaces } as TranscriptPorts}>
        <Harness
          rows={rows}
          scrollElement={scrollElement}
          renderRow={renderRow}
        />
      </TranscriptPortsProvider>,
    );
    await act(async () => {});
    const iframe = container.querySelector("iframe")!;
    const pageWindow = { postMessage: () => {} };
    Object.defineProperty(iframe, "contentWindow", { value: pageWindow });
    const scrollTo = (top: number) =>
      act(() => {
        scrollElement.scrollTop = top;
        scrollElement.dispatchEvent(new Event("scroll"));
      });
    const mounted = () =>
      [...container.querySelectorAll("[data-row-key]")].map((el) =>
        Number(el.getAttribute("data-index")),
      );

    await act(async () => {
      window.dispatchEvent(
        new MessageEvent("message", {
          source: pageWindow as unknown as MessageEventSource,
          data: {
            jsonrpc: "2.0",
            id: "1",
            method: "surface/call-open",
            params: { callId: "c1", tool: "watch" },
          },
        }),
      );
    });
    scrollTo(9000);

    expect(container.querySelector("iframe")).toBe(iframe);
    expect(rowStart(container, rows[0].key)).toBe(0);
    expect(mounted()[0]).toBe(0);
    expect(mounted()[1]).toBeGreaterThan(20);

    act(() => endCall());
    expect(container.querySelector("iframe")).toBeNull();
    expect(mounted()[0]).toBeGreaterThan(20);
  });
});
