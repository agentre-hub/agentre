import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { OrgAgentRow } from "./org-agent-row";
import { orgStackedPaddingLeft } from "./org-indent";
import type { OrgIndexRow } from "./org-index-model";

const row = { agent: { id: 7, name: "Eva" } } as OrgIndexRow;

function renderRow(gap?: string) {
  return render(
    <OrgAgentRow
      row={row}
      indent={0}
      selected={false}
      onSelect={vi.fn()}
      gap={gap}
    />,
  );
}

describe("OrgAgentRow gap", () => {
  it("给了 gap：画 6px status-waiting 点，可读名带原因", () => {
    const { container } = renderRow("Cannot chat yet");
    const dot = container.querySelector("[data-gap-dot]")!;
    expect(dot).toBeInTheDocument();
    expect(dot).toHaveAttribute("aria-hidden", "true");
    expect(dot.className).toContain("size-1.5");
    expect(dot.className).toContain("bg-status-waiting");
    expect(
      screen.getByRole("button", { name: "Eva, Cannot chat yet" }),
    ).toBeInTheDocument();
  });

  it("没给 gap：无点，可读名仍是名字本身", () => {
    const { container } = renderRow();
    expect(container.querySelector("[data-gap-dot]")).toBeNull();
    expect(screen.getByTestId("org-row-select-7")).not.toHaveAttribute(
      "aria-label",
    );
  });
});

describe('OrgAgentRow 两行档（density="stacked"）', () => {
  const engineRow = {
    agent: {
      id: 7,
      name: "Eva",
      engine: { name: "Claude Code" },
    },
  } as unknown as OrgIndexRow;

  function renderStacked(r: OrgIndexRow, gap?: string) {
    return render(
      <OrgAgentRow
        row={r}
        indent={0}
        selected={false}
        onSelect={vi.fn()}
        density="stacked"
        gap={gap}
      />,
    );
  }

  it("第二行是生效的引擎配置名，选择按钮命中区 ≥44px", () => {
    renderStacked(engineRow);
    expect(screen.getByTestId("org-row-second-7")).toHaveTextContent(
      /^Claude Code$/,
    );
    expect(screen.getByTestId("org-row-select-7").className).toContain(
      "min-h-11",
    );
  });

  it("手机上读作一份名单：不画缩进导引线，组内的行与组头同一条左缘", () => {
    const { container } = render(
      <OrgAgentRow
        row={engineRow}
        indent={1}
        selected={false}
        onSelect={vi.fn()}
        density="stacked"
      />,
    );
    expect(
      container.querySelector('[data-slot="org-indent-rail"]'),
    ).not.toBeInTheDocument();
    expect(screen.getByTestId("org-row-7").style.paddingLeft).toBe(
      `${orgStackedPaddingLeft(0)}px`,
    );
  });

  it("待配置：原因以可见文字替换第二行，点与可读名保留", () => {
    const { container } = renderStacked(engineRow, "Cannot chat yet");
    const second = screen.getByTestId("org-row-second-7");
    expect(second).toHaveTextContent("Cannot chat yet");
    expect(second).not.toHaveTextContent("Claude Code");
    expect(container.querySelector("[data-gap-dot]")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Eva, Cannot chat yet" }),
    ).toBeInTheDocument();
  });

  it("不传 density：没有第二行，行尾仍是引擎配置名", () => {
    render(
      <OrgAgentRow
        row={engineRow}
        indent={0}
        selected={false}
        onSelect={vi.fn()}
      />,
    );
    expect(screen.queryByTestId("org-row-second-7")).toBeNull();
    expect(screen.getByTestId("org-row-tail-7")).toHaveTextContent(
      "Claude Code",
    );
  });
});

// 组织索引（规格 2026-11-25「组织索引」）：行尾写成员生效的引擎配置名，跟随时同样写名字。
// 解析不到任何一份时行尾不写。
describe("OrgAgentRow 引擎配置行尾", () => {
  const engineRow = (
    engine: {
      name: string;
      model?: string;
      modelSource?: "provider" | "cli";
    } | null,
  ) =>
    ({
      agent: {
        id: 7,
        name: "Eva",
        engine,
      },
    }) as unknown as OrgIndexRow;

  it("Given a host that speaks engine profiles, When the row renders, Then the tail is the effective engine profile name", () => {
    render(
      <OrgAgentRow
        row={engineRow({ name: "Team Codex" })}
        indent={0}
        selected={false}
        onSelect={vi.fn()}
      />,
    );
    expect(screen.getByTestId("org-row-tail-7")).toHaveTextContent(
      /^Team Codex$/,
    );
  });

  it("Given the member resolves to no engine profile, When the row renders, Then there is no tail rather than a stale backend name", () => {
    render(
      <OrgAgentRow
        row={engineRow(null)}
        indent={0}
        selected={false}
        onSelect={vi.fn()}
      />,
    );
    expect(screen.queryByTestId("org-row-tail-7")).toBeNull();
  });

  it("Given the stacked density, When the row renders, Then the second line is the engine profile name", () => {
    render(
      <OrgAgentRow
        row={engineRow({ name: "Team Codex" })}
        indent={0}
        selected={false}
        onSelect={vi.fn()}
        density="stacked"
      />,
    );
    expect(screen.getByTestId("org-row-second-7")).toHaveTextContent(
      /^Team Codex$/,
    );
  });

  // 规格 2026-12-10「组织索引」：有生效的模型覆盖时行尾在引擎配置名后接型号。
  it("Given the member's model override applies, When the row renders in either density, Then the engine profile name is followed by the model", () => {
    const { unmount } = render(
      <OrgAgentRow
        row={engineRow({ name: "Standard", model: "Sonnet 4.5" })}
        indent={0}
        selected={false}
        onSelect={vi.fn()}
      />,
    );
    expect(screen.getByTestId("org-row-tail-7")).toHaveTextContent(
      /^Standard · Sonnet 4\.5$/,
    );
    unmount();

    render(
      <OrgAgentRow
        row={engineRow({ name: "Standard", model: "Sonnet 4.5" })}
        indent={0}
        selected={false}
        onSelect={vi.fn()}
        density="stacked"
      />,
    );
    expect(screen.getByTestId("org-row-second-7")).toHaveTextContent(
      /^Standard · Sonnet 4\.5$/,
    );
  });

  it("Given a CLI-source override following the CLI default, When the row renders, Then the tail names the CLI default", () => {
    render(
      <OrgAgentRow
        row={engineRow({ name: "Codex", model: "", modelSource: "cli" })}
        indent={0}
        selected={false}
        onSelect={vi.fn()}
      />,
    );
    expect(screen.getByTestId("org-row-tail-7")).toHaveTextContent(
      /^Codex · CLI default$/,
    );
  });

  it("Given a CLI-source override with a resolved model, When the row renders, Then the model is shown, not the CLI default", () => {
    render(
      <OrgAgentRow
        row={engineRow({ name: "Codex", model: "gpt-5", modelSource: "cli" })}
        indent={0}
        selected={false}
        onSelect={vi.fn()}
      />,
    );
    expect(screen.getByTestId("org-row-tail-7")).toHaveTextContent(
      /^Codex · gpt-5$/,
    );
  });

  it("Given a provider-source override, When the row renders, Then the tail is engine and model", () => {
    render(
      <OrgAgentRow
        row={engineRow({
          name: "Standard",
          model: "Sonnet 4.5",
          modelSource: "provider",
        })}
        indent={0}
        selected={false}
        onSelect={vi.fn()}
      />,
    );
    expect(screen.getByTestId("org-row-tail-7")).toHaveTextContent(
      /^Standard · Sonnet 4\.5$/,
    );
  });

  it("Given no applicable override, When the row renders, Then only the engine name shows (even with a provider source and empty model)", () => {
    render(
      <OrgAgentRow
        row={engineRow({
          name: "Standard",
          model: "",
          modelSource: "provider",
        })}
        indent={0}
        selected={false}
        onSelect={vi.fn()}
      />,
    );
    expect(screen.getByTestId("org-row-tail-7")).toHaveTextContent(
      /^Standard$/,
    );
  });
});

describe("OrgAgentRow 空间不够时", () => {
  it("Given 名字、上级与引擎配置名放不下一行, Then 名字按自身宽度占位，引擎配置名最先截断并能悬停看全", () => {
    render(
      <OrgAgentRow
        row={
          {
            agent: {
              id: 7,
              name: "Release Manager",
              engine: { name: "Claude Code · 工作" },
            },
            reportsToName: "Eva",
          } as unknown as OrgIndexRow
        }
        indent={0}
        selected={false}
        onSelect={vi.fn()}
      />,
    );
    const shrink = (el: Element) =>
      Number(/shrink-\[(\d+)\]/.exec(el.className)?.[1] ?? 1);
    const nameBox = screen.getByText("Release Manager").parentElement!;
    const tail = screen.getByTestId("org-row-tail-7");
    const reportsTo = document.querySelector(
      '[data-slot="org-row-reports-to"]',
    )!;

    // flex-1 的基准宽是 0：名字只分得到别人挑剩的。
    expect(nameBox).toHaveClass("flex-auto", "min-w-0");
    expect(tail).toHaveClass("min-w-0", "truncate");
    expect(tail).toHaveAttribute("title", "Claude Code · 工作");
    expect(shrink(tail)).toBeGreaterThan(shrink(reportsTo));
    expect(shrink(reportsTo)).toBeGreaterThan(shrink(nameBox));
  });
});
