import type React from "react";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { describe, expect, it, vi } from "vitest";

// 扫描的成功结果走 Sonner；用例只看说了哪一句。
const sonnerMocks = vi.hoisted(() => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

vi.mock("sonner", () => sonnerMocks);

import {
  AGENTRE_UI_NAMESPACE,
  EngineProfilesPanel,
  agentreUiResources,
  LlmProvidersPanel,
  type BackendType,
  type EngineProfileView,
  type EngineSettingsPorts,
} from "../index";

function createPorts(
  overrides: Partial<EngineSettingsPorts> = {},
): EngineSettingsPorts {
  return {
    listProviders: vi.fn().mockResolvedValue([
      {
        id: "provider-1",
        providerKey: "provider-1",
        name: "Anthropic",
        type: "anthropic",
        baseUrl: "https://api.anthropic.com",
        maskedApiKey: "••••1234",
        hasApiKey: true,
        enabled: true,
        defaultModelKey: "model-1",
      },
    ]),
    listModels: vi.fn().mockResolvedValue([]),
    createProvider: vi.fn(),
    updateProvider: vi.fn(),
    deleteProvider: vi.fn(),
    setProviderEnabled: vi.fn(),
    setModelEnabled: vi.fn(),
    createModels: vi.fn(),
    updateModel: vi.fn(),
    deleteModel: vi.fn(),
    setDefaultModel: vi.fn(),
    listEngineProfiles: vi.fn().mockResolvedValue([
      {
        id: "backend-1",
        syncId: "backend-1",
        name: "Claude Code",
        type: "claudecode",
        llmProviderKey: "provider-1",
        llmModelKey: "model-1",
      },
    ]),
    createEngineProfile: vi.fn(),
    updateEngineProfile: vi.fn(),
    deleteEngineProfile: vi.fn(),
    engineProfiles: {
      references: vi.fn().mockResolvedValue({ agents: [], departments: [] }),
      setAccountDefault: vi.fn(),
      deviceStatus: vi.fn().mockResolvedValue([]),
    },
    ...overrides,
  };
}

function backendRow(overrides: Partial<EngineProfileView>): EngineProfileView {
  return {
    id: 1,
    syncId: "backend-1",
    name: "Claude Code",
    type: "claudecode",
    llmProviderKey: "",
    llmModelKey: "",
    llmProviderActive: true,
    agentCount: 0,
    ...overrides,
  } as EngineProfileView;
}

function renderWithTranslations(node: React.ReactNode) {
  const i18n = createInstance();
  void i18n.use(initReactI18next).init({
    lng: "en",
    fallbackLng: "en",
    resources: { en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en } },
    react: { useSuspense: false },
  });
  return render(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>);
}

function renderPanel(ports: EngineSettingsPorts) {
  return renderWithTranslations(
    <EngineProfilesPanel
      ports={ports}
      renderHeader={(actions) => <div>{actions}</div>}
    />,
  );
}

async function openCreateDialog(user: ReturnType<typeof userEvent.setup>) {
  await screen.findByText("Claude Code");
  await user.click(screen.getByTestId("agent-backend-create"));
  return screen.findByRole("dialog");
}

describe("engine settings optional ports", () => {
  it("Given a provider panel without testProvider or discoverModels ports, When a provider is rendered, Then the unavailable actions are hidden", async () => {
    renderWithTranslations(<LlmProvidersPanel ports={createPorts()} />);

    await screen.findAllByText("Anthropic");
    expect(
      screen.queryByRole("button", { name: /test connection/i }),
    ).toBeNull();
    expect(screen.queryByRole("button", { name: /discover/i })).toBeNull();
  });

  it("Given a backend panel, When a backend is rendered, Then no scan or path editing affordance is offered", async () => {
    renderWithTranslations(<EngineProfilesPanel ports={createPorts()} />);

    await screen.findByText("Claude Code");
    expect(screen.queryByRole("button", { name: /auto-detect/i })).toBeNull();
    expect(screen.queryByLabelText(/cli path/i)).toBeNull();
  });
});

describe("engine settings backend capabilities", () => {
  const browserBackendTypes: readonly BackendType[] = [
    "claudecode",
    "codex",
    "piagent",
    "openclaw",
  ];

  it("hides existing backends whose type the host does not support", async () => {
    renderPanel(
      createPorts({
        supportedBackendTypes: browserBackendTypes,
        listEngineProfiles: vi.fn().mockResolvedValue([
          backendRow({ name: "Claude Code", type: "claudecode" }),
          backendRow({
            id: 2,
            syncId: "backend-2",
            name: "Hermes",
            type: "hermes",
          }),
        ]),
      }),
    );

    expect(await screen.findByText("Claude Code")).toBeTruthy();
    expect(screen.queryByText("Hermes")).toBeNull();
  });

  it("limits pointer and arrow-key selection to the host's supported backend types", async () => {
    const user = userEvent.setup();
    renderPanel(createPorts({ supportedBackendTypes: browserBackendTypes }));
    const dialog = await openCreateDialog(user);

    expect(within(dialog).queryByRole("radio", { name: /^Hermes/ })).toBeNull();
    const pi = within(dialog).getByRole("radio", { name: /Pi Agent/ });
    await user.click(pi);
    await user.keyboard("{ArrowRight}");

    expect(
      within(dialog).getByRole("radio", { name: /OpenClaw Gateway/ }),
    ).toHaveAttribute("aria-checked", "true");
  });

  it("keeps all backend types when the host does not declare a restriction", async () => {
    const user = userEvent.setup();
    renderPanel(createPorts());
    const dialog = await openCreateDialog(user);

    expect(within(dialog).getByRole("radio", { name: /^Hermes/ })).toBeTruthy();
  });
});

describe("engine settings CLI probing", () => {
  it("Given a host without resolveBackendCLIPath, When the create dialog opens, Then no probe badge is rendered", async () => {
    const user = userEvent.setup();
    renderPanel(createPorts());

    const dialog = await openCreateDialog(user);

    expect(
      within(dialog).getByRole("radio", { name: /^Claude Code/ }),
    ).toBeTruthy();
    expect(dialog.querySelectorAll("[data-probe-state]").length).toBe(0);
  });

  it("Given a host with resolveBackendCLIPath, When probes return found, not found, or throw, Then each CLI type shows the matching badge", async () => {
    const user = userEvent.setup();
    const resolveBackendCLIPath = vi.fn(async (backendType: string) => {
      if (backendType === "claudecode") {
        return { found: true, path: "/usr/local/bin/claude" };
      }
      if (backendType === "codex") {
        return { found: false, path: "" };
      }
      throw new Error("spawn failed");
    });
    renderPanel(createPorts({ resolveBackendCLIPath }));

    const dialog = await openCreateDialog(user);

    await waitFor(() => {
      expect(
        dialog
          .querySelector('[data-backend-type="claudecode"] [data-probe-state]')
          ?.getAttribute("data-probe-state"),
      ).toBe("installed");
      expect(
        dialog
          .querySelector('[data-backend-type="codex"] [data-probe-state]')
          ?.getAttribute("data-probe-state"),
      ).toBe("missing");
      expect(
        dialog
          .querySelector('[data-backend-type="piagent"] [data-probe-state]')
          ?.getAttribute("data-probe-state"),
      ).toBe("failed");
      expect(
        dialog
          .querySelector('[data-backend-type="antigravity"] [data-probe-state]')
          ?.getAttribute("data-probe-state"),
      ).toBe("failed");
    });
  });
});

describe("engine settings host-writable fields", () => {
  it("Given a host without the OpenClaw backend ports, When the OpenClaw type is selected, Then no Gateway token field is offered", async () => {
    const user = userEvent.setup();
    renderPanel(createPorts());

    const dialog = await openCreateDialog(user);
    await user.click(
      within(dialog).getByRole("radio", { name: /OpenClaw Gateway/ }),
    );

    expect(
      await within(dialog).findByLabelText(/Gateway WebSocket URL/i),
    ).toBeTruthy();
    expect(within(dialog).queryByLabelText(/token/i)).toBeNull();
  });

  it("Given a host with the OpenClaw backend ports, When the OpenClaw type is selected, Then the token can still be entered", async () => {
    const user = userEvent.setup();
    // 宿主自己是一台设备（hasLocalDevice）时凭据门放行——这条用例只关心「宿主有没有
    // 这个能力端口」，不是凭据门本身。
    renderPanel(
      createPorts({
        createOpenClawEngineProfile: vi.fn(),
        hasLocalDevice: true,
      }),
    );

    const dialog = await openCreateDialog(user);
    await user.click(
      within(dialog).getByRole("radio", { name: /OpenClaw Gateway/ }),
    );

    expect(await within(dialog).findByLabelText(/token/i)).toBeTruthy();
  });
});

// 没有本机的宿主（控制台）上跑 CLI 的一定是别的机器：bypass 时提示补 IS_SANDBOX=1。
describe("engine settings IS_SANDBOX 一键补键", () => {
  const bypassRemoteBackend = {
    id: "backend-1",
    syncId: "backend-1",
    name: "Claude Code",
    type: "claudecode",
    llmProviderKey: "provider-1",
    llmModelKey: "model-1",
    defaultPermissionMode: "bypassPermissions",
  };

  it("宿主给了 addIsSandbox 端口时，编辑既有后端能一键补键，只送 sync_id", async () => {
    const user = userEvent.setup();
    const addIsSandbox = vi.fn().mockResolvedValue(undefined);
    renderPanel(
      createPorts({
        listEngineProfiles: vi.fn().mockResolvedValue([bypassRemoteBackend]),
        addIsSandbox,
      }),
    );

    await user.click(await screen.findByLabelText("Edit Claude Code"));
    const dialog = await screen.findByRole("dialog");
    await user.click(
      await within(dialog).findByRole("button", { name: /Add IS_SANDBOX=1/ }),
    );

    await waitFor(() => expect(addIsSandbox).toHaveBeenCalledWith("backend-1"));
  });

  /** 补完给出确认态：浏览器读不回 env_json，这一下点击是它唯一的反馈来源。 */
  it("补键成功后按钮换成已配置", async () => {
    const user = userEvent.setup();
    renderPanel(
      createPorts({
        listEngineProfiles: vi.fn().mockResolvedValue([bypassRemoteBackend]),
        addIsSandbox: vi.fn().mockResolvedValue(undefined),
      }),
    );

    await user.click(await screen.findByLabelText("Edit Claude Code"));
    const dialog = await screen.findByRole("dialog");
    await user.click(
      await within(dialog).findByRole("button", { name: /Add IS_SANDBOX=1/ }),
    );

    expect(
      await within(dialog).findByText(/Configured in env_json/),
    ).toBeInTheDocument();
  });

  /** 宿主两条路都没有（既编辑不了整表、也没有这个端口）就别把按钮摆出来。 */
  it("宿主没有 addIsSandbox 端口且编辑不了 env 表时不出按钮", async () => {
    const user = userEvent.setup();
    renderPanel(
      createPorts({
        listEngineProfiles: vi.fn().mockResolvedValue([bypassRemoteBackend]),
      }),
    );

    await user.click(await screen.findByLabelText("Edit Claude Code"));
    const dialog = await screen.findByRole("dialog");

    expect(
      within(dialog).queryByRole("button", { name: /Add IS_SANDBOX=1/ }),
    ).toBeNull();
  });
});

/**
 * 保存只带「本次编辑里用户改过的字段」（规格 web 前端：未改动字段保持服务端当前值）。
 * 宿主拿 changedFields 决定 PATCH 里放哪些键；编辑器打开时那份整稿里其余的值可能
 * 早已被别的设备改掉，整份发回去就会把它们撤回。
 */
describe("engine settings backend save changedFields", () => {
  const claudeBackend = backendRow({
    syncId: "backend-1",
    name: "Claude Code",
    type: "claudecode",
    defaultPermissionMode: "acceptEdits",
    reasoningEffort: "high",
  });

  it("Given an existing backend, When only the default permission mode changes, Then the update names only config.defaultPermissionMode", async () => {
    const user = userEvent.setup();
    const updateEngineProfile = vi.fn().mockResolvedValue(claudeBackend);
    renderPanel(
      createPorts({
        listEngineProfiles: vi.fn().mockResolvedValue([claudeBackend]),
        updateEngineProfile,
      }),
    );

    await user.click(
      await screen.findByRole("button", { name: "Edit Claude Code" }),
    );
    const dialog = await screen.findByRole("dialog");
    await user.click(
      within(dialog).getByRole("combobox", {
        name: "Default Permission Mode",
      }),
    );
    await user.click(
      await screen.findByRole("option", { name: /plan · Read-only/ }),
    );
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(updateEngineProfile).toHaveBeenCalled());
    const input = updateEngineProfile.mock.calls[0][1];
    expect(input.changedFields).toEqual(["config.defaultPermissionMode"]);
    expect(input.defaultPermissionMode).toBe("plan");
  });

  it("Given an existing backend, When the name is edited and then restored, Then the update names no field", async () => {
    const user = userEvent.setup();
    const updateEngineProfile = vi.fn().mockResolvedValue(claudeBackend);
    renderPanel(
      createPorts({
        listEngineProfiles: vi.fn().mockResolvedValue([claudeBackend]),
        updateEngineProfile,
      }),
    );

    await user.click(
      await screen.findByRole("button", { name: "Edit Claude Code" }),
    );
    const dialog = await screen.findByRole("dialog");
    const nameInput = within(dialog).getByDisplayValue("Claude Code");
    await user.type(nameInput, "X");
    expect(nameInput).toHaveValue("Claude CodeX");
    await user.type(nameInput, "{Backspace}");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(updateEngineProfile).toHaveBeenCalled());
    expect(updateEngineProfile.mock.calls[0][1].changedFields).toEqual([]);
  });

  it("Given a new backend, When it is created, Then changedFields names every populated field", async () => {
    const user = userEvent.setup();
    const createEngineProfile = vi
      .fn()
      .mockResolvedValue(backendRow({ syncId: "backend-new" }));
    renderPanel(createPorts({ createEngineProfile }));

    const dialog = await openCreateDialog(user);
    await user.type(within(dialog).getByLabelText(/name/i), "My Claude");
    await user.click(
      within(dialog).getByRole("combobox", {
        name: "Default Permission Mode",
      }),
    );
    await user.click(
      await screen.findByRole("option", { name: /plan · Read-only/ }),
    );
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(createEngineProfile).toHaveBeenCalled());
    expect(createEngineProfile.mock.calls[0][0].changedFields).toEqual([
      "type",
      "name",
      "envJson",
      "config.defaultPermissionMode",
    ]);
  });
});

/**
 * 宿主在账号通道提示同步变化时递增 refreshSignal：面板经既有端口重拉清单，
 * 已打开的编辑弹窗里用户敲到一半的内容不能被冲掉。
 */
describe("engine settings refreshSignal", () => {
  function renderWithSignal(build: (signal: number) => React.ReactElement) {
    const i18n = createInstance();
    void i18n.use(initReactI18next).init({
      lng: "en",
      fallbackLng: "en",
      resources: { en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en } },
      react: { useSuspense: false },
    });
    const view = render(
      <I18nextProvider i18n={i18n}>{build(1)}</I18nextProvider>,
    );
    return (signal: number) =>
      view.rerender(
        <I18nextProvider i18n={i18n}>{build(signal)}</I18nextProvider>,
      );
  }

  it("Given an open backend editor with typed values, When refreshSignal changes, Then the list is fetched again and the typed name stays", async () => {
    const user = userEvent.setup();
    const ports = createPorts();
    const setSignal = renderWithSignal((signal) => (
      <EngineProfilesPanel
        ports={ports}
        refreshSignal={signal}
        renderHeader={(actions) => <div>{actions}</div>}
      />
    ));

    const dialog = await openCreateDialog(user);
    // 新建时名称预填运行时名；先清掉再敲，钉的是「敲过的名字不被刷新冲掉」。
    await user.clear(within(dialog).getByLabelText(/name/i));
    await user.type(within(dialog).getByLabelText(/name/i), "Half typed");
    expect(ports.listEngineProfiles).toHaveBeenCalledTimes(1);

    setSignal(2);

    await waitFor(() =>
      expect(ports.listEngineProfiles).toHaveBeenCalledTimes(2),
    );
    await waitFor(() => expect(ports.listProviders).toHaveBeenCalledTimes(2));
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(within(dialog).getByLabelText(/name/i)).toHaveValue("Half typed");
  });

  it("Given an open provider form with typed values, When refreshSignal changes, Then providers are fetched again and the typed name stays", async () => {
    const user = userEvent.setup();
    const ports = createPorts();
    const setSignal = renderWithSignal((signal) => (
      <LlmProvidersPanel
        ports={ports}
        refreshSignal={signal}
        renderHeader={(actions) => <div>{actions}</div>}
      />
    ));

    await screen.findAllByText("Anthropic");
    await user.click(screen.getByRole("button", { name: "New Provider" }));
    const dialog = await screen.findByRole("dialog");
    const nameInput = within(dialog).getByPlaceholderText(
      "Example: production / local Ollama",
    );
    await user.type(nameInput, "Half typed");
    expect(ports.listProviders).toHaveBeenCalledTimes(1);

    setSignal(2);

    await waitFor(() => expect(ports.listProviders).toHaveBeenCalledTimes(2));
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(nameInput).toHaveValue("Half typed");
  });
});
