import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// 部门详情「成员默认引擎」（规格 2026-11-25「部门」）：在「归属 / 负责人」下，同一张引擎卡
// 与选择弹层；第一项为「跟随上级部门」（顶层部门为「跟随账号默认」）。

const app = vi.hoisted(() => ({
  GetDepartmentEngine: vi.fn(),
  ListMemoriesByOwners: vi.fn(),
  CountMemoriesByOwners: vi.fn(),
}));
vi.mock("../../../../../wailsjs/go/app/App", async (importActual) => ({
  ...(await importActual<Record<string, unknown>>()),
  ...app,
}));
const nav = vi.hoisted(() => ({ openEngineProfileCreate: vi.fn() }));
vi.mock("../../settings/engine-profile-create", () => nav);

import { OrgDetailDepartment } from "../org-detail-department";
import type { OrgDepartment } from "../types";
import type { engine_profile_svc } from "../../../../../wailsjs/go/models";

const PROFILES = [
  { id: 1, name: "Default Claude", type: "claudecode", agentCount: 2 },
  { id: 2, name: "Team Codex", type: "codex", agentCount: 0 },
] as unknown as engine_profile_svc.EngineProfileItem[];

const top = {
  id: 1,
  name: "Engineering",
  description: "",
  icon: "",
  accentColor: "agent-2",
  parentId: 0,
  leadAgentId: 0,
  defaultEngineProfileId: 0,
} as unknown as OrgDepartment;
const sub = { ...top, id: 2, name: "Backend", parentId: 1 } as OrgDepartment;

function view(over: Record<string, unknown> = {}) {
  return {
    departmentId: 1,
    engineProfileId: 0,
    inherited: {
      engineProfileId: 1,
      engineProfileName: "Default Claude",
      runtimeType: "claudecode",
      source: "account_default",
    },
    effective: {
      engineProfileId: 1,
      engineProfileName: "Default Claude",
      runtimeType: "claudecode",
      source: "account_default",
    },
    ...over,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  app.GetDepartmentEngine.mockResolvedValue(view());
  app.ListMemoriesByOwners.mockResolvedValue([]);
  app.CountMemoriesByOwners.mockResolvedValue([]);
  window.go = { app: { App: app } } as unknown as typeof window.go;
});
afterEach(() => {
  delete window.go;
});

function renderDept(department: OrgDepartment) {
  const onSetEngine = vi
    .fn()
    .mockResolvedValue(
      view({ departmentId: department.id, engineProfileId: 2 }),
    );
  render(
    <MemoryRouter>
      <OrgDetailDepartment
        department={department}
        allDepartments={[top, sub]}
        allAgents={[]}
        leadCandidates={[]}
        engineProfiles={PROFILES}
        onSetEngine={onSetEngine}
        onUpdate={vi.fn().mockResolvedValue(undefined)}
        onMove={vi.fn().mockResolvedValue(undefined)}
        onDelete={vi.fn().mockResolvedValue(undefined)}
        onSelect={vi.fn()}
        onClose={vi.fn()}
      />
    </MemoryRouter>,
  );
  return { onSetEngine };
}

describe("部门「成员默认引擎」", () => {
  it("Given a top-level department, When the structure column renders, Then the engine field sits under the leader and follows the account default", async () => {
    renderDept(top);
    const structure = screen.getByRole("region", { name: "Structure" });
    const field = await within(structure).findByRole("region", {
      name: "Default engine for members",
    });
    expect(
      within(field).getByText("Follows account default"),
    ).toBeInTheDocument();
    expect(app.GetDepartmentEngine).toHaveBeenCalledWith({ departmentId: 1 });
  });

  it("Given a sub-department, When the picker opens and a profile is picked, Then the first item follows the parent department and the department engine write carries the pick", async () => {
    app.GetDepartmentEngine.mockResolvedValue(view({ departmentId: 2 }));
    const { onSetEngine } = renderDept(sub);
    const field = await screen.findByRole("region", {
      name: "Default engine for members",
    });
    await userEvent.click(
      within(field).getByRole("button", { name: /Default Claude/ }),
    );
    const options = screen.getAllByRole("menuitemradio");
    expect(options[0]).toHaveTextContent(
      "Follows parent department · Default Claude",
    );
    await userEvent.click(options[2]);
    expect(onSetEngine).toHaveBeenCalledWith({
      departmentId: 2,
      engineProfileId: 2,
    });
    expect(
      await within(field).findByRole("button", { name: /Team Codex/ }),
    ).toBeInTheDocument();
  });
});
