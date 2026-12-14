import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { beforeEach, describe, it, expect, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../../i18n";
import type { TranscriptBlockToolApproval } from "../dto";
import type { TranscriptPorts } from "../ports";
import { TranscriptPortsProvider } from "../ports-context";

import { ToolApprovalCard } from "./card";

// toolKey="ctl" 卡片(方案 B「变更清单卡」,spec 决策 6)独立测试文件:覆盖
// ChangeRow 的字段前后值/密钥掩码/级联删除文案,以及各 status 的整卡渲染。
// 路由分派(toolKey!=="ctl" 仍走旧 JSON 卡、畸形 toolInput 兜底)的用例留在
// card.test.tsx,因为那正是 ToolApprovalCard 这个既有路由入口的职责。
const answerToolApproval = vi.fn();

function makePorts(): TranscriptPorts {
  return {
    answerToolPermission: vi.fn(async () => {}),
    answerUserQuestion: vi.fn(async () => {}),
    answerToolApproval,
    resolveExecApproval: vi.fn(async () => ({ status: "resolved" })),
    resolvePlanAction: vi.fn(async () => ({})),
  };
}

function renderCtlCard(overrides: Partial<TranscriptBlockToolApproval> = {}) {
  const approval: TranscriptBlockToolApproval = {
    toolKey: "ctl",
    requestId: "ctl-1",
    toolName: "ctl_update_provider",
    status: "pending",
    toolInput: {
      command:
        "agrctl update provider openrouter --base-url https://openrouter.ai/api/v1 --api-key=…",
      changes: [
        {
          op: "update",
          kind: "provider",
          id: 4,
          name: "openrouter",
          fields: [
            {
              field: "baseURL",
              before: "https://openrouter.ai/api",
              after: "https://openrouter.ai/api/v1",
            },
            { field: "apiKey", secret: true },
          ],
        },
      ],
    },
    ...overrides,
  };

  return render(
    <TranscriptPortsProvider ports={makePorts()}>
      <ToolApprovalCard approval={approval} sessionId={7} />
    </TranscriptPortsProvider>,
  );
}

describe("CtlApprovalCard (toolKey=ctl change-list card)", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    answerToolApproval.mockResolvedValue(undefined);
  });

  it("renders the fixed title, command line, op/kind/name and field before→after while pending", () => {
    renderCtlCard();

    expect(screen.getByText("Config change")).toBeDefined();
    expect(screen.getByText("Approval needed")).toBeDefined();
    expect(
      screen.getByText(
        "agrctl update provider openrouter --base-url https://openrouter.ai/api/v1 --api-key=…",
      ),
    ).toBeDefined();
    expect(screen.getByRole("img", { name: "Updated" })).toBeDefined();
    expect(screen.getByText("LLM provider")).toBeDefined();
    expect(screen.getByText("openrouter")).toBeDefined();
    expect(screen.getByText(/baseURL/)).toBeDefined();
    expect(screen.getByText("https://openrouter.ai/api")).toBeDefined();
    expect(screen.getByText("https://openrouter.ai/api/v1")).toBeDefined();
  });

  it("never shows a secret field's value, only the redaction copy", () => {
    renderCtlCard();

    expect(screen.getByText("Updated (value hidden)")).toBeDefined();
    // 密钥字段名仍然可见(用户要知道改了哪个字段),但没有任何值字符串泄出。
    expect(screen.getByText(/apiKey/)).toBeDefined();
  });

  it("shows a create row without a before value and a localized kind label", () => {
    renderCtlCard({
      toolInput: {
        command:
          "agrctl create agent --name reviewer --department 研发部 --backend claude-local",
        changes: [
          {
            op: "create",
            kind: "agent",
            name: "reviewer",
            fields: [{ field: "department", after: "研发部" }],
          },
        ],
      },
    });

    expect(screen.getByRole("img", { name: "Created" })).toBeDefined();
    expect(screen.getByText("Agent")).toBeDefined();
    expect(screen.getByText("reviewer")).toBeDefined();
    expect(screen.queryByText("line-through")).toBeNull();
  });

  it("labels a memory write outside a session (desktop approval) with a localized kind", () => {
    renderCtlCard({
      toolInput: {
        command: "agrctl create memory --summary 用 pnpm --layer global",
        changes: [
          {
            op: "create",
            kind: "memory",
            name: "用 pnpm",
            fields: [{ field: "layer", after: "global" }],
          },
        ],
      },
    });

    expect(screen.getByText("Memory")).toBeDefined();
    expect(screen.queryByText("memory")).toBeNull();
  });

  it("Given an engine profile write, When rendered, Then the kind is the localized engine profile label rather than the raw kind", () => {
    renderCtlCard({
      toolInput: {
        command: "agrctl update engine fast --model sonnet",
        changes: [
          {
            op: "update",
            kind: "engine",
            name: "fast",
            fields: [{ field: "model", before: "opus", after: "sonnet" }],
          },
        ],
      },
    });

    expect(screen.getByText("Engine profile")).toBeDefined();
    expect(screen.queryByText("engine")).toBeNull();
  });

  it("shows the cascade counts for a delete with --cascade", () => {
    renderCtlCard({
      toolInput: {
        command: "agrctl delete department 临时小组 --cascade",
        changes: [
          {
            op: "delete",
            kind: "department",
            name: "临时小组",
            cascade: { departments: 1, agents: 2 },
          },
        ],
      },
    });

    expect(screen.getByRole("img", { name: "Deleted" })).toBeDefined();
    expect(screen.getByText("Department")).toBeDefined();
    expect(
      screen.getByText(/also deletes 1 sub-department\(s\) and 2 agent\(s\)/),
    ).toBeDefined();
  });

  it("submits allow:true via the shared answerToolApproval port on approve", async () => {
    const user = userEvent.setup();
    renderCtlCard();

    await user.click(screen.getByText("Approve"));

    await waitFor(() => {
      expect(answerToolApproval).toHaveBeenCalledWith({
        sessionId: 7,
        requestId: "ctl-1",
        allow: true,
      });
    });
  });

  it("shows an inline error and stays retryable when the answer port rejects, then succeeds on retry", async () => {
    answerToolApproval.mockRejectedValueOnce(new Error("relay offline"));
    const user = userEvent.setup();
    renderCtlCard();

    await user.click(screen.getByText("Approve"));

    expect(await screen.findByText("Approval submission failed")).toBeDefined();
    const approveButton = screen.getByRole("button", { name: "Approve" });
    expect(approveButton).toBeEnabled();

    await user.click(approveButton);
    await waitFor(() => {
      expect(answerToolApproval).toHaveBeenCalledTimes(2);
    });
  });

  it("renders a read-only status pill and result text once approved, with no buttons", () => {
    renderCtlCard({ status: "approved", result: "已更新 provider openrouter" });

    expect(screen.getByRole("img", { name: "Approved" })).toBeDefined();
    expect(screen.queryByText("Approved")).toBeNull();
    expect(screen.getByText("已更新 provider openrouter")).toBeDefined();
    expect(screen.queryByText("Approve")).toBeNull();
    expect(screen.queryByText("Reject")).toBeNull();
    // 已批准之后卡片仍展示变更清单,方便回看批的是什么。
    expect(screen.getByText("openrouter")).toBeDefined();
  });

  it("renders a read-only status pill once denied", () => {
    renderCtlCard({ status: "denied", result: "用户拒绝了删除操作" });

    expect(screen.getByRole("img", { name: "Denied" })).toBeDefined();
    expect(screen.queryByText("Rejected")).toBeNull();
    expect(screen.getByText("用户拒绝了删除操作")).toBeDefined();
    expect(screen.queryByText("Approve")).toBeNull();
  });

  it("renders a read-only status pill once expired", () => {
    renderCtlCard({ status: "expired" });

    expect(screen.getByRole("img", { name: "Expired" })).toBeDefined();
    expect(screen.queryByText("Expired")).toBeNull();
    expect(screen.queryByText("Approve")).toBeNull();
  });

  it("Given a pending card, When rendered, Then no outcome mark is shown", () => {
    renderCtlCard();

    expect(
      screen.queryByRole("img", { name: /Approved|Denied|Expired/ }),
    ).toBeNull();
  });

  it("Given create/update/delete changes, When rendered, Then each row carries its op icon instead of a text pill", () => {
    renderCtlCard({
      toolInput: {
        command: "agrctl x",
        changes: [
          { op: "create", kind: "agent", name: "a1" },
          { op: "update", kind: "agent", name: "a2" },
          { op: "delete", kind: "agent", name: "a3" },
        ],
      },
    });

    expect(screen.getByRole("img", { name: "Created" })).toBeDefined();
    expect(screen.getByRole("img", { name: "Updated" })).toBeDefined();
    expect(screen.getByRole("img", { name: "Deleted" })).toBeDefined();
    expect(screen.queryByText("Create")).toBeNull();
    expect(screen.queryByText("Update")).toBeNull();
    expect(screen.queryByText("Delete")).toBeNull();
  });
});

// 自动化的变更清单：资源类型是「自动化」，每个可能出现的字段都有本地化标签（而不是
// 直接显示 ctl 契约里的字段名）。
describe("CtlApprovalCard (multi-line values)", () => {
  // 脚本与多行提示词是批准的人真正要看的东西:换行必须留着(不是挤成一行),长到一定程度限高
  // 滚动,而不是把卡撑得读不下去。
  it("Given a script change, When rendered, Then the code keeps its newlines in a capped block", () => {
    renderCtlCard({
      toolInput: {
        command: "agrctl update automation daily --script-file ./scan.sh",
        changes: [
          {
            op: "update",
            kind: "automation",
            id: 5,
            name: "daily",
            fields: [
              {
                field: "script",
                before: "2 lines",
                after: "#!/bin/sh\necho a\necho b\n",
              },
            ],
          },
        ],
      },
    });

    const code = screen.getByTestId("ctl-field-script");
    expect(code.textContent).toBe("#!/bin/sh\necho a\necho b\n");
    expect(code.className).toContain("whitespace-pre-wrap");
    expect(code.className).toContain("overflow-auto");
    expect(code.className).toContain("max-h-");
    expect(code.className).toContain("font-mono");
  });

  // 单行值保持行内渲染:不该整块铺开。
  it("Given a single-line value, When rendered, Then it stays inline", () => {
    renderCtlCard({
      toolInput: {
        command: "agrctl update automation daily --cron '0 9 * * 1-5'",
        changes: [
          {
            op: "update",
            kind: "automation",
            id: 5,
            name: "daily",
            fields: [
              { field: "cron", before: "0 8 * * *", after: "0 9 * * 1-5" },
            ],
          },
        ],
      },
    });

    const value = screen.getByTestId("ctl-field-cron");
    expect(value.className).not.toContain("whitespace-pre-wrap");
    expect(value.className).not.toContain("max-h-");
  });
});

describe("CtlApprovalCard (automation changes)", () => {
  it("Given an automation change, When rendered, Then the kind and every field carry a localized label", () => {
    const fields = [
      "name",
      "enabled",
      "executionDevice",
      "scheduleEnabled",
      "cron",
      "timezone",
      "sourceEnabled",
      "interpreter",
      "interpreterPath",
      "script",
      "env",
      "projectId",
      "agentId",
      "engineId",
      "device",
      "providerId",
      "modelId",
      "permissionMode",
      "prompt",
    ].map((field) => ({ field, after: "x" }));

    renderCtlCard({
      toolInput: {
        command: "agrctl update automation daily --cron '0 9 * * 1-5'",
        changes: [
          { op: "update", kind: "automation", id: 5, name: "daily", fields },
        ],
      },
    });

    expect(screen.getByText("Automation")).toBeDefined();
    expect(screen.queryByText("automation")).toBeNull();

    const labels: Record<string, string> = {
      name: "Name",
      enabled: "Enabled",
      executionDevice: "Execution device",
      scheduleEnabled: "Schedule",
      cron: "Cron",
      timezone: "Timezone",
      sourceEnabled: "Data source",
      interpreter: "Interpreter",
      interpreterPath: "Interpreter path",
      script: "Script",
      env: "Environment",
      projectId: "Project",
      agentId: "Agent",
      engineId: "Engine profile",
      device: "Session device",
      providerId: "LLM provider",
      modelId: "Model",
      permissionMode: "Permission mode",
      prompt: "Prompt",
    };
    for (const [field, label] of Object.entries(labels)) {
      expect(screen.getByText(`${label}:`), label).toBeDefined();
      expect(screen.queryByText(`${field}:`), field).toBeNull();
    }
  });

  it("Given the Chinese bundle, When rendered, Then the automation labels are Chinese", () => {
    const i18n = createInstance();
    void i18n.use(initReactI18next).init({
      defaultNS: "common",
      fallbackLng: "zh-CN",
      interpolation: { escapeValue: false },
      lng: "zh-CN",
      resources: {
        "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
      },
      react: { useSuspense: false },
    });
    const approval: TranscriptBlockToolApproval = {
      toolKey: "ctl",
      requestId: "ctl-9",
      toolName: "ctl_create_automation",
      status: "pending",
      toolInput: {
        command: "agrctl create automation --name daily",
        changes: [
          {
            op: "create",
            kind: "automation",
            name: "daily",
            fields: [
              { field: "executionDevice", after: "build-box" },
              { field: "script", after: "3 lines" },
              { field: "env", after: "TOKEN=***" },
            ],
          },
        ],
      },
    };

    render(
      <I18nextProvider i18n={i18n}>
        <TranscriptPortsProvider ports={makePorts()}>
          <ToolApprovalCard approval={approval} sessionId={7} />
        </TranscriptPortsProvider>
      </I18nextProvider>,
    );

    expect(screen.getByText("自动化")).toBeDefined();
    expect(screen.getByText("执行设备:")).toBeDefined();
    expect(screen.getByText("脚本:")).toBeDefined();
    expect(screen.getByText("环境变量:")).toBeDefined();
  });
});
