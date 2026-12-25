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

function renderDetail(agent: OrgAgent) {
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

describe("OrgDetailAgent · 成员插件勾选", () => {
  it("Given an agent, When rendered in OrgDetailAgent, Then no per-agent card switch exists and only grantable plugins (including skills+UI without tools) are listed", async () => {
    const uiOnly = makePlugin({
      syncId: "plg-ui-only",
      key: "graph-view",
      name: "GraphView",
      manifest: {
        ui: {
          api: 1,
          supported: true,
          claims: [{ placement: "fence", name: "graph" }],
        },
      } as unknown as plugin_svc.PluginManifestView,
      agentSyncIds: [],
    });
    const skillsAndUI = makePlugin({
      syncId: "plg-skills-ui",
      key: "rich-widgets",
      name: "RichWidgets",
      autoGrant: true,
      agentSyncIds: [],
      excludedAgentSyncIds: [],
      manifest: {
        skills: ["draw-widget"],
        ui: {
          api: 1,
          supported: true,
          claims: [{ placement: "tag", name: "widget" }],
        },
      } as unknown as plugin_svc.PluginManifestView,
    });
    app.ListPlugins.mockResolvedValue([uiOnly, skillsAndUI]);
    app.PatchPlugin.mockImplementation(
      async (_syncId: string, patch: { excludedAgentSyncIds?: string[] }) => ({
        ...skillsAndUI,
        excludedAgentSyncIds: patch.excludedAgentSyncIds ?? [],
      }),
    );

    renderDetail(makeAgent());

    expect(
      screen.queryByRole("switch", {
        name: /需要时在对话里画卡片|Draw interactive cards/i,
      }),
    ).toBeNull();

    const block = await screen.findByTestId("member-plugins-block");
    const widgetCheckbox = await within(block).findByRole("checkbox", {
      name: /RichWidgets/,
    });
    expect(widgetCheckbox.getAttribute("aria-checked")).toBe("true");
    expect(within(block).queryByText("GraphView")).toBeNull();

    fireEvent.click(widgetCheckbox);
    await waitFor(() => {
      expect(app.PatchPlugin).toHaveBeenCalledWith(
        "plg-skills-ui",
        expect.objectContaining({
          excludedAgentSyncIds: ["agent-sync-7"],
        }),
      );
    });
    expect(widgetCheckbox.getAttribute("aria-checked")).toBe("false");
  });

  it("Given installed plugins, When rendered in OrgDetailAgent, Then it wires MemberPluginsBlock to desktop PluginsPort and Wails refresh events", async () => {
    const github = makePlugin({
      syncId: "plg-github",
      name: "GitHub",
      agentSyncIds: ["agent-sync-other"],
    });
    app.ListPlugins.mockResolvedValueOnce([github]).mockResolvedValueOnce([
      {
        ...github,
        agentSyncIds: ["agent-sync-other", "agent-sync-7"],
      },
      makePlugin({
        syncId: "plg-linear",
        key: "linear",
        name: "Linear",
        agentSyncIds: [],
      }),
    ]);
    app.PatchPlugin.mockImplementation(
      async (_syncId: string, patch: { agentSyncIds?: string[] }) => ({
        ...github,
        agentSyncIds: patch.agentSyncIds ?? [],
      }),
    );

    renderDetail(makeAgent());

    const block = await screen.findByTestId("member-plugins-block");
    const ghCheckbox = await within(block).findByRole("checkbox", {
      name: /GitHub/,
    });
    expect(ghCheckbox.getAttribute("aria-checked")).toBe("false");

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

    // Wails 事件推送后通过 refreshKey 刷新共享组件。
    await act(async () => {
      runtimeListeners.get("plugins:changed")?.();
    });
    expect(await within(block).findByText("Linear")).toBeDefined();
  });
});
