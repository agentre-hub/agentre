import { render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { OrgDetailAgent } from "../org-detail-agent";
import { OrgDetailDepartment } from "../org-detail-department";
import type { OrgAgent, OrgDepartment } from "../types";
import { noEngineWrites } from "./engine-props";

// 模型目录随 config:changed / sync:applied 静默重读：这里只要事件订阅不真的碰 window.runtime。
vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: vi.fn(() => vi.fn()),
}));

// 详情落在主区，分三栏：身份 / 行为 / 执行。部门没有第二组身份字段，它的名字 / 描述 /
// 记号 / 主题色全在共享身份区那一行里，往下只剩 结构 / 成员 两栏。
// 每一栏都是一个具名 region，读屏能直接跳；字段集合与今天一致，变的是它们落在哪一栏。

const dept: OrgDepartment = {
  id: 1,
  name: "工程部",
  description: "",
  icon: "hammer",
  accentColor: "agent-2",
  parentId: 0,
  leadAgentId: 0,
  leadAgentName: "",
  sortOrder: 1,
  directAgentCount: 1,
  subdepartmentCount: 0,
  memberCount: 1,
  createtime: 0,
  updatetime: 0,
} as OrgDepartment;

const agent = (overrides: Partial<OrgAgent> = {}): OrgAgent =>
  ({
    id: 7,
    name: "Eva",
    description: "工程总监",
    avatarColor: "agent-2",
    avatarIcon: "",
    avatarDataUrl: "",
    systemBadge: "",
    departmentId: 1,
    departmentName: "工程部",
    parentAgentId: 0,
    parentAgentName: "",
    engineProfileId: 5,
    sortOrder: 1,
    prompt: ["你是 Eva。"],
    skills: [],
    effectiveEngine: {
      engineProfileId: 5,
      engineProfileName: "Claude Code",
      runtimeType: "claudecode",
      source: "account_default",
    },
    tools: [],
    createtime: 0,
    updatetime: 0,
    ...overrides,
  }) as OrgAgent;

beforeEach(() => {
  window.go = {
    app: {
      App: {
        GetBackendCapabilities: vi
          .fn()
          .mockResolvedValue({ capabilities: ["mcp_tools"] }),
      },
    },
  };
});

afterEach(() => {
  delete window.go;
});

function renderAgent(overrides: Partial<OrgAgent> = {}) {
  render(
    <MemoryRouter initialEntries={["/org"]}>
      <OrgDetailAgent
        agent={agent(overrides)}
        departments={[dept]}
        agents={[agent(overrides)]}
        engineProfiles={[]}
        engineWrites={noEngineWrites()}
        isLeadOf={null}
        availableTools={["org"]}
        onUpdate={vi.fn().mockResolvedValue(undefined)}
        onMove={vi.fn().mockResolvedValue(undefined)}
        onDelete={vi.fn().mockResolvedValue(undefined)}
        onUploadAvatar={vi.fn().mockResolvedValue(undefined)}
        onDeleteAvatar={vi.fn().mockResolvedValue(undefined)}
        onClose={vi.fn()}
      />
    </MemoryRouter>,
  );
}

describe("agent detail columns", () => {
  it("Given an agent is selected, When the detail renders, Then it has the three columns identity / behavior / execution", () => {
    renderAgent();
    expect(
      screen.getByRole("region", { name: "Identity" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("region", { name: "Behavior" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("region", { name: "Execution" }),
    ).toBeInTheDocument();
  });

  it("Given the shared identity header, When the columns render, Then placement, behavior and execution remain in their columns", async () => {
    renderAgent();

    const identity = screen.getByRole("region", { name: "Identity" });
    const header = screen.getByLabelText("Name").closest("header")!;
    expect(within(header).getByLabelText("Description")).toBeInTheDocument();
    expect(within(header).getByLabelText("Change avatar")).toBeInTheDocument();
    expect(within(identity).queryByLabelText("Name")).toBeNull();
    // 归属：身份栏里的那一个下拉（部门 / 上级 Agent 二选一）。
    expect(
      within(identity).getByRole("combobox", { name: "Placement" }),
    ).toBeInTheDocument();

    const behavior = screen.getByRole("region", { name: "Behavior" });
    expect(
      within(behavior).getByLabelText("System Prompt"),
    ).toBeInTheDocument();
    expect(
      await within(behavior).findByRole("list", { name: "Tools" }),
    ).toBeInTheDocument();

    const execution = screen.getByRole("region", { name: "Execution" });
    expect(
      within(execution).getByRole("heading", { name: "Engine" }),
    ).toBeInTheDocument();
  });
});

describe("department detail columns", () => {
  it("Given a department is selected, When the detail renders, Then identity sits in the header and structure / members keep their columns", () => {
    render(
      <OrgDetailDepartment
        department={dept}
        allDepartments={[dept]}
        allAgents={[]}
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

    // 身份只有 header 里那一行：名字 / 描述 / 记号 / 主题色都在里面。
    const header = screen.getByLabelText("Name").closest("header")!;
    expect(within(header).getByLabelText("Description")).toBeInTheDocument();
    expect(within(header).getByLabelText("Change icon")).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Identity" })).toBeNull();

    const structure = screen.getByRole("region", { name: "Structure" });
    expect(
      within(structure).getByRole("combobox", { name: "Parent" }),
    ).toBeInTheDocument();
    expect(
      within(structure).getByRole("combobox", { name: "Leader" }),
    ).toBeInTheDocument();

    const members = screen.getByRole("region", { name: "Members" });
    expect(
      within(members).getByRole("heading", { name: "Members" }),
    ).toBeInTheDocument();
  });
});
