import * as React from "react";
import { Folder } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useShallow } from "zustand/react/shallow";
import {
  ComposerOptionsButton,
  ContextMeter,
  fallbackPermissionModeMetaUI,
  MachineOfflineBanner,
  MachineRemovedBanner,
  normalizePermissionMode,
  PERMISSION_MODE_META_UI,
  PermissionModePill,
  QueuedMessagesBar,
  prepareTranscriptShrink,
  resolveTextOnlyModelName,
  SessionLocationProvider,
  TooltipProvider,
  TranscriptJumpControl,
  TranscriptPortsProvider,
  TranscriptSkeleton,
  type ChatComposerDraft,
  type FillComposerInput,
  type PickerEngineSection,
  type ReasoningEffortValue,
  useTranscriptScroll,
  useVisibleMessageId,
} from "@agentre-hub/agentre-ui";

import { useCCUsage } from "@/hooks/use-cc-usage";
import { useChatSession } from "@/hooks/use-chat-session";
import { useProjectTree } from "@/hooks/use-project-tree";
import { reasonToDisplayStatus } from "@/lib/attention-display";
import { parseCodedError } from "@/lib/app-error";
import { splitErrorDetail } from "@/lib/error-detail";
import { toast } from "sonner";
import {
  findProjectColorToken,
  findProjectPath,
  projectChain,
} from "@/lib/project-chain";
import {
  countPendingBelow,
  formatCompactRelativeTime as relativeTime,
} from "@agentre-hub/agentre-ui";
import { cn } from "@agentre-hub/agentre-ui";
import { useActiveChatActionsStore } from "@/stores/active-chat-actions-store";
import { useSessionAttention } from "@/stores/attention-store";
import { useClearedBackgroundTasksStore } from "@/stores/cleared-background-tasks-store";
import {
  useChatStreamsStore,
  useSessionLiveBlocks,
} from "@/stores/chat-streams-store";
import {
  useChatTabsStore,
  type NewSessionSeed,
  type NewSessionSelection,
} from "@/stores/chat-tabs-store";
import {
  useQueuedMessagesStore,
  type QueuedMessage,
} from "@/stores/queued-messages-store";
import { useSessionConnectionState } from "@/stores/session-conn-store";
import { usePromptSuggestionStore } from "@/stores/prompt-suggestion-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionReadStore } from "@/stores/session-read-store";
import { useSessionRoot } from "@/stores/session-root-store";

import {
  useBackendCapabilities,
  useSessionCapabilities,
} from "./capability/use-capabilities";
import {
  ChatComposer,
  QuotaMeter,
  type ChatComposerHandle,
  type ChatTranscriptHandle,
} from "./chat";
import { ChatContextToolWindows } from "./chat-context-sidebar";
import {
  mintReviewFocusNonce,
  resolveReviewMessageTarget,
  useSessionConversation,
} from "./chat-context-sidebar/review-tool-window";
import { useFilePreviewTabsStore } from "@/stores/file-preview-tabs-store";
import { useToolWindowLayout } from "@/stores/tool-window-layout-store";
import type {
  ParsedReviewMessage,
  ReviewSideFocusTarget,
} from "@agentre-hub/agentre-ui";
import { ChatPanelHeader } from "./chat-panel/chat-panel-header";
import { ChatPanelConfirmDialogs } from "./chat-panel/confirm-dialogs";
import { supportsCopyLaunchCommand } from "./chat-panel/launch-command";
import type { ChatPanelNotice } from "./chat-panel/notice";
import { ChatPanelNoticeAlert } from "./chat-panel/notice-alert";
import { SessionLoadError } from "./chat-panel/session-load-error";
import { UnsavedTurnNotice } from "./chat-panel/unsaved-turn-notice";
import { toLinkRoots } from "./transcript-ports-desktop";
import { LiveChatTranscript } from "./chat-panel/live-transcript";
import {
  useLiveBlocksByMessage,
  usePanelStreamSummary,
} from "./chat-panel/use-panel-stream-summary";
import { useAutonomousTurnEvents } from "./chat-panel/use-autonomous-turn-events";
import { useChatActions } from "./chat-panel/use-chat-actions";
import { useSessionTranscriptPorts } from "./chat-panel/use-session-transcript-ports";
import { useLocalCommandLauncher } from "./chat-panel/use-local-command-launcher";
import { useTranscriptCatchUp } from "./chat-panel/use-transcript-catchup";
import { usePlanActionStarted } from "./chat-panel/use-plan-action-started";
import { useProviderChangeReload } from "./chat-panel/use-provider-change-reload";
import { useTurnSettledCleanup } from "./chat-panel/use-turn-settled-cleanup";
import { useMessageActions } from "./chat-panel/use-message-actions";
import { LiveChatRailSummary } from "./editor-split/chat-rail";
import {
  EditorSplit,
  EditorSplitFileActions,
} from "./editor-split/editor-split";
import { useEditorSplit } from "./editor-split/use-editor-split";
import { FilePreviewPanel } from "./file-preview/file-preview-panel";
import { computeComposerContextUsage } from "./chat-panel-context-usage";
import { deriveComposerCapabilities } from "./chat-panel/composer-capabilities";
import { usePermissionMode } from "./permission-mode";
import { ProviderPill, useProviderPill } from "./model-pill";
import {
  ReasoningEffortPill,
  useReasoningEffortPill,
} from "./reasoning-effort";
import {
  NewSessionDeviceHost,
  type NewSessionTarget,
} from "./chat-panel/new-session-device-host";
import {
  NewSessionPickers,
  NewSessionRecents,
} from "./chat-panel/new-session-pickers";
import { useEngineProfiles } from "./chat-panel/use-engine-profiles";
import { draftFollowValues } from "./chat-panel/draft-follow-values";
import { deriveBackgroundTasks } from "./background-tasks/derive";
import type { BackgroundTask, SessionProcess } from "./background-tasks/types";
import { useSessionProcesses } from "./background-tasks/use-session-processes";
import { openWebPreview } from "./tool-windows/web-preview-store";
import { usePanelShown } from "./chat-panel/panel-shown";
import { deriveTaskProgress } from "./task-progress/derive";
import { TaskProgressBar } from "./task-progress/task-progress-bar";
import type { AgentColor, AgentStatus } from "./types";
import { agentIconColorClassName } from "./types";

import {
  GenerateChatSessionTitle,
  KillSessionProcess,
  MarkChatSessionRead,
  OpenSessionProcessPort,
  StopBackgroundTask,
  StopChatMessage,
} from "../../../wailsjs/go/app/App";
import { BrowserOpenURL } from "../../../wailsjs/runtime/runtime";
import type { chat_svc } from "../../../wailsjs/go/models";

type ChatAgentItem = chat_svc.ChatAgentItem;

const EMPTY_CLEARED: string[] = [];
const EMPTY_QUEUED: QueuedMessage[] = [];
// 无分叉资格时的空集合同一身份（测试里 mock 的 useChatSession 可能不提供这一项）。
const EMPTY_FORKABLE_MESSAGE_IDS: ReadonlySet<number> = new Set();
// caps 未到位时的占位 meta。模块级常量:内联字面量每次渲染都是新身份,会让
// usePermissionMode 的重置 effect 每次都跑、cycleMode 每次都换身份。
const EMPTY_PERMISSION_MODE_META = {
  allowedModes: [] as string[],
  defaultMode: "",
  switchableDuringTurn: false,
  order: [] as string[],
};

// ── composer 的 props 身份 ───────────────────────────────────────────────────
// ChatPanel 订阅本会话的流,随每个文字 delta 重渲染(转录区要它)。composer 是 memo
// 的,只要递给它的 props 身份不变,它和里面的编辑器就不跟着重渲染。下面两个小工具
// 用来把「每次渲染新建、值却没变」的东西压回同一个身份。

/** 身份恒定的回调,调用时总是转给最近一次渲染传进来的那个 fn(不会读到旧闭包)。 */
function useLatestCallback<A extends unknown[], R>(
  fn: (...args: A) => R,
): (...args: A) => R {
  const ref = React.useRef(fn);
  React.useLayoutEffect(() => {
    ref.current = fn;
  });
  return React.useCallback((...args: A) => ref.current(...args), []);
}

/** 与上一次浅比相等时沿用上一次的对象(借 zustand 的 useShallow:按浅比记住上次结果)。 */
function useShallowStable<T>(value: T): T {
  return useShallow((v: T) => v)(value);
}

// ─── ChatPanel ───────────────────────────────────────────────────────────────

type NewSessionContext = {
  /** 新建会话挂到此项目。0 = 自由会话。*/
  projectId?: number;
};

type ChatPanelProps = {
  /** 当前要渲染的会话；0 = 新建对话页（见下两项）或空态。*/
  sessionId: number;
  /** sessionId=0 时将要对话的 Agent，首发 RPC 后建立新会话。*/
  newSessionAgent?: ChatAgentItem | null;
  /**
   * 新建对话页里改选 Agent / 项目。给了它，Agent 还没选定（名单没到、取失败）时也照样
   * 显示这一页：可以先写，选定后再发。
   */
  onNewSessionSelect?: (selection: NewSessionSelection) => void;
  /** 新建对话页里草稿从无到有、从有到无时回调。*/
  onNewDraftChange?: (hasDraft: boolean) => void;
  /** 新建对话页下半（空白页的待处理卡片）：开始写字就收起，清空后再出现。*/
  newConversationBelow?: React.ReactNode;
  /** 新建会话时附加的项目上下文。仅 sessionId=0 路径生效。*/
  newSessionContext?: NewSessionContext;
  /** 新建会话的预填 / 预选（看板任务「开始会话」）；缺省 = 全部走新建会话的默认。*/
  newSessionSeed?: NewSessionSeed;
  /** 新会话首发成功后回调，父级用来同步 selectedSessionId/agentId。*/
  onSessionCreated?: (sessionId: number, agentId: number) => void;
  /** 新建会话派到一台远端桌面端（R18）成功后回调，父级关掉新建 Tab 并打开 Peer Tab。*/
  onPeerSessionCreated?: (peer: {
    fingerprint: string;
    // 派到远端桌面端的那条对话按 conversation_id 寻址，不是本机 chat_sessions.id。
    conversationId: string;
    title: string;
    deviceName: string;
  }) => void;
  /** 会话被删除或加载失败时回调，父级清掉选中状态。*/
  onSessionDeleted?: () => void;
  /** 任何会让父级列表（Agent / 项目）需要刷新的 RPC 成功后调一次。*/
  onSidebarShouldReload?: () => void;
  /** 标题上方的小字 meta，比如 "📂 Agentre / backend / sess-142"。*/
  headerTopline?: React.ReactNode;
  /** sessionId=0 且未提供 newSessionAgent 时的空态。*/
  emptyState?: React.ReactNode;
  /** 该 ChatPanel 当前是否是可见的 tab；用于在切回时补一次"跟随到底"。默认 true。*/
  active?: boolean;
  /** 当前 mounted tab 的稳定 id。用于跨路由 remount 恢复滚动；关闭 tab 后新 id 不复用。*/
  scrollStateKey?: string;
  /** 从「变更」工具窗发起或打开已有审阅时的导航回调。*/
  onOpenReview?: (id: string) => void;
  /** 会话处于只读或已归档态：界面插件不能发消息，插件页面不能写，仍可查看。*/
  readOnly?: boolean;
};

function ChatPanel({
  sessionId,
  newSessionAgent,
  onNewSessionSelect,
  onNewDraftChange,
  newConversationBelow,
  newSessionContext,
  newSessionSeed,
  onSessionCreated,
  onPeerSessionCreated,
  onSessionDeleted,
  onSidebarShouldReload,
  headerTopline,
  emptyState,
  active = true,
  scrollStateKey,
  onOpenReview,
  readOnly = false,
}: ChatPanelProps) {
  const { t } = useTranslation();
  // 流式状态(streams / queuedBySession / liveBlocks ...)全部托管在跨路由长存的
  // zustand store 里。ChatPanel 只做「读 + 派发」,不再持有状态副本,这样切到其它路由
  // 再切回来时,store 里累积的 liveDelta / liveBlocks / queued 都能直接还原。
  const openStream = useChatStreamsStore((s) => s.openStream);
  // 面板只订阅主轮次流的会话级读数(进度条 / typing indicator / 停止按钮),文字 delta
  // 不改变它们 —— 面板(头部 / 工具窗外壳 / composer)因此不随每个 delta 重渲染。逐帧
  // 的流式正文由 LiveChatTranscript 自己订阅。后台 subagent 活动流不是一轮在跑
  // (LiveStream.background),不参与。
  const { streaming, liveUsage, liveContextWindow, liveCompacting } =
    usePanelStreamSummary(sessionId);
  const currentQueued = useQueuedMessagesStore(
    (s) => s.queuedBySession.get(sessionId)?.items ?? null,
  );
  // 回合收尾时没送达、等用户处置的排队条目。
  const droppedItems = useQueuedMessagesStore(
    (s) => s.droppedBySession.get(sessionId) ?? null,
  );
  const [notice, setNotice] = React.useState<ChatPanelNotice | null>(null);
  // 新会话「在哪台设备上跑」与「这次改用」的引擎配置（规格 2026-11-25「会话」）：只在空
  // 会话态生效的瞬态选择，随首发 Send 透传（SendRequest.ExecDevice / EngineProfileID）。
  // 看板任务的种子点名了就从它起手。每个 tab 独立的 ChatPanel 实例随 tab 重新挂载，不必
  // 手动按 agent / session 重置。
  const [manualDevice, setManualDevice] = React.useState(
    newSessionSeed?.execDevice ?? "",
  );
  const [engineOverride, setEngineOverride] = React.useState(
    newSessionSeed?.engineProfileId ?? 0,
  );
  // 设备芯片报上来的派发结果：undefined = 还没算出来（不拦发送），null = 所有设备都不
  // 通过（禁用发送），否则是选中的设备与所用引擎配置。
  const [newSessionTarget, setNewSessionTarget] = React.useState<
    NewSessionTarget | null | undefined
  >(undefined);
  // 设备芯片的参数变了、新方案还没回来：手里的派发结果是旧参数算的，先拦住发送。
  const [newSessionTargetPending, setNewSessionTargetPending] =
    React.useState(false);
  // 新建对话页（规格 2026-12-23-home-redesign）：首发前的样子，发出后原地变成对话。
  const isNewConversation =
    !sessionId && Boolean(newSessionAgent || onNewSessionSelect);
  // 换了 Agent：换用的引擎配置与派发结果都是给上一个 Agent 的，不再成立；手动选的设备
  // 留着，由派发重算时判断还能不能用。
  const [draftAgentId, setDraftAgentId] = React.useState(
    newSessionAgent?.id ?? 0,
  );
  if (
    isNewConversation &&
    newSessionAgent &&
    newSessionAgent.id !== draftAgentId
  ) {
    setDraftAgentId(newSessionAgent.id);
    if (draftAgentId > 0) {
      setEngineOverride(0);
      setNewSessionTarget(undefined);
    }
  }
  // 输入框底栏里放 Agent / 项目 / 设备芯片的那一格（芯片用 portal 画进来）。
  const [chipSlot, setChipSlot] = React.useState<HTMLElement | null>(null);
  // 换到不收图片的 Agent 时图片仍留在草稿里，只是先拦住发送。
  const [draftHasImages, setDraftHasImages] = React.useState(false);
  const [hasNewDraft, setHasNewDraft] = React.useState(false);
  const handleNewDraftChange = React.useCallback(
    (draft: ChatComposerDraft) => {
      const hasImages = draft.images.length > 0;
      const hasDraft = hasImages || draft.text !== "";
      setDraftHasImages(hasImages);
      setHasNewDraft(hasDraft);
      onNewDraftChange?.(hasDraft);
    },
    [onNewDraftChange],
  );

  const {
    session,
    messages,
    setMessages,
    loading: sessionLoading,
    error: sessionError,
    reload: reloadSession,
    forkableMessageIds = EMPTY_FORKABLE_MESSAGE_IDS,
    forkableUntilNextTurnIds = EMPTY_FORKABLE_MESSAGE_IDS,
    hasEarlierBlocks,
    loadingEarlierBlocks,
    loadEarlierBlocks,
  } = useChatSession(sessionId, {
    mayReleaseHistory: () => prepareTranscriptShrink(scrollStateKey),
  });
  useProviderChangeReload(reloadSession);
  // 面板真正在屏幕上可见：切到其它 Tab 或切离 /chat 路由（外层 display:none）时均为 false。
  const panelShown = usePanelShown();
  // 编辑区分屏（spec「编辑区与文件」）：会话开着文件时对话 | 文件 两栏；文件占满时
  // 内容页缩成左侧窄栏——头部让位、转录收起（不卸载），换成「最后一条用户消息 +
  // 正在执行的动作」，输入框还是原来那一个（同一个实例，草稿不丢）。
  const fileFull = useEditorSplit(session?.id ?? 0).layout === "file-full";
  // 转录收起期间按「不在前台」处理（隐藏 tab、路由 display:none 收起、文件占满同一条路）：
  // 虚拟器卸载可见行并冻住滚动几何，避免 display:none 触发 0px 测量污染行高缓存；
  // 还原时由 active 翻回 true 的那一跳恢复滚动位置。
  const transcriptShown = active && panelShown && !fileFull;
  // ChatComposer 命令式句柄:doSend 失败时用它恢复草稿（restoreDraft）/ 丢弃草稿
  // （clearDraft）。ChatComposer 内部已清空输入框,不恢复用户刚打的内容会永久丢失。
  const composerRef = React.useRef<ChatComposerHandle>(null);
  const composerColumnRef = React.useRef<HTMLDivElement>(null);
  /**
   * 新建对话页选完 Agent、项目或设备：接着写，不停在选择按钮上（再按空格会又打开它）。
   * 当场聚焦：编辑器自己的聚焦命令晚一帧，会关掉这期间又打开的选择列表。
   */
  const focusComposer = React.useCallback(
    () =>
      composerColumnRef.current
        ?.querySelector<HTMLElement>("[contenteditable='true']")
        ?.focus(),
    [],
  );
  // 分叉成功打开的新 tab 一进来就能打字（spec 2026-12-04「分叉流程」3）：chat-tabs
  // store 给这条会话记过一条一次性的「打开后聚焦输入框」请求，本次挂载读一次就消费掉。
  // 用 state 初值而不是订阅，是因为请求只对“挂载这一下”有意义：之后 Composer 的
  // autoFocusOnMount 翻回去不该触发任何动作，重挂载（关掉再从侧栏打开）也不该再抢焦点。
  const [focusComposerOnMount] = React.useState(
    () =>
      sessionId > 0 &&
      useChatTabsStore.getState().pendingComposerFocusSessionId === sessionId,
  );
  React.useEffect(() => {
    if (focusComposerOnMount) {
      useChatTabsStore.getState().consumeComposerFocus(sessionId);
    }
  }, [focusComposerOnMount, sessionId]);
  // 发送 RPC 在途时禁用发送按钮并显示 spinner。
  const [sendInFlight, setSendInFlight] = React.useState(false);
  const [titleRegenerating, setTitleRegenerating] = React.useState(false);

  const rawPromptSuggestion = usePromptSuggestionStore((s) =>
    sessionId > 0 ? (s.suggestions.get(sessionId) ?? null) : null,
  );
  const handleDismissPromptSuggestion = React.useCallback(() => {
    if (sessionId > 0) {
      usePromptSuggestionStore.getState().clearSuggestion(sessionId);
    }
  }, [sessionId]);

  const { reason: attentionReason } = useSessionAttention(sessionId);

  // 自主续轮(后台任务完成后 CLI 自己跑的一轮)与后台 subagent 活动轮的会话级旁路
  // 订阅整块住在 useAutonomousTurnEvents 里。
  useAutonomousTurnEvents({
    sessionId,
    openStream,
    setMessages,
    setNotice,
  });

  // ── 内部派生 breadcrumb（从 session.projectId + useProjectTree）──
  const { tree } = useProjectTree();
  const sessionProjectId = session?.projectId ?? 0;
  const currentSessionId = session?.id ?? 0;
  // 种子带的工作目录是入口给的：页内改选了别的项目，就以那个项目的目录为准。
  const newSessionProjectId = newSessionContext?.projectId ?? 0;
  const [entryProjectId] = React.useState(newSessionProjectId);
  const newSessionCwd =
    sessionId === 0 &&
    (newSessionProjectId === 0 || newSessionProjectId === entryProjectId)
      ? (newSessionSeed?.cwd ?? "")
      : "";
  const composerCwd = React.useMemo(
    () =>
      session?.cwd ||
      findProjectPath(tree, newSessionProjectId) ||
      newSessionCwd,
    [newSessionCwd, newSessionProjectId, session?.cwd, tree],
  );
  const newSessionProjectName = React.useMemo(
    () =>
      newSessionProjectId > 0
        ? projectChain(tree, newSessionProjectId).join(" / ")
        : "",
    [newSessionProjectId, tree],
  );
  const derivedTopline = React.useMemo(() => {
    if (currentSessionId <= 0) return null;
    const sessionIDNode = (
      <span className="text-muted-foreground">sess-{currentSessionId}</span>
    );
    if (sessionProjectId <= 0) return sessionIDNode;
    const chain = projectChain(tree, sessionProjectId);
    if (chain.length === 0) return sessionIDNode;
    const projectIconColorClass = agentIconColorClassName(
      findProjectColorToken(tree, sessionProjectId),
    );
    return (
      <span className="inline-flex items-center gap-1.5">
        <Folder
          className={cn("size-3", projectIconColorClass)}
          aria-hidden="true"
        />
        <span className="text-foreground">{chain.join(" / ")}</span>
        <span className="text-muted-foreground">·</span>
        {sessionIDNode}
      </span>
    );
  }, [tree, sessionProjectId, currentSessionId]);

  // 持久化的会话加载失败不再静默关闭 tab:改为在转录区渲染错误卡（Retry / Close），
  // 由用户决定去留。真正的删除流（confirmDelete）才调 onSessionDeleted。

  // ── Transcript 滚动跟随 ──
  // 滚动几何(贴底跟随意图 / 折叠恢复守卫 / 快照存取 / 回到底部 / 下面还有 N 轮)整块
  // 住在共享包的 useTranscriptScroll 里 —— 那是纯 DOM 工作,不认 Wails 也不认 store。
  // 这里只留转录渲染器的句柄。
  const transcriptHandleRef = React.useRef<ChatTranscriptHandle>(null);

  // 宿主只递 tab / 活跃态 / 消息进去,并把锚点恢复转交给转录渲染器(只有虚拟器知道某条
  // 消息此刻落在哪一行)。流式增量的贴底不走 liveRevision(那要面板随每个 delta 重渲染),
  // 由订阅流的 LiveChatTranscript 在提交后调 followLiveContent。
  const {
    bottomVisibleId,
    followBottom: followTranscriptBottom,
    followLiveContent,
    onScroll: handleTranscriptScroll,
    scrollElement: transcriptElement,
    scrollRef: transcriptRef,
    scrollToBottom: handleBackToBottom,
    setScrollElement: setTranscriptNode,
    showBackToBottom,
    turnsBelow,
  } = useTranscriptScroll({
    active: transcriptShown,
    messages,
    scrollToAnchor: (anchorId, anchorOffset, anchorRowKey) =>
      transcriptHandleRef.current?.scrollToAnchor(
        anchorId,
        anchorOffset,
        anchorRowKey,
      ) ?? false,
    sessionId,
    tabKey: scrollStateKey,
  });
  // 右侧 outline 高亮联动：跟踪 transcript 当前视野焦点对应的 message id。
  const visibleMessageId = useVisibleMessageId(transcriptRef);
  const parsedActiveMessageId =
    visibleMessageId != null ? Number(visibleMessageId) : NaN;
  const activeMessageId =
    Number.isFinite(parsedActiveMessageId) && parsedActiveMessageId > 0
      ? parsedActiveMessageId
      : null;
  // 全部在流的 liveBlocks 拍平 —— 后台任务面板 / task-progress 是**会话级**视图,
  // 用户轮和后台流里起的任务都要收进来。
  // 只订阅块集合:文字 delta 不改变它,下面的会话级派生因此不随每帧重扫。
  const allLiveBlocks = useSessionLiveBlocks(sessionId);
  // 逐条在流的块集合(同样不随文字 delta 变),给下面的「N 项待处理」按消息定位。
  const liveBlocksByMessage = useLiveBlocksByMessage(sessionId);
  // 回到底部药丸的「N 项待处理」:视口下沿之后仍未决的审批 / 提问,按活状态现算,
  // 与补齐(catch-up)无关。
  const pendingBelow = React.useMemo(
    () =>
      showBackToBottom
        ? countPendingBelow(
            [
              ...messages,
              // 在流消息的 liveBlocks 与持久化块按 requestId 去重(同一张卡可能两处都有)。
              ...Array.from(liveBlocksByMessage, ([id, blocks]) => ({
                id,
                blocks,
              })),
            ],
            bottomVisibleId,
          )
        : 0,
    [bottomVisibleId, liveBlocksByMessage, messages, showBackToBottom],
  );
  // 连接态是会话级的(不挂在某条流上),由 ChatStreamsHost 订阅 chat:conn:<sid> 写入。
  // 断连期间会话仍然是「运行中」—— 这里只换活信号的形态,不碰 agentStatus。
  const reconnecting = useSessionConnectionState(sessionId) === "reconnecting";

  // CLI mode 控件：claudecode 使用 permission mode，codex 使用 collaboration
  // mode 的 default/plan 子集。DB 是 source-of-truth；新会话还没有 sessionId
  // 时先保存在本地 state，首发 Send payload 会把 mode 写入新 session 行。
  // 空会话态以派发所用引擎配置的运行时为准（设备芯片报上来），caps / pill 与 Send 都跟随
  // 它；还没算出来时先用成员行上的后端类型。
  const newSessionBackendType =
    newSessionTarget?.backendType || (newSessionAgent?.backendType ?? "");
  const activeBackendType = session?.backendType ?? newSessionBackendType;

  // Claude Code OAuth 配额 HUD:仅 claudecode backend 显示。device 维度优先 session
  // (已存在的会话);新会话以设备芯片选中的那台为准(还没算出来时按本机)。
  const activeDeviceID =
    session?.deviceID ?? (newSessionTarget ? newSessionTarget.deviceId : "");
  // 本地命令那一族(起停 PTY、命令卡结算、命令历史检索范围、未首发会话的惰性建会
  // 话)整块住在 useLocalCommandLauncher 里。
  const {
    localCommandHistoryScope,
    handleLocalCommandModeChange,
    handleStopLocalCommand,
    runLocalCommand,
  } = useLocalCommandLauncher({
    sessionId,
    session,
    newSessionAgent,
    newSessionProjectId: newSessionContext?.projectId,
    composerCwd,
    onSessionCreated,
    onSidebarShouldReload,
    setNotice,
  });
  const activeDeviceName =
    session?.deviceName ??
    (newSessionTarget ? newSessionTarget.deviceName : "");
  const quotaDeviceLabel = activeDeviceID
    ? activeDeviceName || `device #${activeDeviceID}`
    : t("chatPanel.localDevice");
  // caps 来自后端 runtime 的 Capabilities — UI 不再按 backendType 硬分支。
  // 已有 session 走 GetSessionCapabilities;新对话(sessionId<=0)按
  // newSessionBackendType 走 GetBackendCapabilities — 这样 PermissionModePill
  // 在新对话首发前就能正确渲染并落定 backend 预设的 defaultPermissionMode。改选
  // 设备或引擎配置后 newSessionBackendType 跟随实际后端，caps 也随之更新。
  const { caps: sessionCaps, reload: reloadSessionCaps } =
    useSessionCapabilities(sessionId > 0 ? sessionId : undefined, streaming);
  const loadDelivery = React.useCallback(
    async () => (await reloadSessionCaps())?.delivery ?? null,
    [reloadSessionCaps],
  );
  const { caps: backendCaps } = useBackendCapabilities(
    sessionId > 0 ? undefined : newSessionBackendType || undefined,
  );
  const caps = sessionCaps ?? backendCaps;
  // 控件可见性的判定收敛在 deriveComposerCapabilities：Hermes 只声明
  // abort，于是 steer / permission mode / 反向提问 / 图片 / 思考力度 / 压缩
  // 一并关掉，不靠 JSX 里散落的 `caps?.has(...)` 各自记账。
  const composerCaps = deriveComposerCapabilities(caps, activeBackendType);
  const isModeSwitchable = composerCaps.canSetPermissionMode;
  // reasoning_effort 能力位为假时(openclaw)整颗控件不渲染,不是置灰(spec 决策 6)。
  const supportsReasoningEffort = composerCaps.supportsReasoningEffort;
  const canStopBackgroundTask = composerCaps.canStopBackgroundTask;
  const supportsImageInput = composerCaps.supportsImageInput;
  const supportsCompactRPC = composerCaps.supportsCompact;
  const canSteer = composerCaps.canSteer;
  const canGenerateTitle = Boolean(caps?.has("generate_title"));
  // 重新生成 / 编辑 / 分叉同属 fork_session 一组（spec 2026-12-04 决策 5/6）：
  // 不传处理函数，共享转录行就不画图标，ACP / Hermes / OpenClaw 会话不再出现
  // 点了才报错的按钮。
  const supportsForkSession = composerCaps.supportsForkSession;
  // 分叉资格是会话级列表：每次 LoadSession（含增量）都由后端按整条转录重算。列表轮中不
  // 重拉，所以有一轮在跑时，「下一轮一开始就失效」的那几条（Claude Code / Pi 整段派生的
  // 最后一条回复：位置随新一轮后移，锚点要等这一轮收尾才落库）不给分叉。
  const canForkMessage = React.useCallback(
    (messageId: number) =>
      forkableMessageIds.has(messageId) &&
      !(streaming && forkableUntilNextTurnIds.has(messageId)),
    [forkableMessageIds, forkableUntilNextTurnIds, streaming],
  );

  // composerContextUsage：当前会话 inputBox 底栏的「上下文用量」数据。
  //   - max  = session.contextWindow（解析顺序见 chat_svc.resolveContextWindow；为 0 时整块隐藏）。
  //   - used 优先用 liveUsage（runtime translator 在每次 API call 边界后端推一条
  //     StreamUsage,TotalInputTokens 已 family-aware 聚合好），fallback 到最新
  //     一条 assistant message 的 totalInputTokens 列。
  const effectiveContextWindow =
    liveContextWindow > 0 ? liveContextWindow : (session?.contextWindow ?? 0);
  const composerContextUsage = React.useMemo(
    () =>
      computeComposerContextUsage(messages, effectiveContextWindow, liveUsage),
    [messages, effectiveContextWindow, liveUsage],
  );
  const taskProgress = React.useMemo(
    () => deriveTaskProgress(messages, allLiveBlocks),
    [messages, allLiveBlocks],
  );
  const clearedList = useClearedBackgroundTasksStore((s) =>
    sessionId > 0 ? (s.cleared[sessionId] ?? EMPTY_CLEARED) : EMPTY_CLEARED,
  );
  const clearedSet = React.useMemo(() => new Set(clearedList), [clearedList]);
  const backgroundTasks = React.useMemo(
    () => deriveBackgroundTasks(messages, allLiveBlocks, clearedSet),
    [messages, allLiveBlocks, clearedSet],
  );
  const clearCompletedTasks = useClearedBackgroundTasksStore(
    (s) => s.clearCompleted,
  );
  const handleClearCompleted = React.useCallback(() => {
    if (sessionId <= 0) return;
    const doneIds = backgroundTasks
      .filter((tk) => tk.status !== "running")
      .map((tk) => tk.toolUseId);
    clearCompletedTasks(sessionId, doneIds);
  }, [sessionId, backgroundTasks, clearCompletedTasks]);
  // 切换供应商 / 思考力度、指定工作目录之后重载会话。身份稳定:两颗 pill 的回调
  // 依赖它,它一变 pill 就跟着换身份,memo 的 composer 随之每次重渲染。
  const reloadAfterChange = React.useCallback(
    () => void reloadSession(),
    [reloadSession],
  );
  // stopSubagent 停掉一个正在运行的后台任务/子 agent(下发 CLI stop_task,按发起它的
  // tool_use_id 定位;后端从持久化 subagent_state 读出 CLI task_id)。停成功后把块翻 canceled,
  // reload 让面板/卡片显示「已停止」。失败时报错、reload 后把错误抛回调用方 ——
  // 转录 AgentSpawn 卡片与后台任务弹层都靠这个 reject 把停止键从进行态复原。
  const stopSubagent = React.useCallback(
    async (toolUseId: string) => {
      if (sessionId <= 0 || !toolUseId) return;
      try {
        await StopBackgroundTask({ sessionId, toolUseId });
        await reloadSession();
      } catch (e: unknown) {
        const { msg, detail } = splitErrorDetail(e);
        console.error("[chat] stop background task failed", e);
        setNotice({
          kind: "error",
          text: t("chatPanel.errors.stopBackgroundTask", { msg }),
          detail,
        });
        // 后端没停成(如缺 task_id / 已 evict):reload 把真实状态拉回,避免按钮点了没反应。
        await reloadSession();
        throw e;
      }
    },
    [sessionId, reloadSession, t],
  );
  // stopChildSession 停掉一条异步 agrctl 卡托管的子会话(弹层那一行没有 CLI task_id,
  // 停的是子会话本身)。失败时报错并把错误抛回调用方,让行上的停止键从进行态复原;
  // 成功只代表请求已被接受,卡片继续显示进行态到子会话状态变化。
  const stopChildSession = React.useCallback(
    async (task: BackgroundTask) => {
      if (task.childSessionId == null) return;
      try {
        await StopChatMessage({ sessionId: task.childSessionId });
      } catch (e: unknown) {
        const { msg, detail } = splitErrorDetail(e);
        console.error("[chat] stop child session failed", e);
        setNotice({
          kind: "error",
          text: t("chatPanel.errors.stopChildSession", { msg }),
          detail,
        });
        throw e;
      }
    },
    [t],
  );
  // 会话进程:面板真摆在眼前且有会话时才轮询;弹层打开立刻补拉,结束后立刻刷新。
  const {
    processes: sessionProcesses,
    known: sessionProcessesKnown,
    refresh: refreshProcesses,
  } = useSessionProcesses(sessionId > 0 ? sessionId : undefined, panelShown);
  const handleProcessesOpenChange = React.useCallback(
    (open: boolean) => {
      if (open) void refreshProcesses();
    },
    [refreshProcesses],
  );
  // 结束成功 toast 写明结束了哪条命令;失败报错后把错误抛回弹层,让结束键从进行态复原。
  // 两种结果都刷新列表:成功时行随之消失。
  const handleKillProcess = React.useCallback(
    async (p: SessionProcess) => {
      if (sessionId <= 0) return;
      try {
        await KillSessionProcess(sessionId, p.pid, p.startedAt);
      } catch (e: unknown) {
        console.error("[chat] kill session process failed", e);
        toast.error(
          t("chatPanel.backgroundTasks.killProcessFailed", {
            msg: splitErrorDetail(e).msg,
          }),
        );
        await refreshProcesses();
        throw e;
      }
      toast.success(
        t("chatPanel.backgroundTasks.killedProcess", { command: p.command }),
      );
      await refreshProcesses();
    },
    [sessionId, refreshProcesses, t],
  );
  // 打开被点的那个端口:多端口进程每个端口各有一颗按钮。
  const handleOpenProcess = React.useCallback(
    async (port: number) => {
      if (sessionId <= 0) return;
      try {
        const url = await OpenSessionProcessPort(sessionId, port);
        BrowserOpenURL(url);
      } catch (e: unknown) {
        console.error("[chat] open session process port failed", e);
        // 沿用端口转发现有的失败文案;过桥的业务码前缀是内部记号,剥掉。
        const { msg } = splitErrorDetail(e);
        toast.error(
          t("remoteDevices.portForward.actionFailed", {
            // 端口转发失败经 coded_error.go 过桥，前缀是内部记号，剥掉再上屏。
            message: parseCodedError(msg)?.message ?? msg,
          }),
        );
      }
    },
    [sessionId, t],
  );
  // 引擎配置（规格 2026-11-25「会话」）：新会话所用的那份（换用的，否则成员生效的）决定
  // 模型胶囊跟随谁、CLI 目录与权限预设；首发派到另一台桌面端时带它的账号级同步身份。
  // 模型胶囊弹层顶部的「引擎配置」一节在新会话里可换，第一轮发出后只读显示钉住的那份。
  const { profiles: engineProfiles, loaded: engineProfilesLoaded } =
    useEngineProfiles(Boolean(newSessionAgent) || sessionId > 0);
  // 种子（看板任务）点名的引擎配置已经删了：丢掉它，按成员生效的那份派发 —— 带着它首发
  // 只会换来「引擎配置不存在」。
  React.useEffect(() => {
    if (
      engineProfilesLoaded &&
      engineOverride > 0 &&
      !engineProfiles.some((p) => p.id === engineOverride)
    ) {
      setEngineOverride(0);
    }
  }, [engineProfilesLoaded, engineProfiles, engineOverride]);
  const newSessionEngineId =
    newSessionTarget?.engineProfileId || engineOverride;
  const newSessionEngine = React.useMemo(
    () =>
      sessionId > 0 || !newSessionEngineId
        ? undefined
        : engineProfiles.find((p) => p.id === newSessionEngineId),
    [engineProfiles, newSessionEngineId, sessionId],
  );
  const memberEngineId = newSessionTarget?.memberEngineProfileId ?? 0;
  const pinnedEngineId = session?.engineProfileId ?? 0;
  const engineSection = React.useMemo<PickerEngineSection | undefined>(() => {
    if (engineProfiles.length === 0) return undefined;
    const options = engineProfiles.map((p) => ({
      id: String(p.id),
      name: p.name,
      runtime: p.type,
      detail: p.llmProviderName || undefined,
    }));
    if (sessionId > 0) {
      return pinnedEngineId > 0
        ? { options, selectedId: String(pinnedEngineId), locked: true }
        : undefined;
    }
    if (!newSessionEngineId) return undefined;
    return {
      options,
      selectedId: String(newSessionEngineId),
      memberDefaultId: memberEngineId ? String(memberEngineId) : undefined,
      onSelect: (id) => {
        const next = Number(id);
        // 选回成员默认的那份 = 不再换用。
        setEngineOverride(next === memberEngineId ? 0 : next);
      },
    };
  }, [
    engineProfiles,
    sessionId,
    pinnedEngineId,
    newSessionEngineId,
    memberEngineId,
  ]);

  // PermissionMode pill 数据从 caps.permissionModeMeta 拉;caps 未到位时
  // 用空 meta 做 placeholder(pill 整体被 isModeSwitchable 守护)。
  const permissionModeMeta =
    caps?.permissionModeMeta ?? EMPTY_PERMISSION_MODE_META;
  const permissionMode = usePermissionMode({
    sessionId: isModeSwitchable && sessionId > 0 ? sessionId : undefined,
    permissionModeMeta,
    runtimeKey: activeBackendType,
    initialMode: session?.permissionMode,
    initialModeAtLaunch: session?.permissionModeAtLaunch,
    hasActiveSession: messages.length > 0,
    // 新会话场景下 session 还不存在 → initialMode 是 undefined；
    // 这里把 backend 管理员预设透下去，让 pill 起手值和 chat_svc.Send
    // spawn 时的 mode 一致（否则会被硬编码默认值覆盖）。
    backendDefaultMode:
      newSessionEngine?.defaultPermissionMode ??
      newSessionAgent?.defaultPermissionMode,
  });
  // switchableDuringTurn=false 的 runtime(典型 codex)在 turn 进行中不允许切 mode。
  const modeSwitchingDisabled =
    permissionModeMeta.switchableDuringTurn === false &&
    (streaming ||
      session?.agentStatus === "running" ||
      session?.agentStatus === "waiting");

  // ProviderPill:composer 里的 LLM 供应商选择器。新建会话（sessionId===0）与已有
  // 会话共用同一颗 pill（同一组件、同一弹层、同一位置），差异只在数据来源与禁用
  // 条件（规格 2026-08-10「已有会话切换 LLM 供应商」决策 10，取代 2026-08-09 决策 7
  // 的「已有会话不渲染任何切换器」）：不可切换（openclaw / 无兼容供应商 / 加载中）
  // 时 pill 常显但 disabled + tooltip 说明原因，不再隐藏。
  // 新建会话的绑定供应商来自 newSessionAgent（尚无 session 行）；已有会话来自
  // ChatSessionDetail.agentProviderKey / agentModelKey / providerKey / modelKey。已有会话
  // 选中后立即持久化（SetChatSessionModelTarget），成功再 reloadSession() 把新追加的
  // switch notice 拉进 transcript。
  const draftFollow = draftFollowValues({
    target: newSessionTarget,
    engineOverride,
    agent: newSessionAgent ?? undefined,
    engine: newSessionEngine,
  });
  const draftBoundCLIModel = draftFollow.cliModel;
  const draftBoundProviderKey = draftFollow.providerKey;
  const draftBoundModelKey = draftFollow.modelKey;
  const draftBoundReasoningEffort =
    draftFollow.reasoningEffort as ReasoningEffortValue;

  const boundProviderKey =
    sessionId > 0 ? session?.agentProviderKey : draftBoundProviderKey;
  const boundModelKey =
    sessionId > 0 ? session?.agentModelKey : draftBoundModelKey;

  const providerPill = useProviderPill({
    // CLI 自带模型目录按会话钉住的引擎配置（新会话：所用的那份）在它那台设备上取
    // （规格 2026-11-25「会话」）。
    engineProfileId:
      sessionId > 0 ? session?.engineProfileId : newSessionEngine?.id,
    engineSection,
    boundCLIModel: sessionId > 0 ? session?.agentCLIModel : draftBoundCLIModel,
    persistedCLIModelMode: session?.cliModelMode,
    persistedCLIModel: session?.cliModel,
    actualCLIModel: session?.actualCLIModel,
    cliModelError: session?.cliModelError,
    cliModelPending: session?.cliModelPending,
    deviceLabel: activeDeviceID ? quotaDeviceLabel : undefined,
    backendType: activeBackendType,
    boundProviderKey,
    boundModelKey,
    sessionId,
    persistedProviderKey: sessionId > 0 ? session?.providerKey : undefined,
    persistedModelKey: sessionId > 0 ? session?.modelKey : undefined,
    // 远端执行时只看目标设备公布的 fixed-model 能力位（供应商随这一轮带租约，不再按设备
    // 目录门控）；最近使用按执行位置隔离。
    executionLocation: activeDeviceID,
    onSwitched: reloadAfterChange,
  });

  // 生效目标优先取会话覆盖（新会话为瞬态选择）；providerKey 非空而 modelKey 为空
  // 表示该供应商当前默认模型，不得回落到成员/引擎配置的 modelKey。
  const textOnlyModelName = resolveTextOnlyModelName(
    providerPill.catalog,
    providerPill.providerKey
      ? {
          providerKey: providerPill.providerKey,
          modelKey: providerPill.modelKey,
        }
      : {
          providerKey: boundProviderKey ?? "",
          modelKey: boundModelKey ?? "",
        },
  );

  // ReasoningEffortPill:composer 底栏 trailing 侧的会话级思考力度控件(spec
  // 2026-09-01 决策 6/9)。后端未声明 reasoning_effort 能力(openclaw)时
  // supportsReasoningEffort 为假,整颗控件不渲染,这里的 hook 调用本身不受影响
  // (React Hooks 规则:hook 无条件调用,渲染与否由下面的 JSX 条件控制)。
  //
  // 两个持久化值来自 ChatSessionDetail,与 providerKey / agentProviderKey 那一组
  // 同构:会话行上的值(空 = 跟随 Agent,同时是控件的 no-op 判据)与该会话跟随的档位
  // (弹层「→ 跟随 Agent · <档位>」解析副行)。分开传:有效档位由控件自己合成,宿主
  // 这里不再合成第二次(硬不变量 2)。
  // 草稿态(sessionId===0)还没有会话行,persistedReasoningEffort 留空(保证跟随时首发
  // 不把成员覆盖写成会话覆盖),跟随档位取自派发计划/成员生效值。
  const reasoningEffortPill = useReasoningEffortPill({
    sessionId,
    // 两格在 DTO 上是裸 string(落库前已按 entity 那张六档表校验过),窄化成档位
    // 联合类型的做法与后端编辑器里那一处一致(agentre-ui/engine/engine-profiles.tsx)。
    persistedReasoningEffort:
      sessionId > 0
        ? ((session?.reasoningEffort ?? "") as ReasoningEffortValue)
        : undefined,
    persistedBackendReasoningEffort:
      sessionId > 0
        ? ((session?.agentReasoningEffort ?? "") as ReasoningEffortValue)
        : draftBoundReasoningEffort,
    onSwitched: reloadAfterChange,
  });

  // 重生成 / 编辑 / 删除 / 改名这一族(确认弹窗 state + RPC + 乐观截断重排)整块
  // 住在 useMessageActions 里。
  const {
    pendingRegenId,
    setPendingRegenId,
    handleRegenerate,
    confirmRegenerate,
    pendingForkId,
    setPendingForkId,
    forkInFlight,
    handleFork,
    confirmFork,
    handleRetryTurn,
    pendingDeleteId,
    setPendingDeleteId,
    handleDelete,
    confirmDelete,
    pendingRename,
    setPendingRename,
    confirmRename,
    activeEditing,
    setEditingMessage,
    handleEdit,
    confirmEdit,
  } = useMessageActions({
    sessionId,
    messages,
    setMessages,
    isModeSwitchable,
    permissionModeValue: permissionMode.mode,
    followTranscriptBottom,
    openStream,
    onSessionDeleted,
    onSidebarShouldReload,
    setNotice,
  });

  const headerStatus = reasonToDisplayStatus(
    attentionReason,
    (session?.agentStatus as AgentStatus) || "idle",
  );
  // canStop 双源：
  //   1. streaming(有一条轮次流) —— 本客户端刚起的 turn，openStream 是同步 store 写，
  //      比 useChatSession.reload 早；解决 Regenerate / Edit / Send-existing 的「服务端
  //      已 running 但前端 agentStatus 还是上轮 idle」窗口。
  //   2. status === running/waiting —— 服务端权威态，覆盖「app 重启时另一会话仍在跑」
  //      场景（store 里没 entry）。
  // 不看 headerStatus：它是显示色，把「只有后台任务在跑」折成 running、「未读」折成
  // waiting，那两种都没有可停的一轮，停止键点了没反应。
  const canStop =
    streaming ||
    session?.agentStatus === "running" ||
    session?.agentStatus === "waiting" ||
    attentionReason === "running" ||
    attentionReason === "needs_attention";

  // composer / 头部触发的那一族会话 RPC(首发与续发、压缩、goal、排队与撤销、软中断、
  // 复制启动命令)与回车的分派整块住在 useChatActions 里。停止的两个入口(提交位与
  // 顶带)共用这里的 doStop 与 stopping。
  const {
    doSend,
    doSendSurfaceReply,
    doStop,
    stopping,
    doCancelQueued,
    doWithdrawQueued,
    doChangeQueuedMode,
    doSettleDropped,
    handleCopyLaunchCommand,
    handleComposerSubmit,
  } = useChatActions({
    sessionId,
    session,
    newSessionAgent,
    newSessionContext,
    newSessionCwd,
    setMessages,
    reloadSession,
    openStream,
    followTranscriptBottom,
    composerRef,
    setSendInFlight,
    setNotice,
    onSessionCreated,
    onPeerSessionCreated,
    onSidebarShouldReload,
    streaming,
    canStop,
    activeBackendType,
    canSteer,
    delivery: caps?.delivery,
    loadDelivery,
    isModeSwitchable,
    permissionModeValue: permissionMode.mode,
    supportsImageInput,
    supportsCompactRPC,
    // 正在重算时手里那份是旧参数算的：失败提示上的「重试」不经输入框的拦截，不能按它派发，
    // 交给后端派发。
    newSessionTarget: newSessionTargetPending
      ? null
      : (newSessionTarget ?? null),
    execDevice: manualDevice,
    engineProfileId: engineOverride,
    issueId: newSessionSeed?.issueId,
    engineProfileSyncId: newSessionEngine?.syncId,
    cliModelMode: providerPill.cliModelMode,
    cliModel: providerPill.cliModel,
    providerKey: providerPill.providerKey,
    modelKey: providerPill.modelKey,
    // 草稿态选中的思考力度随首条消息与会话一同落库(spec 2026-09-01「新建会话」),
    // 与上面那对瞬态 ModelTarget 同一条路;已有会话由后端忽略这一格。
    reasoningEffort: reasoningEffortPill.value,
    recordDraftTarget: providerPill.recordDraftTarget,
    editing: activeEditing !== null,
    confirmEdit,
  });

  const handleFillComposer = React.useCallback((input: FillComposerInput) => {
    composerRef.current?.insertText(input.text, { source: input.source });
  }, []);

  // 会话不能写的原因。界面插件与插件页面仍可查看，页面试图发消息时把它原样告诉页面。
  const readOnlyReason = readOnly
    ? t("chatPanel.sendUnavailable.readOnly")
    : !session?.deviceID
      ? undefined
      : session.deviceRemoved
        ? t("chatPanel.sendUnavailable.deviceRemoved")
        : session.online === false
          ? t("chatPanel.sendUnavailable.deviceOffline")
          : undefined;
  // 设备离线不算只读：插件调用照常交给执行端，由它答「设备离线」。
  const transcriptReadOnly = readOnly || Boolean(session?.deviceRemoved);

  const sessionTranscriptPorts = useSessionTranscriptPorts({
    sessionId: session?.id ?? sessionId,
    conversationId: session?.conversationId ?? "",
    readOnlyReason,
    cannotSendReason:
      streaming && !canSteer
        ? t("chatPanel.errors.steerUnsupported")
        : undefined,
    onSendSurfaceReply: doSendSurfaceReply,
    onFillComposer: handleFillComposer,
  });

  // ── composer 的 props(身份稳定,见文件顶 useLatestCallback 那段)──
  const handleComposerSubmitStable = useLatestCallback(
    (payload: Parameters<typeof handleComposerSubmit>[0]) => {
      if (sessionId > 0) {
        usePromptSuggestionStore.getState().clearSuggestion(sessionId);
      }
      return handleComposerSubmit(payload);
    },
  );
  const handleRegenerateTitle = React.useCallback(
    async (targetSessionId: number) => {
      if (titleRegenerating) return;
      setTitleRegenerating(true);
      try {
        const res = await GenerateChatSessionTitle({
          sessionId: targetSessionId,
        } as never);
        const nextTitle = res?.title?.trim();
        if (nextTitle) {
          useSessionMetaStore
            .getState()
            .bulkUpsert([[targetSessionId, { title: nextTitle }]]);
        }
      } catch (e) {
        const { msg, detail } = splitErrorDetail(e);
        setNotice({
          kind: "error",
          text: t("chatPanel.errors.generateTitle", { msg }),
          detail,
        });
      } finally {
        setTitleRegenerating(false);
      }
    },
    [setNotice, t, titleRegenerating],
  );
  const handleRenameFromHeader = useLatestCallback(() => {
    if (!session) return;
    const latestTitle =
      useSessionMetaStore.getState().metas.get(session.id)?.title ??
      session.title;
    setPendingRename({ id: session.id, draft: latestTitle });
  });
  const handleRegenerateTitleFromBridge = useLatestCallback(() => {
    if (!session) return;
    void handleRegenerateTitle(session.id);
  });
  const handleCopyLaunchCommandFromBridge = useLatestCallback(() => {
    if (!session) return;
    void handleCopyLaunchCommand(session.id);
  });
  // 将本会话的头部操作桥接到 active-chat-actions-store 供 ⌘K 调用：
  // 回调由 useLatestCallback 保持身份恒定，仅在会话切换或能力/忙态变化时写一次，
  // 流式输出期间不触发 store 写入也不引起重渲染。
  const chatActionsOwnerRef = React.useRef({});
  const canCopyLaunchCommand = supportsCopyLaunchCommand(session?.backendType);
  React.useEffect(() => {
    if (currentSessionId <= 0) return;
    const owner = chatActionsOwnerRef.current;
    return () => {
      useActiveChatActionsStore.getState().unregister(currentSessionId, owner);
    };
  }, [currentSessionId]);
  React.useEffect(() => {
    if (currentSessionId <= 0) return;
    useActiveChatActionsStore.getState().register(
      currentSessionId,
      {
        canGenerateTitle,
        titleRegenerating,
        canCopyLaunchCommand,
        rename: handleRenameFromHeader,
        regenerateTitle: handleRegenerateTitleFromBridge,
        copyLaunchCommand: handleCopyLaunchCommandFromBridge,
      },
      chatActionsOwnerRef.current,
    );
  }, [
    currentSessionId,
    canGenerateTitle,
    titleRegenerating,
    canCopyLaunchCommand,
    handleRenameFromHeader,
    handleRegenerateTitleFromBridge,
    handleCopyLaunchCommandFromBridge,
  ]);
  const handleCancelEdit = React.useCallback(
    () => setEditingMessage(null),
    [setEditingMessage],
  );
  const handleComposerStop = useLatestCallback(() => {
    if (session) void doStop(session.id);
  });
  const handleCommandSubmit = useLatestCallback((command: string) =>
    runLocalCommand(sessionId, command),
  );
  const handleSlashRpc = useLatestCallback((cmd: { name: string }) => {
    console.warn(
      `slash rpc not wired: cmd=${cmd.name} backend=${activeBackendType}`,
    );
  });
  const handleCancelQueued = useLatestCallback(
    (id: string) => void doCancelQueued(sessionId, id),
  );
  const handleClearQueued = useLatestCallback(
    () => void doCancelQueued(sessionId, ""),
  );
  const handleWithdrawQueued = useLatestCallback(
    (id: string) => void doWithdrawQueued(sessionId, id),
  );
  const handleQueuedModeChange = useLatestCallback(
    (id: string, mode: "insert" | "after_turn") =>
      void doChangeQueuedMode(sessionId, id, mode),
  );
  const handleSendQueuedNow = useLatestCallback(
    (id: string) => void doChangeQueuedMode(sessionId, id, "now"),
  );
  // 「恢复为草稿」：这一轮已经结束，内容交给输入框接住（接在现有草稿后面）。
  const handleRestoreDropped = useLatestCallback(
    () => void doSettleDropped(true),
  );
  const handleDiscardDropped = useLatestCallback(
    () => void doSettleDropped(false),
  );
  const composerEditing = activeEditing !== null;
  // 看板「开始会话」的种子：输入框预填一次（不发送），模型目标在生效后端落定后预选
  // 一次——后端落定前预选会被 pill 随后端类型变化的重置抹掉。
  const seedTextAppliedRef = React.useRef<NewSessionSeed | null>(null);
  const [seedModelApplied, setSeedModelApplied] =
    React.useState<NewSessionSeed | null>(null);
  const setProviderTarget = providerPill.setTarget;
  React.useEffect(() => {
    if (!newSessionSeed || sessionId > 0) return;
    if (seedTextAppliedRef.current !== newSessionSeed) {
      seedTextAppliedRef.current = newSessionSeed;
      if (newSessionSeed.text) {
        if (newSessionSeed.source) {
          composerRef.current?.insertText(newSessionSeed.text, {
            source: newSessionSeed.source,
          });
        } else {
          composerRef.current?.appendDraft(newSessionSeed.text);
        }
      }
    }
    if (seedModelApplied === newSessionSeed || !newSessionSeed.providerKey) {
      return;
    }
    // 派发结果（所用引擎配置的运行时）落定后再预选，否则会被 pill 随后端类型变化的重置抹掉。
    if (!newSessionTarget) return;
    setSeedModelApplied(newSessionSeed);
    setProviderTarget({
      providerKey: newSessionSeed.providerKey,
      modelKey: newSessionSeed.modelKey ?? "",
    });
  }, [
    newSessionSeed,
    seedModelApplied,
    sessionId,
    newSessionTarget,
    setProviderTarget,
  ]);

  // Claude 配额只描述下一轮会用 Claude 账号登录的那次运行：claudecode 且没有供应商。
  // 供应商取 providerPill 已经算好的 effectiveKey（会话 override > 引擎绑定，新会话再
  // 叠加瞬态选择），这里不另写一套优先级。轮中改供应商只影响下一轮
  // （SetChatSessionModelTarget），所以跟用户眼前选中的那一项走。
  const newSessionRouteUnknown =
    sessionId === 0 &&
    (newSessionTarget === undefined ||
      newSessionTarget === null ||
      newSessionTargetPending);
  // 看板种子点名了供应商：pill 还没把种子应用上时，不能先按 CLI 登录取一次配额。
  const seedProviderPending =
    sessionId === 0 &&
    Boolean(newSessionSeed?.providerKey) &&
    seedModelApplied !== newSessionSeed;
  const quotaRouteKnown =
    sessionId > 0 ? Boolean(session) : !newSessionRouteUnknown;
  const quotaDeviceKey =
    quotaRouteKnown &&
    !seedProviderPending &&
    activeBackendType === "claudecode" &&
    providerPill.effectiveKey === ""
      ? activeDeviceID
        ? `remote:${activeDeviceID}`
        : "local"
      : "";
  const quotaUsage = useCCUsage(quotaDeviceKey);
  const stableProviderPill = useShallowStable(providerPill);
  const stableReasoningEffortPill = useShallowStable(reasoningEffortPill);
  const queuedItems = currentQueued ?? EMPTY_QUEUED;
  const {
    mode: permissionModeValue,
    setMode: setPermissionMode,
    error: permissionModeError,
    permissionModeAtLaunch,
    hasActiveSession: permissionHasActiveSession,
    cycleMode: cyclePermissionMode,
  } = permissionMode;
  // 底栏：设置项（pills）靠左，计量器贴着提交键 ——
  // 「发之前看一眼还剩多少」的读序，与 agentre-server 同一套。
  const composerLeadingControls = React.useMemo(
    () =>
      isNewConversation ? (
        // 放不下时让名字截断，发送键永远留在框内。
        <div
          ref={setChipSlot}
          className="flex min-w-0 items-center gap-1 [&>button]:shrink"
        />
      ) : isModeSwitchable || activeBackendType ? (
        // 底栏放不下时先让模型名截断：这一格收缩、权限钉住，发送与停止永远留在框内
        // （与网页端 SessionComposer 同一写法）。
        <div className="flex min-w-0 shrink-[999] items-center gap-1">
          {isModeSwitchable ? (
            <span className="shrink-0">
              <PermissionModePill
                mode={permissionModeValue}
                modes={permissionModeMeta.order}
                onSelect={setPermissionMode}
                errorMessage={permissionModeError}
                disabled={modeSwitchingDisabled}
                runtimeKey={activeBackendType}
                permissionModeAtLaunch={permissionModeAtLaunch}
                hasActiveSession={permissionHasActiveSession}
              />
            </span>
          ) : null}
          {activeBackendType && activeBackendType !== "hermes" ? (
            <ProviderPill {...stableProviderPill} />
          ) : null}
        </div>
      ) : null,
    [
      activeBackendType,
      isModeSwitchable,
      isNewConversation,
      modeSwitchingDisabled,
      permissionHasActiveSession,
      permissionModeAtLaunch,
      permissionModeError,
      permissionModeMeta.order,
      permissionModeValue,
      setPermissionMode,
      stableProviderPill,
    ],
  );
  // 新建对话页把模型、思考力度与权限收进一个按钮；不支持的项不列。
  const permissionModeDefault = normalizePermissionMode(
    undefined,
    permissionModeMeta.allowedModes,
    permissionModeMeta.defaultMode,
    newSessionEngine?.defaultPermissionMode ??
      newSessionAgent?.defaultPermissionMode,
  );
  const newConversationOptions = React.useMemo(() => {
    if (!isNewConversation) return null;
    const engineName = engineOverride > 0 ? (newSessionEngine?.name ?? "") : "";
    const modelName =
      stableProviderPill.resolvedModelLabel ||
      stableProviderPill.pillState.providerLabel;
    const items = [];
    if (
      activeBackendType &&
      stableProviderPill.disabledReason !== "unsupportedBackend"
    ) {
      items.push({
        id: "model",
        label: t("chatPanel.newConversation.options.model"),
        value: [engineName, modelName].filter(Boolean).join(" · "),
        changed: Boolean(
          engineOverride > 0 ||
          stableProviderPill.providerKey ||
          stableProviderPill.cliModelMode,
        ),
        control: <ProviderPill {...stableProviderPill} />,
      });
    }
    if (supportsReasoningEffort) {
      items.push({
        id: "reasoning",
        label: t("chatPanel.newConversation.options.reasoning"),
        value: stableReasoningEffortPill.value,
        changed: stableReasoningEffortPill.value !== "",
        control: <ReasoningEffortPill {...stableReasoningEffortPill} />,
      });
    }
    if (isModeSwitchable) {
      items.push({
        id: "permission",
        label: t("chatPanel.newConversation.options.permission"),
        value: (
          PERMISSION_MODE_META_UI[permissionModeValue] ??
          fallbackPermissionModeMetaUI(permissionModeValue)
        ).label,
        changed: permissionModeValue !== permissionModeDefault,
        control: (
          <PermissionModePill
            mode={permissionModeValue}
            modes={permissionModeMeta.order}
            onSelect={setPermissionMode}
            errorMessage={permissionModeError}
            runtimeKey={activeBackendType}
          />
        ),
      });
    }
    return <ComposerOptionsButton items={items} />;
  }, [
    activeBackendType,
    engineOverride,
    isModeSwitchable,
    isNewConversation,
    newSessionEngine?.name,
    permissionModeDefault,
    permissionModeError,
    permissionModeMeta.order,
    permissionModeValue,
    setPermissionMode,
    stableProviderPill,
    stableReasoningEffortPill,
    supportsReasoningEffort,
    t,
  ]);
  const composerTrailingControls = React.useMemo(
    () => (
      <>
        {quotaDeviceKey ? (
          <QuotaMeter data={quotaUsage} deviceLabel={quotaDeviceLabel} />
        ) : null}
        {composerContextUsage && composerContextUsage.max > 0 ? (
          <ContextMeter
            used={composerContextUsage.used}
            max={composerContextUsage.max}
          />
        ) : null}
        {/* 紧邻提交键(决策 9):trailingControls 整体排在 ChatComposer
            的提交键之前,这里放在片段末尾让它成为 trailing 侧最靠右
            的一个。 */}
        {newConversationOptions ??
          (supportsReasoningEffort ? (
            <ReasoningEffortPill {...stableReasoningEffortPill} />
          ) : null)}
      </>
    ),
    [
      composerContextUsage,
      newConversationOptions,
      quotaDeviceKey,
      quotaDeviceLabel,
      quotaUsage,
      stableReasoningEffortPill,
      supportsReasoningEffort,
    ],
  );
  // 「会话信息」工具窗的输入：输入框旁那几颗控件的同一份状态（所以标签逐字一致），
  // 控件不显示时对应项为 undefined，窗口据此不画那一行。
  const sessionInfoInput = React.useMemo(
    () => ({
      session,
      permissionMode: isModeSwitchable ? permissionModeValue : undefined,
      modelLabel:
        activeBackendType && activeBackendType !== "hermes"
          ? providerPill.resolvedModelLabel
          : undefined,
      reasoningEffort: supportsReasoningEffort
        ? reasoningEffortPill.value || reasoningEffortPill.backendValue
        : undefined,
      contextUsage: composerContextUsage,
      onCopyLaunchCommand: session
        ? () => void handleCopyLaunchCommand(session.id)
        : undefined,
    }),
    [
      session,
      isModeSwitchable,
      permissionModeValue,
      activeBackendType,
      providerPill.resolvedModelLabel,
      supportsReasoningEffort,
      reasoningEffortPill.value,
      reasoningEffortPill.backendValue,
      composerContextUsage,
      handleCopyLaunchCommand,
    ],
  );
  const composerTopSlot = React.useMemo(
    () => (
      <>
        <TaskProgressBar progress={taskProgress} sessionRunning={canStop} />
        <QueuedMessagesBar
          queued={queuedItems}
          onCancel={handleCancelQueued}
          onWithdraw={handleWithdrawQueued}
          onModeChange={handleQueuedModeChange}
          onSendNow={handleSendQueuedNow}
          withdrawDisabled={composerEditing}
          onClearAll={handleClearQueued}
          dropped={droppedItems}
          onRestoreDropped={handleRestoreDropped}
          onDiscardDropped={handleDiscardDropped}
        />
      </>
    ),
    [
      canStop,
      composerEditing,
      droppedItems,
      handleCancelQueued,
      handleClearQueued,
      handleDiscardDropped,
      handleQueuedModeChange,
      handleRestoreDropped,
      handleSendQueuedNow,
      handleWithdrawQueued,
      queuedItems,
      taskProgress,
    ],
  );
  // 工具窗共享的会话事实是 memo 的:跳转与「指定路径后重载」的回调同样要身份稳定。
  const handleJumpToMessage = React.useCallback((mid: number) => {
    transcriptHandleRef.current?.scrollToMessage(mid);
  }, []);

  // prop 优先，无 prop 时降级到内部派生值。
  const effectiveTopline = headerTopline ?? derivedTopline;

  // 补齐落定后的「跳到最新」:转录行数上报与销账整块住在 useTranscriptCatchUp 里 ——
  // 那段「行数取数口为什么两端各调一次」的理由跟着搬了过去。
  const catchUp = useTranscriptCatchUp({
    sessionId,
    messages,
    showBackToBottom,
  });

  // 跨路由 turn 落定后的善后(done / error / aborted / closed / steer_consumed 的收尾)
  // 整块住在 useTurnSettledCleanup 里 —— 那四条理由跟着搬了过去。
  useTurnSettledCleanup({
    sessionId,
    setMessages,
    reloadSession,
    onSidebarShouldReload,
  });

  // ── Mark-read: 仅当当前 ChatPanel 是「可见 tab」时,把 lastMessageAt 推进到
  // 服务端 last_read_at 并同步到 read overlay。chat-panel-host 会把所有 tab
  // 都 mount(隐藏 tab 用 visibility:hidden),所以一定要 gate 在 active prop 上 ——
  // 否则后台 tab 在 turn 完成 / 启动恢复时会被错误地标记为已读,未读 indicator
  // 永远不出现。
  //
  // 触发时机:active 翻成 true、sessionId 变化、或 session.lastMessageAt 推进
  // (turn 落定 → reloadSession → meta/lastMessageAt 更新)。lastMessageAt=0
  // 是没有消息的新会话,无需 mark。
  const sessionLastMessageAt = session?.lastMessageAt ?? 0;
  React.useEffect(() => {
    if (!active || sessionId <= 0 || sessionLastMessageAt <= 0) return;
    void MarkChatSessionRead({
      sessionId,
      timestamp: sessionLastMessageAt,
    });
    useSessionReadStore.getState().markRead(sessionId, sessionLastMessageAt);
  }, [active, sessionId, sessionLastMessageAt]);

  const handlePlanActionStarted = usePlanActionStarted({
    followTranscriptBottom,
    setMessages,
    openStream,
    onSidebarShouldReload,
  });

  // ── render ──
  const showEmpty = !sessionId && !isNewConversation;
  const imagesUnsupported = draftHasImages && !supportsImageInput;
  // 还不能发、但可以继续写：没选定 Agent、没有设备能跑、派发还没重算完、上一条在途、
  // 带着这个 Agent 不收的图片。
  const newConversationBlocked =
    isNewConversation &&
    (!newSessionAgent ||
      newSessionTarget === null ||
      newSessionTargetPending ||
      sendInFlight ||
      imagesUnsupported);

  // ── 头部 ──
  // 头部在「已有会话 / 加载中 / 加载失败」三态都渲染，高度写死为两行标题的高度、内容
  // 整块垂直居中：切 tab、标题长短都不再顶动版面（规格 2026-08-23 决策 2/3）。新建对话页
  // 没有头部：Agent、项目与设备就在输入框里。
  const liveSessionTitle = useSessionMetaStore((s) =>
    session ? s.metas.get(session.id)?.title : undefined,
  );
  const resolvedSessionTitle = liveSessionTitle ?? session?.title ?? "";
  const headerTitle = session
    ? resolvedSessionTitle || t("chatPanel.untitled")
    : sessionError
      ? t("chatPanel.header.unavailableTitle")
      : t("chatPanel.loading.aria");
  const visiblePromptSuggestion =
    session &&
    !canStop &&
    (currentQueued?.length ?? 0) === 0 &&
    !attentionReason &&
    !fileFull
      ? rawPromptSuggestion
      : null;
  // 输入带的边界只在真的有转录可滚时才有话说：新建会话未首发时没有转录，
  // 上一条会话残留的滚动位置不该在这里画一条线；窄栏里也没有转录。
  const showBandEdge = showBackToBottom && !isNewConversation && !fileFull;
  // 还没有任何转录可看：加载中且既无会话也无消息。骨架与滚动带的 busy 语义共用
  // 这一个判定，两者因此不会各说各话。
  const awaitingTranscript =
    sessionLoading && !session && messages.length === 0;
  const conversation = useSessionConversation(
    session?.id ?? 0,
    Boolean(session && !isNewConversation),
  );
  const [reviewFocusTarget, setReviewFocusTarget] =
    React.useState<ReviewSideFocusTarget | null>(null);
  const handleOpenReviewMessage = React.useCallback(
    (target: ParsedReviewMessage) => {
      const sid = session?.id ?? 0;
      void resolveReviewMessageTarget(target, conversation).then((res) => {
        if (!res.ok) {
          toast.error(t("chatContext.review.openMessageFailed"), {
            description:
              res.reason ||
              (res.notFound
                ? t("chatContext.review.openMessageNotFound")
                : undefined),
          });
          return;
        }
        const resolved = res.target;
        if (resolved.codeFilePath && sid > 0) {
          useFilePreviewTabsStore
            .getState()
            .openReviewPreview(sid, resolved.reviewId, resolved.codeFilePath);
        }
        if (resolved.inConversation) {
          setReviewFocusTarget({
            reviewId: resolved.reviewId,
            itemId: resolved.itemId,
            threadId: resolved.threadId,
            nonce: mintReviewFocusNonce(),
          });
          useToolWindowLayout.getState().show("review");
        } else {
          onOpenReview?.(resolved.reviewId);
        }
      });
    },
    [conversation, onOpenReview, session?.id, t],
  );

  const panel = (
    <TooltipProvider delayDuration={200}>
      {/* Wails 事件订阅器现在挂在 App 顶层的 <ChatStreamsHost />,跨路由长存,
          ChatPanel 这里只读 store 状态、不再自己订阅。 */}

      {showEmpty ? (
        (emptyState ?? null)
      ) : (
        // 关键：isNewConversation → 已有会话 切换时，<ChatComposer> 必须保持挂载，
        // 否则 TipTap editor 实例随子树卸载重建，用户刚发完首条消息焦点就跑了。
        // 布局：工具窗骨架（ChatContextToolWindows → ToolWindowLayout）把编辑区摆在
        //   左边，右侧是工具窗槽位与最右的图标条，都落在外框上 ——
        //   <main> 是内容页（content-sheet）：头部铺顶，下面 transcript + notice +
        //     ChatComposer；新建对话页没有头部，transcript 那一格换成标题，整组居中；
        //   编辑区分屏（EditorSplit）把内容页放在左栏，会话开着文件时右栏是文件
        //     预览；文件占满时内容页缩成窄栏（头部与转录换成窄栏摘要）。
        //   新建会话提示页不显示图标条与工具窗，但编辑区在树里的位置不变——
        //   ChatComposer 固定在输入带那一列的同一个 child 位置，跨分支保持同一 React 实例。
        <ChatContextToolWindows
          sessionId={session?.id ?? 0}
          messages={messages}
          activeMessageId={activeMessageId}
          cwd={session?.cwd ?? ""}
          remote={Boolean(session?.deviceID)}
          cwdUnavailableReason={session?.cwdUnavailableReason}
          projectId={session?.projectId}
          onCwdSpecified={reloadAfterChange}
          onJumpToMessage={handleJumpToMessage}
          sessionInfo={sessionInfoInput}
          processes={sessionProcessesKnown ? sessionProcesses : undefined}
          onRefreshProcesses={refreshProcesses}
          onOpenReview={onOpenReview}
          conversation={conversation}
          agentName={session?.agentName}
          reviewFocusTarget={reviewFocusTarget}
          hidden={isNewConversation}
        >
          <EditorSplit
            sessionId={session?.id ?? 0}
            file={
              <FilePreviewPanel
                sessionId={session?.id ?? 0}
                cwd={session?.cwd ?? ""}
                actions={
                  <EditorSplitFileActions sessionId={session?.id ?? 0} />
                }
              />
            }
          >
            <main
              aria-label={fileFull ? t("editorSplit.rail.title") : undefined}
              className="content-sheet flex min-h-0 min-w-0 flex-1 flex-col"
            >
              {fileFull || isNewConversation ? null : (
                <ChatPanelHeader
                  session={session}
                  title={headerTitle}
                  status={headerStatus}
                  topline={effectiveTopline}
                  agentName={session?.agentName ?? ""}
                  metaTail={session ? relativeTime(session.lastMessageAt) : ""}
                  backgroundTasks={backgroundTasks}
                  processes={sessionProcesses}
                  onOpenProcess={(_process, port) =>
                    void handleOpenProcess(port)
                  }
                  onPreviewProcess={(_process, port) =>
                    openWebPreview(sessionId, `http://localhost:${port}/`)
                  }
                  onKillProcess={handleKillProcess}
                  onProcessesOpenChange={handleProcessesOpenChange}
                  onClearCompletedTasks={handleClearCompleted}
                  onStopTask={
                    canStopBackgroundTask
                      ? (task) => stopSubagent(task.toolUseId)
                      : undefined
                  }
                  onStopSession={stopChildSession}
                  onLocateTask={(task) => {
                    if (task.messageId != null) {
                      transcriptHandleRef.current?.scrollToMessage(
                        task.messageId,
                      );
                    }
                  }}
                  canStop={canStop}
                  stopping={stopping}
                  onStop={(id) => void doStop(id)}
                  onRename={(target) =>
                    setPendingRename({
                      id: target.id,
                      draft: liveSessionTitle ?? target.title,
                    })
                  }
                  canGenerateTitle={canGenerateTitle}
                  titleRegenerating={titleRegenerating}
                  onRegenerateTitle={(id) => void handleRegenerateTitle(id)}
                  onCopyLaunchCommand={(id) => void handleCopyLaunchCommand(id)}
                  onDelete={(id) => handleDelete(id)}
                />
              )}

              {/* ── Body: chat ── 输入框宽度 = transcript 宽度,与对话流同列。 */}
              <div
                className={cn(
                  "flex min-h-0 min-w-0 flex-1 flex-col",
                  isNewConversation && "overflow-y-auto",
                )}
              >
                {fileFull ? (
                  <LiveChatRailSummary
                    sessionId={sessionId}
                    messages={messages}
                    cwd={session?.cwd ?? ""}
                  />
                ) : null}
                {isNewConversation ? (
                  // 上下 auto 外边距把标题与输入带整组居中；放不下时从顶部开始滚。下面还有
                  // 内容时改为固定的上边距：那一块收起、展开、增减，输入框都不跟着动。
                  <h1
                    className={cn(
                      "shrink-0 px-7 pt-10 pb-3 text-center text-2xl font-semibold",
                      newConversationBelow === undefined
                        ? "mt-auto"
                        : "mt-[12vh]",
                    )}
                  >
                    {t("chatPanel.newConversation.heading")}
                  </h1>
                ) : (
                  <section
                    ref={setTranscriptNode}
                    data-testid="chat-transcript-scroll"
                    hidden={fileFull}
                    onScroll={handleTranscriptScroll}
                    // 「下面还会变」由这一条 busy 说，骨架自己对读屏隐身（决策 9）。
                    aria-busy={awaitingTranscript}
                    className="transcript-fade-top min-h-0 flex-1 overflow-auto px-7 pt-6"
                  >
                    {sessionError ? (
                      <SessionLoadError
                        error={sessionError}
                        onRetry={() => void reloadSession()}
                        onClose={() => onSessionDeleted?.()}
                      />
                    ) : awaitingTranscript ? (
                      <TranscriptSkeleton className="ml-10 max-w-measure py-2" />
                    ) : (
                      <>
                        <TranscriptPortsProvider ports={sessionTranscriptPorts}>
                          <LiveChatTranscript
                            ref={transcriptHandleRef}
                            liveSessionId={sessionId}
                            liveActive={active && panelShown}
                            onLiveContentCommitted={followLiveContent}
                            agentName={session?.agentName ?? "Agent"}
                            agentColor={
                              (session?.agentColor as AgentColor) || "agent-1"
                            }
                            cwd={session?.cwd}
                            sessionId={session?.id ?? 0}
                            scrollElement={transcriptElement}
                            virtualize
                            active={transcriptShown}
                            messages={messages}
                            hasEarlierMessages={hasEarlierBlocks}
                            loadingEarlier={loadingEarlierBlocks}
                            onLoadEarlier={() => void loadEarlierBlocks()}
                            fallbackModel={providerPill.resolvedModelId}
                            streaming={streaming}
                            liveCompacting={liveCompacting}
                            reconnecting={reconnecting}
                            readOnly={transcriptReadOnly}
                            onContinue={() => {
                              if (!session) return;
                              void doSend(session.id, session.agentId, {
                                text: t("chatPanel.errorCard.continueMessage"),
                              });
                            }}
                            onRetryTurn={
                              supportsForkSession
                                ? (messageId) => handleRetryTurn(messageId)
                                : undefined
                            }
                            backendType={session?.backendType}
                            onRerun={
                              supportsForkSession
                                ? (messageId) => handleRegenerate(messageId)
                                : undefined
                            }
                            onEdit={
                              supportsForkSession
                                ? (messageId) => handleEdit(messageId)
                                : undefined
                            }
                            onFork={
                              supportsForkSession
                                ? (messageId) => handleFork(messageId)
                                : undefined
                            }
                            onOpenReviewMessage={handleOpenReviewMessage}
                            canFork={canForkMessage}
                            onPlanActionStarted={handlePlanActionStarted}
                            onStopSubagent={
                              canStopBackgroundTask ? stopSubagent : undefined
                            }
                            onStopLocalCommand={handleStopLocalCommand}
                            tabStateKey={scrollStateKey}
                          />
                        </TranscriptPortsProvider>
                        {showBackToBottom ? (
                          <TranscriptJumpControl
                            catchUp={catchUp}
                            turnsBelow={turnsBelow}
                            pendingBelow={pendingBelow}
                            onJump={handleBackToBottom}
                            // 这一端的转录列靠左（滚动容器是整面板宽的 px-7，列本身
                            // 让出 40px 头像 gutter 再封顶 max-w-measure，没有
                            // mx-auto）。药丸要与消息正文、输入框共用一条中线，就得
                            // 按这条列算 —— 与 chat-composer-column 同一组类名。
                            className="ml-10 max-w-measure"
                          />
                        ) : null}
                      </>
                    )}
                  </section>
                )}

                {/* ── 输入带 ──
                    转录、通知、离线横幅、守卫、输入框共用同一条列（决策 5）：左右
                    内边距与转录同值，内容让出 28px 头像列 + gap-3 再封顶
                    --container-measure —— 输入框的第一个字符与消息正文的第一个字符
                    落在同一条竖线上。
                    边界跟随贴底（决策 6）：贴底 = 一整片，没有渐隐；未贴底 = 一段向上
                    渐隐把末行压掉一半，读作"下面还有"——不画分隔线（无边框改版）。
                    信号复用 showBackToBottom（与「回到底部」浮层同条件），零新状态。 */}
                <div
                  data-testid="chat-composer-band"
                  data-scrolled={showBandEdge ? "true" : "false"}
                  className={cn(
                    "relative shrink-0",
                    fileFull ? "px-3 pt-2 pb-3" : "px-7 pt-2 pb-4",
                    isNewConversation && "mb-auto pb-10",
                  )}
                >
                  {showBandEdge ? (
                    <div
                      data-testid="chat-composer-band-fade"
                      aria-hidden="true"
                      className="pointer-events-none absolute inset-x-0 -top-3.5 h-3.5 bg-gradient-to-t from-sheet to-transparent"
                    />
                  ) : null}
                  <div
                    ref={composerColumnRef}
                    data-testid="chat-composer-column"
                    className={cn(
                      "flex flex-col gap-2",
                      isNewConversation
                        ? "mx-auto w-full max-w-2xl"
                        : !fileFull && "ml-10 max-w-measure",
                    )}
                  >
                    {notice ? (
                      <ChatPanelNoticeAlert
                        notice={notice}
                        onDismiss={() => setNotice(null)}
                      />
                    ) : null}
                    <UnsavedTurnNotice sessionId={sessionId} />

                    {/* 会话所在设备已移除（spec 2026-11-30）：与下面的离线二选一。 */}
                    {session && session.deviceID && session.deviceRemoved ? (
                      <MachineRemovedBanner
                        machineName={session.deviceName}
                        fingerprint={session.deviceID}
                        onStartNew={() =>
                          useChatTabsStore
                            .getState()
                            .openNewSession(
                              session.projectId ?? 0,
                              session.agentId,
                              "",
                            )
                        }
                      />
                    ) : null}

                    {/* 会话所在机器离线（R15b）：钉住的档在远端且当前离线，续轮不会改派——
                  给一条走得通的路，而不是让用户对着卡死的输入框干等。 */}
                    {session &&
                    session.deviceID &&
                    !session.deviceRemoved &&
                    session.online === false ? (
                      <MachineOfflineBanner
                        machineName={session.deviceName || session.deviceID}
                        onStartNew={() =>
                          useChatTabsStore
                            .getState()
                            .openNewSession(
                              session.projectId ?? 0,
                              session.agentId,
                              "",
                            )
                        }
                      />
                    ) : null}

                    {/* ── Composer ── */}
                    <ChatComposer
                      ref={composerRef}
                      sending={sendInFlight}
                      // 已有会话的这一轮在跑时提交位让给停止键,Esc 也能停(C2)。
                      running={!!session && canStop}
                      runningDelivery={composerCaps.runningDelivery}
                      onStop={session ? handleComposerStop : undefined}
                      stopping={stopping}
                      editing={activeEditing !== null}
                      editDraft={activeEditing?.text}
                      onCancelEdit={handleCancelEdit}
                      // 新建对话页一打开就抓焦点，用户一进来就能直接打字。分叉成功打开的新
                      // tab 同样要点名抓一次（见 focusComposerOnMount）。除此之外续聊已有
                      // 会话不抢焦点，避免打断侧栏切换的鼠标交互。
                      autoFocusOnMount={
                        isNewConversation || focusComposerOnMount
                      }
                      sendBlocked={newConversationBlocked}
                      onDraftChange={
                        isNewConversation ? handleNewDraftChange : undefined
                      }
                      // 窄栏放不下底栏那排设置与计量，只留输入与发送。
                      leadingControls={
                        fileFull ? undefined : composerLeadingControls
                      }
                      trailingControls={
                        fileFull ? undefined : composerTrailingControls
                      }
                      onShiftTab={
                        isModeSwitchable && !modeSwitchingDisabled
                          ? cyclePermissionMode
                          : undefined
                      }
                      topSlot={composerTopSlot}
                      onSubmit={handleComposerSubmitStable}
                      backendType={activeBackendType}
                      agentId={session?.agentId ?? newSessionAgent?.id ?? 0}
                      cwd={composerCwd}
                      localCommandHistoryScope={localCommandHistoryScope}
                      onCommandModeChange={handleLocalCommandModeChange}
                      // 草稿里已有图片时不收走：换回收图片的 Agent 就能接着发。
                      supportsImageInput={
                        supportsImageInput ||
                        (isNewConversation && draftHasImages)
                      }
                      textOnlyModelName={textOnlyModelName}
                      onCommandSubmit={handleCommandSubmit}
                      onSlashRpc={handleSlashRpc}
                      promptSuggestion={visiblePromptSuggestion}
                      onDismissPromptSuggestion={handleDismissPromptSuggestion}
                    />
                    {isNewConversation ? (
                      <>
                        {imagesUnsupported && caps ? (
                          <p
                            role="status"
                            className="text-xs text-status-waiting-text"
                          >
                            {t("chatPanel.errors.imageUnsupported")}
                          </p>
                        ) : null}
                        {/* 芯片按 Agent、项目、设备的次序画进输入框。 */}
                        {onNewSessionSelect ? (
                          <NewSessionPickers
                            agentId={newSessionAgent?.id ?? 0}
                            projectId={newSessionProjectId}
                            chipSlot={chipSlot}
                            disabled={sendInFlight}
                            onSelect={onNewSessionSelect}
                            onPicked={focusComposer}
                          />
                        ) : null}
                        {newSessionAgent ? (
                          <NewSessionDeviceHost
                            chipSlot={chipSlot}
                            agentId={newSessionAgent.id}
                            agentName={newSessionAgent.name}
                            projectId={newSessionProjectId}
                            projectName={newSessionProjectName}
                            engineProfileId={engineOverride}
                            manualDevice={manualDevice}
                            profiles={engineProfiles}
                            onManualDevice={setManualDevice}
                            onUseEngineProfile={setEngineOverride}
                            onPicked={focusComposer}
                            onTarget={setNewSessionTarget}
                            onPending={setNewSessionTargetPending}
                          />
                        ) : null}
                        {onNewSessionSelect ? (
                          <NewSessionRecents
                            agentId={newSessionAgent?.id ?? 0}
                            projectId={newSessionProjectId}
                            disabled={sendInFlight}
                            onSelect={onNewSessionSelect}
                            onPicked={focusComposer}
                          />
                        ) : null}
                        {/* 收起时不卸载：卡片里写到一半的回复与在途的提交还在。 */}
                        {newConversationBelow === undefined ? null : (
                          <div hidden={hasNewDraft || sendInFlight}>
                            {newConversationBelow}
                          </div>
                        )}
                      </>
                    ) : null}
                  </div>
                </div>
              </div>
            </main>
          </EditorSplit>
        </ChatContextToolWindows>
      )}
      <ChatPanelConfirmDialogs
        pendingRegenId={pendingRegenId}
        setPendingRegenId={setPendingRegenId}
        onConfirmRegenerate={() => void confirmRegenerate()}
        pendingForkId={pendingForkId}
        setPendingForkId={setPendingForkId}
        forkInFlight={forkInFlight}
        onConfirmFork={() => void confirmFork()}
        pendingDeleteId={pendingDeleteId}
        setPendingDeleteId={setPendingDeleteId}
        onConfirmDelete={() => void confirmDelete()}
        pendingRename={pendingRename}
        setPendingRename={setPendingRename}
        onConfirmRename={() => void confirmRename()}
      />
    </TooltipProvider>
  );

  // 转录 / 预览面板里点文件链接「文件不在本机」时,原因取决于会话在哪台机器上。
  // 判据与文件侧栏的 remote 同一个(LoadSession 出口已把本机指纹收敛成空串);
  // 新会话还没落库时不知道,不猜。
  const sessionLocation = session
    ? session.deviceID
      ? "remote"
      : "local"
    : undefined;
  // 转录链接按会话已认领的工作根归属(spec「文件链接」),与标题栏胶囊同一份集合。
  const claimedRoots = useSessionRoot(session?.id ?? 0).roots;
  const sessionCwd = session?.cwd ?? "";
  const linkRoots = React.useMemo(
    () => (sessionCwd ? toLinkRoots(claimedRoots, sessionCwd) : undefined),
    [claimedRoots, sessionCwd],
  );

  return (
    <SessionLocationProvider location={sessionLocation} roots={linkRoots}>
      {panel}
    </SessionLocationProvider>
  );
}

export { ChatPanel };
export type { ChatPanelProps };
