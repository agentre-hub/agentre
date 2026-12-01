// 共享编辑器里凭据操作的状态展示 + 门控。引擎配置不属于某台设备，凭据只存在设备本机
// 上：用 hasLocalDevice 的宿主形状（桌面）覆盖「查一次本机凭据状态」与登录 / token，
// 用没有本机的宿主形状（控制台 / 浏览器）覆盖「只能在设备上设置」的门控。
import type React from "react";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { describe, expect, it, vi } from "vitest";

import {
  AGENTRE_UI_NAMESPACE,
  EngineProfilesPanel,
  agentreUiResources,
  type EngineProfileView,
  type EngineSettingsPorts,
} from "../index";

function createPorts(
  overrides: Partial<EngineSettingsPorts> = {},
): EngineSettingsPorts {
  return {
    listProviders: vi.fn().mockResolvedValue([]),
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
    listEngineProfiles: vi.fn().mockResolvedValue([]),
    createEngineProfile: vi.fn(),
    updateEngineProfile: vi.fn(),
    deleteEngineProfile: vi.fn(),
    engineProfiles: {
      references: vi.fn().mockResolvedValue({ agents: [], departments: [] }),
      setAccountDefault: vi.fn(),
      deviceStatus: vi.fn().mockResolvedValue([]),
    },
    hasLocalDevice: true,
    ...overrides,
  };
}

function openclawBackend(
  overrides: Partial<EngineProfileView> = {},
): EngineProfileView {
  return {
    id: 1,
    syncId: "sync-openclaw-1",
    name: "Gateway box",
    type: "openclaw",
    llmProviderKey: "",
    llmModelKey: "",
    agentCount: 0,
    openClawGatewayUrl: "wss://gw.example.com/ws",
    hasToken: true,
    ...overrides,
  } as EngineProfileView;
}

function claudeBackend(
  overrides: Partial<EngineProfileView> = {},
): EngineProfileView {
  return {
    id: 3,
    syncId: "sync-claude-1",
    name: "Claude local",
    type: "claudecode",
    llmProviderKey: "",
    llmModelKey: "",
    agentCount: 0,
    ...overrides,
  } as EngineProfileView;
}

function hermesBackend(
  overrides: Partial<EngineProfileView> = {},
): EngineProfileView {
  return {
    id: 2,
    syncId: "sync-hermes-1",
    name: "Gated hermes",
    type: "hermes",
    llmProviderKey: "",
    llmModelKey: "",
    agentCount: 0,
    hermesUrl: "http://10.0.0.8:9119",
    hermesAuthProvider: "basic",
    hermesUserId: "stale-user",
    ...overrides,
  } as EngineProfileView;
}

function renderWithTranslations(
  node: React.ReactNode,
  language: "en" | "zh-CN" = "en",
) {
  const i18n = createInstance();
  void i18n.use(initReactI18next).init({
    lng: language,
    fallbackLng: language,
    resources: {
      [language]: { [AGENTRE_UI_NAMESPACE]: agentreUiResources[language] },
    },
    react: { useSuspense: false },
  });
  return render(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>);
}

function renderPanel(
  ports: EngineSettingsPorts,
  language: "en" | "zh-CN" = "en",
) {
  return renderWithTranslations(
    <EngineProfilesPanel
      ports={ports}
      renderHeader={(actions) => <div>{actions}</div>}
    />,
    language,
  );
}

async function openEditDialog(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
  language: "en" | "zh-CN" = "en",
) {
  const label = language === "zh-CN" ? `编辑 ${name}` : `Edit ${name}`;
  await user.click(await screen.findByLabelText(label));
  return screen.findByRole("dialog");
}

describe("shared editor credential status (desktop-shaped host)", () => {
  it("Given an OpenClaw engine profile, When the editor opens, Then it queries this machine's status once by type/syncId", async () => {
    const user = userEvent.setup();
    const engineProfileCredentialStatus = vi.fn().mockResolvedValue({
      openClawTokenSaved: true,
      hermesLoggedIn: false,
    });
    renderPanel(
      createPorts({
        listEngineProfiles: vi.fn().mockResolvedValue([openclawBackend()]),
        updateOpenClawEngineProfile: vi.fn(),
        engineProfileCredentialStatus,
      }),
    );

    await openEditDialog(user, "Gateway box");

    await waitFor(() =>
      expect(engineProfileCredentialStatus).toHaveBeenCalledWith({
        type: "openclaw",
        syncId: "sync-openclaw-1",
        hermesUrl: undefined,
      }),
    );
  });

  it("Given the live status says the token is not saved, When the editor renders, Then it shows the empty-token copy rather than the last-known hasToken", async () => {
    const user = userEvent.setup();
    renderPanel(
      createPorts({
        listEngineProfiles: vi
          .fn()
          .mockResolvedValue([openclawBackend({ hasToken: true })]),
        updateOpenClawEngineProfile: vi.fn(),
        engineProfileCredentialStatus: vi.fn().mockResolvedValue({
          openClawTokenSaved: false,
          hermesLoggedIn: false,
        }),
      }),
    );

    const dialog = await openEditDialog(user, "Gateway box");

    expect(
      await within(dialog).findByPlaceholderText("Optional token"),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByPlaceholderText(/stored securely/i),
    ).toBeNull();
  });

  it("Given a Hermes backend whose synced fields say logged in, When the live status says logged out on this machine, Then it shows the sign-in form, not the stale logged-in pill", async () => {
    const user = userEvent.setup();
    renderPanel(
      createPorts({
        listEngineProfiles: vi.fn().mockResolvedValue([hermesBackend()]),
        listHermesAuthProviders: vi.fn().mockResolvedValue([]),
        loginHermes: vi.fn(),
        logoutHermes: vi.fn(),
        engineProfileCredentialStatus: vi.fn().mockResolvedValue({
          openClawTokenSaved: false,
          hermesLoggedIn: false,
        }),
      }),
    );

    const dialog = await openEditDialog(user, "Gated hermes");

    await waitFor(() =>
      expect(within(dialog).queryByText(/Signed in as stale-user/)).toBeNull(),
    );
    expect(
      within(dialog).getByRole("button", { name: "Sign in" }),
    ).toBeInTheDocument();
  });

  it("Given a saved Hermes engine profile signed in on this machine, When Sign out is clicked, Then the logout names the profile so the identity it shows is cleared too", async () => {
    const user = userEvent.setup();
    const logoutHermes = vi.fn().mockResolvedValue(undefined);
    renderPanel(
      createPorts({
        listEngineProfiles: vi
          .fn()
          .mockResolvedValue([hermesBackend({ hermesUserId: "user-7" })]),
        listHermesAuthProviders: vi.fn().mockResolvedValue([]),
        loginHermes: vi.fn(),
        logoutHermes,
        engineProfileCredentialStatus: vi.fn().mockResolvedValue({
          openClawTokenSaved: false,
          hermesLoggedIn: true,
          hermesProvider: "basic",
          hermesUserId: "user-7",
        }),
      }),
    );

    const dialog = await openEditDialog(user, "Gated hermes");
    await user.click(
      await within(dialog).findByRole("button", { name: "Sign out" }),
    );

    expect(logoutHermes).toHaveBeenCalledWith({
      engineProfileId: 2,
      url: "http://10.0.0.8:9119",
    });
  });
});

describe("shared editor credential gate (browser-shaped host, no local device)", () => {
  it("Given a Hermes engine profile, When the editor opens, Then it says credentials are set up on the device, sends no credential request, and offers no sign-in or test", async () => {
    const user = userEvent.setup();
    const engineProfileCredentialStatus = vi.fn();
    const listHermesAuthProviders = vi.fn();
    renderPanel(
      createPorts({
        hasLocalDevice: undefined,
        listEngineProfiles: vi.fn().mockResolvedValue([hermesBackend()]),
        listHermesAuthProviders,
        loginHermes: vi.fn(),
        logoutHermes: vi.fn(),
        engineProfileCredentialStatus,
      }),
    );

    const dialog = await openEditDialog(user, "Gated hermes");

    expect(
      await within(dialog).findByText(
        "Credentials live on each device, not in the account. Set them up in the Agentre desktop app on that device.",
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", { name: "Sign in" }),
    ).toBeNull();
    expect(
      within(dialog).getByRole("button", { name: "Test Connection" }),
    ).toBeDisabled();
    expect(engineProfileCredentialStatus).not.toHaveBeenCalled();
    expect(listHermesAuthProviders).not.toHaveBeenCalled();
  });

  it("Given an OpenClaw engine profile, When the editor opens, Then the same note shows and no token field is offered", async () => {
    const user = userEvent.setup();
    const engineProfileCredentialStatus = vi.fn();
    renderPanel(
      createPorts({
        hasLocalDevice: undefined,
        listEngineProfiles: vi.fn().mockResolvedValue([openclawBackend()]),
        updateOpenClawEngineProfile: vi.fn(),
        engineProfileCredentialStatus,
      }),
    );

    const dialog = await openEditDialog(user, "Gateway box");

    expect(
      await within(dialog).findByText(
        "Credentials live on each device, not in the account. Set them up in the Agentre desktop app on that device.",
      ),
    ).toBeInTheDocument();
    // 门控命中时整个 token 输入直接不摆出来（与「宿主没有这个能力端口」同一条既有
    // 语义：不可用就别给一个填了也送不出去的框），而不是摆一个禁用态的框。
    expect(within(dialog).queryByLabelText(/token/i)).toBeNull();
    expect(engineProfileCredentialStatus).not.toHaveBeenCalled();
  });
});

describe("shared editor Hermes provider selection vs. the live status answer", () => {
  it("Given the credential status answers after the provider directory, When it says logged out, Then the selected provider survives and Sign in submits it", async () => {
    const user = userEvent.setup();
    const loginHermes = vi
      .fn()
      .mockResolvedValue({ provider: "basic", userId: "user-9" });
    const listHermesAuthProviders = vi
      .fn()
      .mockResolvedValue([
        { name: "basic", displayName: "Basic", supportsPassword: true },
      ]);
    // 状态查询比提供方目录晚落地。「没登录」是一句关于身份的回答，不该顺手把
    // 登录表单里选好的 provider 抹掉——那一格在登出态下是输入，不是状态展示。
    const engineProfileCredentialStatus = vi.fn().mockImplementation(
      () =>
        new Promise((resolve) => {
          setTimeout(
            () => resolve({ openClawTokenSaved: false, hermesLoggedIn: false }),
            0,
          );
        }),
    );
    renderPanel(
      createPorts({
        listEngineProfiles: vi
          .fn()
          .mockResolvedValue([hermesBackend({ hermesUserId: "" })]),
        listHermesAuthProviders,
        loginHermes,
        logoutHermes: vi.fn(),
        engineProfileCredentialStatus,
      }),
    );

    const dialog = await openEditDialog(user, "Gated hermes");
    await waitFor(() => expect(listHermesAuthProviders).toHaveBeenCalled());
    await waitFor(() =>
      expect(engineProfileCredentialStatus).toHaveBeenCalled(),
    );

    await user.type(within(dialog).getByLabelText("Username"), "alice");
    await user.type(within(dialog).getByLabelText("Password"), "pw");
    await user.click(within(dialog).getByRole("button", { name: "Sign in" }));

    await waitFor(() =>
      expect(loginHermes).toHaveBeenCalledWith(
        expect.objectContaining({ provider: "basic", username: "alice" }),
      ),
    );
  });
});

// 凭据失败的文案规范（spec「所有凭据相关错误按界面文案规范解析成中英文可读句子，
// 不直接显示协议原文」）。列表行的测试连接与编辑器里的那颗按钮走同一条判定，
// 因此结构化码在两处都必须先翻成人话再落地。
describe("readable copy for a structured OpenClaw test failure", () => {
  const notPairedResult = {
    ok: false,
    code: "OPENCLAW_NOT_PAIRED",
    message:
      "openclaw gateway RPC NOT_PAIRED: pairing required: device is not approved yet",
    latencyMs: 8,
  };

  it("Given the gateway answers NOT_PAIRED, When the row's test connection finishes, Then the flash reads the pairing sentence and never the gateway's protocol text", async () => {
    const user = userEvent.setup();
    renderPanel(
      createPorts({
        listEngineProfiles: vi.fn().mockResolvedValue([openclawBackend()]),
        updateOpenClawEngineProfile: vi.fn(),
        engineProfileCredentialStatus: vi.fn().mockResolvedValue({
          openClawTokenSaved: true,
          hermesLoggedIn: false,
        }),
        testEngineProfile: vi.fn(),
        testOpenClawEngineProfile: vi.fn().mockResolvedValue(notPairedResult),
      }),
    );

    await user.click(
      await screen.findByLabelText("Test connection for Gateway box"),
    );

    expect(
      await screen.findByText(
        /This Gateway requires device pairing before granting the requested scopes/,
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText(/openclaw gateway RPC/)).toBeNull();
  });
});

// 说明必须与现状一致：引擎配置不属于某台设备，token 只存在录入它的这台桌面端上；
// OpenClaw 只在桌面端运行，不会派发到远端 agentred。
describe("the OpenClaw local-only note", () => {
  it("Given an OpenClaw engine profile on a desktop host, When the editor opens, Then the note says where the token lives and the token field plus test stay usable", async () => {
    const user = userEvent.setup();
    renderPanel(
      createPorts({
        listEngineProfiles: vi.fn().mockResolvedValue([openclawBackend()]),
        updateOpenClawEngineProfile: vi.fn(),
        engineProfileCredentialStatus: vi.fn().mockResolvedValue({
          openClawTokenSaved: false,
          hermesLoggedIn: false,
        }),
        testOpenClawEngineProfile: vi.fn(),
      }),
    );

    const dialog = await openEditDialog(user, "Gateway box");

    expect(
      within(dialog).queryByText(
        /until secure secret enrollment is implemented/,
      ),
    ).toBeNull();
    expect(
      await within(dialog).findByText(
        "The token is stored only on the desktop where you enter it, never on the account server. OpenClaw runs only on a desktop and is never dispatched to a remote agentred.",
      ),
    ).toBeInTheDocument();
    expect(
      await within(dialog).findByPlaceholderText("Optional token"),
    ).toBeEnabled();
    expect(
      within(dialog).getByRole("button", { name: "Test Connection" }),
    ).toBeEnabled();
  });

  it("Given the zh-CN bundle, When the note is read, Then it states the same current truth", () => {
    const zh = agentreUiResources["zh-CN"] as Record<string, unknown>;
    const note = (
      (
        (zh.engineProfiles as Record<string, unknown>).openclaw as Record<
          string,
          unknown
        >
      ).remoteUnavailable as string
    ).trim();
    expect(note).toBe(
      "Token 只保存在录入它的这台桌面端上，不经过账号服务器。OpenClaw 只在桌面端运行，不会派发到远端 agentred。",
    );
  });
});

// 本地代理说明只说密钥去了哪：CLI 进程拿不到供应商密钥，网关转发时才换成真实密钥；
// 未关联供应商时 CLI 走自身登录，没有供应商密钥可提。
describe("the local proxy note's key statement", () => {
  const cases = [
    {
      language: "en",
      running: ["token issued by the app", "not the provider key"],
      unlinked: ["no provider key"],
      wrong: [
        /Secrets stay inside the app/i,
        /secrets do not pass through the app/i,
      ],
    },
    {
      language: "zh-CN",
      running: ["App 颁发的 token", "拿不到供应商密钥"],
      unlinked: ["没有供应商密钥"],
      wrong: [/密钥不出 App/, /密钥不经 App/],
    },
  ] as const;

  it.each(cases)(
    "Given $language and a linked provider, When the editor opens, Then the proxy note says the CLI only gets a token",
    async ({ language, running, wrong }) => {
      const user = userEvent.setup();
      renderPanel(
        createPorts({
          listEngineProfiles: vi
            .fn()
            .mockResolvedValue([claudeBackend({ llmProviderKey: "p-1" })]),
          gatewayStatus: vi.fn().mockResolvedValue({
            status: "running",
            listenURL: "http://127.0.0.1:52401",
          }),
        }),
        language,
      );

      const dialog = await openEditDialog(user, "Claude local", language);
      const note = await within(dialog).findByText(/127\.0\.0\.1:52401/);
      for (const fact of running) expect(note).toHaveTextContent(fact);
      for (const claim of wrong) expect(note).not.toHaveTextContent(claim);
    },
  );

  it.each(cases)(
    "Given $language and no provider, When the editor opens, Then the proxy note says no provider key is involved",
    async ({ language, unlinked, wrong }) => {
      const user = userEvent.setup();
      renderPanel(
        createPorts({
          listEngineProfiles: vi.fn().mockResolvedValue([claudeBackend()]),
        }),
        language,
      );

      const dialog = await openEditDialog(user, "Claude local", language);
      const note = await within(dialog).findByText(
        language === "zh-CN" ? /未关联供应商/ : /No provider is linked/,
      );
      for (const fact of unlinked) expect(note).toHaveTextContent(fact);
      for (const claim of wrong) expect(note).not.toHaveTextContent(claim);
    },
  );
});
