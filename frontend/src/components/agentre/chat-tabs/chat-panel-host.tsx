// frontend/src/components/agentre/chat-tabs/chat-panel-host.tsx
import * as React from "react";
import { Sparkles } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import {
  Badge,
  Button,
  cn,
  loadRecentCombos,
  pruneChatPanelScrollState,
} from "@agentre-hub/agentre-ui";

import { lazyView } from "../lazy-boundary";
import { ChatPanel } from "../chat-panel";
import { PanelShownContext } from "../chat-panel/panel-shown";
import { useAutonomousTurnEvents } from "../chat-panel/use-autonomous-turn-events";
import { useTurnSettledCleanup } from "../chat-panel/use-turn-settled-cleanup";
import { PeerPanel } from "../peer/peer-panel";
import { formatChord, formatPrimaryModifier } from "../shortcuts/format";
import {
  PALETTE_OPEN_ID,
  TAB_CHIP_IDS,
  TAB_CLOSE_ID,
  getDefaultBindings,
} from "../shortcuts/registry";
import { useOptionalShortcutsContext } from "../shortcuts/shortcuts-provider";
import type { KeyChord } from "../shortcuts/types";
import { useProjectMemberIds } from "@/hooks/use-project-member-ids";
import { useProjectTree } from "@/hooks/use-project-tree";
import { openAgentGaps } from "@/lib/agent-setup-link";
import {
  newConversationAgents,
  newConversationProjects,
  pickNewConversation,
} from "@/lib/new-conversation";
import { detectBrowserPlatform } from "@/lib/platform";
import { linkSessionToIssue } from "@/stores/issue-links-store";
import { reloadSidebarSources } from "@/stores/sidebar-reload";
import type {
  ChatTab,
  NewSessionSelection,
  TabKind,
} from "@/stores/chat-tabs-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { useChatStreamsStore } from "@/stores/chat-streams-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { openSettings } from "@/stores/settings-dialog-store";
import { useToolWindowLayout } from "@/stores/tool-window-layout-store";
import { SessionTerminalsHost } from "../tool-windows/session-terminals-host";

type PanelHostState = {
  tabs: ChatTab[];
  activeTabId: string | null;
  order: string[];
  /** 被激活过的 tab：对话面板首次激活时才挂载，之后一直保持挂载。 */
  activated: ReadonlySet<string>;
};

function reconcilePanelOrder(order: string[], tabs: ChatTab[]) {
  const liveIds = new Set(tabs.map((tab) => tab.id));
  const next = order.filter((id) => liveIds.has(id));
  const knownIds = new Set(next);

  for (const tab of tabs) {
    if (knownIds.has(tab.id)) continue;
    next.push(tab.id);
    knownIds.add(tab.id);
  }

  return next;
}

// 已关闭的 tab 移出集合，当前活动 tab 加进集合；没有变化时原样返回同一引用。
function reconcileActivated(
  activated: ReadonlySet<string>,
  tabs: ChatTab[],
  activeTabId: string | null,
): ReadonlySet<string> {
  const liveIds = new Set(tabs.map((tab) => tab.id));
  const stale = [...activated].some((id) => !liveIds.has(id));
  const addActive =
    activeTabId !== null &&
    liveIds.has(activeTabId) &&
    !activated.has(activeTabId);
  if (!stale && !addActive) return activated;
  const next = new Set([...activated].filter((id) => liveIds.has(id)));
  if (addActive) next.add(activeTabId);
  return next;
}

function nextHostState(
  prev: PanelHostState,
  tabs: ChatTab[],
  activeTabId: string | null,
): PanelHostState {
  return {
    tabs,
    activeTabId,
    order:
      prev.tabs === tabs ? prev.order : reconcilePanelOrder(prev.order, tabs),
    activated: reconcileActivated(prev.activated, tabs, activeTabId),
  };
}

function tabsByPanelOrder(tabs: ChatTab[], order: string[]) {
  const byId = new Map(tabs.map((tab) => [tab.id, tab]));
  return order
    .map((id) => byId.get(id))
    .filter((tab): tab is ChatTab => Boolean(tab));
}

export function ChatPanelHost({
  shown = true,
  onOpenReview,
}: {
  /** 整块对话区此刻是否摆在用户眼前（离开对话页时宿主只把它藏起来、不卸载）。 */
  shown?: boolean;
  /** 从对话工具窗跳转到审阅详情页。 */
  onOpenReview?: (id: string) => void;
} = {}) {
  const tabs = useChatTabsStore((s) => s.tabs);
  const activeTabId = useChatTabsStore((s) => s.activeTabId);
  const [hostState, setHostState] = React.useState<PanelHostState>(() => ({
    tabs,
    activeTabId,
    order: reconcilePanelOrder([], tabs),
    activated: reconcileActivated(new Set(), tabs, activeTabId),
  }));

  useToolWindowScope(tabs, activeTabId);

  let current = hostState;
  if (hostState.tabs !== tabs || hostState.activeTabId !== activeTabId) {
    current = nextHostState(hostState, tabs, activeTabId);
    setHostState(current);
  }
  const { order: panelOrder, activated } = current;

  const panelTabs = React.useMemo(
    () => tabsByPanelOrder(tabs, panelOrder),
    [panelOrder, tabs],
  );
  React.useEffect(() => {
    pruneChatPanelScrollState(new Set(tabs.map((tab) => tab.id)));
  }, [tabs]);

  // 会话终端的面板常驻在这里（不随任何会话标签卸载）：终端只在用户关标签或进程自己
  // 退出时才结束，隐藏终端工具窗、关掉 / 替换会话标签都不该杀进程。
  if (tabs.length === 0) {
    return (
      <>
        <ChatEmptyState />
        <SessionTerminalsHost />
      </>
    );
  }

  return (
    <div className="relative flex h-full min-h-0 flex-1 flex-col overflow-hidden">
      <SessionTerminalsHost />
      {panelTabs.map((t) =>
        t.meta.kind === "terminal" ? (
          <HostedTerminalPanel
            key={t.id}
            tab={t}
            active={t.id === activeTabId}
          />
        ) : t.meta.kind === "peer" ? (
          <HostedPeerPanel key={t.id} tab={t} active={t.id === activeTabId} />
        ) : activated.has(t.id) ? (
          <HostedPanel
            key={t.id}
            tab={t}
            active={t.id === activeTabId}
            shown={shown && t.id === activeTabId}
            onOpenReview={onOpenReview}
          />
        ) : (
          // 恢复后还没被点开过的对话 tab 不挂面板（启动时只有活动 tab 发请求）。
          <DormantSessionTab key={t.id} tab={t} />
        ),
      )}
    </div>
  );
}

// 工具窗布局按眼前这条对话有没有项目换右侧那一份。在绘制前换好，免得右侧先闪一下；
// 读索引行就有的 projectId，不等会话详情。还不知道属于哪边（新会话提示页、终端标签、
// 元数据没到）时保持原样。
function useToolWindowScope(tabs: ChatTab[], activeTabId: string | null) {
  const meta = tabs.find((tab) => tab.id === activeTabId)?.meta;
  const sessionId = meta?.kind === "session" ? meta.sessionId : 0;
  const projectId = useSessionMetaStore(
    (s) => s.metas.get(sessionId)?.projectId,
  );
  React.useLayoutEffect(() => {
    if (projectId === undefined) return;
    useToolWindowLayout.getState().setScope(projectId > 0 ? "project" : "free");
  }, [projectId]);
}

// 空聊天态分两档 (spec §7):
//   - 1B: 没有任何可对话 Agent → 两步引导 (先配引擎, 再开始对话; 只有第一步带跳转按钮)
//   - 1C: 已有可对话 Agent → 保留原占位, 底部补一行「N 个 Agent 未配置引擎」徽标 + 去组织架构链接
function ChatEmptyState() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const agents = useChatAgentsStore((s) => s.agents);
  const loading = useChatAgentsStore((s) => s.loading);
  const error = useChatAgentsStore((s) => s.error);

  // ChatPanelHost 在非 /chat 路由 (projects / settings / org) 也保持挂载,
  // 此时 sidebar (ChatPage) 未挂载、不会帮我们拉 agents —— 空态自己补一次
  // load (已有一轮在读时并上去), 保证两档判定数据新鲜。
  React.useEffect(() => {
    void useChatAgentsStore.getState().load();
  }, []);

  const hasChattable = agents.some((a) => a.chattable);
  const unconfiguredIds = agents
    .filter((a) => a.blockReason === "no-backend")
    .map((a) => a.id);

  // 命令面板的 chord 跟随用户绑定与平台，不写死 ⌘P。
  const shortcuts = useOptionalShortcutsContext();
  const paletteChord =
    shortcuts?.bindings.get(PALETTE_OPEN_ID) ??
    getDefaultBindings().get(PALETTE_OPEN_ID)!;
  const paletteLabel = formatChord(
    paletteChord,
    shortcuts?.platform ?? detectBrowserPlatform(),
  );

  if (!loading && !error && !hasChattable) {
    return <SetupGuide />;
  }

  return (
    <main className="content-sheet flex flex-1 flex-col items-center justify-center gap-3 px-8 text-center">
      <span className="inline-flex size-14 items-center justify-center rounded-lg bg-primary-soft">
        <Sparkles className="size-6 text-primary" aria-hidden="true" />
      </span>
      <div className="text-base font-semibold">{t("chatTabs.empty.title")}</div>
      <div className="text-xs text-muted-foreground">
        {t("chatTabs.empty.description", { chord: paletteLabel })}
      </div>
      {unconfiguredIds.length > 0 ? (
        <div className="mt-3 flex items-center gap-2 text-xs">
          <Badge
            variant="outline"
            className="bg-status-waiting-bg px-2 py-0 text-2xs text-foreground"
          >
            {t("chatTabs.empty.unconfigured.count", {
              count: unconfiguredIds.length,
            })}
          </Badge>
          <Button
            type="button"
            variant="link"
            className="h-auto px-0 text-xs"
            onClick={() => openAgentGaps(navigate, unconfiguredIds)}
          >
            {t("chatTabs.empty.unconfigured.goOrg")}
          </Button>
        </div>
      ) : null}
      <ChatShortcuts />
    </main>
  );
}

function ChatShortcuts() {
  const { t } = useTranslation();
  // kbd 文案按平台生成：有 Provider 就跟它的 platform，没有（极少数测试场景）
  // 才退回浏览器探测。绑定优先读用户重绑后的值，没有才用注册表默认值。
  const shortcuts = useOptionalShortcutsContext();
  const platform = shortcuts?.platform ?? detectBrowserPlatform();
  const chordFor = (id: string, fallback: KeyChord): KeyChord =>
    shortcuts?.bindings.get(id) ?? fallback;

  const firstTabChord = chordFor(TAB_CHIP_IDS[0], {
    mod: "primary",
    key: "1",
  });
  const lastTabChord = chordFor(TAB_CHIP_IDS[TAB_CHIP_IDS.length - 1], {
    mod: "primary",
    key: String(TAB_CHIP_IDS.length),
  });
  // macOS 习惯在区间两端都写出修饰键（⌘1..⌘9）；其它平台只在开头写一次
  // （Ctrl+1..9）。
  const firstTabLabel = formatChord(firstTabChord, platform);
  const lastTabLabel = formatChord(lastTabChord, platform);
  const tabsLabel =
    platform === "darwin"
      ? `${firstTabLabel}..${lastTabLabel}`
      : `${firstTabLabel}..${lastTabChord.key}`;
  const closeLabel = formatChord(
    chordFor(TAB_CLOSE_ID, { mod: "primary", key: "W" }),
    platform,
  );
  // 「Click」是词不是键：macOS 沿用原样的空格（⌘ Click），其它平台与
  // formatChord 一致用「+」（Ctrl+Click）。
  const clickLabel = `${formatPrimaryModifier(platform)}${
    platform === "darwin" ? " " : "+"
  }Click`;

  return (
    <div className="mt-2 flex items-center gap-3 text-xs text-muted-foreground">
      <kbd className="rounded-md bg-button-fill px-2 py-1 font-mono">
        {tabsLabel}
      </kbd>
      {t("chatTabs.empty.shortcuts.switch")}
      <kbd className="rounded-md bg-button-fill px-2 py-1 font-mono">
        {closeLabel}
      </kbd>
      {t("chatTabs.empty.shortcuts.close")}
      <kbd className="rounded-md bg-button-fill px-2 py-1 font-mono">
        {clickLabel}
      </kbd>
      {t("chatTabs.empty.shortcuts.openInNewTab")}
    </div>
  );
}

type SetupStepStatus = "current" | "waiting";

// 1B 引导清单：只在还没有成员用上引擎配置时出现（有了就换成普通空态），所以第一步总是
// 当前该做的，后面的总在等它。只描述应用确实知道的事：供应商能不能用由开跑时的派发结果
// 决定，这里不猜。
function SetupChecklist() {
  const { t } = useTranslation();

  const steps: Array<{
    id: string;
    title: string;
    description: string;
    status: SetupStepStatus;
    actionLabel: string;
    onAction?: () => void;
  }> = [
    {
      id: "backend",
      title: t("chatTabs.empty.setupGuide.backend.title"),
      description: t("chatTabs.empty.setupGuide.backend.description"),
      status: "current",
      actionLabel: t("chatTabs.empty.setupGuide.actions.configure"),
      onAction: () => openSettings("engine-profile"),
    },
    {
      id: "start",
      title: t("chatTabs.empty.setupGuide.start.title"),
      description: t("chatTabs.empty.setupGuide.start.description"),
      status: "waiting",
      actionLabel: t("chatTabs.empty.setupGuide.actions.waiting"),
    },
  ];

  return (
    <>
      {/* 标题与说明跟着清单一起渲染：步数取自 steps 数组，加减一步文案自己跟着变，
          不会像写死的「两步」那样跟实际行数对不上。Fragment 不产生额外节点，
          DOM 结构与原先一致。 */}
      <div className="text-base font-semibold">
        {t("chatTabs.empty.setupGuide.title", { count: steps.length })}
      </div>
      <div className="max-w-md text-xs text-muted-foreground">
        {t("chatTabs.empty.setupGuide.description")}
      </div>
      <div className="flex w-full max-w-lg flex-col gap-1 rounded-lg bg-field-fill p-1 text-left">
        {steps.map((step, i) => (
          <SetupChecklistRow key={step.id} index={i + 1} {...step} />
        ))}
      </div>
    </>
  );
}

/** 还没有能用的 Agent：两步引导。空白页与新建对话页共用。 */
function SetupGuide() {
  return (
    // content-sheet 自带 overflow-hidden 裁圆角；清单矮窗口下要能滚，滚动放在里面一层。
    <main className="content-sheet flex flex-1 flex-col">
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-3 overflow-auto px-8 py-10 text-center">
        <span className="inline-flex size-14 items-center justify-center rounded-lg bg-primary-soft">
          <Sparkles className="size-6 text-primary" aria-hidden="true" />
        </span>
        <SetupChecklist />
      </div>
    </main>
  );
}

function SetupChecklistRow({
  id,
  index,
  title,
  description,
  status,
  actionLabel,
  onAction,
}: {
  id: string;
  index: number;
  title: string;
  description: string;
  status: SetupStepStatus;
  actionLabel: string;
  onAction?: () => void;
}) {
  const waiting = status === "waiting";

  return (
    <div
      data-testid={`setup-step-${id}`}
      data-status={status}
      className={cn(
        "flex items-center gap-3 rounded-md px-3 py-2.5",
        waiting && "opacity-70",
      )}
    >
      <span
        aria-hidden="true"
        className={cn(
          "inline-flex size-5 shrink-0 items-center justify-center rounded-full text-2xs font-semibold",
          status === "current" &&
            "bg-status-waiting-bg text-status-waiting-text",
          waiting && "bg-button-fill text-muted-foreground",
        )}
      >
        {index}
      </span>
      <div className="min-w-0 flex-1">
        <div className="text-sm font-medium">{title}</div>
        <div className="text-xs text-muted-foreground">{description}</div>
      </div>
      <Button
        type="button"
        size="sm"
        variant={status === "current" ? "default" : "outline"}
        disabled={waiting}
        onClick={onAction}
      >
        {actionLabel}
      </Button>
    </div>
  );
}

const noop = () => {};
const noopAsync = () => Promise.resolve();

// 未挂载面板的对话 tab 仍要接住面板自己订阅的会话级旁路事件：自主续轮 / 后台
// subagent 活动轮起手时翻 running 并开流（之后由全局 ChatStreamsHost 接管），
// 轮次落定时刷新侧栏来源。转录与 notice 属于面板，首次激活挂载时从后端加载。
const DormantSessionTab = React.memo(function DormantSessionTab({
  tab,
}: {
  tab: ChatTab;
}) {
  const sessionId = tab.meta.kind === "session" ? tab.meta.sessionId : 0;
  const openStream = useChatStreamsStore((s) => s.openStream);
  useAutonomousTurnEvents({
    sessionId,
    openStream,
    setMessages: noop,
    setNotice: noop,
  });
  useTurnSettledCleanup({
    sessionId,
    setMessages: noop,
    reloadSession: noopAsync,
    onSidebarShouldReload: reloadSidebarSources,
  });
  return null;
});

const HostedPanel = React.memo(function HostedPanel({
  tab,
  active,
  shown,
  onOpenReview,
}: {
  tab: ChatTab;
  active: boolean;
  /** 当前 Tab 且对话区可见；面板里的浮层据此收起。 */
  shown: boolean;
  onOpenReview?: (id: string) => void;
}) {
  const sid = tab.meta.kind === "session" ? tab.meta.sessionId : 0;
  const isNewTab = tab.meta.kind === "new";
  const newAgentId = tab.meta.kind === "new" ? tab.meta.agentId : 0;
  const newProjectId = tab.meta.kind === "new" ? tab.meta.projectId : 0;
  const newSeed = tab.meta.kind === "new" ? tab.meta.seed : undefined;
  const agents = useChatAgentsStore((s) => s.agents);
  const agentsLoading = useChatAgentsStore((s) => s.loading);
  const agentsError = useChatAgentsStore((s) => s.error);
  const agent = isNewTab
    ? (agents.find((a) => a.id === newAgentId) ?? null)
    : null;
  // 选定过 Agent 之后它才被删掉：不替用户换人，也不收走写到一半的内容。
  const [hadAgent, setHadAgent] = React.useState(false);
  if (agent && !hadAgent) setHadAgent(true);
  const agentUndecided = isNewTab && !agent && !hadAgent;
  const noUsableAgent =
    agentUndecided &&
    !agentsLoading &&
    !agentsError &&
    !agents.some((a) => a.chattable);
  const setNewSessionSelection = useChatTabsStore(
    (s) => s.setNewSessionSelection,
  );
  const handleNewSessionSelect = React.useCallback(
    (selection: NewSessionSelection) =>
      setNewSessionSelection(tab.id, selection),
    [setNewSessionSelection, tab.id],
  );
  const resolveNewTab = useChatTabsStore((s) => s.resolveNewTab);
  const closeTab = useChatTabsStore((s) => s.closeTab);
  const openPeerTab = useChatTabsStore((s) => s.openPeerTab);
  const newSessionContext = React.useMemo(
    () => (isNewTab ? { projectId: newProjectId } : undefined),
    [isNewTab, newProjectId],
  );
  const seedIssueId = newSeed?.issueId;
  const handleSessionCreated = React.useCallback(
    (newSid: number) => {
      resolveNewTab(tab.id, newSid);
      // 看板任务「开始会话」：会话在首条消息发出时才建成，关联也在此刻才建立。
      if (seedIssueId) void linkSessionToIssue(newSid, seedIssueId);
    },
    [resolveNewTab, seedIssueId, tab.id],
  );
  // R18 桌面派发：新建会话派到另一台桌面端成功后，关掉新建 Tab 并打开 Peer Tab。
  const handlePeerSessionCreated = React.useCallback(
    (peer: {
      fingerprint: string;
      conversationId: string;
      title: string;
      deviceName: string;
    }) => {
      closeTab(tab.id);
      openPeerTab({
        fingerprint: peer.fingerprint,
        conversationId: peer.conversationId,
        title: peer.title,
        deviceName: peer.deviceName,
      });
    },
    [closeTab, openPeerTab, tab.id],
  );
  const handleSessionDeleted = React.useCallback(
    () => closeTab(tab.id),
    [closeTab, tab.id],
  );
  const handleSidebarShouldReload = React.useCallback(() => {
    // 统一信号: 让对话页 (chat-agents-store) 与会话索引
    // (session-index-store 已加载的 scope) 两条来源都同步刷新。新建会话 /
    // 删除会话 / 改标题 / turn 结束等 RPC 完成都走这里, 不必等下次
    // mount。两个 store 各自 inflight dedup, 调用安全。
    reloadSidebarSources();
  }, []);

  // 每次该 Tab 从隐藏切到 active(包括 tab-strip 单击、overflow menu、⌘1..⌘9、
  // cmd+click 新开后激活、closeTab 后自动激活相邻 tab),把焦点交回 TipTap 输入框。
  // ProseMirror contenteditable 支持原生 .focus(),光标停在上次位置即可,不需要
  // 强行跳到末尾。
  const wrapperRef = React.useRef<HTMLDivElement>(null);
  const prevActiveRef = React.useRef<boolean | null>(null);
  React.useEffect(() => {
    const prev = prevActiveRef.current;
    prevActiveRef.current = active;
    if (!active || prev === true) return;
    const editor = wrapperRef.current?.querySelector<HTMLElement>(
      "[contenteditable='true']",
    );
    if (!editor) return;
    // 用 microtask 等 display:none → flex 切换完, Radix 菜单 / popover 关闭时
    // 的焦点夺回也已让出,再 focus 才能稳稳落到编辑器上。
    const id = window.setTimeout(() => editor.focus(), 0);
    return () => window.clearTimeout(id);
  }, [active]);

  return (
    <div
      ref={wrapperRef}
      data-tab-id={tab.id}
      data-active={active}
      aria-hidden={!active}
      className={panelFrameClassName(active)}
    >
      {agentUndecided ? (
        <ResolveNewSessionAgent
          agentId={newAgentId}
          projectId={newProjectId}
          onSelect={handleNewSessionSelect}
        />
      ) : null}
      {noUsableAgent ? (
        <SetupGuide />
      ) : (
        <PanelShownContext.Provider value={shown}>
          <ChatPanel
            active={active}
            scrollStateKey={tab.id}
            sessionId={sid}
            onOpenReview={onOpenReview}
            newSessionAgent={isNewTab ? agent : null}
            onNewSessionSelect={isNewTab ? handleNewSessionSelect : undefined}
            newSessionContext={newSessionContext}
            newSessionSeed={newSeed}
            onSessionCreated={handleSessionCreated}
            onPeerSessionCreated={handlePeerSessionCreated}
            onSessionDeleted={handleSessionDeleted}
            onSidebarShouldReload={handleSidebarShouldReload}
          />
        </PanelShownContext.Provider>
      )}
    </div>
  );
});

// xterm 整棵树只在出现终端标签时才拉；失败时由 lazyView 的边界显示重试。
const TerminalPanel = lazyView(
  () =>
    import("@agentre-hub/agentre-ui/terminal").then((m) => ({
      default: m.TerminalPanel,
    })),
  { overlay: true },
);

const HostedTerminalPanel = React.memo(function HostedTerminalPanel({
  tab,
  active,
}: {
  tab: ChatTab;
  active: boolean;
}) {
  const closeTab = useChatTabsStore((s) => s.closeTab);
  const meta = tab.meta as Extract<TabKind, { kind: "terminal" }>;
  const handleClose = React.useCallback(
    () => closeTab(tab.id),
    [closeTab, tab.id],
  );
  // 断线后「新开终端」:同一项目 / 设备起一个全新标签;旧标签留着看输出,由用户关。
  const openTerminal = useChatTabsStore((s) => s.openTerminal);
  const handleNewTerminal = React.useCallback(
    () => openTerminal(meta.projectId, meta.deviceId),
    [openTerminal, meta.projectId, meta.deviceId],
  );

  return (
    <div
      data-tab-id={tab.id}
      data-active={active}
      aria-hidden={!active}
      className={panelFrameClassName(active)}
    >
      <TerminalPanel
        terminalID={meta.terminalId}
        projectId={meta.projectId}
        deviceId={meta.deviceId}
        active={active}
        attach={meta.attach}
        onClose={handleClose}
        onNewTerminal={handleNewTerminal}
      />
    </div>
  );
});

// HostedPeerPanel 承载一枚远端桌面会话 Peer Tab（R19）：attach/pull/live 由
// peer-session-store 管理，关闭 Tab 只 detach 本端接入、不删除对端会话。
const HostedPeerPanel = React.memo(function HostedPeerPanel({
  tab,
  active,
}: {
  tab: ChatTab;
  active: boolean;
}) {
  const closeTab = useChatTabsStore((s) => s.closeTab);
  const meta = tab.meta as Extract<TabKind, { kind: "peer" }>;
  const handleClose = React.useCallback(
    () => closeTab(tab.id),
    [closeTab, tab.id],
  );

  return (
    <div
      data-tab-id={tab.id}
      data-active={active}
      aria-hidden={!active}
      className={panelFrameClassName(active)}
    >
      <PeerPanel
        fingerprint={meta.fingerprint}
        conversationId={meta.conversationId}
        title={tab.title ?? ""}
        deviceName={meta.deviceName}
        active={active}
        onClose={handleClose}
      />
    </div>
  );
});

function panelFrameClassName(active: boolean): string {
  const base = "h-full min-h-0 flex-1 flex-col";
  if (active) return `${base} relative z-10 flex`;
  // 隐藏面板加 content-visibility:hidden：保持 display:flex（不触发 display:none 契约变化），
  // 同时让 WebKit 跳过隐藏面板的布局/绘制与 PositionIterator 逐字符回扫。
  return `${base} invisible pointer-events-none absolute inset-0 z-0 flex overflow-hidden [content-visibility:hidden]`;
}

/**
 * 新建对话页的 Agent 还没定下来（入口没点名、名单没到，或点名的已经没了）：名单到位后
 * 按初始选择规则补上，之后就不再挂着。已经选定过又被删掉的不走这里替用户换。
 */
function ResolveNewSessionAgent({
  agentId,
  projectId,
  onSelect,
}: {
  agentId: number;
  projectId: number;
  onSelect: (selection: NewSessionSelection) => void;
}) {
  const agents = useChatAgentsStore((s) => s.agents);
  const reloadAgents = useChatAgentsStore((s) => s.reload);
  const { tree, loaded } = useProjectTree();
  const memberIds = useProjectMemberIds(projectId);
  // 点名的 Agent 可能只是名单还没同步到：先重读一次，读完仍没有才换下一条规则。
  const [fresh, setFresh] = React.useState(false);
  React.useEffect(() => {
    let cancelled = false;
    void reloadAgents().then(() => {
      if (!cancelled) setFresh(true);
    });
    return () => {
      cancelled = true;
    };
  }, [reloadAgents]);
  React.useEffect(() => {
    if (!fresh || !loaded || memberIds === null) return;
    const picked = pickNewConversation({
      entry: {
        agentId: agentId || undefined,
        projectId: projectId || undefined,
      },
      recents: loadRecentCombos(),
      agents: newConversationAgents(agents),
      projects: newConversationProjects(tree),
      memberIds,
    });
    if (picked) onSelect(picked);
  }, [agentId, agents, fresh, loaded, memberIds, onSelect, projectId, tree]);
  return null;
}
