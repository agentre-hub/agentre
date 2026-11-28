import "@testing-library/jest-dom/vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { OrgSkillGrants, buildOrgSkillChips } from "./org-skill-grants";

// 「技能」（规格「成员详情『执行』栏」2）：技能授权芯片（继承 / 强制开 / 强制关）加「管理
// 技能」；授权的包在某台设备上没装时芯片带警示色并写「<设备名> 未装」；运行时不支持技能包时
// 只显示一行原因；与新运行时对不上的授权显示为失效并可一键移除。

describe("buildOrgSkillChips", () => {
  it("Given grants over a catalog, Then inherited packs come first, then forced on, then forced off, and missing devices attach to their pack", () => {
    const chips = buildOrgSkillChips({
      grants: [
        { id: "superpowers@market", enabled: true },
        { id: "noisy@market", enabled: false },
      ],
      packs: [
        { id: "docs@market", name: "docs", globallyEnabled: true, count: 4 },
        { id: "noisy@market", name: "noisy", globallyEnabled: true },
        { id: "superpowers@market", name: "Superpowers", count: 12 },
      ],
      missing: [{ packId: "superpowers@market", deviceNames: ["gpu-box"] }],
    });

    expect(chips).toEqual([
      {
        id: "docs@market",
        label: "docs",
        count: 4,
        tone: "inherit",
        missingOn: [],
      },
      {
        id: "superpowers@market",
        label: "Superpowers",
        count: 12,
        tone: "on",
        missingOn: ["gpu-box"],
      },
      {
        id: "noisy@market",
        label: "noisy",
        count: undefined,
        tone: "off",
        missingOn: [],
      },
    ]);
  });

  it("Given a grant whose pack is not in the catalog, Then its label falls back to the pack id before @", () => {
    expect(
      buildOrgSkillChips({
        grants: [{ id: "ghost@local", enabled: true }],
        packs: [],
        missing: [],
      })[0],
    ).toMatchObject({ label: "ghost", tone: "on" });
  });
});

describe("OrgSkillGrants", () => {
  it("Given chips, When rendered, Then a pack missing on a device is marked with a warning and that device, and overrides can be removed", async () => {
    const onRemove = vi.fn();
    const onManage = vi.fn();
    render(
      <OrgSkillGrants
        chips={[
          { id: "docs@m", label: "docs", tone: "inherit", missingOn: [] },
          {
            id: "sp@m",
            label: "Superpowers",
            tone: "on",
            missingOn: ["gpu-box", "cpu-box"],
          },
        ]}
        invalid={[]}
        onRemove={onRemove}
        onManage={onManage}
      />,
    );

    const missing = screen.getByText("Not installed on gpu-box, cpu-box");
    expect(missing.closest("[data-skill-chip]")).toHaveAttribute(
      "data-missing",
      "true",
    );
    expect(screen.queryByRole("button", { name: "Remove docs" })).toBeNull();
    await userEvent.click(
      screen.getByRole("button", { name: "Remove Superpowers" }),
    );
    expect(onRemove).toHaveBeenCalledWith("sp@m");
    await userEvent.click(
      screen.getByRole("button", { name: "Manage skills" }),
    );
    expect(onManage).toHaveBeenCalledTimes(1);
  });

  it("Given grants made for another runtime, When rendered, Then they are listed as stale and one click removes them", async () => {
    const onRemoveInvalid = vi.fn();
    render(
      <OrgSkillGrants
        chips={[]}
        invalid={[{ id: "old@m", label: "old" }]}
        onRemove={vi.fn()}
        onRemoveInvalid={onRemoveInvalid}
      />,
    );

    const stale = screen.getByRole("group", {
      name: "These grants were made for another runtime and no longer apply",
    });
    expect(within(stale).getByText("old")).toBeInTheDocument();
    await userEvent.click(
      screen.getByRole("button", { name: "Remove stale grants" }),
    );
    expect(onRemoveInvalid).toHaveBeenCalledTimes(1);
  });

  it("Given a runtime without skill packs, When rendered, Then only the reason line shows", () => {
    render(
      <OrgSkillGrants
        chips={[{ id: "docs@m", label: "docs", tone: "on", missingOn: [] }]}
        invalid={[]}
        unsupportedRuntime="openclaw"
        onRemove={vi.fn()}
        onManage={vi.fn()}
      />,
    );

    expect(
      screen.getByText(
        "OpenClaw Gateway manages its own skills; Agentre does not grant skill packs per member",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText("docs")).toBeNull();
    expect(screen.queryByRole("button", { name: "Manage skills" })).toBeNull();
  });
});
