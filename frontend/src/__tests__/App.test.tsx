import {
  act,
  createEvent,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import App from "../App";
import { AppRoot } from "../app-root";
import * as appRouting from "@/lib/app-routing";
import { useChatAgentsStore, type AgentSlim } from "@/stores/chat-agents-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useSessionLocateStore } from "@/stores/session-locate-store";
import { useSettingsDialogStore } from "@/stores/settings-dialog-store";
import { useToolWindowLayout } from "@/stores/tool-window-layout-store";

// 这些视图在 App 里按需加载。测试里第一次加载要现场转换一整片模块,机器忙时会超过
// findBy 默认等的 1 秒。在这里静态导入,让转换发生在收集阶段,用例里只剩一次已缓存的
// import()。按需加载本身由 app-lazy-load.test.tsx 测。
import "@/components/agentre/command-palette/command-palette";
import "@/components/agentre/automations-page";
import "@/components/agentre/issues-page";
import "@/components/agentre/memory-page";
import "@/components/agentre/org-chart-page";
import "@/components/agentre/plugins-page";
import "@/components/agentre/settings/page";

// App 渲染 <TurnCompleteNotifier/>，它在 mount 时通过 wailsjs runtime 订阅
// "notification:click"。这些 App 用例不关心该订阅、也不一定设置 window.runtime，
// 故把 Events* 桩成安全 no-op；Window*/Environment 仍走真实实现委托到 window.runtime。
vi.mock("../../wailsjs/runtime/runtime", async () => {
  const actual = await vi.importActual<
    typeof import("../../wailsjs/runtime/runtime")
  >("../../wailsjs/runtime/runtime");
  return {
    ...actual,
    EventsOn: vi.fn(() => () => {}),
    EventsOff: vi.fn(),
  };
});

// 生成的 llm_provider_svc 命名空间在 vitest 的 SSR 变换下只保留了部分
// DTO 类，而其它 domain 命名空间正常。App 层的 LLM Provider 集成场景会
// 构造这些 DTO（例如连接测试请求），因此这里只替换 llm_provider_svc，
// 保持其余命名空间（chat_svc / agent_svc / ...）不变。
vi.mock("../../wailsjs/go/models", async () => {
  const actual = await vi.importActual<
    typeof import("../../wailsjs/go/models")
  >("../../wailsjs/go/models");
  class ModelClass {
    static createFrom(source: Record<string, unknown> = {}) {
      return new ModelClass(source);
    }
    constructor(init?: Record<string, unknown>) {
      if (init) Object.assign(this, init);
    }
  }
  // 任意 llm_provider_svc 类都落到 ModelClass，避免枚举遗漏新 DTO。
  const svc = new Proxy(
    {},
    {
      get: () => ModelClass,
      has: () => true,
    },
  );
  return { ...actual, llm_provider_svc: svc };
});

const themeStorageKey = "agentre.theme";
const windowSizeStorageKey = "agentre.windowSize";
const lastPathStorageKey = "agentre.lastPath";
const themeLabelByValue: Record<"system" | "light" | "dark", string> = {
  dark: "Dark",
  light: "Light",
  system: "System",
};
let restoreMatchMedia: (() => void) | undefined;

async function selectThemeOption(
  user: ReturnType<typeof userEvent.setup>,
  trigger: HTMLElement,
  value: "system" | "light" | "dark",
) {
  await user.click(trigger);
  const option = await screen.findByRole("option", {
    name: themeLabelByValue[value],
  });
  await user.click(option);
}

type MockWailsRuntimeOptions = {
  fullscreen?: boolean;
  platform?: string;
  size?: { h: number; w: number };
};

function fireSelectAllKey(
  target: Document | HTMLElement,
  modifier: "ctrl" | "meta" = "meta",
) {
  const event = createEvent.keyDown(target, {
    bubbles: true,
    cancelable: true,
    code: "KeyA",
    ctrlKey: modifier === "ctrl",
    key: "a",
    metaKey: modifier === "meta",
  });

  Object.defineProperty(event, "ctrlKey", {
    configurable: true,
    value: modifier === "ctrl",
  });
  Object.defineProperty(event, "metaKey", {
    configurable: true,
    value: modifier === "meta",
  });

  fireEvent(target, event);

  return event;
}

function mockSystemColorScheme(initialDark = false) {
  const originalMatchMedia = window.matchMedia;
  const listeners = new Set<EventListenerOrEventListenerObject>();
  const mediaQueryList = {
    matches: initialDark,
    media: "(prefers-color-scheme: dark)",
    onchange: null,
    addEventListener: vi.fn(
      (_event: string, listener: EventListenerOrEventListenerObject) => {
        listeners.add(listener);
      },
    ),
    removeEventListener: vi.fn(
      (_event: string, listener: EventListenerOrEventListenerObject) => {
        listeners.delete(listener);
      },
    ),
    addListener: vi.fn((listener: EventListenerOrEventListenerObject) => {
      listeners.add(listener);
    }),
    removeListener: vi.fn((listener: EventListenerOrEventListenerObject) => {
      listeners.delete(listener);
    }),
    dispatchEvent: vi.fn(() => true),
  } as unknown as MediaQueryList;

  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    value: vi.fn(() => mediaQueryList),
  });

  restoreMatchMedia = () => {
    if (originalMatchMedia) {
      Object.defineProperty(window, "matchMedia", {
        configurable: true,
        value: originalMatchMedia,
      });
    } else {
      Reflect.deleteProperty(window, "matchMedia");
    }
  };

  return {
    setDark(dark: boolean) {
      Object.defineProperty(mediaQueryList, "matches", {
        configurable: true,
        value: dark,
      });
      const event = {
        matches: dark,
        media: mediaQueryList.media,
      } as MediaQueryListEvent;

      listeners.forEach((listener) => {
        if (typeof listener === "function") {
          listener(event);
        } else {
          listener.handleEvent(event);
        }
      });
    },
  };
}

function mockDesktopViewport() {
  const originalMatchMedia = window.matchMedia;
  const listenersByQuery = new Map<
    string,
    Set<EventListenerOrEventListenerObject>
  >();

  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    value: vi.fn((query: string) => {
      const listeners = new Set<EventListenerOrEventListenerObject>();
      listenersByQuery.set(query, listeners);

      return {
        matches: query.includes("min-width: 1024px"),
        media: query,
        onchange: null,
        addEventListener: vi.fn(
          (_event: string, listener: EventListenerOrEventListenerObject) => {
            listeners.add(listener);
          },
        ),
        removeEventListener: vi.fn(
          (_event: string, listener: EventListenerOrEventListenerObject) => {
            listeners.delete(listener);
          },
        ),
        addListener: vi.fn((listener: EventListenerOrEventListenerObject) => {
          listeners.add(listener);
        }),
        removeListener: vi.fn(
          (listener: EventListenerOrEventListenerObject) => {
            listeners.delete(listener);
          },
        ),
        dispatchEvent: vi.fn(() => true),
      } as unknown as MediaQueryList;
    }),
  });

  restoreMatchMedia = () => {
    listenersByQuery.clear();

    if (originalMatchMedia) {
      Object.defineProperty(window, "matchMedia", {
        configurable: true,
        value: originalMatchMedia,
      });
    } else {
      Reflect.deleteProperty(window, "matchMedia");
    }
  };
}

function mockLlmProviders() {
  const existing =
    (window as unknown as { go?: { app?: { App?: Record<string, unknown> } } })
      .go?.app?.App ?? {};
  Object.defineProperty(window, "go", {
    configurable: true,
    value: {
      app: {
        App: {
          ...existing,
          ListLLMProviders: vi.fn(() =>
            Promise.resolve({
              items: [
                {
                  baseUrl: "",
                  createtime: 0,
                  defaultModelKey: "mk-sonnet",
                  enabled: true,
                  hasApiKey: true,
                  id: 1,
                  maskedApiKey: "sk-ant-•••••••••••••• xJ12",
                  modelCount: 1,
                  name: "Production",
                  providerKey: "pk-production",
                  type: "anthropic",
                  updatetime: 0,
                },
                {
                  baseUrl: "http://localhost:11434/v1",
                  createtime: 0,
                  defaultModelKey: "",
                  enabled: false,
                  hasApiKey: false,
                  id: 2,
                  maskedApiKey: "",
                  modelCount: 0,
                  name: "Ollama 本机",
                  providerKey: "pk-ollama",
                  type: "openai-chat",
                  updatetime: 0,
                },
              ],
            }),
          ),
          ListLLMModels: vi.fn(() =>
            Promise.resolve({
              items: [
                {
                  contextWindow: 200000,
                  createtime: 0,
                  enabled: true,
                  id: 11,
                  isDefault: true,
                  maxOutput: 64000,
                  modelId: "claude-sonnet-4-6",
                  modelKey: "mk-sonnet",
                  name: "Sonnet",
                  providerId: 1,
                  providerKey: "pk-production",
                  updatetime: 0,
                },
              ],
            }),
          ),
          CreateLLMProvider: vi.fn(() =>
            Promise.resolve({
              item: {
                baseUrl: "https://api.example.com",
                createtime: 0,
                defaultModelKey: "mk-sonnet",
                enabled: false,
                hasApiKey: true,
                id: 99,
                maskedApiKey: "sk-ant-•••••••••••••• xJ12",
                name: "Draft Anthropic",
                providerKey: "pk-99",
                type: "anthropic",
                updatetime: 0,
              },
            }),
          ),
          TestLLMProvider: vi.fn(() =>
            Promise.resolve({
              message: "模型调用成功",
              modelCount: 0,
              ok: true,
            }),
          ),
        },
      },
    },
  });
}

function mockOrgData() {
  const existing =
    (window as unknown as { go?: { app?: { App?: Record<string, unknown> } } })
      .go?.app?.App ?? {};
  Object.defineProperty(window, "go", {
    configurable: true,
    value: {
      app: {
        App: {
          ...existing,
          LoadOrg: vi.fn(() =>
            Promise.resolve({
              departments: [
                {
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
                },
              ],
              agents: [
                {
                  id: 1,
                  name: "CEO 助手",
                  description: "默认入口",
                  avatarColor: "agent-1",
                  avatarDataUrl: "",
                  systemBadge: "DEFAULT",
                  departmentId: 0,
                  departmentName: "",
                  engineProfileId: 0,
                  sortOrder: 0,
                  prompt: [],
                  skills: [],
                  createtime: 0,
                  updatetime: 0,
                },
                {
                  id: 2,
                  name: "Eva",
                  description: "工程总监",
                  avatarColor: "agent-2",
                  avatarDataUrl: "",
                  systemBadge: "",
                  departmentId: 1,
                  departmentName: "工程部",
                  engineProfileId: 0,
                  sortOrder: 1,
                  prompt: [],
                  skills: [],
                  createtime: 0,
                  updatetime: 0,
                },
              ],
            }),
          ),
        },
      },
    },
  });
}

// 设置 › 引擎 › 引擎配置页读的是 ListEngineProfiles（不再是 ListEngineProfiles）。
function mockEngineProfiles() {
  const existing =
    (window as unknown as { go?: { app?: { App?: Record<string, unknown> } } })
      .go?.app?.App ?? {};
  Object.defineProperty(window, "go", {
    configurable: true,
    value: {
      app: {
        App: {
          ...existing,
          ListEngineProfiles: vi.fn(() =>
            Promise.resolve({
              items: [
                {
                  id: 1,
                  syncId: "ep-default",
                  type: "builtin",
                  name: "默认助手",
                  llmProviderKey: "pk-anthropic",
                  llmProviderName: "Anthropic",
                  llmProviderType: "anthropic",
                  llmProviderModel: "sonnet-4-6",
                  llmProviderActive: true,
                  llmModelKey: "",
                  isAccountDefault: true,
                  agentCount: 0,
                  createtime: 0,
                  updatetime: 0,
                },
                {
                  id: 2,
                  syncId: "ep-bedrock",
                  type: "builtin",
                  name: "AWS Bedrock",
                  llmProviderKey: "pk-bedrock",
                  llmProviderName: "AWS Bedrock",
                  llmProviderType: "anthropic",
                  llmProviderModel: "sonnet-4-6",
                  llmProviderActive: true,
                  llmModelKey: "",
                  isAccountDefault: false,
                  agentCount: 0,
                  createtime: 0,
                  updatetime: 0,
                },
              ],
            }),
          ),
        },
      },
    },
  });
}

function mockAutomations() {
  const existing =
    (window as unknown as { go?: { app?: { App?: Record<string, unknown> } } })
      .go?.app?.App ?? {};
  const autoA = {
    id: 2,
    syncId: "01AUTO2",
    name: "Jira urgent",
    enabled: true,
    executionDevice: null,
    schedule: {
      enabled: true,
      cron: "*/5 * * * *",
      timezone: "Asia/Shanghai",
    },
    webhookEnabled: false,
    source: {
      enabled: true,
      interpreter: "bash",
      interpreterPath: "",
      script: "echo '{\"items\":[]}'",
      env: [{ key: "JIRA_TOKEN", value: "********", secret: true }],
    },
    action: {
      projectId: 0,
      agentId: 1,
      engineProfileId: 0,
      deviceFingerprint: "",
      llmProviderKey: "",
      llmModelKey: "",
      permissionMode: "",
      prompt: "Check alerts",
    },
    nextRunAt: 0,
    lastCheckedAt: Date.now() - 60_000,
    lastRun: { status: "completed", at: Date.now() - 120_000 },
  };
  const autoB = {
    ...autoA,
    id: 3,
    syncId: "01AUTO3",
    name: "RSS advisories",
    enabled: false,
    lastRun: null,
  };
  const run = {
    id: 100,
    status: "completed",
    trigger: "schedule",
    firedAt: Date.now() - 60_000,
    startedAt: Date.now() - 59_000,
    finishedAt: Date.now() - 55_000,
    durationMs: 4000,
    items: [{ title: "payment callback timeout", dedupeKey: "OPS-4821" }],
    itemCount: 1,
    prompt: "Check alerts",
    reason: "",
    session: null,
  };
  const app = {
    ...existing,
    ListAutomations: vi.fn(() => Promise.resolve([autoA, autoB])),
    CreateAutomation: vi.fn((req) =>
      Promise.resolve({ ...autoA, id: 9, ...req }),
    ),
    UpdateAutomation: vi.fn((req) => Promise.resolve({ ...autoA, ...req })),
    DeleteAutomation: vi.fn(() => Promise.resolve()),
    SetAutomationEnabled: vi.fn((id, enabled) =>
      Promise.resolve({ ...autoA, id, enabled }),
    ),
    RunAutomationNow: vi.fn(() =>
      Promise.resolve({
        outcome: "started",
        runId: 101,
        status: "running",
        reason: "",
      }),
    ),
    ListAutomationRuns: vi.fn(() => Promise.resolve([run])),
    ListAutomationExecDevices: vi.fn(() => Promise.resolve(null)),
    ProbeInterpreters: vi.fn(() =>
      Promise.resolve([
        { key: "bash", path: "/bin/bash", installed: true },
        { key: "node", path: "/usr/bin/node", installed: true },
        { key: "python", path: "/usr/bin/python3", installed: true },
        { key: "pwsh", path: "", installed: false },
      ]),
    ),
  };
  Object.defineProperty(window, "go", {
    configurable: true,
    value: { app: { App: app } },
  });
  return app;
}

// runtimeEventStubs supplies no-op EventsOn/EventsOff so always-mounted
// subscribers (e.g. QuitConfirmDialog's "app:quit-blocked" listener) don't blow
// up on window.runtime.EventsOnMultiple when <App/> renders without a full runtime.
function runtimeEventStubs() {
  return {
    EventsOn: vi.fn(() => vi.fn()),
    EventsOnMultiple: vi.fn(() => vi.fn()),
    EventsOff: vi.fn(),
    EventsEmit: vi.fn(),
    OnFileDrop: vi.fn(),
    OnFileDropOff: vi.fn(),
  };
}

function mockWailsRuntime({
  fullscreen = false,
  platform = "darwin",
  size = { h: 768, w: 1024 },
}: MockWailsRuntimeOptions = {}) {
  const runtime = {
    ...runtimeEventStubs(),
    Environment: vi.fn(() =>
      Promise.resolve({
        arch: "arm64",
        buildType: "dev",
        platform,
      }),
    ),
    WindowGetSize: vi.fn(() => Promise.resolve(size)),
    WindowCenter: vi.fn(),
    WindowIsFullscreen: vi.fn(() => Promise.resolve(fullscreen)),
    WindowSetSize: vi.fn(),
    WindowShow: vi.fn(),
  };

  Object.defineProperty(window, "runtime", {
    configurable: true,
    value: runtime,
  });

  return runtime;
}

beforeEach(async () => {
  // 设置对话框记住「本次运行」最后打开的子页：模块级状态，用例之间要清回初始。
  useSettingsDialogStore.setState({ open: false, page: "appearance" });
  // 工具窗布局（含会话列表收起）也是模块级状态：在对话页再点「对话」会收起会话列表，
  // 不清回初始就会带进后面的用例。
  useToolWindowLayout.setState(useToolWindowLayout.getInitialState(), true);
  const info = vi.mocked((await import("../../wailsjs/go/app/App")).Info);
  info.mockReset();
  info.mockResolvedValue({
    name: "agentre",
    version: "dev",
    commit: "dev",
    env: "test",
    runtimeMode: "interactive",
    channel: "stable",
  });
  // Baseline full runtime so <App/> startup (Environment/Window*) and the
  // always-mounted QuitConfirmDialog's "app:quit-blocked" subscription both
  // work; individual tests still override via mockWailsRuntime as needed.
  mockWailsRuntime();
});

afterEach(() => {
  restoreMatchMedia?.();
  restoreMatchMedia = undefined;
  Reflect.deleteProperty(window, "go");
  Reflect.deleteProperty(window, "runtime");
  vi.useRealTimers();
});

describe("App", () => {
  it("Given a Dev build, When the app boots, Then the status bar offers no update pill and focus triggers no check", async () => {
    const info = vi.mocked((await import("../../wailsjs/go/app/App")).Info);
    info.mockResolvedValue({
      name: "agentre",
      version: "0.9.1",
      commit: "dev",
      env: "test",
      runtimeMode: "interactive",
      channel: "dev",
    });
    const maybeCheck = vi.fn(() => Promise.resolve(null));
    Object.defineProperty(window, "go", {
      configurable: true,
      value: {
        app: {
          App: {
            ...(window.go?.app?.App ?? {}),
            MaybeCheckForUpdate: maybeCheck,
          },
        },
      },
    });

    render(<App />);

    expect(await screen.findByText("0.9.1")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /open update panel/i }),
    ).toBeNull();
    fireEvent(window, new Event("focus"));
    await act(async () => {});
    expect(maybeCheck).not.toHaveBeenCalled();
  });

  it("Given a Beta build, When the app boots, Then the update pill is offered", async () => {
    const info = vi.mocked((await import("../../wailsjs/go/app/App")).Info);
    info.mockResolvedValue({
      name: "agentre",
      version: "0.9.1",
      commit: "dev",
      env: "test",
      runtimeMode: "interactive",
      channel: "beta",
    });

    render(<App />);

    expect(
      await screen.findByRole("button", { name: /open update panel/i }),
    ).toBeInTheDocument();
  });

  it("boots into the chat page and surfaces settings from the rail", async () => {
    const user = userEvent.setup();

    render(<App />);

    expect(screen.getByText("Agentre")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Chat" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(
      screen.getByRole("button", { name: "Settings" }),
    ).not.toHaveAttribute("aria-current");

    await user.click(screen.getByRole("button", { name: "Settings" }));

    const dialog = await screen.findByRole("dialog", { name: "Settings" });
    // 齿轮在对话框打开期间显示为当前项（底下的图标栏被模态遮住，按 testid 取）。
    expect(screen.getByTestId("nav-settings")).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(
      within(dialog).getByRole("heading", { name: "Appearance" }),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("button", { name: "Appearance" }),
    ).toHaveAttribute("aria-current", "page");
    expect(
      within(dialog).getByRole("combobox", { name: "Theme Mode" }),
    ).toBeInTheDocument();
  });

  it("Given the chat page, When the title bar renders, Then the three layout toggles sit in it, and on another page they are absent", async () => {
    const user = userEvent.setup();

    render(<App />);

    const banner = screen.getByRole("banner");
    expect(
      within(banner).getByTestId("layout-toggle-sessionList"),
    ).toBeInTheDocument();
    expect(
      within(banner).getByTestId("layout-toggle-bottom"),
    ).toBeInTheDocument();
    expect(
      within(banner).getByTestId("layout-toggle-right"),
    ).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Board" }));

    await waitFor(() => {
      expect(
        screen.queryByTestId("layout-toggle-right"),
      ).not.toBeInTheDocument();
    });
  });

  it("restores the last opened page from localStorage on startup", async () => {
    localStorage.setItem(lastPathStorageKey, "/issues");

    render(<App />);

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Board" })).toHaveAttribute(
        "aria-current",
        "page",
      );
    });
    expect(screen.getByRole("button", { name: "Chat" })).not.toHaveAttribute(
      "aria-current",
    );
  });

  it("falls back to the chat page when the stored last path is unknown", async () => {
    localStorage.setItem(lastPathStorageKey, "/does-not-exist");

    render(<App />);

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Chat" })).toHaveAttribute(
        "aria-current",
        "page",
      );
    });
  });

  it("persists the current page to localStorage when navigating", async () => {
    const user = userEvent.setup();

    render(<App />);

    await user.click(screen.getByRole("button", { name: "Board" }));

    await waitFor(() => {
      expect(localStorage.getItem(lastPathStorageKey)).toBe("/issues");
    });

    await user.click(screen.getByRole("button", { name: "Chat" }));

    await waitFor(() => {
      expect(localStorage.getItem(lastPathStorageKey)).toBe("/chat");
    });
  });

  it("Given the page underneath is Board, When settings opens, Then lastPath keeps Board instead of recording /settings", async () => {
    const user = userEvent.setup();

    render(<App />);

    await user.click(screen.getByRole("button", { name: "Board" }));
    await waitFor(() => {
      expect(localStorage.getItem(lastPathStorageKey)).toBe("/issues");
    });

    await user.click(screen.getByRole("button", { name: "Settings" }));
    await screen.findByRole("dialog", { name: "Settings" });

    expect(localStorage.getItem(lastPathStorageKey)).toBe("/issues");
  });

  it("Given lastPath holds a path that is not a page, When the app starts, Then it lands on chat with settings closed", async () => {
    // 规格「路由与恢复」：设置是弹窗不是页面，/settings 按未知路径落到默认页。
    localStorage.setItem(lastPathStorageKey, "/settings");

    render(<App />);

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Chat" })).toHaveAttribute(
        "aria-current",
        "page",
      );
    });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getAllByRole("main")).toHaveLength(1);
  });

  it("keeps the theme toggle directly above settings in the left rail", () => {
    render(<App />);

    const navRail = screen.getByRole("complementary", {
      name: "Primary navigation",
    });
    const settingsButton = within(navRail).getByRole("button", {
      name: "Settings",
    });
    const themeToggle = within(navRail).getByRole("button", {
      name: /Toggle theme/,
    });

    expect(navRail).toHaveClass("w-14", "px-2");
    // 外框：图标栏与标题栏、状态栏同一块 chrome 表面，之间不画线；工作区在其上是内容页。
    expect(navRail).toHaveClass("bg-chrome");
    expect(navRail.className).not.toMatch(/(^|\s)border(-r)?(\s|$)/);
    expect(navRail.className).not.toContain("bg-rail");
    expect(navRail.parentElement?.parentElement).toHaveClass("bg-chrome");
    expect(settingsButton).toHaveClass("size-10");
    expect(themeToggle).toHaveClass("size-10");
    expect(themeToggle).toHaveClass("mt-auto");
    expect(settingsButton).not.toHaveClass("mt-auto");
    expect(Array.from(navRail.children).at(-2)).toBe(themeToggle);
    expect(Array.from(navRail.children).at(-1)).toBe(settingsButton);
  });

  it("places organization after issues in the left rail workflow group", () => {
    render(<App />);

    const navRail = screen.getByRole("complementary", {
      name: "Primary navigation",
    });
    const labels = within(navRail)
      .getAllByRole("button")
      .map((button) => button.getAttribute("aria-label"));

    expect(labels.slice(0, 7)).toEqual([
      "Chat",
      "Board",
      "Reviews",
      "Organization",
      "Automations",
      "Memory",
      "Plugins",
    ]);
  });

  it("restores the saved Wails window size before showing the hidden startup window", async () => {
    const runtime = mockWailsRuntime();

    localStorage.setItem(
      windowSizeStorageKey,
      JSON.stringify({ height: 720, width: 1120 }),
    );

    render(<AppRoot />);

    await waitFor(() => {
      expect(runtime.WindowSetSize).toHaveBeenCalledWith(1120, 720);
      expect(runtime.WindowCenter).toHaveBeenCalled();
      expect(runtime.WindowShow).toHaveBeenCalled();
    });

    expect(runtime.WindowSetSize.mock.invocationCallOrder[0]).toBeLessThan(
      runtime.WindowCenter.mock.invocationCallOrder[0],
    );
    expect(runtime.WindowCenter.mock.invocationCallOrder[0]).toBeLessThan(
      runtime.WindowShow.mock.invocationCallOrder[0],
    );
  });

  it.each(["headless", "unknown"])(
    "disables every native window API when runtime mode is %s",
    async (runtimeMode) => {
      const runtime = mockWailsRuntime();
      const info = vi.mocked((await import("../../wailsjs/go/app/App")).Info);
      info.mockResolvedValueOnce({
        name: "agentre",
        version: "dev",
        commit: "dev",
        env: "test",
        runtimeMode,
        channel: "stable",
      });

      localStorage.setItem(
        windowSizeStorageKey,
        JSON.stringify({ height: 720, width: 1120 }),
      );
      render(<AppRoot />);
      fireEvent(window, new Event("resize"));
      fireEvent(window, new Event("beforeunload"));
      fireEvent(window, new Event("pagehide"));

      await waitFor(() => {
        expect(info).toHaveBeenCalled();
      });
      expect(runtime.WindowSetSize).not.toHaveBeenCalled();
      expect(runtime.WindowCenter).not.toHaveBeenCalled();
      expect(runtime.WindowShow).not.toHaveBeenCalled();
      expect(runtime.WindowIsFullscreen).not.toHaveBeenCalled();
      expect(runtime.WindowGetSize).not.toHaveBeenCalled();
    },
  );

  it("stores the normal Wails window size after resize", async () => {
    const runtime = mockWailsRuntime({ size: { h: 760, w: 1180 } });

    render(<AppRoot />);

    await waitFor(() => {
      expect(runtime.WindowShow).toHaveBeenCalled();
    });
    fireEvent(window, new Event("resize"));

    await waitFor(() => {
      expect(runtime.WindowGetSize).toHaveBeenCalled();
      expect(localStorage.getItem(windowSizeStorageKey)).toBe(
        JSON.stringify({ height: 760, width: 1180 }),
      );
    });
  });

  it("stores the current Wails window size after maximized resize", async () => {
    const runtime = mockWailsRuntime({
      size: { h: 900, w: 1600 },
    });

    localStorage.setItem(
      windowSizeStorageKey,
      JSON.stringify({ height: 760, width: 1180 }),
    );

    render(<AppRoot />);

    await waitFor(() => {
      expect(runtime.WindowShow).toHaveBeenCalled();
    });
    fireEvent(window, new Event("resize"));

    await waitFor(() => {
      expect(runtime.WindowGetSize).toHaveBeenCalled();
      expect(localStorage.getItem(windowSizeStorageKey)).toBe(
        JSON.stringify({ height: 900, width: 1600 }),
      );
    });
  });

  it("does not overwrite the saved window size while fullscreen", async () => {
    const runtime = mockWailsRuntime({
      fullscreen: true,
      size: { h: 900, w: 1600 },
    });

    localStorage.setItem(
      windowSizeStorageKey,
      JSON.stringify({ height: 760, width: 1180 }),
    );

    render(<AppRoot />);

    await waitFor(() => {
      expect(runtime.WindowShow).toHaveBeenCalled();
    });
    fireEvent(window, new Event("resize"));

    await waitFor(() => {
      expect(runtime.WindowIsFullscreen).toHaveBeenCalled();
      expect(runtime.WindowGetSize).not.toHaveBeenCalled();
      expect(localStorage.getItem(windowSizeStorageKey)).toBe(
        JSON.stringify({ height: 760, width: 1180 }),
      );
    });
  });

  it("uses Command for global select-all on darwin while preserving editable fields", async () => {
    const user = userEvent.setup();
    const runtime = mockWailsRuntime({ platform: "darwin" });

    render(<App />);

    await waitFor(() => {
      expect(runtime.Environment).toHaveBeenCalled();
      expect(screen.getByText("⌘P")).toBeInTheDocument();
    });

    const appChrome = screen.getByText("Agentre").closest("header");

    if (!(appChrome instanceof HTMLElement)) {
      throw new Error("Expected Agentre to render inside the app chrome");
    }

    const ctrlEvent = fireSelectAllKey(appChrome, "ctrl");
    const metaEvent = fireSelectAllKey(appChrome, "meta");

    expect(ctrlEvent.defaultPrevented).toBe(false);
    expect(metaEvent.defaultPrevented).toBe(true);

    await user.click(screen.getByRole("button", { name: "Chat" }));

    const textareaEvent = fireSelectAllKey(
      screen.getByPlaceholderText("Search sessions, projects, agents"),
      "meta",
    );

    expect(textareaEvent.defaultPrevented).toBe(false);
  });

  it("uses Ctrl for global select-all on windows", async () => {
    const runtime = mockWailsRuntime({ platform: "windows" });

    render(<App />);

    await waitFor(() => {
      expect(runtime.Environment).toHaveBeenCalled();
    });

    const appChrome = screen.getByText("Agentre").closest("header");

    if (!(appChrome instanceof HTMLElement)) {
      throw new Error("Expected Agentre to render inside the app chrome");
    }

    const metaEvent = fireSelectAllKey(appChrome, "meta");
    const ctrlEvent = fireSelectAllKey(appChrome, "ctrl");

    expect(metaEvent.defaultPrevented).toBe(false);
    expect(ctrlEvent.defaultPrevented).toBe(true);
  });

  // 规格 S6：图标栏 tooltip 显示页面快捷键，从 bindings 读、按平台格式化。
  it.each([
    ["darwin", /⌘B/],
    ["windows", /Ctrl\+B/],
  ])(
    "Given the app on %s, When the rail renders, Then the Board tooltip shows its bound shortcut",
    async (platform, chord) => {
      const runtime = mockWailsRuntime({ platform });

      render(<App />);

      await waitFor(() => expect(runtime.Environment).toHaveBeenCalled());
      await waitFor(() =>
        expect(
          screen.getByRole("button", { name: "Board" }),
        ).toHaveAccessibleDescription(chord),
      );
    },
  );

  it("switches between implemented pages from the left rail", async () => {
    const user = userEvent.setup();

    render(<App />);

    await user.click(screen.getByRole("button", { name: "Chat" }));

    expect(screen.getByRole("button", { name: "Chat" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(
      screen.getByRole("button", { name: "Settings" }),
    ).not.toHaveAttribute("aria-current");
    expect(
      screen.getByRole("complementary", { name: "Session index" }),
    ).toHaveStyle({ width: "320px" });
    expect(
      screen.getByPlaceholderText("Search sessions, projects, agents"),
    ).toBeInTheDocument();
    // 空聊天态: 测试环境没有可对话 Agent (ListChatAgents 未 mock, agents=[]),
    // 因此显示 spec §7 组 1B 的带状态引导清单而非旧占位。
    expect(
      screen.getByText("2 steps to your first conversation"),
    ).toBeInTheDocument();
    // TabStrip + ChatPanelHost right pane is visible on /chat
    expect(
      document.querySelector('[data-page-has-chat="true"]'),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("heading", { name: "Engine Profiles" }),
    ).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Settings" }));

    const dialog = await screen.findByRole("dialog", { name: "Settings" });
    expect(screen.getByTestId("nav-settings")).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(screen.getByTestId("nav-chat")).not.toHaveAttribute("aria-current");
    expect(
      within(dialog).getByRole("heading", { name: "Appearance" }),
    ).toBeInTheDocument();
    // 对话页没有被藏起来：设置浮在它上面。
    expect(
      document.querySelector('[data-page-has-chat="true"]'),
    ).toBeInTheDocument();
  });

  it("opens the implemented Board workspace from the left rail", async () => {
    const user = userEvent.setup();

    render(<App />);

    await user.click(screen.getByRole("button", { name: "Board" }));

    const main = screen.getByRole("main");

    expect(screen.getByRole("button", { name: "Board" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    // Real data layer: the default IssueList mock returns no issues, so the
    // workspace renders its empty state rather than the old static placeholder.
    expect(await within(main).findByText("No tasks yet")).toBeInTheDocument();
    expect(
      within(main).getByText("0 tasks · 0 in progress"),
    ).toBeInTheDocument();
    expect(
      within(main).getAllByRole("button", { name: "New task" }).length,
    ).toBeGreaterThan(0);
    expect(
      within(main).queryByText("Under construction"),
    ).not.toBeInTheDocument();
  });

  it("opens the Automations workspace from the left rail and redirects remembered /hooks", async () => {
    const user = userEvent.setup();
    mockAutomations();

    render(<App />);

    await user.click(screen.getByRole("button", { name: "Automations" }));

    expect(screen.getByRole("button", { name: "Automations" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect((await screen.findAllByText("Jira urgent")).length).toBeGreaterThan(
      0,
    );
    expect(screen.getByText("RSS advisories")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Settings" })).toBeInTheDocument();
    expect(localStorage.getItem(lastPathStorageKey)).toBe("/automations");
  });

  it("redirects a remembered /hooks lastPath to /automations on startup", async () => {
    mockAutomations();
    localStorage.setItem(lastPathStorageKey, "/hooks");

    render(<App />);

    expect((await screen.findAllByText("Jira urgent")).length).toBeGreaterThan(
      0,
    );
    expect(screen.getByRole("button", { name: "Automations" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(localStorage.getItem(lastPathStorageKey)).toBe("/automations");
  });

  it("redirects direct /hooks route navigation to /automations", async () => {
    mockAutomations();
    const spy = vi
      .spyOn(appRouting, "getInitialPath")
      .mockReturnValueOnce("/hooks");
    try {
      render(<App />);

      expect(
        (await screen.findAllByText("Jira urgent")).length,
      ).toBeGreaterThan(0);
      expect(
        screen.getByRole("button", { name: "Automations" }),
      ).toHaveAttribute("aria-current", "page");
      expect(localStorage.getItem(lastPathStorageKey)).toBe("/automations");
    } finally {
      spy.mockRestore();
    }
  });

  it("loads and lists departments + agents on the organization page", async () => {
    const user = userEvent.setup();
    mockOrgData();
    render(<App />);

    await user.click(screen.getByRole("button", { name: "Organization" }));

    // 组织页是按需加载的 chunk：先等它挂上，再等 LoadOrg promise 落地
    await screen.findByText("工程部");
    await waitFor(() => {
      expect(
        screen.queryByText("Loading org chart..."),
      ).not.toBeInTheDocument();
    });

    // department row from the mock
    expect(screen.getByText("工程部")).toBeInTheDocument();
    // CEO + Eva rows
    expect(screen.getByText("CEO 助手")).toBeInTheDocument();
    expect(screen.getByText("Eva")).toBeInTheDocument();
  });

  it("uses the shared dialog shell for organization create dialogs", async () => {
    const user = userEvent.setup();
    mockOrgData();
    render(<App />);

    await user.click(screen.getByRole("button", { name: "Organization" }));
    // 组织页是按需加载的 chunk：先等它挂上、数据到位，再断言其余。
    await screen.findByText("工程部");
    await waitFor(() => {
      expect(
        screen.queryByText("Loading org chart..."),
      ).not.toBeInTheDocument();
    });

    await user.click(screen.getByRole("button", { name: "New Department" }));

    let dialog = await screen.findByRole("dialog");
    let body = within(dialog)
      .getByLabelText("Name")
      .closest("[data-slot='dialog-shell-body']");
    let footer = dialog.querySelector("[data-slot='dialog-shell-footer']");

    expect(body).toHaveClass("px-5", "py-4");
    // 无边框改版：页脚靠浅填充与正文分开，不再画分隔线。
    expect(footer).toHaveClass("bg-secondary/40");
    expect(footer?.className).not.toMatch(/(^|\s)border(-[a-z]+)*(\s|$)/);

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });

    await user.click(screen.getByRole("button", { name: "New Agent" }));

    dialog = await screen.findByRole("dialog");
    body = within(dialog)
      .getByLabelText("Name")
      .closest("[data-slot='dialog-shell-body']");
    footer = dialog.querySelector("[data-slot='dialog-shell-footer']");

    expect(body).toHaveClass("px-5", "py-4");
    // 无边框改版：页脚靠浅填充与正文分开，不再画分隔线。
    expect(footer).toHaveClass("bg-secondary/40");
    expect(footer?.className).not.toMatch(/(^|\s)border(-[a-z]+)*(\s|$)/);
  });

  it("opens detail panel when selecting an agent", async () => {
    const user = userEvent.setup();
    mockOrgData();
    render(<App />);

    await user.click(screen.getByRole("button", { name: "Organization" }));
    // 组织页是按需加载的 chunk：先等它挂上、数据到位，再断言其余。
    await screen.findByText("工程部");
    await waitFor(() => {
      expect(
        screen.queryByText("Loading org chart..."),
      ).not.toBeInTheDocument();
    });

    // initial state: empty detail panel
    expect(
      screen.getByText("Select a department or agent to view details"),
    ).toBeInTheDocument();

    // click Eva row
    const evaRow = screen.getByText("Eva").closest("button");
    if (!evaRow) throw new Error("Eva row not found");
    await user.click(evaRow);

    // agent detail rendered — description field carries the editable label
    const descInput = await screen.findByDisplayValue("工程总监");
    expect(descInput).toBeInTheDocument();
  });

  it("keeps the organization index beside the detail in the main area", async () => {
    const user = userEvent.setup();
    mockOrgData();
    const { container } = render(<App />);

    await user.click(screen.getByRole("button", { name: "Organization" }));
    // 组织页是按需加载的 chunk：先等它挂上、数据到位，再断言其余。
    await screen.findByText("工程部");
    await waitFor(() => {
      expect(
        screen.queryByText("Loading org chart..."),
      ).not.toBeInTheDocument();
    });

    const detailPanel = container.querySelector(
      '[data-slot="org-detail-panel"]',
    );
    expect(detailPanel).toBeInTheDocument();
    // 详情占主区（索引是左边固定宽的一列）：三栏详情在 380px 的右抽屉里装不下。
    expect(detailPanel).toHaveClass("flex-1", "min-w-0");
    expect(container.querySelector('[data-slot="org-index-pane"]')).toHaveClass(
      "w-[300px]",
      "shrink-0",
    );
    expect(
      container.querySelector('[data-slot="org-detail-drawer"]'),
    ).toBeNull();
    expect(
      within(detailPanel as HTMLElement).getByText(
        "Select a department or agent to view details",
      ),
    ).toBeInTheDocument();

    expect(container.querySelector('[data-slot="org-index"]')).not.toBeNull();

    const evaRow = screen.getByText("Eva").closest("button");
    if (!evaRow) throw new Error("Eva row not found");
    await user.click(evaRow);

    expect(await screen.findByDisplayValue("工程总监")).toBeInTheDocument();
    expect(
      container.querySelector('[data-slot="org-detail-drawer"]'),
    ).toBeNull();
  });

  it("renders only engine profile management on the Engine Profiles page", async () => {
    const user = userEvent.setup();

    mockEngineProfiles();
    mockLlmProviders();
    render(<App />);

    await user.click(screen.getByRole("button", { name: "Settings" }));
    // 设置对话框是懒加载的 chunk：等导航出现再点，不依赖前面的用例已经把它加载过。
    await user.click(
      await screen.findByRole("button", { name: "Engine Profiles" }),
    );

    const backendList = await screen.findByRole("list", {
      name: "Engine profile list",
    });

    // 新版列表不再横向滚动：无 table-container 包裹，自身也不 overflow-x-auto。
    expect(backendList.closest("[data-slot='table-container']")).toBeNull();
    expect(backendList).not.toHaveClass("overflow-x-auto");
    await waitFor(() => {
      expect(within(backendList).getByText("默认助手")).toBeInTheDocument();
      // 后端名与绑定摘要里的供应商名都可能等于 "AWS Bedrock"，用 getAllByText 断言存在。
      expect(
        within(backendList).getAllByText("AWS Bedrock").length,
      ).toBeGreaterThanOrEqual(1);
      // 绑定摘要把供应商名与模型 ID 拆成独立 span，分别断言；"sonnet-4-6" 两个后端都有。
      expect(within(backendList).getByText("Anthropic")).toBeInTheDocument();
      expect(
        within(backendList).getAllByText("sonnet-4-6").length,
      ).toBeGreaterThanOrEqual(1);
    });

    expect(
      screen.queryByRole("table", { name: "LLM provider list" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "New Provider" }),
    ).not.toBeInTheDocument();
  });

  it("marks copyable app content as selectable text", async () => {
    const user = userEvent.setup();

    render(<App />);

    mockEngineProfiles();
    mockLlmProviders();

    await user.click(screen.getByRole("button", { name: "Settings" }));
    // 设置对话框是懒加载的 chunk：等导航出现再点，不依赖前面的用例已经把它加载过。
    await user.click(
      await screen.findByRole("button", { name: "Engine Profiles" }),
    );

    const backendList = await screen.findByRole("list", {
      name: "Engine profile list",
    });
    await waitFor(() => {
      expect(within(backendList).getByText("默认助手")).toBeInTheDocument();
    });

    expect(
      within(backendList)
        .getByText("默认助手")
        .closest("[data-selectable-text='true']"),
    ).toBeInTheDocument();
  });

  it("shows provider management after selecting LLM providers", async () => {
    const user = userEvent.setup();

    mockLlmProviders();
    render(<App />);

    await user.click(screen.getByRole("button", { name: "Settings" }));
    await user.click(
      await screen.findByRole("button", { name: "LLM Providers" }),
    );

    // 供应商导航按类型分组，展示端点 + 启用状态
    const nav = await screen.findByRole("complementary", {
      name: "Provider list",
    });
    const production = await within(nav).findByRole("button", {
      name: /Production/,
    });
    expect(
      within(production).getByText(/https:\/\/api\.anthropic\.com/),
    ).toBeInTheDocument();
    expect(within(production).getByText(/1 models/)).toBeInTheDocument();
    expect(within(production).queryByText("Enabled")).not.toBeInTheDocument();
    const ollama = within(nav).getByRole("button", { name: /Ollama 本机/ });
    expect(
      within(ollama).getByText(/http:\/\/localhost:11434\/v1/),
    ).toBeInTheDocument();
    // 停用的供应商只出 Disabled 徽标，不再同时挂模型计数。
    expect(within(ollama).queryByText(/0 models/)).not.toBeInTheDocument();
    expect(within(ollama).getByText("Disabled")).toBeInTheDocument();

    expect(
      screen.getByRole("button", { name: "LLM Providers" }),
    ).toHaveAttribute("aria-current", "page");
    expect(
      screen.getByRole("button", { name: "Engine Profiles" }),
    ).not.toHaveAttribute("aria-current");
    expect(
      screen.queryByRole("list", { name: "Engine profile list" }),
    ).not.toBeInTheDocument();

    // 选中供应商的工作区展示连接配置 + 默认模型行
    const workspace = await screen.findByRole("region", {
      name: /Production models/,
    });
    expect(
      within(workspace).getByText("https://api.anthropic.com"),
    ).toBeInTheDocument();
    expect(
      within(workspace).getByText("sk-ant-•••••••••••••• xJ12"),
    ).toBeInTheDocument();
    expect(
      within(workspace).getAllByText("claude-sonnet-4-6").length,
    ).toBeGreaterThanOrEqual(1);
    // 模型行主行显示 display name，modelKey 已移入编辑弹窗不再出现在行内。页头的
    // 默认模型也写展示名，所以是两处：页头元信息 + 模型行主行。
    expect(within(workspace).getAllByText("Sonnet")).toHaveLength(2);
    expect(within(workspace).queryByText("mk-sonnet")).not.toBeInTheDocument();

    // mockup 注解①：唯一的「新增供应商」入口落在 H1 页头行内，不再单独占一层 strip
    const pageHeader = screen
      .getByRole("heading", { level: 1, name: "LLM Providers" })
      .closest('[data-slot="settings-page-header"]');
    expect(pageHeader).not.toBeNull();
    expect(
      within(pageHeader as HTMLElement).getByRole("button", {
        name: "New Provider",
      }),
    ).toBeInTheDocument();
    expect(
      screen.getAllByRole("button", { name: "New Provider" }),
    ).toHaveLength(1);
  });

  it("tests an LLM provider by calling the configured model", async () => {
    const user = userEvent.setup();

    mockLlmProviders();
    render(<App />);

    await user.click(screen.getByRole("button", { name: "Settings" }));
    await user.click(
      await screen.findByRole("button", { name: "LLM Providers" }),
    );

    const workspace = await screen.findByRole("region", {
      name: /Production models/,
    });

    await user.click(
      within(workspace).getByRole("button", { name: "Test Production" }),
    );

    const appBridge = (
      window as unknown as {
        go?: { app?: { App?: Record<string, ReturnType<typeof vi.fn>> } };
      }
    ).go?.app?.App;

    // 空 modelKey → 测试 Provider 当前默认模型
    expect(appBridge?.TestLLMProvider).toHaveBeenCalledWith(
      expect.objectContaining({ id: 1, modelKey: "" }),
    );
    expect(
      await screen.findByText(/"Production" call succeeded \(\d+ms\)/),
    ).toBeInTheDocument();
  });

  it("opens under construction pages from unimplemented settings items", async () => {
    const user = userEvent.setup();
    const unimplementedSettingsItems = ["MCP Servers"];

    mockDesktopViewport();
    render(<App />);

    await user.click(screen.getByRole("button", { name: "Settings" }));

    const settingsNav = screen.getByRole("complementary", {
      name: "Settings",
    });

    for (const label of unimplementedSettingsItems) {
      await user.click(
        within(settingsNav).getByRole("button", { name: label }),
      );

      const main = screen.getByRole("dialog", { name: "Settings" });

      expect(
        within(settingsNav).getByRole("button", { name: label }),
      ).toHaveAttribute("aria-current", "page");
      expect(
        within(main).getByRole("heading", { name: label }),
      ).toBeInTheDocument();
      expect(within(main).getByText("Under construction")).toBeInTheDocument();
      expect(
        within(main).queryByRole("combobox", { name: "Theme Mode" }),
      ).not.toBeInTheDocument();
    }
  });

  it("opens the ctl skill panel from the Skills / Tools settings item", async () => {
    const user = userEvent.setup();

    mockDesktopViewport();
    render(<App />);

    await user.click(screen.getByRole("button", { name: "Settings" }));
    const settingsNav = screen.getByRole("complementary", {
      name: "Settings",
    });
    await user.click(
      within(settingsNav).getByRole("button", { name: "Skills / Tools" }),
    );

    const main = screen.getByRole("dialog", { name: "Settings" });
    expect(
      await within(main).findByRole("heading", {
        name: "Agentre Skill Pack",
      }),
    ).toBeInTheDocument();
    expect(
      within(main).queryByText("Under construction"),
    ).not.toBeInTheDocument();
    expect(
      await within(main).findByRole("button", { name: "Install" }),
    ).toBeInTheDocument();
  });

  it("opens data-backup panel from settings nav", async () => {
    const user = userEvent.setup();

    mockDesktopViewport();
    render(<App />);

    await user.click(screen.getByRole("button", { name: "Settings" }));

    const settingsNav = screen.getByRole("complementary", {
      name: "Settings",
    });

    await user.click(
      within(settingsNav).getByRole("button", { name: "Data & Backup" }),
    );

    const main = screen.getByRole("dialog", { name: "Settings" });

    expect(
      within(settingsNav).getByRole("button", { name: "Data & Backup" }),
    ).toHaveAttribute("aria-current", "page");
    expect(
      within(main).getByRole("heading", { name: "Data & Backup" }),
    ).toBeInTheDocument();
    expect(
      within(main).queryByText("Under construction"),
    ).not.toBeInTheDocument();
  });

  it("restores the saved dark theme before user interaction", async () => {
    const user = userEvent.setup();
    localStorage.setItem(themeStorageKey, "dark");

    render(<App />);

    expect(document.documentElement).toHaveClass("dark");

    await user.click(screen.getByRole("button", { name: "Settings" }));

    const settingsMain = await screen.findByRole("dialog", {
      name: "Settings",
    });

    expect(
      within(settingsMain).getByRole("combobox", { name: "Theme Mode" }),
    ).toHaveTextContent("Dark");
  });

  it("selects manual light and dark themes from settings appearance", async () => {
    const user = userEvent.setup();

    localStorage.setItem(themeStorageKey, "light");

    render(<App />);

    // 外壳的布局事实在打开设置之前看：模态打开后底下的外壳对辅助技术隐藏。
    const navRail = screen.getByRole("complementary", {
      name: "Primary navigation",
    });
    const topBar = screen.getByRole("banner");
    expect(
      within(topBar).queryByRole("combobox", { name: "Theme Mode" }),
    ).not.toBeInTheDocument();
    expect(
      within(topBar).queryByRole("button", { name: /Toggle theme/ }),
    ).not.toBeInTheDocument();
    expect(
      within(navRail).getByRole("button", { name: /Toggle theme/ }),
    ).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Settings" }));

    const settingsMain = await screen.findByRole("dialog", {
      name: "Settings",
    });
    const themeSelect = within(settingsMain).getByRole("combobox", {
      name: "Theme Mode",
    });

    expect(document.documentElement).not.toHaveClass("dark");
    expect(themeSelect).toHaveTextContent("Light");

    await selectThemeOption(user, themeSelect, "dark");

    expect(document.documentElement).toHaveClass("dark");
    expect(localStorage.getItem(themeStorageKey)).toBe("dark");
    expect(themeSelect).toHaveTextContent("Dark");

    await selectThemeOption(user, themeSelect, "light");

    expect(document.documentElement).not.toHaveClass("dark");
    expect(localStorage.getItem(themeStorageKey)).toBe("light");
    expect(themeSelect).toHaveTextContent("Light");
  });

  it("follows the saved system theme and reacts to system color-scheme changes", async () => {
    const user = userEvent.setup();
    const systemColorScheme = mockSystemColorScheme(false);
    localStorage.setItem(themeStorageKey, "system");

    render(<App />);

    await user.click(screen.getByRole("button", { name: "Settings" }));

    const settingsMain = await screen.findByRole("dialog", {
      name: "Settings",
    });
    const themeSelect = within(settingsMain).getByRole("combobox", {
      name: "Theme Mode",
    });

    expect(document.documentElement).not.toHaveClass("dark");
    expect(themeSelect).toHaveTextContent("System");

    act(() => {
      systemColorScheme.setDark(true);
    });

    expect(document.documentElement).toHaveClass("dark");
    expect(localStorage.getItem(themeStorageKey)).toBe("system");
    expect(themeSelect).toHaveTextContent("System");
  });

  it("can switch between following the system and manual preferences", async () => {
    const user = userEvent.setup();
    mockSystemColorScheme(true);
    localStorage.setItem(themeStorageKey, "light");

    render(<App />);

    await user.click(screen.getByRole("button", { name: "Settings" }));

    const settingsMain = await screen.findByRole("dialog", {
      name: "Settings",
    });
    const themeSelect = within(settingsMain).getByRole("combobox", {
      name: "Theme Mode",
    });

    expect(document.documentElement).not.toHaveClass("dark");
    expect(themeSelect).toHaveTextContent("Light");

    await selectThemeOption(user, themeSelect, "system");

    expect(document.documentElement).toHaveClass("dark");
    expect(localStorage.getItem(themeStorageKey)).toBe("system");
    expect(themeSelect).toHaveTextContent("System");

    await selectThemeOption(user, themeSelect, "light");

    expect(document.documentElement).not.toHaveClass("dark");
    expect(localStorage.getItem(themeStorageKey)).toBe("light");
    expect(themeSelect).toHaveTextContent("Light");
  });
});

describe("Settings dialog", () => {
  async function openFromRail(user: ReturnType<typeof userEvent.setup>) {
    await user.click(screen.getByTestId("nav-settings"));
    return screen.findByRole("dialog", { name: "Settings" });
  }

  it("Given the chat page with a typed search, When settings opens from the gear, Then it floats over the page: the page stays mounted, the breadcrumb names it, and the document keeps one main", async () => {
    const user = userEvent.setup();
    render(<App />);

    const search = screen.getByPlaceholderText(
      "Search sessions, projects, agents",
    );
    await user.type(search, "draft");

    const dialog = await openFromRail(user);

    expect(dialog).toHaveAttribute("role", "dialog");
    expect(search.isConnected).toBe(true);
    expect(search).toHaveValue("draft");
    expect(document.querySelectorAll("main")).toHaveLength(1);
    expect(within(dialog).queryByRole("main")).not.toBeInTheDocument();
    expect(screen.getByRole("banner", { hidden: true })).toHaveTextContent(
      "Chat",
    );
    expect(screen.getByRole("banner", { hidden: true })).not.toHaveTextContent(
      "Settings",
    );
    expect(screen.getByTestId("nav-settings")).toHaveAttribute(
      "aria-current",
      "page",
    );
    // 保留的 testid：e2e 靠它们点进同步子页。
    expect(
      within(dialog).getByTestId("settings-nav-appearance"),
    ).toBeInTheDocument();
  });

  it("Given settings is open, When Esc is pressed, Then it closes and focus returns to the gear", async () => {
    const user = userEvent.setup();
    render(<App />);

    await openFromRail(user);
    await user.keyboard("{Escape}");

    await waitFor(() => {
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });
    await waitFor(() => {
      expect(screen.getByTestId("nav-settings")).toHaveFocus();
    });
    expect(screen.getByTestId("nav-settings")).not.toHaveAttribute(
      "aria-current",
    );
    expect(screen.getByTestId("nav-chat")).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("Given settings is open, When the close button is clicked, Then it closes", async () => {
    const user = userEvent.setup();
    render(<App />);

    const dialog = await openFromRail(user);
    await user.click(within(dialog).getByRole("button", { name: "Close" }));

    await waitFor(() => {
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });
  });

  it("Given settings is open, When the scrim is clicked, Then it closes", async () => {
    const user = userEvent.setup();
    render(<App />);

    await openFromRail(user);
    const scrim = document.querySelector<HTMLElement>(
      '[data-slot="settings-dialog-overlay"]',
    );
    if (!scrim) throw new Error("expected the settings scrim");
    await user.click(scrim);

    await waitFor(() => {
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });
  });

  it("Given settings is open, When the title-bar strip is pressed, Then the window stays draggable and settings stays open", async () => {
    const user = userEvent.setup();
    render(<App />);

    await openFromRail(user);
    const strip = document.querySelector<HTMLElement>(
      '[data-slot="settings-drag-region"]',
    );
    if (!strip) throw new Error("expected a draggable title-bar strip");
    expect(strip).toHaveClass("wails-drag");

    await user.click(strip);

    expect(
      screen.getByRole("dialog", { name: "Settings" }),
    ).toBeInTheDocument();
  });

  it("Given the app on darwin, When ⌘, is pressed twice, Then settings opens over the page and then closes", async () => {
    const runtime = mockWailsRuntime({ platform: "darwin" });
    render(<App />);
    await waitFor(() => {
      expect(runtime.Environment).toHaveBeenCalled();
    });

    fireEvent.keyDown(window, { key: ",", code: "Comma", metaKey: true });
    expect(
      await screen.findByRole("dialog", { name: "Settings" }),
    ).toBeInTheDocument();

    fireEvent.keyDown(window, { key: ",", code: "Comma", metaKey: true });
    await waitFor(() => {
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });
    expect(localStorage.getItem(lastPathStorageKey)).toBe("/chat");
  });

  it("Given a sub-page was opened earlier this run, When settings reopens without a target, Then it lands on that sub-page", async () => {
    const user = userEvent.setup();
    render(<App />);

    let dialog = await openFromRail(user);
    await user.click(
      within(dialog).getByRole("button", { name: "Keyboard Shortcuts" }),
    );
    await user.keyboard("{Escape}");
    await waitFor(() => {
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });

    dialog = await openFromRail(user);

    expect(
      within(dialog).getByRole("button", { name: "Keyboard Shortcuts" }),
    ).toHaveAttribute("aria-current", "page");
  });

  it("Given a shortcut is recording, When Esc is pressed, Then recording stops and settings stays open", async () => {
    const user = userEvent.setup();
    render(<App />);

    const dialog = await openFromRail(user);
    await user.click(
      within(dialog).getByRole("button", { name: "Keyboard Shortcuts" }),
    );
    await user.click(
      within(dialog).getAllByRole("button", { name: "Record" })[0]!,
    );
    expect(
      within(dialog).getByText("Press a new shortcut..."),
    ).toBeInTheDocument();

    await user.keyboard("{Escape}");

    expect(
      screen.getByRole("dialog", { name: "Settings" }),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByText("Press a new shortcut..."),
    ).not.toBeInTheDocument();
  });

  it("Given a dialog opened inside settings, When Esc is pressed, Then only that top dialog closes", async () => {
    const user = userEvent.setup();
    render(<App />);

    const dialog = await openFromRail(user);
    await user.click(
      within(dialog).getByRole("button", { name: "Keyboard Shortcuts" }),
    );
    await user.click(
      within(dialog).getByRole("button", { name: "Reset All to Defaults" }),
    );
    // 嵌套的那一层叠在设置之上（设置此时被它的模态隐藏，所以按 hidden 数）。
    expect(screen.getAllByRole("dialog", { hidden: true })).toHaveLength(2);

    await user.keyboard("{Escape}");

    await waitFor(() => {
      expect(screen.getAllByRole("dialog", { hidden: true })).toHaveLength(1);
    });
    expect(
      screen.getByRole("dialog", { name: "Settings" }),
    ).toBeInTheDocument();
  });
});

describe("App · Automations leave guard", () => {
  it("Given unsaved edits on Automations, When clicking another rail item and cancelling, Then opens discard confirmation and keeps the draft intact", async () => {
    const user = userEvent.setup();
    localStorage.setItem(lastPathStorageKey, "/automations");
    mockAutomations();
    render(<App />);

    const nameInput = await screen.findByLabelText("Name");
    expect(nameInput).toHaveValue("Jira urgent");

    await user.clear(nameInput);
    await user.type(nameInput, "Jira urgent edited");

    await user.click(screen.getByTestId("nav-issues"));

    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText('Discard changes to "Jira urgent edited"?'),
    ).toBeInTheDocument();

    await user.click(
      within(dialog).getByRole("button", { name: "Keep editing" }),
    );
    await waitFor(() => {
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });

    expect(screen.getByTestId("nav-automations")).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(screen.getByLabelText("Name")).toHaveValue("Jira urgent edited");
  });

  it("Given unsaved edits on Automations, When clicking another rail item and confirming discard, Then navigates to the target page", async () => {
    const user = userEvent.setup();
    localStorage.setItem(lastPathStorageKey, "/automations");
    mockAutomations();
    render(<App />);

    const nameInput = await screen.findByLabelText("Name");
    await user.type(nameInput, " v2");

    await user.click(screen.getByTestId("nav-issues"));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Discard" }));

    await waitFor(() => {
      expect(screen.getByTestId("nav-issues")).toHaveAttribute(
        "aria-current",
        "page",
      );
    });
    expect(localStorage.getItem(lastPathStorageKey)).toBe("/issues");
  });

  it("Given unsaved edits on Automations, When pressing a navigation shortcut (⌘B), Then intercepts and navigates only after confirming", async () => {
    const user = userEvent.setup();
    const runtime = mockWailsRuntime({ platform: "darwin" });
    localStorage.setItem(lastPathStorageKey, "/automations");
    mockAutomations();
    render(<App />);
    await waitFor(() => {
      expect(runtime.Environment).toHaveBeenCalled();
    });

    const nameInput = await screen.findByLabelText("Name");
    await user.type(nameInput, " dirty");

    // 留在 /automations 的快捷键（⌘Y）不拦
    fireEvent.keyDown(window, { key: "y", code: "KeyY", metaKey: true });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    // 切到 /issues 的快捷键（⌘B）必须弹放弃确认
    fireEvent.keyDown(window, { key: "b", code: "KeyB", metaKey: true });
    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText('Discard changes to "Jira urgent dirty"?'),
    ).toBeInTheDocument();
    expect(screen.getByTestId("nav-automations")).toHaveAttribute(
      "aria-current",
      "page",
    );

    await user.click(within(dialog).getByRole("button", { name: "Discard" }));
    await waitFor(() => {
      expect(screen.getByTestId("nav-issues")).toHaveAttribute(
        "aria-current",
        "page",
      );
    });
  });

  it("Given a clean draft or after saving edits, When navigating away from Automations, Then leaves immediately without prompting", async () => {
    const user = userEvent.setup();
    localStorage.setItem(lastPathStorageKey, "/automations");
    const app = mockAutomations();
    let storedName = "Jira urgent";
    app.ListAutomations.mockImplementation(async () => [
      {
        id: 2,
        syncId: "01AUTO2",
        name: storedName,
        enabled: true,
        executionDevice: null,
        schedule: {
          enabled: true,
          cron: "*/5 * * * *",
          timezone: "Asia/Shanghai",
        },
        webhookEnabled: false,
        source: {
          enabled: true,
          interpreter: "bash",
          interpreterPath: "",
          script: "echo '{\"items\":[]}'",
          env: [{ key: "JIRA_TOKEN", value: "********", secret: true }],
        },
        action: {
          projectId: 0,
          agentId: 1,
          engineProfileId: 0,
          deviceFingerprint: "",
          llmProviderKey: "",
          llmModelKey: "",
          permissionMode: "",
          prompt: "Check alerts",
        },
        nextRunAt: 0,
        lastCheckedAt: Date.now() - 60_000,
        lastRun: { status: "completed", at: Date.now() - 120_000 },
      },
    ]);
    app.UpdateAutomation.mockImplementation(async (req: { name: string }) => {
      storedName = req.name;
      return (await app.ListAutomations())[0];
    });

    const { unmount } = render(<App />);
    await screen.findByLabelText("Name");

    // 无编辑时直接离开，不弹确认
    await user.click(screen.getByTestId("nav-issues"));
    await waitFor(() => {
      expect(screen.getByTestId("nav-issues")).toHaveAttribute(
        "aria-current",
        "page",
      );
    });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    // 回到自动化页，修改并保存后离开，不弹确认
    await user.click(screen.getByTestId("nav-automations"));
    const nameInput = await screen.findByLabelText("Name");
    await user.clear(nameInput);
    await user.type(nameInput, "Jira saved");
    // 头部与表单末尾各有一颗「Save」，按哪颗都一样。
    await user.click(screen.getAllByRole("button", { name: "Save" })[0]);
    await waitFor(() => {
      expect(app.UpdateAutomation).toHaveBeenCalledTimes(1);
    });
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
    });

    await user.click(screen.getByTestId("nav-issues"));
    await waitFor(() => {
      expect(screen.getByTestId("nav-issues")).toHaveAttribute(
        "aria-current",
        "page",
      );
    });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    unmount();
  });
});

describe("App · SessionLocateShortcuts", () => {
  afterEach(() => {
    useChatTabsStore.setState({ tabs: [], activeTabId: null, closedTabs: [] });
    useSessionLocateStore.getState().__reset();
  });

  it("Given an active local saved session tab while viewing /issues, When pressing Shift+Cmd+E, Then App navigates to /chat and triggers session locate", async () => {
    localStorage.setItem(lastPathStorageKey, "/issues");
    const runtime = mockWailsRuntime({ platform: "darwin" });
    Object.assign(runtime, {
      OnFileDrop: vi.fn(),
      OnFileDropOff: vi.fn(),
    });
    const existingApp =
      (
        window as unknown as {
          go?: { app?: { App?: Record<string, unknown> } };
        }
      ).go?.app?.App ?? {};
    const appStubs: Record<string, unknown> = {
      ...existingApp,
      ProjectListTree: vi.fn(() => Promise.resolve([])),
      RemoteDeviceList: vi.fn(() => Promise.resolve([])),
      ServerListDevices: vi.fn(() => Promise.resolve([])),
      ListChatAgents: vi.fn(() => Promise.resolve({ agents: [] })),
      ListChatIndexSessions: vi.fn(() =>
        Promise.resolve({ sessions: [], total: 0, hasMore: false }),
      ),
      ListChatSessionsByIDs: vi.fn(() => Promise.resolve({ sessions: [] })),
      LoadChatSession: vi.fn(() =>
        Promise.resolve({
          session: {
            id: 42,
            agentId: 1,
            agentName: "Eng",
            agentColor: "agent-1",
            projectId: 0,
            title: "Saved chat",
            agentStatus: "idle",
            needsAttention: false,
            lastMessageAt: 1000,
            lastReadAt: 1000,
          },
          messages: [],
        }),
      ),
    };
    Object.defineProperty(window, "go", {
      configurable: true,
      value: {
        app: {
          App: new Proxy(appStubs, {
            get(target, prop) {
              if (prop in target) return target[prop as string];
              return vi.fn(() => Promise.reject(new Error("unstubbed")));
            },
          }),
        },
      },
    });
    useSessionLocateStore.getState().__reset();
    useChatTabsStore.setState({
      tabs: [
        {
          id: "tab-42",
          meta: { kind: "session", sessionId: 42 },
          isPreview: false,
          isPinned: false,
          pinAt: 0,
          openedAt: 1,
        },
      ],
      activeTabId: "tab-42",
    });

    const { unmount } = render(<App />);
    await waitFor(() => {
      expect(runtime.Environment).toHaveBeenCalled();
    });
    await waitFor(() => {
      expect(screen.getByTestId("nav-issues")).toHaveAttribute(
        "aria-current",
        "page",
      );
    });

    fireEvent.keyDown(window, {
      key: "E",
      code: "KeyE",
      metaKey: true,
      shiftKey: true,
    });

    await waitFor(() => {
      expect(screen.getByTestId("nav-chat")).toHaveAttribute(
        "aria-current",
        "page",
      );
    });
    unmount();
  });
});

describe("App · SessionNextPendingShortcuts", () => {
  afterEach(() => {
    useChatAgentsStore.getState().__reset();
    useChatTabsStore.setState({ tabs: [], activeTabId: null, closedTabs: [] });
    useSessionLocateStore.getState().__reset();
  });

  it("Given a pending approval session while viewing /issues, When pressing Shift+Cmd+A, Then App navigates to /chat, opens that session, and emits a passive locate", async () => {
    localStorage.setItem(lastPathStorageKey, "/issues");
    const runtime = mockWailsRuntime({ platform: "darwin" });
    Object.assign(runtime, {
      OnFileDrop: vi.fn(),
      OnFileDropOff: vi.fn(),
    });
    const existingApp =
      (
        window as unknown as {
          go?: { app?: { App?: Record<string, unknown> } };
        }
      ).go?.app?.App ?? {};
    const pendingSession = {
      id: 88,
      agentId: 1,
      title: "Needs approval",
      status: "waiting",
      needsAttention: true,
      lastMessageAt: 2000,
      lastReadAt: 1000,
    };
    const appStubs: Record<string, unknown> = {
      ...existingApp,
      ProjectListTree: vi.fn(() => Promise.resolve([])),
      RemoteDeviceList: vi.fn(() => Promise.resolve([])),
      ServerListDevices: vi.fn(() => Promise.resolve([])),
      ListChatAgents: vi.fn(() =>
        Promise.resolve({
          agents: [
            {
              id: 1,
              name: "Eng",
              avatarColor: "agent-1",
              sessions: [pendingSession],
              attentionSessions: [],
            },
          ],
        }),
      ),
      ListChatIndexSessions: vi.fn(() =>
        Promise.resolve({ sessions: [], total: 0, hasMore: false }),
      ),
      ListChatSessionsByIDs: vi.fn(() => Promise.resolve({ sessions: [] })),
      LoadChatSession: vi.fn(() =>
        Promise.resolve({
          session: {
            id: 88,
            agentId: 1,
            agentName: "Eng",
            agentColor: "agent-1",
            projectId: 0,
            title: "Needs approval",
            agentStatus: "waiting",
            needsAttention: true,
            lastMessageAt: 2000,
            lastReadAt: 1000,
          },
          messages: [],
        }),
      ),
    };
    Object.defineProperty(window, "go", {
      configurable: true,
      value: {
        app: {
          App: new Proxy(appStubs, {
            get(target, prop) {
              if (prop in target) return target[prop as string];
              return vi.fn(() => Promise.reject(new Error("unstubbed")));
            },
          }),
        },
      },
    });

    useSessionLocateStore.getState().__reset();
    useChatTabsStore.setState({ tabs: [], activeTabId: null, closedTabs: [] });
    useChatAgentsStore.setState({
      agents: [
        {
          id: 1,
          name: "Eng",
          avatarColor: "agent-1",
          sessions: [pendingSession],
          attentionSessions: [],
          sessionIds: [88],
        } as unknown as AgentSlim,
      ],
      loading: false,
      error: null,
    });

    const { unmount } = render(<App />);
    await waitFor(() => {
      expect(runtime.Environment).toHaveBeenCalled();
    });
    await waitFor(() => {
      expect(screen.getByTestId("nav-issues")).toHaveAttribute(
        "aria-current",
        "page",
      );
    });

    fireEvent.keyDown(window, {
      key: "A",
      code: "KeyA",
      metaKey: true,
      shiftKey: true,
    });

    await waitFor(() => {
      expect(screen.getByTestId("nav-chat")).toHaveAttribute(
        "aria-current",
        "page",
      );
    });
    const { tabs, activeTabId } = useChatTabsStore.getState();
    const activeTab = tabs.find((t) => t.id === activeTabId);
    expect(activeTab?.meta).toEqual({ kind: "session", sessionId: 88 });
    unmount();
  });
});
