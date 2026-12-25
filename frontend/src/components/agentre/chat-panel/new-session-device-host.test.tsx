import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";

import { ORG_SELECTED_STORAGE_KEY } from "@/lib/agent-setup-link";

import { useDeviceFocusStore } from "../settings/device-focus";
import {
  NewSessionDeviceHost,
  type NewSessionTarget,
} from "./new-session-device-host";

// 新会话设备芯片的桌面端接缝（规格 2026-11-25「会话」）：派发方案取自
// ListNewSessionCandidates（带本会话换用的引擎配置与手动设备），设备上下线推送时重算；
// 把选中的设备与引擎配置报给父级；无处可跑时就地修复、找一份能跑的引擎配置。

const eventHandlers = new Map<string, (payload: unknown) => void>();
vi.mock("../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: (name: string, cb: (payload: unknown) => void) => {
    eventHandlers.set(name, cb);
    return () => eventHandlers.delete(name);
  },
}));

vi.mock("../project-settings-drawer", () => ({
  ProjectSettingsDrawer: ({
    projectID,
    focus,
    focusDevice,
  }: {
    projectID: number;
    focus?: string;
    focusDevice?: string;
  }) =>
    projectID > 0 ? (
      <div
        data-testid="project-settings-drawer"
        data-focus={focus}
        data-focus-device={focusDevice}
      />
    ) : null,
}));

type Plan = {
  found: boolean;
  chosen: string;
  chosenBy: string;
  manualUnavailable?: boolean;
  engine: {
    id: number;
    name: string;
    runtime: string;
    providerKey?: string;
    providerName?: string;
    modelKey?: string;
    cliModel?: string;
    reasoningEffort?: string;
  };
  devices: Array<Record<string, unknown>>;
};

const SELF = {
  fingerprint: "sha256:self",
  name: "",
  kind: "desktop",
  isSelf: true,
  eligible: true,
  projectPath: "/work/demo",
};
const PEER = {
  fingerprint: "sha256:peer",
  name: "office-mac",
  kind: "desktop",
  isSelf: false,
  eligible: true,
  projectPath: "/Users/o/demo",
};
const BOX = {
  fingerprint: "sha256:box",
  name: "build-server",
  kind: "agentred",
  isSelf: false,
  eligible: true,
  projectPath: "/srv/demo",
};

function plan(over: Partial<Plan> = {}): Plan {
  return {
    found: true,
    chosen: SELF.fingerprint,
    chosenBy: "account_order",
    engine: {
      id: 1,
      name: "Standard",
      runtime: "claudecode",
      providerKey: "anthropic",
      providerName: "Anthropic",
      modelKey: "",
    },
    devices: [SELF, PEER, BOX],
    ...over,
  };
}

function stub(
  candidates: (req: Record<string, unknown>) => Plan,
  extra: Record<string, unknown> = {},
) {
  const ListNewSessionCandidates = vi.fn(async (req: Record<string, unknown>) =>
    candidates(req),
  );
  const GetProjectDefaultDevice = vi.fn(async () => "");
  const SetProjectDefaultDevice = vi.fn(async () => undefined);
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  (window as any).go = {
    app: {
      App: {
        ListNewSessionCandidates,
        GetProjectDefaultDevice,
        SetProjectDefaultDevice,
        ...extra,
      },
    },
  };
  return {
    ListNewSessionCandidates,
    GetProjectDefaultDevice,
    SetProjectDefaultDevice,
  };
}

const PROFILES = [
  { id: 1, syncId: "ep-1", name: "Standard", type: "claudecode", active: true },
  { id: 2, syncId: "ep-2", name: "Review", type: "codex", active: true },
];

function renderHost(
  over: Partial<React.ComponentProps<typeof NewSessionDeviceHost>> = {},
) {
  // 真实页面里这一格在输入框底栏，芯片用 portal 画进来。
  const chipSlot = document.body.appendChild(document.createElement("div"));
  onTestFinished(() => chipSlot.remove());
  const props: React.ComponentProps<typeof NewSessionDeviceHost> = {
    chipSlot,
    agentId: 7,
    agentName: "Frontend",
    projectId: 3,
    projectName: "demo",
    engineProfileId: 0,
    manualDevice: "",
    profiles: PROFILES,
    onManualDevice: vi.fn(),
    onUseEngineProfile: vi.fn(),
    onTarget: vi.fn(),
    onPending: vi.fn(),
    ...over,
  };
  const view = render(
    <MemoryRouter>
      <NewSessionDeviceHost {...props} />
    </MemoryRouter>,
  );
  return { ...view, props };
}

/** 方案回来之前芯片是占位、点不开。 */
async function readyChip() {
  await waitFor(() =>
    expect(screen.getByTestId("new-session-device-chip")).toBeEnabled(),
  );
  return screen.getByTestId("new-session-device-chip");
}

beforeEach(() => {
  eventHandlers.clear();
});

afterEach(() => {
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  delete (window as any).go;
});

describe("NewSessionDeviceHost", () => {
  it("Given a member and project, When the plan loads, Then it asks with the session's engine override and manual device and reports the chosen device and engine", async () => {
    const calls = stub(() =>
      plan({ chosen: BOX.fingerprint, chosenBy: "manual" }),
    );
    const onTarget = vi.fn();
    renderHost({ engineProfileId: 2, manualDevice: BOX.fingerprint, onTarget });

    await waitFor(() =>
      expect(onTarget).toHaveBeenLastCalledWith(
        expect.objectContaining<Partial<NewSessionTarget>>({
          kind: "daemon",
          deviceId: BOX.fingerprint,
          deviceName: "build-server",
          backendType: "claudecode",
          llmProviderKey: "anthropic",
          engineProfileId: 1,
        }),
      ),
    );
    expect(calls.ListNewSessionCandidates).toHaveBeenCalledWith(
      expect.objectContaining({
        agentId: 7,
        projectId: 3,
        engineProfileId: 2,
        manualDevice: BOX.fingerprint,
      }),
    );
    expect(screen.getByTestId("new-session-device-chip")).toHaveTextContent(
      "build-server",
    );
  });

  it("Given this computer is chosen, When reported, Then the target is local with no device id; Given another desktop, Then it is a desktop target", async () => {
    stub(() => plan());
    const onTarget = vi.fn();
    const { unmount } = renderHost({ onTarget });
    await waitFor(() =>
      expect(onTarget).toHaveBeenLastCalledWith(
        expect.objectContaining({ kind: "local", deviceId: "" }),
      ),
    );
    unmount();

    stub(() => plan({ chosen: PEER.fingerprint }));
    const onPeer = vi.fn();
    renderHost({ onTarget: onPeer });
    await waitFor(() =>
      expect(onPeer).toHaveBeenLastCalledWith(
        expect.objectContaining({
          kind: "desktop",
          deviceId: PEER.fingerprint,
        }),
      ),
    );
  });

  it("Given a device comes online or goes offline, When the backend pushes the state change, Then the plan is asked again", async () => {
    const calls = stub(() => plan());
    renderHost();
    await waitFor(() =>
      expect(calls.ListNewSessionCandidates).toHaveBeenCalledTimes(1),
    );
    await act(async () => {
      eventHandlers.get("remote.device.state")?.({});
    });
    await waitFor(() =>
      expect(calls.ListNewSessionCandidates).toHaveBeenCalledTimes(2),
    );
  });

  it("Given the draft lists a device, When config:changed fires and the next plan no longer has it, Then the line no longer lists it without a parameter change", async () => {
    let removed = false;
    const calls = stub(() =>
      removed
        ? plan({ devices: [SELF, PEER] })
        : plan({ devices: [SELF, PEER, BOX] }),
    );
    const user = userEvent.setup();
    renderHost();
    await user.click(await readyChip());
    const picker = await screen.findByTestId("new-session-device-picker");
    expect(within(picker).getByText("build-server")).toBeInTheDocument();

    removed = true;
    await act(async () => {
      eventHandlers.get("config:changed")?.({});
    });

    await waitFor(() =>
      expect(within(picker).queryByText("build-server")).toBeNull(),
    );
    expect(calls.ListNewSessionCandidates).toHaveBeenCalledTimes(2);
  });

  it("Given the draft lists a device, When sync:applied fires and the next plan no longer has it, Then the line shows the new plan", async () => {
    let removed = false;
    stub(() =>
      removed
        ? plan({ chosen: PEER.fingerprint })
        : plan({ chosen: BOX.fingerprint }),
    );
    renderHost();
    expect(await readyChip()).toHaveTextContent("build-server");

    removed = true;
    await act(async () => {
      eventHandlers.get("sync:applied")?.({});
    });

    await waitFor(() =>
      expect(screen.getByTestId("new-session-device-chip")).toHaveTextContent(
        "office-mac",
      ),
    );
  });

  it("Given the draft lists a device, When the account's device list changes and the next plan no longer has it, Then the line no longer lists it", async () => {
    let removed = false;
    const calls = stub(() =>
      removed
        ? plan({ devices: [SELF, PEER] })
        : plan({ devices: [SELF, PEER, BOX] }),
    );
    const user = userEvent.setup();
    renderHost();
    await user.click(await readyChip());
    const picker = await screen.findByTestId("new-session-device-picker");
    expect(within(picker).getByText("build-server")).toBeInTheDocument();

    removed = true;
    await act(async () => {
      eventHandlers.get("remote.devices.changed")?.({});
    });

    await waitFor(() =>
      expect(within(picker).queryByText("build-server")).toBeNull(),
    );
    expect(calls.ListNewSessionCandidates).toHaveBeenCalledTimes(2);
  });

  it("Given a provider was disabled, When config:changed fires and the next plan can run, Then the disabled reason disappears", async () => {
    let enabled = false;
    stub(() =>
      enabled
        ? plan()
        : plan({
            found: false,
            chosen: "",
            chosenBy: "",
            devices: [
              {
                ...BOX,
                eligible: false,
                reason: {
                  code: "provider_disabled",
                  provider: "Anthropic",
                },
              },
            ],
          }),
    );
    renderHost();
    expect(
      await screen.findByText("Anthropic is disabled"),
    ).toBeInTheDocument();

    enabled = true;
    await act(async () => {
      eventHandlers.get("config:changed")?.({});
    });

    await waitFor(() =>
      expect(screen.queryByText("Anthropic is disabled")).toBeNull(),
    );
    expect(await readyChip()).toHaveTextContent("This computer");
  });

  it("Given the draft mounts, When no config or device change arrives, Then the plan is read exactly once", async () => {
    const calls = stub(() => plan());
    renderHost();
    expect(await readyChip()).toBeInTheDocument();
    await act(async () => {});
    expect(calls.ListNewSessionCandidates).toHaveBeenCalledTimes(1);
  });

  it("Given a config change was already handled, When the user then picks another device, Then the plan is read once for that pick", async () => {
    const calls = stub(() => plan());
    const { rerender, props } = renderHost();
    expect(await readyChip()).toBeInTheDocument();
    await act(async () => {
      eventHandlers.get("config:changed")?.({});
    });
    await waitFor(() =>
      expect(calls.ListNewSessionCandidates).toHaveBeenCalledTimes(2),
    );

    rerender(
      <MemoryRouter>
        <NewSessionDeviceHost {...props} manualDevice={PEER.fingerprint} />
      </MemoryRouter>,
    );
    await act(async () => {});
    expect(calls.ListNewSessionCandidates).toHaveBeenCalledTimes(3);
  });

  it("Given two reads overlap, When the older one answers last, Then the newest plan stays on the line", async () => {
    let releaseFirst: (p: Plan) => void = () => {};
    let reads = 0;
    stub(() => {
      reads += 1;
      if (reads === 1) {
        return new Promise<Plan>((resolve) => {
          releaseFirst = resolve;
        }) as unknown as Plan;
      }
      return plan({ chosen: BOX.fingerprint });
    });
    renderHost();

    await act(async () => {
      eventHandlers.get("config:changed")?.({});
    });
    expect(await readyChip()).toHaveTextContent("build-server");

    await act(async () => {
      releaseFirst(plan({ chosen: PEER.fingerprint }));
    });
    expect(screen.getByTestId("new-session-device-chip")).toHaveTextContent(
      "build-server",
    );
  });

  it("Given the manually picked device became unavailable, When the plan falls back, Then the manual pick is dropped", async () => {
    stub(() => plan({ manualUnavailable: true }));
    const onManualDevice = vi.fn();
    renderHost({ manualDevice: PEER.fingerprint, onManualDevice });
    await waitFor(() => expect(onManualDevice).toHaveBeenCalledWith(""));
  });

  it("Given the popover, When a device is picked or made the project default, Then the manual pick is reported and the default is written for the project", async () => {
    const user = userEvent.setup();
    const calls = stub(() => plan());
    const onManualDevice = vi.fn();
    renderHost({ onManualDevice });

    await user.click(await readyChip());
    const picker = await screen.findByTestId("new-session-device-picker");
    await user.click(within(picker).getAllByRole("radio")[2]);
    expect(onManualDevice).toHaveBeenCalledWith(BOX.fingerprint);

    await user.click(await readyChip());
    await user.click(
      await screen.findByRole("button", {
        name: "Make it the project default",
      }),
    );
    await waitFor(() =>
      expect(calls.SetProjectDefaultDevice).toHaveBeenCalledWith(
        3,
        SELF.fingerprint,
      ),
    );
  });

  it("Given no device can run, When another engine profile can, Then the empty state offers it and the composer is told nothing can run", async () => {
    const user = userEvent.setup();
    stub((req) =>
      req.engineProfileId === 2
        ? plan({ engine: { id: 2, name: "Review", runtime: "codex" } })
        : plan({
            found: false,
            chosen: "",
            chosenBy: "",
            devices: [
              {
                ...SELF,
                eligible: false,
                reason: { code: "no_project_path", project: "demo" },
              },
              {
                ...BOX,
                eligible: false,
                reason: { code: "not_logged_in", runtime: "claudecode" },
              },
            ],
          }),
    );
    const onTarget = vi.fn();
    const onUseEngineProfile = vi.fn();
    renderHost({ onTarget, onUseEngineProfile });

    const panel = await screen.findByTestId("new-session-device-problem");
    await waitFor(() => expect(onTarget).toHaveBeenLastCalledWith(null));
    await user.click(
      await within(panel).findByRole("button", {
        name: "Use “Review” this time",
      }),
    );
    expect(onUseEngineProfile).toHaveBeenCalledWith(2);

    await user.click(within(panel).getByRole("button", { name: "Add path" }));
    // 「添加路径」打开项目设置并聚焦那台设备（规格「会话」），不只是落到那一节。
    expect(screen.getByTestId("project-settings-drawer")).toHaveAttribute(
      "data-focus-device",
      SELF.fingerprint,
    );

    await user.click(within(panel).getByRole("button", { name: "Sign in" }));
    expect(useDeviceFocusStore.getState().consume()).toBe(BOX.fingerprint);
  });

  it("Given another engine profile is offered, When a device push re-checks it, Then the offer stays until the new answer says otherwise", async () => {
    const blockedPlan = plan({
      found: false,
      chosen: "",
      chosenBy: "",
      devices: [
        {
          ...BOX,
          eligible: false,
          reason: { code: "not_logged_in", runtime: "claudecode" },
        },
      ],
    });
    let altReads = 0;
    let releaseAlt: (p: Plan) => void = () => {};
    stub((req) => {
      if (req.engineProfileId !== 2) return blockedPlan;
      altReads += 1;
      if (altReads === 1) {
        return plan({ engine: { id: 2, name: "Review", runtime: "codex" } });
      }
      return new Promise<Plan>((resolve) => {
        releaseAlt = resolve;
      }) as unknown as Plan;
    });
    renderHost();
    const offer = { name: "Use “Review” this time" };
    const panel = await screen.findByTestId("new-session-device-problem");
    await within(panel).findByRole("button", offer);

    await act(async () => {
      eventHandlers.get("remote.device.state")?.({});
    });
    await waitFor(() => expect(altReads).toBe(2));
    // 重查还在路上：上一次的答案仍然有效，按钮不该先消失再回来。
    expect(
      within(screen.getByTestId("new-session-device-problem")).getByRole(
        "button",
        offer,
      ),
    ).toBeInTheDocument();

    await act(async () => {
      releaseAlt(
        plan({ found: false, chosen: "", chosenBy: "", devices: [BOX] }),
      );
    });
    await waitFor(() => expect(screen.queryByRole("button", offer)).toBeNull());
  });

  it("Given a device is ruled out by where the member may run, When the user picks the fix, Then it opens that member's settings", async () => {
    const user = userEvent.setup();
    localStorage.removeItem(ORG_SELECTED_STORAGE_KEY);
    stub(() =>
      plan({
        found: false,
        chosen: "",
        chosenBy: "",
        devices: [
          { ...BOX, eligible: false, reason: { code: "not_in_devices" } },
        ],
      }),
    );
    renderHost();

    const panel = await screen.findByTestId("new-session-device-problem");
    await user.click(
      within(panel).getByRole("button", { name: "Change where it runs" }),
    );

    expect(localStorage.getItem(ORG_SELECTED_STORAGE_KEY)).toBe(
      JSON.stringify({ kind: "agent", id: 7 }),
    );
  });

  it("Given a plan chose another desktop, When the user picks a different device and the new plan is still on its way, Then the host reports pending and never reports the old target for the new pick", async () => {
    let release: (p: Plan) => void = () => {};
    stub((req) =>
      req.manualDevice === SELF.fingerprint
        ? (new Promise<Plan>((resolve) => {
            release = resolve;
          }) as unknown as Plan)
        : plan({ chosen: PEER.fingerprint }),
    );
    const onTarget = vi.fn();
    const onPending = vi.fn();
    const { rerender, props } = renderHost({ onTarget, onPending });
    await waitFor(() =>
      expect(onTarget).toHaveBeenLastCalledWith(
        expect.objectContaining({
          kind: "desktop",
          deviceId: PEER.fingerprint,
        }),
      ),
    );
    const reported = onTarget.mock.calls.length;

    rerender(
      <MemoryRouter>
        <NewSessionDeviceHost {...props} manualDevice={SELF.fingerprint} />
      </MemoryRouter>,
    );
    await waitFor(() => expect(onPending).toHaveBeenLastCalledWith(true));
    expect(onTarget.mock.calls.length).toBe(reported);

    await act(async () => {
      release(plan({ chosen: SELF.fingerprint, chosenBy: "manual" }));
    });
    await waitFor(() =>
      expect(onTarget).toHaveBeenLastCalledWith(
        expect.objectContaining({ kind: "local", deviceId: "" }),
      ),
    );
    expect(onPending).toHaveBeenLastCalledWith(false);
  });

  it("Given a plan was reported, When the plan for a new pick fails, Then the old target is withdrawn (backend dispatch decides) and nothing stays pending", async () => {
    stub((req) => {
      if (req.manualDevice === BOX.fingerprint) throw new Error("boom");
      return plan({ chosen: PEER.fingerprint });
    });
    const onTarget = vi.fn();
    const onPending = vi.fn();
    const { rerender, props } = renderHost({ onTarget, onPending });
    await waitFor(() =>
      expect(onTarget).toHaveBeenLastCalledWith(
        expect.objectContaining({ kind: "desktop" }),
      ),
    );
    rerender(
      <MemoryRouter>
        <NewSessionDeviceHost {...props} manualDevice={BOX.fingerprint} />
      </MemoryRouter>,
    );
    await waitFor(() => expect(onTarget).toHaveBeenLastCalledWith(undefined));
    await userEvent.setup().click(await readyChip());
    expect(
      await screen.findByRole("button", { name: "Retry" }),
    ).toBeInTheDocument();
    // 撤回旧目标与清掉 pending 都在失败状态之后的那次 effect 里，等它跑完再断言。
    await waitFor(() => expect(onTarget).toHaveBeenLastCalledWith(undefined));
    await waitFor(() => expect(onPending).toHaveBeenLastCalledWith(false));
  });

  it("Given the plan cannot be computed, When it fails, Then the composer is not blocked and a retry asks again", async () => {
    const user = userEvent.setup();
    let fail = true;
    const calls = stub(() => {
      if (fail) throw new Error("boom");
      return plan();
    });
    const onTarget = vi.fn();
    renderHost({ onTarget });
    await user.click(await readyChip());
    const retry = await screen.findByRole("button", { name: "Retry" });
    expect(onTarget).not.toHaveBeenCalledWith(null);
    fail = false;
    await user.click(retry);
    await waitFor(() =>
      expect(calls.ListNewSessionCandidates).toHaveBeenCalledTimes(2),
    );
    expect(await readyChip()).toBeInTheDocument();
  });

  it("Given the plan engine carries member-resolved model, CLI model and reasoning effort, When resolved, Then onTarget forwards them to the draft composer", async () => {
    stub(() =>
      plan({
        engine: {
          id: 1,
          name: "Standard",
          runtime: "claudecode",
          providerKey: "anthropic",
          providerName: "Anthropic",
          modelKey: "m-opus",
          cliModel: "opus",
          reasoningEffort: "xhigh",
        },
      }),
    );
    const onTarget = vi.fn();
    renderHost({ onTarget });

    await waitFor(() =>
      expect(onTarget).toHaveBeenCalledWith(
        expect.objectContaining({
          llmProviderKey: "anthropic",
          llmModelKey: "m-opus",
          cliModel: "opus",
          reasoningEffort: "xhigh",
        }),
      ),
    );
  });
});
