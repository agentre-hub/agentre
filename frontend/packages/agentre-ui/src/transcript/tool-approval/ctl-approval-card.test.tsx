import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { beforeEach, describe, it, expect, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../../i18n";
import { isCtlAutomationRun } from "../../index";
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

  it("shows a localized kind and the command that will run when an app is registered", () => {
    renderCtlCard({
      toolInput: {
        command: "agrctl create app --dir ./panel",
        changes: [
          {
            op: "create",
            kind: "app",
            name: "Status panel",
            fields: [{ field: "run", after: "node server.mjs" }],
          },
        ],
      },
    });
    expect(screen.getByText("App")).toBeInTheDocument();
    expect(screen.queryByText("app")).toBeNull();
    expect(screen.getByText("node server.mjs")).toBeInTheDocument();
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
        decision: "once",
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

// 运行卡:`agrctl run automation` 的审批卡不改变任何定义,op 也不是写入的 create / update /
// delete。它要自己的一枚本地化徽标,而不是借修改 / 删除的图标让人以为在改配置;试运行还要把
// 将原样执行的脚本正文摊开。
//
// 这里每个用例都自带 i18next 实例:文件里的中文用例会换掉 react-i18next 的默认实例,靠默认
// 实例的话结果就跟着执行顺序变了。
function renderRunCard(
  lng: "en" | "zh-CN",
  toolInput: Record<string, unknown>,
) {
  const i18n = createInstance();
  void i18n.use(initReactI18next).init({
    defaultNS: "common",
    fallbackLng: lng,
    interpolation: { escapeValue: false },
    lng,
    resources: {
      [lng]: { [AGENTRE_UI_NAMESPACE]: agentreUiResources[lng] },
    },
    react: { useSuspense: false },
  });
  const approval: TranscriptBlockToolApproval = {
    toolKey: "ctl",
    requestId: "ctl-runs",
    toolName: "ctl_run_automation",
    status: "pending",
    toolInput,
  };

  return render(
    <I18nextProvider i18n={i18n}>
      <TranscriptPortsProvider ports={makePorts()}>
        <ToolApprovalCard approval={approval} sessionId={7} />
      </TranscriptPortsProvider>
    </I18nextProvider>,
  );
}

describe("isCtlAutomationRun", () => {
  it("Given only run / dry_run changes, When checked, Then it returns true", () => {
    expect(
      isCtlAutomationRun([{ op: "run", kind: "automation", name: "daily" }]),
    ).toBe(true);
    expect(
      isCtlAutomationRun([
        { op: "dry_run", kind: "automation", name: "daily" },
      ]),
    ).toBe(true);
    expect(
      isCtlAutomationRun([
        { op: "run", kind: "automation", name: "daily" },
        { op: "dry_run", kind: "automation", name: "weekly" },
      ]),
    ).toBe(true);
  });

  it("Given any write op, empty list, or malformed input, When checked, Then it returns false", () => {
    expect(
      isCtlAutomationRun([{ op: "create", kind: "automation", name: "daily" }]),
    ).toBe(false);
    expect(
      isCtlAutomationRun([{ op: "update", kind: "provider", name: "x" }]),
    ).toBe(false);
    expect(
      isCtlAutomationRun([{ op: "delete", kind: "agent", name: "a" }]),
    ).toBe(false);
    expect(
      isCtlAutomationRun([
        { op: "run", kind: "automation", name: "daily" },
        { op: "update", kind: "automation", name: "daily" },
      ]),
    ).toBe(false);
    expect(isCtlAutomationRun([])).toBe(false);
    expect(isCtlAutomationRun(null)).toBe(false);
    expect(isCtlAutomationRun(undefined)).toBe(false);
    expect(isCtlAutomationRun("bad" as unknown as never)).toBe(false);
    expect(isCtlAutomationRun([{ op: "run" } as unknown as never])).toBe(false);
  });
});

describe("CtlApprovalCard (automation runs)", () => {
  it("Given a run card, When rendered, Then the header says Run automation and the op reads as a localized Run badge", () => {
    renderRunCard("en", {
      command: "agrctl run automation daily",
      changes: [
        {
          op: "run",
          kind: "automation",
          id: 5,
          name: "daily",
          fields: [
            { field: "agentId", after: "reviewer" },
            { field: "executionDevice", after: "build-box (this device)" },
          ],
        },
      ],
    });

    expect(screen.getByText("Run automation")).toBeDefined();
    expect(screen.queryByText("Config change")).toBeNull();
    expect(screen.getByText("Run")).toBeDefined();
    expect(screen.queryByRole("img", { name: "Created" })).toBeNull();
    expect(screen.queryByRole("img", { name: "Updated" })).toBeNull();
    expect(screen.queryByRole("img", { name: "Deleted" })).toBeNull();
    expect(screen.getByText("Automation")).toBeDefined();
    expect(screen.getByText("daily")).toBeDefined();
    expect(screen.getByText("Agent:")).toBeDefined();
    expect(screen.getByText("Execution device:")).toBeDefined();
  });

  it("Given a dry-run card, When rendered, Then the header says Run automation and the body says Dry run with the script", () => {
    renderRunCard("en", {
      command: "agrctl run automation daily --dry-run",
      changes: [
        {
          op: "dry_run",
          kind: "automation",
          id: 5,
          name: "daily",
          fields: [{ field: "script", after: "#!/bin/sh\necho a\n" }],
        },
      ],
    });

    expect(screen.getByText("Run automation")).toBeDefined();
    expect(screen.queryByText("Config change")).toBeNull();
    expect(screen.getByText("Dry run")).toBeDefined();
    const code = screen.getByTestId("ctl-field-script");
    expect(code.textContent).toBe("#!/bin/sh\necho a\n");
    expect(code.className).toContain("whitespace-pre-wrap");
  });

  // 判定只看解析后的 changes，不看命令行文本或 toolName。
  it("Given mismatched command or toolName, When deciding header copy, Then parsed changes win", () => {
    renderCtlCard({
      toolName: "ctl_update_provider",
      toolInput: {
        command: "agrctl update provider openrouter",
        changes: [{ op: "run", kind: "automation", id: 5, name: "daily" }],
      },
    });
    expect(screen.getByText("Run automation")).toBeDefined();
    expect(screen.queryByText("Config change")).toBeNull();
  });

  it("Given a run command with mixed write changes, When rendered, Then the header stays Config change", () => {
    renderRunCard("en", {
      command: "agrctl run automation daily",
      changes: [
        { op: "run", kind: "automation", id: 5, name: "daily" },
        { op: "update", kind: "automation", id: 5, name: "daily" },
      ],
    });

    expect(screen.getByText("Config change")).toBeDefined();
    expect(screen.queryByText("Run automation")).toBeNull();
  });

  // 空清单(老客户端 / 失败路径)不是损坏的载荷:卡片照常渲染命令行与操作按钮,
  // 不该掉回纯 JSON 卡。
  it("Given an empty change list, When rendered, Then the card still renders instead of falling back to raw JSON", () => {
    renderRunCard("en", { command: "agrctl run automation #5", changes: [] });

    expect(screen.getByText("Config change")).toBeDefined();
    expect(screen.getByText("agrctl run automation #5")).toBeDefined();
    expect(screen.getByRole("button", { name: /approve/i })).toBeDefined();
    expect(screen.queryByText(/"changes"/)).toBeNull();
  });

  it("Given the Chinese bundle, When rendered, Then the header and run badges are Chinese", () => {
    renderRunCard("zh-CN", {
      command: "agrctl run automation daily --dry-run",
      changes: [
        {
          op: "run",
          kind: "automation",
          id: 5,
          name: "daily",
          fields: [{ field: "agentId", after: "reviewer" }],
        },
        {
          op: "dry_run",
          kind: "automation",
          id: 5,
          name: "daily",
          fields: [{ field: "script", after: "echo hi" }],
        },
      ],
    });

    expect(screen.getByText("运行自动化")).toBeDefined();
    expect(screen.queryByText("配置变更")).toBeNull();
    expect(screen.getByText("运行")).toBeDefined();
    expect(screen.getByText("试运行")).toBeDefined();
  });
});
