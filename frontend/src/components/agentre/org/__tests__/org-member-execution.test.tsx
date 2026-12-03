import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// 成员详情「执行」栏（规格 2026-11-25「成员详情『执行』栏」）：自上而下 引擎 / 技能 / 在哪跑 /
// 现在能跑在 四块。读走 Wails（本文件就地替身），写走宿主经 useOrgData.mutate 递进来的口子。

const app = vi.hoisted(() => ({
  GetMemberEngine: vi.fn(),
  ListMemberAvailability: vi.fn(),
  GetMemberSkillCatalog: vi.fn(),
  ListDevicePrefs: vi.fn(),
  GetBackendCapabilities: vi.fn(),
  ListMemoriesByOwners: vi.fn(),
  CountMemoriesByOwners: vi.fn(),
}));
vi.mock("../../../../../wailsjs/go/app/App", async (importActual) => ({
  ...(await importActual<Record<string, unknown>>()),
  ...app,
}));
const nav = vi.hoisted(() => ({
  openDeviceInSettings: vi.fn(),
  openEngineProfileCreate: vi.fn(),
  openSettings: vi.fn(),
}));
vi.mock("../../settings/device-focus", () => ({
  openDeviceInSettings: nav.openDeviceInSettings,
}));
vi.mock("../../settings/engine-profile-create", () => ({
  openEngineProfileCreate: nav.openEngineProfileCreate,
}));
vi.mock("@/stores/settings-dialog-store", async (importActual) => ({
  ...(await importActual<Record<string, unknown>>()),
  openSettings: nav.openSettings,
}));

import { OrgDetailAgent } from "../org-detail-agent";
import type { MemberEngineWrites } from "../member-engine";
import type { OrgAgent, OrgDepartment } from "../types";
import type { engine_profile_svc } from "../../../../../wailsjs/go/models";

const dept = { id: 1, name: "工程部", parentId: 0 } as OrgDepartment;

const agent = (over: Partial<OrgAgent> = {}): OrgAgent =>
  ({
    id: 7,
    name: "Eva",
    description: "",
    avatarColor: "agent-2",
    avatarIcon: "",
    avatarDataUrl: "",
    systemBadge: "",
    departmentId: 1,
    departmentName: "工程部",
    parentAgentId: 0,
    prompt: [],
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

const PROFILES = [
  {
    id: 1,
    name: "Default Claude",
    type: "claudecode",
    llmProviderName: "",
    llmProviderModel: "",
    reasoningEffort: "high",
    agentCount: 3,
    isAccountDefault: true,
  },
  {
    id: 2,
    name: "Team Codex",
    type: "codex",
    llmProviderName: "OpenAI",
    llmProviderModel: "gpt-5",
    reasoningEffort: "",
    agentCount: 1,
  },
] as unknown as engine_profile_svc.EngineProfileItem[];

function memberEngine(over: Record<string, unknown> = {}) {
  return {
    agentId: 7,
    engineProfileId: 0,
    constraint: { mode: "any", labels: [], devices: [] },
    skillGrants: [{ id: "superpowers@m", enabled: true }],
    invalidSkillGrants: [],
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

const PLAN = {
  found: true,
  engine: {
    id: 1,
    name: "Default Claude",
    runtime: "claudecode",
    modelSource: "native",
    providerName: "",
  },
  devices: [
    {
      fingerprint: "fp-off",
      name: "Old laptop",
      kind: "desktop",
      eligible: false,
      reason: { code: "offline", lastSeen: 0, labels: [] },
    },
    {
      fingerprint: "fp-mac",
      name: "My Mac",
      kind: "desktop",
      isSelf: true,
      eligible: true,
      chosen: true,
    },
    {
      fingerprint: "fp-box",
      name: "gpu-box",
      kind: "agentred",
      eligible: true,
    },
  ],
};

beforeEach(() => {
  vi.clearAllMocks();
  app.GetMemberEngine.mockResolvedValue(memberEngine());
  app.ListMemberAvailability.mockResolvedValue(PLAN);
  app.GetMemberSkillCatalog.mockResolvedValue({
    runtime: "claudecode",
    supported: true,
    sourceDevice: "fp-mac",
    sourceDeviceName: "My Mac",
    packs: [
      {
        id: "superpowers@m",
        name: "Superpowers",
        installed: true,
        globallyEnabled: false,
        skills: ["a", "b"],
      },
    ],
    invalidGrants: [],
    missingPacks: [
      {
        packId: "superpowers@m",
        devices: [{ fingerprint: "fp-box", name: "gpu-box" }],
      },
    ],
  });
  app.ListDevicePrefs.mockResolvedValue({
    items: [
      { fingerprint: "fp-mac", name: "My Mac", isSelf: true, labels: ["fast"] },
      { fingerprint: "fp-box", name: "gpu-box", labels: ["gpu", "fast"] },
    ],
    localFirst: true,
  });
  app.GetBackendCapabilities.mockResolvedValue({ capabilities: [] });
  app.ListMemoriesByOwners.mockResolvedValue([]);
  app.CountMemoriesByOwners.mockResolvedValue([]);
  // 有的子树经 `@/../wailsjs` 走真实 App.js（读 window.go）：同一份替身挂上去。
  window.go = { app: { App: app } } as unknown as typeof window.go;
});

afterEach(() => {
  delete window.go;
});

function writes(): MemberEngineWrites {
  return {
    setMemberEngine: vi.fn().mockResolvedValue(undefined),
    setMemberExecConstraint: vi.fn().mockResolvedValue(undefined),
    setMemberSkillGrants: vi.fn().mockResolvedValue(undefined),
  };
}

function renderDetail(a: OrgAgent = agent(), w = writes()) {
  const onUpdate = vi.fn().mockResolvedValue(undefined);
  render(
    <MemoryRouter>
      <OrgDetailAgent
        agent={a}
        departments={[dept]}
        agents={[a]}
        engineProfiles={PROFILES}
        engineWrites={w}
        isLeadOf={null}
        availableTools={[]}
        onUpdate={onUpdate}
        onMove={vi.fn().mockResolvedValue(undefined)}
        onDelete={vi.fn().mockResolvedValue(undefined)}
        onUploadAvatar={vi.fn().mockResolvedValue(undefined)}
        onDeleteAvatar={vi.fn().mockResolvedValue(undefined)}
        onClose={vi.fn()}
      />
    </MemoryRouter>,
  );
  return { writes: w, onUpdate };
}

const column = () => screen.getByRole("region", { name: "Execution" });

describe("成员详情「执行」栏", () => {
  it("Given a member following its department, When the column renders, Then it has the four blocks in order and no execution-target list", async () => {
    renderDetail();

    const col = column();
    await within(col).findByText("Follows 工程部");
    const headings = within(col)
      .getAllByRole("heading", { level: 4 })
      .map((h) => h.textContent);
    expect(headings).toEqual([
      "Engine",
      "Skills",
      "Where it runs",
      "Can run now on",
    ]);
    expect(screen.queryByTestId("org-agent-provider-gap")).toBeNull();
    expect(app.GetMemberEngine).toHaveBeenCalledWith({ agentId: 7 });
  });

  it("Given a member without a department (CEO), When the engine card renders, Then it follows the account default", async () => {
    renderDetail(agent({ departmentId: 0, systemBadge: "DEFAULT" }));
    expect(
      await within(column()).findByText("Follows account default"),
    ).toBeInTheDocument();
  });

  it("Given the picker, When the user picks another profile or New engine profile, Then the member engine write or the create intent fires", async () => {
    const { writes: w } = renderDetail();
    const col = column();
    await userEvent.click(
      await within(col).findByRole("button", { name: /Default Claude/ }),
    );
    const option = screen
      .getAllByRole("menuitemradio")
      .find((o) => o.textContent?.startsWith("Team Codex"))!;
    expect(option).toHaveTextContent("1 member");
    await userEvent.click(option);
    expect(w.setMemberEngine).toHaveBeenCalledWith({
      agentId: 7,
      engineProfileId: 2,
    });

    await userEvent.click(
      within(col).getByRole("button", { name: /Default Claude/ }),
    );
    await userEvent.click(
      screen.getByRole("menuitem", { name: "New engine profile" }),
    );
    expect(nav.openEngineProfileCreate).toHaveBeenCalledTimes(1);
  });

  it("Given the dispatch result, When 现在能跑在 renders, Then the first runnable device is the default, rows open that device and 调整顺序 opens Devices", async () => {
    renderDetail();
    const col = column();
    const mac = await within(col).findByRole("button", { name: /My Mac/ });
    expect(within(mac).getByText("Default")).toBeInTheDocument();
    expect(within(mac).getByText("native login")).toBeInTheDocument();
    expect(app.ListMemberAvailability).toHaveBeenCalledWith(7);

    await userEvent.click(within(col).getByRole("button", { name: /gpu-box/ }));
    expect(nav.openDeviceInSettings).toHaveBeenCalledWith("fp-box");
    await userEvent.click(within(col).getByRole("button", { name: "Reorder" }));
    expect(nav.openSettings).toHaveBeenCalledWith("remote-devices");
  });

  it("Given labels on devices, When the user restricts the member to a label, Then the constraint write carries it", async () => {
    const { writes: w } = renderDetail();
    const col = column();
    await userEvent.click(
      await within(col).findByRole("tab", { name: "With labels" }),
    );
    await userEvent.click(within(col).getByRole("button", { name: "Label" }));
    const menu = screen.getByRole("menu");
    expect(
      within(menu)
        .getAllByRole("menuitem")
        .map((m) => m.textContent),
    ).toEqual(["fast", "gpu"]);
    await userEvent.click(within(menu).getByRole("menuitem", { name: "gpu" }));
    expect(w.setMemberExecConstraint).toHaveBeenCalledWith({
      agentId: 7,
      constraint: { mode: "labels", labels: ["gpu"], devices: [] },
    });
  });

  it("Given a granted pack missing on a device, When the skills block renders, Then its chip says which device lacks it", async () => {
    renderDetail();
    expect(
      await within(column()).findByText("Not installed on gpu-box"),
    ).toBeInTheDocument();
  });

  it("Given grants made for another runtime, When the user removes the stale grants, Then only the valid grants are written back", async () => {
    app.GetMemberEngine.mockResolvedValue(
      memberEngine({ invalidSkillGrants: [{ id: "old@m", enabled: true }] }),
    );
    const { writes: w } = renderDetail();
    await userEvent.click(
      await within(column()).findByRole("button", {
        name: "Remove stale grants",
      }),
    );
    expect(w.setMemberSkillGrants).toHaveBeenCalledWith({
      agentId: 7,
      skills: [{ id: "superpowers@m", enabled: true }],
    });
  });

  it("Given a runtime without skill packs, When the skills block renders, Then it shows only the reason line", async () => {
    app.GetMemberSkillCatalog.mockResolvedValue({
      runtime: "openclaw",
      supported: false,
      packs: [],
      invalidGrants: [],
      missingPacks: [],
    });
    renderDetail();
    expect(
      await within(column()).findByText(
        /OpenClaw Gateway manages its own skills/,
      ),
    ).toBeInTheDocument();
    expect(
      within(column()).queryByRole("button", { name: "Manage skills" }),
    ).toBeNull();
  });

  it("Given the availability read fails, When 现在能跑在 renders, Then it says so and retry reads again", async () => {
    app.ListMemberAvailability.mockRejectedValueOnce(new Error("boom"));
    renderDetail();
    const col = column();
    await userEvent.click(
      await within(col).findByRole("button", { name: "Retry" }),
    );
    await waitFor(() =>
      expect(app.ListMemberAvailability).toHaveBeenCalledTimes(2),
    );
    expect(
      await within(col).findByRole("button", { name: /gpu-box/ }),
    ).toBeInTheDocument();
  });

  it("Given a member, When its name is edited, Then the save goes through and carries no execution targets", async () => {
    const { onUpdate } = renderDetail();
    const name = screen.getByDisplayValue("Eva");
    await userEvent.clear(name);
    await userEvent.type(name, "Eve");
    name.blur();
    await waitFor(() => expect(onUpdate).toHaveBeenCalled());
    const request = onUpdate.mock.calls.at(-1)![0];
    expect(request).toMatchObject({ id: 7, name: "Eve" });
    // 执行目标已删除：引擎、在哪跑与技能各走自己的窄写口，整行保存不再带它们。
    expect(request).not.toHaveProperty("execTargets");
    expect(request).not.toHaveProperty("orderOverride");
  });

  // 三态规则沿用既有技能授权（从旧执行目标技能块迁过来的两条）。
  it("Given a globally enabled pack the member does not override, When the skills block renders, Then it is an inherited chip that cannot be removed", async () => {
    app.GetMemberEngine.mockResolvedValue(memberEngine({ skillGrants: [] }));
    app.GetMemberSkillCatalog.mockResolvedValue({
      runtime: "claudecode",
      supported: true,
      sourceDevice: "fp-mac",
      packs: [
        {
          id: "global-on@m",
          name: "global-on",
          installed: true,
          globallyEnabled: true,
          skills: ["a"],
        },
      ],
      invalidGrants: [],
      missingPacks: [],
    });
    renderDetail();
    expect(await within(column()).findByText("global-on")).toBeInTheDocument();
    expect(
      within(column()).queryByRole("button", { name: "Remove global-on" }),
    ).toBeNull();
  });

  it("Given an installed pack that is globally off, When the user forces it off in Manage skills, Then the grants are written with enabled:false", async () => {
    app.GetMemberEngine.mockResolvedValue(memberEngine({ skillGrants: [] }));
    app.GetMemberSkillCatalog.mockResolvedValue({
      runtime: "claudecode",
      supported: true,
      sourceDevice: "fp-mac",
      packs: [
        {
          id: "global-off@m",
          name: "global-off",
          description: "",
          installed: true,
          globallyEnabled: false,
          skills: ["c"],
        },
      ],
      invalidGrants: [],
      missingPacks: [],
    });
    const { writes: w } = renderDetail();
    const manage = await within(column()).findByRole("button", {
      name: "Manage skills",
    });
    await waitFor(() => expect(manage).toBeEnabled());
    await userEvent.click(manage);
    await userEvent.click(await screen.findByRole("button", { name: "Off" }));
    expect(w.setMemberSkillGrants).toHaveBeenCalledWith({
      agentId: 7,
      skills: [{ id: "global-off@m", enabled: false }],
    });
  });
});
