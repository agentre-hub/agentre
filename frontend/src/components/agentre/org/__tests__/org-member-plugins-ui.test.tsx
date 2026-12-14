import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

const runtimeListeners = new Map<string, () => void>();

const app = vi.hoisted(() => ({
  GetMemberEngine: vi.fn(),
  ListMemberAvailability: vi.fn(),
  GetMemberSkillCatalog: vi.fn(),
  ListDevicePrefs: vi.fn(),
  GetBackendCapabilities: vi.fn(),
  MemoryCountOwned: vi.fn(),
  ListLLMProviders: vi.fn(),
  ListLLMModels: vi.fn(),
  ListEngineProfileCLIModels: vi.fn(),
  SetAgentUIEnabled: vi.fn(),
  ListPlugins: vi.fn(),
  ListPluginAgents: vi.fn(),
  PatchPlugin: vi.fn(),
}));

vi.mock("../../../../../wailsjs/go/app/App", async (importActual) => ({
  ...(await importActual<Record<string, unknown>>()),
  ...app,
}));

vi.mock("../../capability/use-capabilities", () => ({
  useBackendCapabilities: () => ({ caps: null }),
}));

vi.mock("../../../../../wailsjs/runtime/runtime", async (importActual) => ({
  ...(await importActual<Record<string, unknown>>()),
  EventsOn: vi.fn((name: string, cb: () => void) => {
    runtimeListeners.set(name, cb);
    return () => {
      if (runtimeListeners.get(name) === cb) runtimeListeners.delete(name);
    };
  }),
}));

import { OrgDetailAgent } from "../org-detail-agent";
import type { MemberEngineWrites } from "../member-engine";
import type { OrgAgent, OrgDepartment } from "../types";
import type {
  engine_profile_svc,
  plugin_svc,
} from "../../../../../wailsjs/go/models";

const dept = { id: 1, name: "工程部", parentId: 0 } as OrgDepartment;

const makeAgent = (over: Partial<OrgAgent> = {}): OrgAgent =>
  ({
    id: 7,
    syncId: "agent-sync-7",
    name: "Eva",
    description: "Researcher",
    avatarColor: "agent-2",
    avatarIcon: "",
    avatarDataUrl: "",
    systemBadge: "",
    departmentId: 1,
    departmentName: "工程部",
    parentAgentId: 0,
    uiEnabled: true,
    prompt: ["Be concise"],
    tools: [],
    engineProfileId: 0,
    effectiveEngine: {
      engineProfileId: 1,
      engineProfileName: "Default Claude",
      runtimeType: "claudecode",
      source: "account_default",
    },
    createtime: 0,
    updatetime: 1,
    ...over,
  }) as unknown as OrgAgent;

const makePlugin = (
  over: Partial<plugin_svc.PluginView> = {},
): plugin_svc.PluginView =>
  ({
    syncId: "plg-github",
    key: "github",
    name: "GitHub",
    version: "1.0.0",
    icon: "🐙",
    enabled: true,
    source: { type: "remote" },
    manifest: {},
    config: {},
    placement: { mode: "session" },
    toolModes: {},
    agentSyncIds: ["agent-sync-other"],
    devices: [],
    ...over,
  }) as unknown as plugin_svc.PluginView;

const writes: MemberEngineWrites = {
  setMemberEngine: vi.fn(async () => undefined),
  setMemberExecConstraint: vi.fn(async () => undefined),
  setMemberSkillGrants: vi.fn(async () => undefined),
  setMemberModelOverride: vi.fn(async () => undefined),
  setMemberReasoningEffortOverride: vi.fn(async () => undefined),
};

const profiles: engine_profile_svc.EngineProfileItem[] = [];

function renderDetail(
  agent: OrgAgent,
  extra: {
    onSetUIEnabled?: (req: {
      id: number;
      enabled: boolean;
    }) => Promise<unknown>;
  } = {},
) {
  return render(
    <MemoryRouter>
      <OrgDetailAgent
        agent={agent}
        departments={[dept]}
        agents={[agent]}
        engineProfiles={profiles}
        engineWrites={writes}
        isLeadOf={null}
        onUpdate={vi.fn(async () => ({}))}
        onMove={vi.fn(async () => ({}))}
        onDelete={vi.fn(async () => ({}))}
        onUploadAvatar={vi.fn(async () => ({}))}
        onDeleteAvatar={vi.fn(async () => ({}))}
        onSetUIEnabled={extra.onSetUIEnabled}
        onClose={vi.fn()}
      />
    </MemoryRouter>,
  );
}

beforeEach(() => {
  runtimeListeners.clear();
  Object.values(app).forEach((fn) => fn.mockReset());
  app.GetMemberEngine.mockResolvedValue({
    agentId: 7,
    engineProfileId: 0,
    constraint: { mode: "any", labels: [], devices: [] },
    skillGrants: [],
    invalidSkillGrants: [],
  });
  app.ListMemberAvailability.mockResolvedValue({ found: true, devices: [] });
  app.GetMemberSkillCatalog.mockResolvedValue({
    runtime: "claudecode",
    supported: true,
    packs: [],
    invalidGrants: [],
    missingPacks: [],
  });
  app.ListDevicePrefs.mockResolvedValue({ items: [], localFirst: true });
  app.GetBackendCapabilities.mockResolvedValue({ capabilities: [] });
  app.MemoryCountOwned.mockResolvedValue(0);
  app.ListPlugins.mockResolvedValue([]);
  app.ListPluginAgents.mockResolvedValue([
    {
      syncId: "agent-sync-7",
      name: "Eva",
      backendSupported: true,
      backendName: "claudecode",
    },
  ]);
});

describe("OrgDetailAgent · 画卡片开关与插件勾选", () => {
  it("Given an agent with uiEnabled=true, When the user toggles 「需要时在对话里画卡片」, Then SetAgentUIEnabled is called and failure rolls back without dropping prompt draft", async () => {
    const onSetUIEnabled = vi
      .fn()
      .mockResolvedValueOnce({ id: 7, enabled: false })
      .mockRejectedValueOnce(new Error("save failed"));

    renderDetail(makeAgent({ uiEnabled: true }), { onSetUIEnabled });

    // 修改系统提示词草稿，后续开关失败或重拉不得丢掉这份未保存输入。
    const promptBox = screen.getByRole("textbox", {
      name: /System Prompt|系统提示词/i,
    });
    fireEvent.change(promptBox, { target: { value: "Keep my unsaved draft" } });

    const toggle = screen.getByRole("switch", {
      name: /需要时在对话里画卡片|Draw interactive cards/i,
    });
    expect(toggle.getAttribute("aria-checked")).toBe("true");

    fireEvent.click(toggle);
    await waitFor(() => {
      expect(onSetUIEnabled).toHaveBeenCalledWith({ id: 7, enabled: false });
    });
    expect(toggle.getAttribute("aria-checked")).toBe("false");

    // 第二次写失败：回滚到 false，且不丢草稿。
    fireEvent.click(toggle);
    await waitFor(() => {
      expect(onSetUIEnabled).toHaveBeenCalledWith({ id: 7, enabled: true });
    });
    await waitFor(() => {
      expect(toggle.getAttribute("aria-checked")).toBe("false");
    });
    expect((promptBox as HTMLTextAreaElement).value).toBe(
      "Keep my unsaved draft",
    );
  });

  it("Given installed plugins, When toggling a plugin in member settings, Then PatchPlugin updates agentSyncIds using the same grant list", async () => {
    const github = makePlugin({
      syncId: "plg-github",
      name: "GitHub",
      agentSyncIds: ["agent-sync-other"],
    });
    const linear = makePlugin({
      syncId: "plg-linear",
      key: "linear",
      name: "Linear",
      agentSyncIds: ["agent-sync-7", "agent-sync-other"],
    });
    app.ListPlugins.mockResolvedValue([github, linear]);
    app.PatchPlugin.mockImplementation(
      async (syncId: string, patch: { agentSyncIds?: string[] }) => ({
        ...(syncId === "plg-github" ? github : linear),
        agentSyncIds: patch.agentSyncIds ?? [],
      }),
    );

    renderDetail(makeAgent());

    const block = await screen.findByTestId("member-plugins-block");
    const ghCheckbox = await within(block).findByRole("checkbox", {
      name: /GitHub/,
    });
    const linearCheckbox = await within(block).findByRole("checkbox", {
      name: /Linear/,
    });

    expect(ghCheckbox.getAttribute("aria-checked")).toBe("false");
    expect(linearCheckbox.getAttribute("aria-checked")).toBe("true");

    // 勾选 GitHub：追加当前 agent syncId，保留已有其他 agent。
    fireEvent.click(ghCheckbox);
    await waitFor(() => {
      expect(app.PatchPlugin).toHaveBeenCalledWith(
        "plg-github",
        expect.objectContaining({
          agentSyncIds: ["agent-sync-other", "agent-sync-7"],
        }),
      );
    });
    expect(ghCheckbox.getAttribute("aria-checked")).toBe("true");

    // 取消勾选 Linear：只移除当前 agent syncId。
    fireEvent.click(linearCheckbox);
    await waitFor(() => {
      expect(app.PatchPlugin).toHaveBeenCalledWith(
        "plg-linear",
        expect.objectContaining({
          agentSyncIds: ["agent-sync-other"],
        }),
      );
    });
    expect(linearCheckbox.getAttribute("aria-checked")).toBe("false");
  });

  it("Given an agent on an unsupported backend, When rendered, Then it shows the unsupported backend note and disables plugin checkboxes", async () => {
    app.ListPlugins.mockResolvedValue([makePlugin()]);
    app.ListPluginAgents.mockResolvedValue([
      {
        syncId: "agent-sync-7",
        name: "Eva",
        backendSupported: false,
        backendName: "builtin",
      },
    ]);

    renderDetail(
      makeAgent({
        effectiveEngine: {
          engineProfileId: 2,
          engineProfileName: "Builtin",
          runtimeType: "builtin",
          source: "member",
          sourceDepartmentId: 0,
          sourceDepartmentName: "",
        },
      }),
    );

    const block = await screen.findByTestId("member-plugins-block");
    expect(
      await within(block).findByText(
        /这个后端不支持插件|This backend does not support plugins/i,
      ),
    ).toBeDefined();
    const ghCheckbox = within(block).getByRole("checkbox", { name: /GitHub/ });
    expect((ghCheckbox as HTMLButtonElement).disabled).toBe(true);
  });

  it("Given overlapping plugin loads and background config:changed refresh, When an older response resolves late, Then stale data is ignored and the list stays mounted", async () => {
    let resolveFirst!: (list: plugin_svc.PluginView[]) => void;
    app.ListPlugins.mockImplementationOnce(
      () =>
        new Promise<plugin_svc.PluginView[]>((resolve) => {
          resolveFirst = resolve;
        }),
    ).mockResolvedValueOnce([
      makePlugin({
        syncId: "plg-fresh",
        name: "FreshPlugin",
        agentSyncIds: ["agent-sync-7"],
      }),
    ]);

    renderDetail(makeAgent());
    const block = await screen.findByTestId("member-plugins-block");

    // 触发后台刷新，新响应先返回。
    await act(async () => {
      runtimeListeners.get("config:changed")?.();
    });
    expect(await within(block).findByText("FreshPlugin")).toBeDefined();

    // 旧响应后返回，不能覆盖 FreshPlugin。
    await act(async () => {
      resolveFirst([
        makePlugin({
          syncId: "plg-stale",
          name: "StalePlugin",
          agentSyncIds: [],
        }),
      ]);
    });
    expect(within(block).getByText("FreshPlugin")).toBeDefined();
    expect(within(block).queryByText("StalePlugin")).toBeNull();
  });
});
