// 部门循环引用（规格 2026-11-30「部门循环引用」）：组织页、详情与记忆目录都要照常
// 返回，每个部门只出现一次；环里的部门以根的样子露出来，用户才有机会把它挪走。

import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  useOrgData: vi.fn(),
  useOrgIndexView: vi.fn(),
}));

vi.mock("sonner", () => ({ toast: { error: vi.fn() } }));
vi.mock("../org/use-org-data", () => ({ useOrgData: mocks.useOrgData }));
vi.mock("../org/use-org-index-view", () => ({
  useOrgIndexView: mocks.useOrgIndexView,
}));
// Agent 详情会拖着 wails 绑定的整棵树（本用例只看部门），与组织页测试同样挡掉。
vi.mock("../org/org-detail-agent", () => ({
  OrgDetailAgent: () => <div data-testid="agent-detail" />,
}));

import { buildMemoryDirectory } from "../memory-page/directory";
import { OrgChartPage } from "../org-chart-page";
import { OrgDetailDepartmentHeader } from "../org/org-detail-department-header";
import {
  OrgDetailDepartment,
  departmentSubtreeIds,
} from "../org/org-detail-department";
import type { OrgAgent, OrgDepartment } from "../org/types";

const dept = (overrides: Partial<OrgDepartment> = {}): OrgDepartment =>
  ({
    id: 1,
    name: "工程部",
    description: "",
    icon: "hammer",
    accentColor: "agent-2",
    parentId: 0,
    leadAgentId: 0,
    leadAgentName: "",
    sortOrder: 0,
    directAgentCount: 0,
    subdepartmentCount: 0,
    memberCount: 0,
    defaultEngineProfileId: 0,
    createtime: 0,
    updatetime: 0,
    ...overrides,
  }) as OrgDepartment;

const agent = (overrides: Partial<OrgAgent> = {}): OrgAgent =>
  ({
    id: 1,
    name: "CEO 助手",
    description: "",
    avatarColor: "agent-1",
    avatarIcon: "",
    avatarDataUrl: "",
    systemBadge: "DEFAULT",
    departmentId: 0,
    departmentName: "",
    parentAgentId: 0,
    parentAgentName: "",
    agentBackendId: 0,
    sortOrder: 0,
    prompt: [],
    skills: [],
    engineProfileId: 0,
    createtime: 0,
    updatetime: 0,
    ...overrides,
  }) as OrgAgent;

// 1 ↔ 2 互指、3 接在 1 下面、4 是自己的上级、5 是正常的顶层并带一个子部门 6。
const CYCLE: OrgDepartment[] = [
  dept({ id: 1, name: "工程部", parentId: 2, sortOrder: 1 }),
  dept({ id: 2, name: "平台组", parentId: 1, sortOrder: 1 }),
  dept({ id: 3, name: "尾巴组", parentId: 1, sortOrder: 2 }),
  dept({ id: 4, name: "自环组", parentId: 4, sortOrder: 2 }),
  dept({ id: 5, name: "产品部", parentId: 0, sortOrder: 3 }),
  dept({ id: 6, name: "设计组", parentId: 5, sortOrder: 1 }),
];

const AGENTS: OrgAgent[] = [
  agent({ id: 1, name: "CEO 助手" }),
  agent({ id: 2, name: "Eva", systemBadge: "", departmentId: 3, sortOrder: 1 }),
];

function orgData(overrides: Record<string, unknown> = {}) {
  const noop = vi.fn();
  return {
    loading: false,
    error: null,
    departments: CYCLE,
    agents: AGENTS,
    engineProfiles: [],
    availableTools: [],
    moveAgent: noop,
    moveDepartment: noop,
    reorderAgents: noop,
    reorderDepartments: noop,
    updateDepartment: noop,
    deleteDepartment: noop,
    updateAgent: noop,
    deleteAgent: noop,
    uploadAgentAvatar: noop,
    deleteAgentAvatar: noop,
    setMemberEngine: noop,
    setMemberExecConstraint: noop,
    setMemberSkillGrants: noop,
    setDepartmentEngine: noop,
    createDepartment: noop,
    createAgent: noop,
    retryLoad: noop,
    ...overrides,
  };
}

beforeEach(() => {
  mocks.useOrgIndexView.mockReturnValue({
    selected: null,
    setSelected: vi.fn(),
    needsSetup: false,
    setNeedsSetup: vi.fn(),
  });
  mocks.useOrgData.mockReturnValue(orgData());
});

describe("组织页 · 部门循环引用", () => {
  it("Given 部门成环, When 渲染组织页, Then 每个部门只出现一次，摘要照常算", () => {
    render(
      <MemoryRouter initialEntries={["/org"]}>
        <OrgChartPage />
      </MemoryRouter>,
    );

    for (const department of CYCLE) {
      expect(screen.getAllByTestId(`org-group-${department.id}`)).toHaveLength(
        1,
      );
    }
    // 环上的 1、2、4 与正常的 5 是顶层；3 在 1 下、6 在 5 下。
    expect(
      screen.getByText("4 departments · 2 sub-departments · 2 agents"),
    ).toBeInTheDocument();
  });
});

describe("部门详情 · 部门循环引用", () => {
  it("Given 上级链成环, When 渲染详情头, Then 路径只画到它自己，不会绕不完", () => {
    render(
      <OrgDetailDepartmentHeader
        department={CYCLE[0]}
        allDepartments={CYCLE}
        identity={{
          name: CYCLE[0].name,
          description: "",
          onNameChange: vi.fn(),
          onDescriptionChange: vi.fn(),
          mark: {
            iconKey: "hammer",
            color: "agent-2",
            onPickIcon: vi.fn(),
            onPickColor: vi.fn(),
          },
        }}
        onDelete={vi.fn()}
        onClose={vi.fn()}
      />,
    );

    expect(screen.getByText("工程部")).toBeInTheDocument();
    expect(screen.queryByText("平台组")).not.toBeInTheDocument();
  });

  it("Given 上级链成环, When 选上级, Then 环里的另一个部门与它的后代都不在候选里", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(
      <OrgDetailDepartment
        department={CYCLE[0]}
        allDepartments={CYCLE}
        allAgents={AGENTS}
        leadCandidates={[]}
        engineProfiles={[]}
        onSetEngine={vi.fn()}
        onUpdate={vi.fn().mockResolvedValue(undefined)}
        onMove={vi.fn().mockResolvedValue(undefined)}
        onDelete={vi.fn().mockResolvedValue(undefined)}
        onSelect={vi.fn()}
        onClose={vi.fn()}
      />,
    );

    const parent = screen.getByRole("combobox", { name: "Parent" });
    // 现在的上级照旧显示出来（数据如此），但不能再选它一次。
    expect(parent).toHaveTextContent("平台组");

    await user.click(parent);
    const options = screen
      .getAllByRole("option")
      .map((option) => option.textContent ?? "");
    expect(options.some((text) => /top level/i.test(text))).toBe(true);
    expect(options).toContain("自环组");
    expect(options).not.toContain("工程部");
    expect(options).not.toContain("平台组");
    expect(options).not.toContain("尾巴组");
  });
});

describe("部门删除确认 · 部门循环引用", () => {
  it("Given 1 ↔ 2 互指, When 统计删 1 会带走的记忆, Then 连环上的 2 和尾巴 3 一起算（与后端级联删除一致）", () => {
    expect([...departmentSubtreeIds(CYCLE, 1)].sort()).toEqual([1, 2, 3]);
    expect([...departmentSubtreeIds(CYCLE, 4)]).toEqual([4]);
    expect([...departmentSubtreeIds(CYCLE, 5)].sort()).toEqual([5, 6]);
  });
});

describe("记忆目录 · 部门循环引用", () => {
  it("Given 部门成环, When 建归属目录, Then 每个部门一次，环上的部门当顶层，尾巴留在下面", () => {
    const directory = buildMemoryDirectory({
      globalLabel: "Global",
      departments: CYCLE,
      agents: [],
      projects: [],
    });

    expect(
      directory.departments.map((entry) => [entry.owner.id, entry.depth]),
    ).toEqual([
      [1, 0],
      [3, 1],
      [2, 0],
      [4, 0],
      [5, 0],
      [6, 1],
    ]);
  });

  it("Given 同一份数据倒序, When 建归属目录, Then 结果一样", () => {
    const forward = buildMemoryDirectory({
      globalLabel: "Global",
      departments: CYCLE,
      agents: [],
      projects: [],
    });
    const backward = buildMemoryDirectory({
      globalLabel: "Global",
      departments: [...CYCLE].reverse(),
      agents: [],
      projects: [],
    });

    expect(backward.departments).toEqual(forward.departments);
  });
});
