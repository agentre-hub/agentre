import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const toastError = vi.hoisted(() => vi.fn());
vi.mock("sonner", () => ({ toast: { error: toastError } }));

import { OrgDetailAgent } from "../org-detail-agent";
import type { OrgAgent, OrgDepartment } from "../types";
import { noEngineWrites } from "./engine-props";

// agent() 是测试夹具。execTargets 是这条 Agent 后端与技能授权的唯一真源
// （R15/R15e）；单档场景占绝大多数，所以夹具额外收 agentBackendId/skills 两个
// **夹具自己的**便捷参数，据它们派生出单元素 execTargets。需要多档的测试直接显式
// 传 execTargets 覆盖掉这份派生。
type AgentOverrides = Partial<OrgAgent> & {
  agentBackendId?: number;
  skills?: { id: string; enabled: boolean }[];
};

const agent = (overrides: AgentOverrides = {}): OrgAgent => {
  const {
    agentBackendId = 0,
    skills = [
      { id: "superpowers@m", enabled: true },
      { id: "frontend-design@m", enabled: true },
    ],
    ...rest
  } = overrides;
  const base = {
    id: 7,
    name: "Eva",
    description: "工程总监",
    avatarColor: "agent-2",
    avatarDataUrl: "",
    systemBadge: "",
    departmentId: 1,
    departmentName: "工程部",
    parentAgentId: 0,
    parentAgentName: "",
    sortOrder: 1,
    prompt: ["你是 Eva。", "负责工程。"],
    execTargets: agentBackendId > 0 ? [{ id: 1, agentBackendId, skills }] : [],
    effectiveEngine: {
      engineProfileId: 5,
      engineProfileName: "Claude Code",
      runtimeType: "claudecode",
      source: "account_default",
    },
    createtime: 0,
    updatetime: 0,
  };
  return { ...base, ...rest } as OrgAgent;
};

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

function renderPanel(
  overrides: AgentOverrides = {},
  availableTools: string[] = [],
) {
  const onUpdate = vi.fn().mockResolvedValue(undefined);
  const onDelete = vi.fn().mockResolvedValue(undefined);
  const onUploadAvatar = vi.fn().mockResolvedValue(undefined);
  const onDeleteAvatar = vi.fn().mockResolvedValue(undefined);
  const onClose = vi.fn();
  render(
    <MemoryRouter initialEntries={["/org"]}>
      <OrgDetailAgent
        agent={agent(overrides)}
        departments={[dept]}
        agents={[]}
        engineProfiles={[]}
        engineWrites={noEngineWrites()}
        isLeadOf={null}
        availableTools={availableTools}
        onUpdate={onUpdate}
        onMove={vi.fn().mockResolvedValue(undefined)}
        onDelete={onDelete}
        onUploadAvatar={onUploadAvatar}
        onDeleteAvatar={onDeleteAvatar}
        onClose={onClose}
      />
    </MemoryRouter>,
  );
  return { onUpdate, onDelete, onUploadAvatar, onDeleteAvatar };
}

function withCaps(caps: string[]) {
  // 面板渲染即调 GetBackendCapabilities（经 useBackendCapabilities，按生效引擎配置的运行时）。
  // 该 binding 走真实 wailsjs App.js（读 window.go.app.App.*），故测试把返回挂到
  // window.go 上覆盖默认空能力（与 chat-panel 等既有模式一致）。
  window.go = {
    app: {
      App: {
        GetBackendCapabilities: vi.fn().mockResolvedValue({
          capabilities: caps,
          permissionModeMeta: null,
        }),
      },
    },
  };
}

beforeEach(() => {
  // 默认空能力，保证未显式 withCaps 的面板测试也能渲染
  // （否则真实 App.js 在 window.go 缺失时抛 Cannot read 'app'）。
  withCaps([]);
});

afterEach(() => {
  delete window.go;
});

describe("OrgDetailAgent", () => {
  it("does not render role or initials inputs", () => {
    renderPanel();
    expect(screen.queryByLabelText("agent-role")).toBeNull();
    expect(screen.queryByLabelText("agent-initials")).toBeNull();
  });

  it("renders identity fields and all sixteen colors inside the shared mark popover", async () => {
    const user = userEvent.setup();
    renderPanel();
    expect(screen.getByLabelText("Name")).toBeInTheDocument();
    expect(screen.getByLabelText("Description")).toBeInTheDocument();
    expect(screen.getAllByLabelText("Change avatar")).toHaveLength(1);
    await user.click(screen.getByLabelText("Change avatar"));
    const colors = screen.getByRole("group", { name: "Color" });
    expect(within(colors).getAllByRole("button")).toHaveLength(16);
    expect(
      within(colors).getByRole("button", { name: "agent-16" }),
    ).toBeInTheDocument();
  });

  it("offers preset, icon, letter and image modes in the shared avatar popover", async () => {
    const user = userEvent.setup();
    renderPanel();
    await user.click(screen.getByLabelText("Change avatar"));
    for (const name of ["Presets", "Icons", "Letters", "Image"]) {
      expect(screen.getByRole("tab", { name })).toBeInTheDocument();
    }
  });

  // 决策 11：不写「向用户解释我们设计」的说明文字，systemPromptHint 点名要删。
  // 「风格 / 语气 / 边界都写进 system prompt —— 不另设字段」讲的是我们没做什么，
  // 用户此刻做决定用不上它；约束该由控件表达。保留的是当下要用的信息（离线说明、
  // 不可用原因、部门删除两策略），它们各有自己的守卫。
  it("Given the behavior column, When it renders, Then the system prompt carries no design-explaining hint", () => {
    renderPanel();
    expect(screen.getByLabelText("System Prompt")).toBeInTheDocument();
    expect(screen.queryByText(/No separate fields are used/)).toBeNull();
    expect(screen.queryByText(/Put style, tone, and boundaries/)).toBeNull();
  });

  it("counts non-whitespace chars in system prompt", async () => {
    const user = userEvent.setup();
    renderPanel({ prompt: [] });
    const ta = screen.getByLabelText("System Prompt");
    await user.type(ta, "hello 世界");
    expect(screen.getByText(/7 chars/)).toBeInTheDocument();
  });

  it.each(["", "data:image/png;base64,aGVsbG8="])(
    "Given uploaded image %s, When uploading or replacing through the shared image port, Then the Wails callback receives the new data URL",
    async (avatarDataUrl) => {
      const user = userEvent.setup();
      const { onUploadAvatar } = renderPanel({ avatarDataUrl });
      await user.click(screen.getByLabelText("Change avatar"));
      await user.click(screen.getByRole("tab", { name: "Image" }));
      expect(
        screen.getByRole("button", {
          name: avatarDataUrl ? "Replace" : "Upload",
        }),
      ).toBeInTheDocument();
      expect(
        screen.getByText("PNG / JPG / WEBP · Max 2MB"),
      ).toBeInTheDocument();
      const file = new File([new Uint8Array([1, 2, 3])], "a.png", {
        type: "image/png",
      });
      const input = document.querySelector(
        'input[type="file"]',
      ) as HTMLInputElement | null;
      if (!input) throw new Error("file input not found");
      fireEvent.change(input, { target: { files: [file] } });
      // FileReader.readAsDataURL 是异步的,等条件而不是等时钟:固定 50ms 在整套并发下
      // 不够用,onload 还没触发断言就落在「调用次数 0」上(同文件另外三处已用 waitFor)。
      await waitFor(() =>
        expect(onUploadAvatar).toHaveBeenCalledWith({
          id: 7,
          dataUrl: expect.stringMatching(/^data:image\/png;base64,/),
        }),
      );
    },
  );

  it("deletes an uploaded avatar through the shared image port", async () => {
    const user = userEvent.setup();
    const { onDeleteAvatar } = renderPanel({
      avatarDataUrl: "data:image/png;base64,aGVsbG8=",
    });
    await user.click(screen.getByLabelText("Change avatar"));
    expect(screen.getByRole("button", { name: "Replace" })).toBeInTheDocument();
    await user.click(
      screen.getByRole("button", { name: "Delete uploaded avatar" }),
    );
    expect(onDeleteAvatar).toHaveBeenCalledWith({ id: 7 });
  });

  it("rejects avatar files over 2MB before the upload port is called", async () => {
    const user = userEvent.setup();
    const { onUploadAvatar } = renderPanel();
    await user.click(screen.getByLabelText("Change avatar"));
    await user.click(screen.getByRole("tab", { name: "Image" }));
    const file = new File([new Uint8Array(2 * 1024 * 1024 + 1)], "large.png", {
      type: "image/png",
    });
    const input = document.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement | null;
    if (!input) throw new Error("file input not found");
    fireEvent.change(input, { target: { files: [file] } });
    expect(
      await screen.findByText(
        "Image too large. Please upload a file under 2MB",
      ),
    ).toBeInTheDocument();
    expect(onUploadAvatar).not.toHaveBeenCalled();
  });

  it("renders the Tools section as one list with no second entry point (no switch, no Add Tool dialog)", async () => {
    withCaps(["skills", "mcp_tools"]);
    renderPanel({ tools: [], agentBackendId: 5 }, ["org"]);
    expect(await screen.findByText("Tools")).toBeInTheDocument();
    expect(
      await screen.findByRole("list", { name: "Tools" }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add Tool" })).toBeNull();
    expect(screen.queryByRole("switch", { name: /Org Structure/i })).toBeNull();
  });

  it("grants the org tool from its row in the tool list and saves it", async () => {
    withCaps(["skills", "mcp_tools"]);
    const user = userEvent.setup();
    const { onUpdate } = renderPanel({ tools: [], agentBackendId: 5 }, ["org"]);
    await user.click(
      await screen.findByRole("button", { name: "Grant Org Structure" }),
    );
    await waitFor(() => expect(onUpdate).toHaveBeenCalled());
    expect(onUpdate).toHaveBeenCalledWith(
      expect.objectContaining({
        tools: expect.arrayContaining([
          expect.objectContaining({ key: "org", enabled: true }),
        ]),
      }),
    );
  });

  it("renders the Org Structure chip when the org tool is enabled", async () => {
    withCaps(["skills", "mcp_tools"]);
    renderPanel({ tools: [{ key: "org", enabled: true }], agentBackendId: 5 }, [
      "org",
    ]);
    await screen.findByText("Tools");
    expect(screen.getByText("Org Structure")).toBeInTheDocument();
  });

  it("renders the reports-to badge avatar at a legible size (size-5, not the cramped size-3.5)", () => {
    const target = agent({ id: 99, name: "Boss", avatarColor: "agent-3" });
    render(
      <MemoryRouter initialEntries={["/org"]}>
        <OrgDetailAgent
          agent={agent({ parentAgentId: 99 })}
          departments={[dept]}
          agents={[target]}
          engineProfiles={[]}
          engineWrites={noEngineWrites()}
          isLeadOf={null}
          availableTools={[]}
          onUpdate={vi.fn().mockResolvedValue(undefined)}
          onMove={vi.fn().mockResolvedValue(undefined)}
          onDelete={vi.fn().mockResolvedValue(undefined)}
          onUploadAvatar={vi.fn().mockResolvedValue(undefined)}
          onDeleteAvatar={vi.fn().mockResolvedValue(undefined)}
          onClose={vi.fn()}
        />
      </MemoryRouter>,
    );
    // 汇报给徽章里的目标头像（role=img, aria-label=目标名）必须 ≥ 行高 (16px)，
    // 否则字母/图标被挤成 8px 糊点。size-3.5(14px) 是历史遗留的过小值。
    const avatar = screen.getByRole("img", { name: "Boss" });
    expect(avatar.className).toContain("size-5");
    expect(avatar.className).not.toContain("size-3.5");
  });

  describe("OrgDetailAgent auto-save", () => {
    it("removes the cancel and save footer buttons", () => {
      renderPanel();
      expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
      expect(screen.queryByRole("button", { name: "Cancel" })).toBeNull();
    });

    it("saves the name on blur", async () => {
      // R15: 保存要求至少一个执行目标，这里显式配一个，测的是「改名会保存」这件事本身。
      const { onUpdate } = renderPanel({ agentBackendId: 5 });
      const input = screen.getByLabelText("Name");
      fireEvent.change(input, { target: { value: "Boris 二号" } });
      fireEvent.blur(input);
      await waitFor(() => expect(onUpdate).toHaveBeenCalled());
      expect(onUpdate).toHaveBeenCalledWith(
        expect.objectContaining({ name: "Boris 二号" }),
      );
    });
  });
});

describe("OrgDetailAgent 删除失败", () => {
  it("Given 删除写入失败（带码）, When 确认删除, Then 确认框留着，后端那句话在页脚、原文进 title，不弹 toast", async () => {
    toastError.mockReset();
    const onDelete = vi
      .fn()
      .mockRejectedValue(new Error("agentre-code:14000 Agent 不存在"));
    render(
      <MemoryRouter initialEntries={["/org"]}>
        <OrgDetailAgent
          agent={agent()}
          departments={[dept]}
          agents={[]}
          engineProfiles={[]}
          engineWrites={noEngineWrites()}
          isLeadOf={null}
          availableTools={[]}
          onUpdate={vi.fn().mockResolvedValue(undefined)}
          onMove={vi.fn().mockResolvedValue(undefined)}
          onDelete={onDelete}
          onUploadAvatar={vi.fn().mockResolvedValue(undefined)}
          onDeleteAvatar={vi.fn().mockResolvedValue(undefined)}
          onClose={vi.fn()}
        />
      </MemoryRouter>,
    );
    await userEvent.click(screen.getByRole("button", { name: "Delete Agent" }));
    await userEvent.click(
      screen.getByRole("button", { name: /Confirm Delete/ }),
    );

    const line = await screen.findByRole("alert");
    expect(line).toHaveTextContent("Agent 不存在");
    expect(line).not.toHaveTextContent("agentre-code");
    expect(line).toHaveAttribute("title", "agentre-code:14000 Agent 不存在");
    expect(toastError).not.toHaveBeenCalled();
    expect(
      screen.getByRole("button", { name: /Confirm Delete/ }),
    ).toBeInTheDocument();
  });

  it("Given 删除写入失败（不带码）, When 确认删除, Then 页脚是通用句，机器原话只进 title；重开确认框时不留上次的失败", async () => {
    toastError.mockReset();
    const onDelete = vi
      .fn()
      .mockRejectedValue(new Error("sqlite: disk I/O error"));
    render(
      <MemoryRouter initialEntries={["/org"]}>
        <OrgDetailAgent
          agent={agent()}
          departments={[dept]}
          agents={[]}
          engineProfiles={[]}
          engineWrites={noEngineWrites()}
          isLeadOf={null}
          availableTools={[]}
          onUpdate={vi.fn().mockResolvedValue(undefined)}
          onMove={vi.fn().mockResolvedValue(undefined)}
          onDelete={onDelete}
          onUploadAvatar={vi.fn().mockResolvedValue(undefined)}
          onDeleteAvatar={vi.fn().mockResolvedValue(undefined)}
          onClose={vi.fn()}
        />
      </MemoryRouter>,
    );
    await userEvent.click(screen.getByRole("button", { name: "Delete Agent" }));
    await userEvent.click(
      screen.getByRole("button", { name: /Confirm Delete/ }),
    );

    const line = await screen.findByRole("alert");
    expect(line).toHaveTextContent("Couldn't delete it");
    expect(line).not.toHaveTextContent("sqlite");
    expect(line).toHaveAttribute("title", "sqlite: disk I/O error");
    expect(toastError).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await userEvent.click(screen.getByRole("button", { name: "Delete Agent" }));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
});
