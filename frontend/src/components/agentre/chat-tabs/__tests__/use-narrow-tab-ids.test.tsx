import { act, render } from "@testing-library/react";
import * as React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useNarrowTabIds } from "../use-narrow-tab-ids";

// happy-dom 没有布局：装一个只记回调的假 ResizeObserver，由测试按宽度喂条目。
type Entry = { target: Element; contentRect: { width: number } };
let fire: (entries: Entry[]) => void = () => {};
const observed: Element[] = [];

class FakeResizeObserver {
  constructor(cb: (entries: Entry[]) => void) {
    fire = cb;
  }
  observe(el: Element) {
    observed.push(el);
  }
  disconnect() {}
}

function Probe({
  ids,
  onNarrow,
}: {
  ids: string[];
  onNarrow: (ids: ReadonlySet<string>) => void;
}) {
  const ref = React.useRef<HTMLDivElement>(null);
  const narrow = useNarrowTabIds(ref, ids);
  onNarrow(narrow);
  return (
    <div ref={ref}>
      {ids.map((id) => (
        <span key={id} data-tab-id={id} />
      ))}
    </div>
  );
}

describe("useNarrowTabIds", () => {
  beforeEach(() => {
    observed.length = 0;
    vi.stubGlobal("ResizeObserver", FakeResizeObserver);
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("Given 一格压到 87px、一格还有 88px, When 观察器回报, Then 只有前者算窄（与 Tab 的 @max-[88px] 胶囊收起同一条线）", () => {
    let narrow: ReadonlySet<string> = new Set();
    render(<Probe ids={["a", "b"]} onNarrow={(n) => (narrow = n)} />);
    const [a, b] = observed;

    act(() => {
      fire([
        { target: a, contentRect: { width: 87 } },
        { target: b, contentRect: { width: 88 } },
      ]);
    });

    expect([...narrow]).toEqual(["a"]);
  });

  it("Given 窄的那格又被放宽, When 观察器回报, Then 不再算窄", () => {
    let narrow: ReadonlySet<string> = new Set();
    render(<Probe ids={["a"]} onNarrow={(n) => (narrow = n)} />);
    const [a] = observed;

    act(() => fire([{ target: a, contentRect: { width: 40 } }]));
    expect(narrow.size).toBe(1);
    act(() => fire([{ target: a, contentRect: { width: 200 } }]));
    expect(narrow.size).toBe(0);
  });

  it("Given 窄的那格被关掉, When tab 列表变化, Then 它不再留在集合里", () => {
    let narrow: ReadonlySet<string> = new Set();
    const { rerender } = render(
      <Probe ids={["a", "b"]} onNarrow={(n) => (narrow = n)} />,
    );
    const [a] = observed;
    act(() => fire([{ target: a, contentRect: { width: 40 } }]));
    expect([...narrow]).toEqual(["a"]);

    rerender(<Probe ids={["b"]} onNarrow={(n) => (narrow = n)} />);
    expect(narrow.size).toBe(0);
  });

  it("Given 环境没有 ResizeObserver, When 渲染, Then 恒为空集（宿主改走 TabStrip 的 narrowTabIds 注入）", () => {
    vi.unstubAllGlobals();
    vi.stubGlobal("ResizeObserver", undefined);
    let narrow: ReadonlySet<string> = new Set(["x"]);
    render(<Probe ids={["a"]} onNarrow={(n) => (narrow = n)} />);
    expect(narrow.size).toBe(0);
  });
});
