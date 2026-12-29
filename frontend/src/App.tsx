// 应用外壳:一个布局(侧栏 + 顶栏 + outlet)、两条重定向、以及路由表。
//
// 外壳用到的纯逻辑在 lib/ 与 hooks/ 下 —— 路由词汇(lib/app-routing.ts)、运行环境
// 判定(lib/platform.ts)、选区助手(lib/text-selection.ts)与两个钩子
// (use-prevent-global-select-all、use-persisted-window-size)。

import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type ComponentProps,
} from "react";
// 与 base.css 里的滚动条规则是一对：那半边把滑块颜色绑到 --sb-thumb 并默认
// 透明，这半边在滚动时改值。两端共用同一份 hook。
import {
  LocalCommandHistoryProvider,
  LocalCommandsProvider,
  TerminalTransportProvider,
  TranscriptLiveStateProvider,
  useAutoHideScrollbars,
} from "@agentre-hub/agentre-ui";
import { useTranslation } from "react-i18next";
import { Toaster } from "sonner";
import {
  MemoryRouter,
  Navigate,
  Outlet,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router-dom";

import {
  AppStatusBar,
  AppTopBar,
  ChatStreamsHost,
  ChatTabsShortcuts,
  TurnCompleteNotifier,
  NotificationToastViewport,
  SessionIndexPage,
  ExternalApprovalDialog,
  PaletteScopeBridge,
  QuitConfirmDialog,
  ShortcutsProvider,
  SyncAppliedHost,
  SidebarButton,
  ThemeToggle,
  type DesktopPlatform,
} from "@/components/agentre";
import { formatChord } from "@/components/agentre/shortcuts/format";
import { useOptionalShortcutsContext } from "@/components/agentre/shortcuts/shortcuts-provider";
import { ThemeProvider, useTheme } from "@agentre-hub/agentre-ui";
import { lazyView } from "@/components/agentre/lazy-boundary";
import { TabStrip } from "@/components/agentre/chat-tabs/tab-strip";
import { LayoutToggles } from "@/components/agentre/tool-windows/layout-toggles";
import { desktopLocalCommandHistoryAccess } from "@/components/agentre/local-command-history-access-desktop";
import { desktopLocalCommandsAccess } from "@/components/agentre/local-commands-access-desktop";
import { desktopTranscriptLiveState } from "@/components/agentre/transcript-live-state-desktop";
import {
  DesktopTranscriptPortsProvider,
  useDesktopTranscriptPorts,
} from "@/components/agentre/transcript-ports-desktop";
import { desktopTerminalTransport } from "@/components/agentre/terminal/terminal-transport-desktop";
import { ChatPanelHost } from "@/components/agentre/chat-tabs/chat-panel-host";
import { EngineAutoAddHost } from "@/components/agentre/engine-auto-add/engine-auto-add-host";
import { AppAgentAccessHost } from "@/components/agentre/apps-page/app-agent-access-host";
import { InstallNoticesHost } from "@/components/agentre/plugins-page/install-notices-host";
import { SessionLocateShortcuts } from "@/components/agentre/session-index/session-locate-shortcuts";
import { SessionNextPendingShortcuts } from "@/components/agentre/session-index/session-next-pending-shortcuts";
import { useChatRailClick } from "@/components/agentre/session-index/use-chat-rail-click";
import { useChatAgents } from "@/hooks/use-chat-agents";
import {
  deriveAppStatusBarState,
  railApprovalCount,
} from "@/lib/app-status-bar";
import {
  unskippedUpdate,
  useUpdateStore,
  useUpdateWatch,
} from "@/stores/update-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useCommandPaletteStore } from "@/stores/command-palette-store";
import { useSettingsDialogStore } from "@/stores/settings-dialog-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionReadStore } from "@/stores/session-read-store";
import { useSessionStatusStore } from "@/stores/session-status-store";
import { Environment } from "../wailsjs/runtime/runtime";
import { Info as FetchAppInfo } from "../wailsjs/go/app/App";

import { usePreventGlobalSelectAll } from "./hooks/use-prevent-global-select-all";
import {
  navItems,
  settingsNavItem,
  getPageBreadcrumbKey,
  writeStoredLastPath,
  getInitialPath,
  isNavItemActive,
} from "./lib/app-routing";
import { useReviewNeedsMe } from "./components/agentre/reviews/use-review-needs-me";
import {
  normalizePlatform,
  detectBrowserPlatform,
  hasWailsRuntime,
} from "./lib/platform";
import { RouteLeaveGuardProvider } from "./lib/route-leave-guard";

// 图标栏导航项 → 快捷键绑定 id（shortcuts/registry.ts 的 nav.*）。
const NAV_BINDING_IDS: Record<string, string> = {
  "/chat": "nav.chat",
  "/issues": "nav.issues",
  "/reviews": "nav.reviews",
  "/org": "nav.org",
  "/automations": "nav.automations",
  "/memory": "nav.memory",
};

// AppLayout 挂在 ShortcutsProvider 外层，读不到上下文；这个小包装在 Provider 里面，
// 按当前绑定与平台把 chord 格式化后交给 SidebarButton。
function RailButton({
  bindingId,
  ...props
}: ComponentProps<typeof SidebarButton> & { bindingId?: string }) {
  const shortcuts = useOptionalShortcutsContext();
  const chord = bindingId ? shortcuts?.bindings.get(bindingId) : undefined;
  const shortcut =
    shortcuts && chord ? formatChord(chord, shortcuts.platform) : undefined;
  return <SidebarButton {...props} shortcut={shortcut} />;
}

// 非聊天路由、设置对话框、命令面板不进启动包：第一次用到才拉 chunk。
// 聊天视图（SessionIndexPage + ChatPanelHost）仍是同步的，首屏不受影响。
const AutomationsPage = lazyView(() =>
  import("@/components/agentre/automations-page").then((m) => ({
    default: m.AutomationsPage,
  })),
);
const MemoryPage = lazyView(() =>
  import("@/components/agentre/memory-page").then((m) => ({
    default: m.MemoryPage,
  })),
);
const AppsPage = lazyView(() =>
  import("@/components/agentre/apps-page").then((m) => ({
    default: m.AppsPage,
  })),
);
const IssuesPage = lazyView(() =>
  import("@/components/agentre/issues-page").then((m) => ({
    default: m.IssuesPage,
  })),
);
const ReviewsPage = lazyView(() =>
  import("@/components/agentre/reviews/reviews-page").then((m) => ({
    default: m.ReviewsPage,
  })),
);
const OrgChartPage = lazyView(() =>
  import("@/components/agentre/org-chart-page").then((m) => ({
    default: m.OrgChartPage,
  })),
);
const PluginsPage = lazyView(() =>
  import("@/components/agentre/plugins-page").then((m) => ({
    default: m.PluginsPage,
  })),
);
const SettingsDialog = lazyView(
  () =>
    import("@/components/agentre/settings/page").then((m) => ({
      default: m.SettingsDialog,
    })),
  { overlay: true },
);
const CommandPalette = lazyView(
  () =>
    import("@/components/agentre/command-palette/command-palette").then(
      (m) => ({ default: m.CommandPalette }),
    ),
  { overlay: true },
);

/** 一旦为真就一直为真：用来「第一次打开才挂载」。 */
function useEverTrue(value: boolean): boolean {
  const [seen, setSeen] = useState(value);
  if (value && !seen) setSeen(true);
  return seen;
}

function AppLayout() {
  const { t } = useTranslation();
  const [platform, setPlatform] = useState<DesktopPlatform>(
    detectBrowserPlatform,
  );
  const [appVersion, setAppVersion] = useState<string>("dev");
  const location = useLocation();
  const navigate = useNavigate();
  // 「对话」图标：在别的页面时回到对话页，已在对话页时收起 / 展开会话列表。
  const onChatRailClick = useChatRailClick();
  // 主题三态、存储与系统跟随都在共享包里（浏览器宿主同用一份）；这里只消费。
  const { effectiveTheme, setThemePreference, themePreference } = useTheme();

  usePreventGlobalSelectAll(platform);
  useAutoHideScrollbars();

  useEffect(() => {
    writeStoredLastPath(location.pathname);
  }, [location.pathname]);

  useEffect(() => {
    let mounted = true;

    if (hasWailsRuntime()) {
      void Environment()
        .then((environment) => {
          if (mounted) {
            setPlatform(normalizePlatform(environment.platform));
          }
        })
        .catch(() => {
          // Browser previews do not expose Wails runtime APIs.
        });
    }

    void (async () => {
      try {
        const info = await FetchAppInfo();
        if (!mounted) return;
        useUpdateStore.getState().setChannel(info?.channel);
        const ver = info?.version?.trim();
        if (ver) setAppVersion(ver);
      } catch {
        // 浏览器预览模式下 Wails 绑定不存在；保留 dev 兜底。
      }
    })();

    return () => {
      mounted = false;
    };
  }, []);

  // 更新检查:订阅后台检查结果 + 窗口重新获得焦点时补一次(受 24h 节流)。
  useUpdateWatch();
  // 齿轮红点只认「还没被跳过的新版本」;状态栏胶囊不受跳过影响,那是两码事。
  const hasPendingUpdate = useUpdateStore((s) => unskippedUpdate(s) !== null);
  // 红点是纯装饰(aria-hidden),它的信息由设置按钮自己的可读名承载。
  const settingsLabel = hasPendingUpdate
    ? t("nav.settingsUpdateAvailable")
    : t(settingsNavItem.labelKey);
  // 设置是浮在当前页面上的对话框，不是路由：齿轮、⌘,、命令面板与各处深链都改 store。
  const settingsOpen = useSettingsDialogStore((s) => s.open);
  const openSettings = useSettingsDialogStore((s) => s.openSettings);
  // 对话框第一次打开才挂载（拉 chunk），挂上之后保持挂载以保留关闭动画与回焦。
  const settingsMounted = useEverTrue(settingsOpen);
  const paletteOpen = useCommandPaletteStore((s) => s.open);
  const paletteMounted = useEverTrue(paletteOpen);
  const openUpdateSettings = useCallback(() => {
    openSettings("version-logs");
  }, [openSettings]);

  // reconcileMissingSessions: 启动时用 ListChatAgents 拿到真实会话集，
  // 把 localStorage 恢复出来的 tabs 里已不存在的会话清掉。
  const { agents } = useChatAgents();
  const sessionStatuses = useSessionStatusStore((s) => s.statuses);
  const sessionMetas = useSessionMetaStore((s) => s.metas);
  const readOverrides = useSessionReadStore((s) => s.overrides);
  const statusBarState = useMemo(
    () =>
      deriveAppStatusBarState(
        agents,
        sessionStatuses,
        sessionMetas,
        readOverrides,
      ),
    [agents, sessionStatuses, sessionMetas, readOverrides],
  );
  const reconcileMissingSessions = useChatTabsStore(
    (s) => s.reconcileMissingSessions,
  );
  const openSession = useChatTabsStore((s) => s.openSession);
  useEffect(() => {
    if (agents.length === 0) return;
    const existing = new Set<number>();
    for (const a of agents) {
      for (const id of a.sessionIds) existing.add(id);
    }
    reconcileMissingSessions(existing);
  }, [agents, reconcileMissingSessions]);

  const breadcrumbKey = getPageBreadcrumbKey(location.pathname);
  const breadcrumb = breadcrumbKey ? t(breadcrumbKey) : "";
  const hasChat = location.pathname === "/chat";

  const ports = useDesktopTranscriptPorts();
  // 不在对话页时，审批只在状态栏里说一次太弱：图标栏「对话」按钮也亮琥珀点。
  const railApprovals = railApprovalCount(
    statusBarState.approvalIds.length,
    hasChat,
  );
  const reviewNeedsMeCount = useReviewNeedsMe();

  return (
    // 端口挂在应用根而不是转录子树：markdown-text 被三棵树共用(转录、文件预览
    // 面板、聊天输入的提及回显),它底下的 rich-link / markdown-image 要用宿主
    // 能力(打开路径 / 外部链接 / 读工作区文件),只挂转录上另外两棵会取不到。
    <DesktopTranscriptPortsProvider ports={ports}>
      <TranscriptLiveStateProvider value={desktopTranscriptLiveState}>
        {/* 终端传输同样挂在应用根：终端标签页由 ChatPanelHost 渲染，
            而本地命令卡片(转录里)未来也要盯同一条 PTY。 */}
        <TerminalTransportProvider transport={desktopTerminalTransport}>
          {/* 本地命令接缝也挂应用根：卡片在转录里，而同一条命令 attach 到终端
              标签后由 ChatPanelHost 渲染，两棵子树都要读得到。 */}
          <LocalCommandsProvider access={desktopLocalCommandsAccess}>
            {/* `!` Shell 历史是可选能力：桌面端挂上它，composer 才渲染历史弹层。 */}
            <LocalCommandHistoryProvider
              access={desktopLocalCommandHistoryAccess}
            >
              <ShortcutsProvider platform={platform}>
                <ChatTabsShortcuts />
                <SessionLocateShortcuts />
                <SessionNextPendingShortcuts />
                <div className="flex h-full min-h-full flex-col overflow-hidden bg-chrome text-foreground">
                  <AppTopBar
                    appName="Agentre"
                    breadcrumb={breadcrumb}
                    layoutToggles={hasChat ? <LayoutToggles /> : undefined}
                    platform={platform}
                  />

                  <div className="flex min-h-0 min-w-0 flex-1">
                    <aside
                      aria-label={t("app.navigationLabel")}
                      className="flex w-14 shrink-0 flex-col items-center gap-1 bg-chrome px-2 py-3"
                    >
                      {navItems.map((item) => {
                        const pendingApprovals =
                          item.path === "/chat" ? railApprovals : 0;
                        const reviewsPending =
                          item.path === "/reviews" ? reviewNeedsMeCount : 0;
                        const label =
                          pendingApprovals > 0
                            ? `${t(item.labelKey)}${t("nav.chatPendingApprovals", { count: pendingApprovals })}`
                            : reviewsPending > 0
                              ? `${t(item.labelKey)}${t("nav.reviewsNeedsMe", { count: reviewsPending })}`
                              : t(item.labelKey);
                        return (
                          <RailButton
                            key={item.labelKey}
                            bindingId={
                              item.path ? NAV_BINDING_IDS[item.path] : undefined
                            }
                            data-testid={`nav-${item.path?.slice(1) ?? item.labelKey}`}
                            label={label}
                            badge={pendingApprovals > 0 || reviewsPending > 0}
                            badgeTone="waiting"
                            icon={item.icon}
                            active={
                              !settingsOpen &&
                              isNavItemActive(location.pathname, item.path)
                            }
                            onClick={
                              item.path === "/chat"
                                ? onChatRailClick
                                : item.path
                                  ? () => navigate(item.path!)
                                  : undefined
                            }
                          />
                        );
                      })}
                      {/* 外壳样式归宿主：wails-no-drag 与导航栏配色是桌面独有的，
                          按钮说什么、点一下变成什么在共享包里。 */}
                      <ThemeToggle className="wails-no-drag mt-auto size-10 rounded-lg text-sidebar-icon hover:bg-rail-accent hover:text-sidebar-accent-foreground [&_svg:not([class*='size-'])]:size-[18px]" />
                      <RailButton
                        bindingId="nav.settings"
                        data-testid="nav-settings"
                        label={settingsLabel}
                        icon={settingsNavItem.icon}
                        badge={hasPendingUpdate}
                        active={settingsOpen}
                        onClick={() => openSettings()}
                      />
                    </aside>

                    <Outlet />

                    <div
                      data-page-has-chat={hasChat}
                      className="flex min-h-0 min-w-0 flex-1 flex-col"
                      style={{ display: hasChat ? "flex" : "none" }}
                    >
                      <TabStrip />
                      <ChatPanelHost
                        shown={hasChat}
                        onOpenReview={(id) =>
                          navigate(`/reviews/${encodeURIComponent(id)}`)
                        }
                      />
                    </div>
                  </div>

                  <AppStatusBar
                    agentCount={statusBarState.agentCount}
                    runningCount={statusBarState.runningCount}
                    approvals={statusBarState.approvals}
                    unread={statusBarState.unread}
                    status={statusBarState.indicatorStatus}
                    version={appVersion}
                    onAttentionClick={(sessionId) => openSession(sessionId)}
                    onOpenUpdateSettings={openUpdateSettings}
                  />
                  {settingsMounted && (
                    <SettingsDialog
                      effectiveTheme={effectiveTheme}
                      onThemePreferenceChange={setThemePreference}
                      themePreference={themePreference}
                    />
                  )}
                  <PaletteScopeBridge />
                  {paletteMounted && <CommandPalette />}
                  <Toaster
                    position="bottom-right"
                    richColors
                    theme={effectiveTheme}
                  />
                </div>
              </ShortcutsProvider>
            </LocalCommandHistoryProvider>
          </LocalCommandsProvider>
        </TerminalTransportProvider>
      </TranscriptLiveStateProvider>
    </DesktopTranscriptPortsProvider>
  );
}

function App() {
  return (
    // 主题挂在最外层：<html> 上那次 class 写入要早于任何页面渲染，晚一帧就是一次白闪。
    <ThemeProvider>
      <MemoryRouter initialEntries={[getInitialPath()]}>
        <RouteLeaveGuardProvider>
          {/* 跨路由长存的流式订阅器:用户切到别的页面时,/chat 整棵会
          unmount,但这里继续维持 Wails EventsOn,把 chunk/tool 事件累到全局
          store,切回来时 ChatPanel 能从 store 还原完整流式状态。*/}
          <ChatStreamsHost />
          <TurnCompleteNotifier />
          {/* 多端同步落地什么就刷什么：项目树没有推送通道，此前靠项目页那条 1 秒
          轮询兜着，轮询随单一会话索引一起删掉了。挂在根上，因为左栏的数据源
          与当前路由无关。*/}
          <SyncAppliedHost />
          {/* 账号还没有引擎配置时，按本机已装的 CLI 自动建好。*/}
          <EngineAutoAddHost />
          <NotificationToastViewport />
          {/* 退出二次确认:常驻订阅 "app:quit-blocked",活跃会话存在时拦截退出弹框。*/}
          <QuitConfirmDialog />
          {/* 外部调用（非 TTY、无会话 token 的 agrctl 写命令）的全局审批弹窗:不论当前在
          哪个页面都要能弹出,常驻挂在这里、跟 QuitConfirmDialog 同一层。*/}
          <ExternalApprovalDialog />
          {/* 应用首次请求使用 agent 的全局授权弹窗：不论当前在哪个页面都要能弹出。 */}
          <AppAgentAccessHost />
          <InstallNoticesHost />
          <Routes>
            <Route element={<AppLayout />}>
              <Route path="/chat" element={<SessionIndexPage />} />
              <Route path="/issues" element={<IssuesPage />} />
              <Route path="/reviews/*" element={<ReviewsPage />} />
              <Route path="/automations" element={<AutomationsPage />} />
              <Route
                path="/hooks"
                element={<Navigate to="/automations" replace />}
              />
              <Route path="/memory" element={<MemoryPage />} />
              <Route path="/plugins/:pluginSyncId?" element={<PluginsPage />} />
              <Route path="/apps" element={<AppsPage />} />
              <Route path="/apps/:appId" element={<AppsPage />} />
              <Route path="/org" element={<OrgChartPage />} />
              <Route path="*" element={<Navigate to="/chat" replace />} />
            </Route>
          </Routes>
        </RouteLeaveGuardProvider>
      </MemoryRouter>
    </ThemeProvider>
  );
}

export default App;
