import { render } from "@testing-library/react";
import * as React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useTabStripScroll } from "../use-tab-strip-scroll";

// happy-dom 没有布局：滚动区的尺寸由测试按需钉死。
function sizeScroller(
  el: HTMLElement,
  scrollWidth: number,
  clientWidth: number,
) {
  Object.defineProperty(el, "scrollWidth", {
    configurable: true,
    value: scrollWidth,
  });
  Object.defineProperty(el, "clientWidth", {
    configurable: true,
    value: clientWidth,
  });
}

function Strip({ ids, activeId }: { ids: string[]; activeId: string | null }) {
  const ref = React.useRef<HTMLDivElement>(null);
  useTabStripScroll(ref, activeId);
  return (
    <div ref={ref} data-testid="scroller">
      {ids.map((id) => (
        <span key={id} data-tab-id={id} />
      ))}
    </div>
  );
}

function wheel(el: HTMLElement, deltaX: number, deltaY: number) {
  const ev = new WheelEvent("wheel", {
    deltaX,
    deltaY,
    bubbles: true,
    cancelable: true,
  });
  el.dispatchEvent(ev);
  return ev;
}

describe("useTabStripScroll · 滚轮", () => {
  it("Given 标签栏放不下（会横向滚）, When 竖向滚轮, Then 标签栏横向滚动且不让页面跟着滚", () => {
    const { getByTestId } = render(<Strip ids={["a"]} activeId={null} />);
    const el = getByTestId("scroller");
    sizeScroller(el, 1600, 900);

    const ev = wheel(el, 0, 120);

    expect(el.scrollLeft).toBe(120);
    expect(ev.defaultPrevented).toBe(true);
  });

  it("Given 触控板横向手势（横向分量更大）, When 滚动, Then 交给浏览器原生横滚，不再叠加", () => {
    const { getByTestId } = render(<Strip ids={["a"]} activeId={null} />);
    const el = getByTestId("scroller");
    sizeScroller(el, 1600, 900);

    const ev = wheel(el, 80, 10);

    expect(el.scrollLeft).toBe(0);
    expect(ev.defaultPrevented).toBe(false);
  });

  it("Given 标签栏放得下, When 竖向滚轮, Then 什么都不拦", () => {
    const { getByTestId } = render(<Strip ids={["a"]} activeId={null} />);
    const el = getByTestId("scroller");
    sizeScroller(el, 900, 900);

    const ev = wheel(el, 0, 120);

    expect(el.scrollLeft).toBe(0);
    expect(ev.defaultPrevented).toBe(false);
  });
});

describe("useTabStripScroll · 切到的 tab 滚进可视区", () => {
  const scrolled: Array<{ id: string | undefined; opts: unknown }> = [];
  beforeEach(() => {
    scrolled.length = 0;
    Element.prototype.scrollIntoView = vi.fn(function (
      this: HTMLElement,
      opts?: unknown,
    ) {
      scrolled.push({ id: this.dataset.tabId, opts });
    });
  });
  afterEach(() => {
    // @ts-expect-error 测试里装的替身，还原成 happy-dom 的缺省（没有）。
    delete Element.prototype.scrollIntoView;
  });

  it("Given 切到另一个 tab（⌘数字 / 侧栏点开 / 新开会话）, When 渲染, Then 只把它滚到刚好看得见（不居中、不动纵向）", () => {
    const { rerender } = render(<Strip ids={["a", "b", "c"]} activeId="a" />);
    scrolled.length = 0;

    rerender(<Strip ids={["a", "b", "c"]} activeId="c" />);

    expect(scrolled).toEqual([
      { id: "c", opts: { block: "nearest", inline: "nearest" } },
    ]);
  });

  it("Given 没有活动 tab, When 渲染, Then 不滚", () => {
    render(<Strip ids={["a"]} activeId={null} />);
    expect(scrolled).toEqual([]);
  });
});
