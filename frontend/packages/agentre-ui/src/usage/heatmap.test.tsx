import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import * as React from "react";
import { describe, expect, it } from "vitest";

import { TouchProvider } from "../ui/touch";
import {
  Heatmap,
  HEATMAP_DESKTOP_WEEKS,
  HEATMAP_MOBILE_WEEKS,
  heatmapColumnsFor,
  HeatmapLegend,
  useHeatmapWeeks,
} from "./heatmap";

const days = [
  { day: "2026-08-28", count: 12 },
  { day: "2026-08-24", count: 3 },
];
const conversations = (n: number) => `${n} conversations`;

function grid(props: Partial<React.ComponentProps<typeof Heatmap>> = {}) {
  return (
    <Heatmap
      label="Activity"
      to="2026-08-28"
      weeks={5}
      days={days}
      formatCount={conversations}
      {...props}
    />
  );
}

function cellOf(day: string): HTMLElement {
  const cell = document.querySelector<HTMLElement>(`[data-day="${day}"]`);
  if (!cell) throw new Error(`no cell for ${day}`);
  return cell;
}

function WeeksProbe({ width }: { width: number }) {
  const { ref, weeks } = useHeatmapWeeks();
  return (
    <div
      data-testid="probe"
      ref={(node) => {
        // 测试环境没有布局，clientWidth 恒为 0；把真机上量到的那个值摆进去。
        if (node)
          Object.defineProperty(node, "clientWidth", {
            value: width,
            configurable: true,
          });
        ref(node);
      }}
    >
      {weeks}
    </div>
  );
}

describe("useHeatmapWeeks", () => {
  it.each([
    [702, heatmapColumnsFor(702)],
    [878, HEATMAP_DESKTOP_WEEKS],
    [0, HEATMAP_MOBILE_WEEKS],
  ])("容器宽 %i 时画 %i 周", (width, weeks) => {
    render(<WeeksProbe width={width} />);
    expect(screen.getByTestId("probe").textContent).toBe(String(weeks));
  });
});

describe("Heatmap", () => {
  it("悬停报出那天的日期与数值，换一格换一份，离开就收起", () => {
    render(grid());
    expect(screen.queryByTestId("heat-tooltip")).toBeNull();

    fireEvent.mouseEnter(cellOf("2026-08-28"));
    expect(screen.getByTestId("heat-tooltip").textContent).toBe(
      "Aug 28, 2026 · 12 conversations",
    );
    fireEvent.mouseEnter(cellOf("2026-08-24"));
    expect(screen.getByTestId("heat-tooltip").textContent).toContain(
      "3 conversations",
    );
    fireEvent.mouseLeave(screen.getByTestId("heat-cells"));
    expect(screen.queryByTestId("heat-tooltip")).toBeNull();
  });

  it("还没到的那天没有读数，也不上色", () => {
    render(grid());
    const blanks = screen
      .getAllByTestId("heat-cell")
      .filter((c) => !c.hasAttribute("data-day"));
    expect(blanks).toHaveLength(1); // 08-28 是周五，只差周六
    expect(blanks[0].className).not.toMatch(/\bbg-/);
    fireEvent.mouseEnter(blanks[0]);
    expect(screen.queryByTestId("heat-tooltip")).toBeNull();
  });

  it("鼠标不动而数据后到：读数跟着新数据走", () => {
    const { rerender } = render(grid({ days: undefined }));
    fireEvent.mouseEnter(cellOf("2026-08-28"));
    expect(screen.getByTestId("heat-tooltip").textContent).toContain(
      "0 conversations",
    );
    rerender(grid());
    expect(screen.getByTestId("heat-tooltip").textContent).toContain(
      "12 conversations",
    );
  });

  it("键盘：聚焦停在今天，左右换周、上下换天，Home / End 到两端，读屏听得到", async () => {
    const user = userEvent.setup();
    render(grid());
    await user.tab();
    expect(screen.getByRole("group", { name: "Activity" })).toHaveFocus();
    const readout = () => screen.getByRole("status").textContent;
    expect(readout()).toBe("Aug 28, 2026 · 12 conversations");

    await user.keyboard("{ArrowRight}{ArrowDown}");
    expect(readout()).toContain("Aug 28, 2026"); // 不会走到今天之后
    await user.keyboard("{ArrowUp}{ArrowUp}{ArrowUp}{ArrowUp}");
    expect(readout()).toBe("Aug 24, 2026 · 3 conversations");
    await user.keyboard("{ArrowLeft}");
    expect(readout()).toContain("Aug 17, 2026");
    await user.keyboard("{Home}");
    expect(readout()).toContain("Jul 26, 2026");
    await user.keyboard("{End}");
    expect(readout()).toContain("Aug 28, 2026");
    await user.tab();
    expect(screen.queryByTestId("heat-tooltip")).toBeNull();
  });

  it("触屏：没点时图下方只有图例，不写操作说明；点一格同一行显示当天，数据更新后仍是那一天", () => {
    const { rerender } = render(
      <TouchProvider>{grid({ legend: true })}</TouchProvider>,
    );
    const readout = () => screen.getByTestId("heatmap-readout").textContent;
    expect(readout()).toBe("");
    expect(screen.getAllByTestId("heat-legend")).toHaveLength(1);

    fireEvent.click(cellOf("2026-08-24"));
    expect(readout()).toBe("Aug 24, 2026 (Mon) · 3 conversations");
    expect(screen.queryByTestId("heat-tooltip")).toBeNull();

    // 截止日往后走了一周：同一坐标已经换成别的日子。
    rerender(
      <TouchProvider>{grid({ to: "2026-09-04", legend: true })}</TouchProvider>,
    );
    expect(readout()).toContain("Aug 24, 2026");
    rerender(
      <TouchProvider>{grid({ to: "2026-12-31", legend: true })}</TouchProvider>,
    );
    expect(readout()).toBe("");
    expect(screen.getAllByTestId("heat-legend")).toHaveLength(1);
  });

  it("图例五档，从少到多", () => {
    render(<HeatmapLegend />);
    expect(
      screen.getAllByTestId("heat-legend-swatch").map((el) => el.dataset.level),
    ).toEqual(["0", "1", "2", "3", "4"]);
    expect(screen.getByTestId("heat-legend").textContent).toBe("LessMore");
  });
});
