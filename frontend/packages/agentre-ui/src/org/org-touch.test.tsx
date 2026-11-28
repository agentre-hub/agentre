// 手机触屏档（touch）：工具清单与组头收放三角的点按区。
// 视觉尽量不变，命中区 ≥44px；不传 touch 时与桌面一致。
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { OrgGroupHeader } from "./org-group-header";
import type { OrgIndexGroup } from "./org-index-model";
import { OrgToolList } from "./org-tool-list";

const svgClass = (el: HTMLElement) =>
  el.querySelector("svg")?.getAttribute("class") ?? "";

describe("OrgToolList touch", () => {
  it("授权键视觉 28px、点按区 44px", () => {
    render(
      <OrgToolList
        toolKeys={["org"]}
        agentTools={[]}
        onToggleGrant={vi.fn()}
        touch
      />,
    );
    const grant = screen.getByRole("button", { name: /^Grant / });
    expect(grant).toHaveClass("h-7", "relative", "before:-inset-y-2");
  });

  it("不传 touch：与桌面一致", () => {
    render(
      <OrgToolList
        toolKeys={["org"]}
        agentTools={[]}
        onToggleGrant={vi.fn()}
      />,
    );
    expect(screen.getByRole("button", { name: /^Grant / })).not.toHaveClass(
      "h-7",
    );
  });
});

describe("OrgGroupHeader 摘要档的收放三角", () => {
  const group = {
    depth: 0,
    department: { id: 3, name: "Eng", memberCount: 5 },
  } as OrgIndexGroup;

  it("三角 16px，点按区 44×44", () => {
    render(
      <OrgGroupHeader
        group={group}
        selected={false}
        onSelect={vi.fn()}
        summary
        onToggleExpanded={vi.fn()}
      />,
    );
    const toggle = screen.getByTestId("org-group-toggle-3");
    expect(toggle).toHaveClass("relative", "before:-inset-3.5");
    expect(svgClass(toggle)).toContain("size-4");
  });

  it("不传 summary：三角仍是 12px", () => {
    render(
      <OrgGroupHeader
        group={group}
        selected={false}
        onSelect={vi.fn()}
        onToggleExpanded={vi.fn()}
      />,
    );
    const toggle = screen.getByTestId("org-group-toggle-3");
    expect(toggle).not.toHaveClass("before:-inset-3.5");
    expect(svgClass(toggle)).toContain("size-3");
  });
});
