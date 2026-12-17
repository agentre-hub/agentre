// 行视图装配:把宿主的头像、cwd、回调包成 render context,并把单个虚拟行渲染出来。
//
// 两件事合成一处,因为它们共用同一批入参(回调 / live 内容契约 / cwd),拆成两个 hook
// 只会让这批入参在组件里出现两遍:
//   1. `renderCtx` —— 交给共享包的 <TranscriptRenderContext.Provider>。头像节点由宿主
//      给(包里的 MessageRow / ChatMessage 不认识桌面端的 16 色 agent 调色板与
//      icon-registry,只借包的 MESSAGE_AVATAR_CLASS 对齐头像列尺寸);这批回调先过
//      useTranscriptCallbacks 的稳定代理(useEvent 模式),只读调用方不传的按存在性门控。
//   2. `renderRowView` —— 单个虚拟行的内容。非 live 行的 live* prop 全部收敛到稳定空值,
//      让 TranscriptRowView 的 React.memo shallow 比较恒命中 —— 每个流式 chunk 只有
//      live 消息(和指示器宿主末行)重渲。
import * as React from "react";

import {
  MESSAGE_AVATAR_CLASS,
  TranscriptRowView,
  type ParsedReviewMessage,
  type PlanActionStream,
  type TranscriptRenderContextValue,
  type TranscriptRow,
} from "@agentre-hub/agentre-ui";

import { useSessionMetaStore } from "../../../../stores/session-meta-store";
import { useTranscriptCallbacks } from "../../use-transcript-callbacks";
import { AgentAvatar } from "../../primitives";
import type { AgentColor } from "../../types";
import { useAgentIdentity } from "../../use-agent-identity";
// 只借组件的 live 内容契约(它比包的 LiveRowContent 多带 liveRetry / liveTurn);
// type-only 导入,不会和 ../../transcript 成运行时环。
import type { TranscriptLiveContent } from "../transcript";

export function useTranscriptRowView({
  agentName,
  agentColor,
  cwd,
  sessionId,
  tabStateKey,
  backendType,
  onRerun,
  onContinue,
  onRetryTurn,
  onEdit,
  onFork,
  canFork,
  onPlanActionStarted,
  onStopSubagent,
  onStopLocalCommand,
  onOpenReviewMessage,
  liveByMessageId,
  lastAssistantId,
  streaming,
  liveCompacting,
  reconnecting,
  fallbackModel,
  readOnly = false,
}: {
  agentName: string;
  agentColor: AgentColor;
  /** 会话的工作目录,用于工具卡片把 cwd 内路径展示为相对路径。 */
  cwd?: string;
  /** 当前 chat session id —— AskUserQuestionCard 提交答案时要带它去 Wails 绑定。 */
  sessionId?: number;
  /** Stable mounted chat tab key for UI drafts that survive route/tab remounts. */
  tabStateKey?: string;
  /** 会话的后端类型,登录失效的错误卡据此给命令。 */
  backendType?: string;
  onRerun?: (messageId: number) => void;
  onContinue?: (messageId: number) => void;
  onRetryTurn?: (messageId: number) => void;
  onEdit?: (messageId: number) => void;
  onFork?: (messageId: number) => void;
  /** 这条回复此刻是否可分叉（后端按整条转录重算的会话级列表）。 */
  canFork?: (messageId: number) => boolean;
  onPlanActionStarted?: (stream: PlanActionStream, userText: string) => void;
  onStopSubagent?: (toolUseId: string) => void;
  onStopLocalCommand?: (terminalId: string) => void | Promise<void>;
  onOpenReviewMessage?: (target: ParsedReviewMessage) => void;
  /** 各消息此刻的流式内容,按 messageId 索引;表里有 key 的消息才在流式中。 */
  liveByMessageId?: ReadonlyMap<number, TranscriptLiveContent>;
  /** 生成指示器(三个点)的宿主消息 id。 */
  lastAssistantId: number | null;
  // 这四个在组件那一侧已经取过默认值(streaming/liveCompacting/reconnecting=false、
  // fallbackModel=""),到这里就是实打实的值 —— 行组件要的是 boolean 而不是 undefined。
  streaming: boolean;
  liveCompacting: boolean;
  reconnecting: boolean;
  fallbackModel: string;
  readOnly?: boolean;
}): {
  renderCtx: TranscriptRenderContextValue;
  renderRowView: (row: TranscriptRow) => React.ReactElement;
} {
  // 这批回调的稳定代理(useEvent 模式)住在 useTranscriptCallbacks 里。
  const {
    stableOnRerun,
    stableOnContinue,
    stableOnRetryTurn,
    stableOnEdit,
    stableOnFork,
    stableOnPlanActionStarted,
    stableOnStopSubagent,
    stableOnStopLocalCommand,
    stableOnOpenReviewMessage,
    hasStopLocalCommand,
  } = useTranscriptCallbacks({
    onRerun,
    onContinue,
    onRetryTurn,
    onEdit,
    onFork,
    onPlanActionStarted,
    onStopSubagent,
    onStopLocalCommand,
    onOpenReviewMessage,
  });

  // 转录头像也画**完整身份**（规格 2026-11-02 决策 17）：会话 meta 只有名字与颜色，
  // 图标 key 与上传图片要按 sessionId 找回 agentId，再从 chat-agents-store 取。
  const agentId = useSessionMetaStore((s) =>
    sessionId ? s.metas.get(sessionId)?.agentId : undefined,
  );
  const identity = useAgentIdentity(agentId);

  // 这几个回调在 context 里只看「传没传」(传了就递稳定代理,代理调用时转给最新那个),
  // 所以 memo 依赖的是存在性而不是身份:ChatPanel 每个流式 flush 都给新的 inline
  // 箭头函数,按身份依赖会让 context 逐帧换新、所有挂着的行跟着重渲。
  const hasEdit = onEdit != null;
  const hasContinue = onContinue != null;
  const hasRetryTurn = onRetryTurn != null;
  const hasRerun = onRerun != null;
  const hasFork = onFork != null;
  const hasStopSubagent = onStopSubagent != null;
  const hasOpenReviewMessage = onOpenReviewMessage != null;

  const renderCtx = React.useMemo<TranscriptRenderContextValue>(
    () => ({
      agentName,
      // 头像节点由宿主给：包里的 MessageRow / ChatMessage 不认识桌面端的 16 色
      // agent 调色板与 icon-registry，只借包的 MESSAGE_AVATAR_CLASS 对齐头像列尺寸。
      agentAvatar: (
        <AgentAvatar
          // 完整身份在 store 里时以它为准；不在时回落会话 meta 的名字与颜色。
          name={identity?.name || agentName}
          initials={(identity?.name || agentName).charAt(0)}
          color={(identity?.color as AgentColor) || agentColor}
          avatarIcon={identity?.avatarIcon}
          avatarDataUrl={identity?.avatarDataUrl}
          size="md"
          className={MESSAGE_AVATAR_CLASS}
        />
      ),
      cwd,
      // 只读调用方不传 onEdit/onRerun 时，上游 ref 为 undefined；
      // 此处有条件地传入稳定代理，让行视图能用 ctx?.onEdit 作存在性门控。
      onEdit: hasEdit ? stableOnEdit : undefined,
      onContinue: hasContinue ? stableOnContinue : undefined,
      onRetryTurn: hasRetryTurn ? stableOnRetryTurn : undefined,
      backendType,
      onPlanActionStarted: stableOnPlanActionStarted,
      onStopLocalCommand: hasStopLocalCommand
        ? stableOnStopLocalCommand
        : undefined,
      onStopSubagent: hasStopSubagent ? stableOnStopSubagent : undefined,
      onOpenReviewMessage: hasOpenReviewMessage
        ? stableOnOpenReviewMessage
        : undefined,
      onRerun: hasRerun ? stableOnRerun : undefined,
      onFork: hasFork ? stableOnFork : undefined,
      canFork,
      sessionId: sessionId ?? 0,
      tabStateKey,
      ...(readOnly ? { readOnly: true } : {}),
    }),
    [
      agentColor,
      agentName,
      backendType,
      canFork,
      cwd,
      identity,
      hasStopLocalCommand,
      hasEdit,
      hasContinue,
      hasRetryTurn,
      hasRerun,
      hasFork,
      hasStopSubagent,
      hasOpenReviewMessage,
      readOnly,
      sessionId,
      stableOnEdit,
      stableOnContinue,
      stableOnRetryTurn,
      stableOnPlanActionStarted,
      stableOnStopLocalCommand,
      stableOnStopSubagent,
      stableOnOpenReviewMessage,
      stableOnRerun,
      stableOnFork,
      tabStateKey,
    ],
  );

  // renderRowView:单个虚拟行的内容。非 live 行的 live* prop 全部收敛到稳定空值,
  // 让 TranscriptRowView 的 React.memo shallow 比较恒命中 —— 每个流式 chunk 只有
  // live 消息(和指示器宿主末行)重渲。
  const renderRowView = React.useCallback(
    (row: TranscriptRow) => {
      // 本行所属消息此刻的流式内容(没有 = 该消息不在流式中)。多条流并存时各查各的。
      const live = liveByMessageId?.get(row.messageId);
      const isLiveTail = row.isLastOfMessage && live != null;
      const showIndicator =
        row.isLastOfMessage &&
        streaming &&
        lastAssistantId != null &&
        row.messageId === lastAssistantId;
      return (
        <TranscriptRowView
          row={row}
          liveTail={isLiveTail ? (live?.liveTail ?? "") : ""}
          liveBlocks={isLiveTail ? live?.liveBlocks : undefined}
          liveRetry={isLiveTail ? (live?.liveRetry ?? null) : null}
          showIndicator={showIndicator}
          compacting={showIndicator && isLiveTail && liveCompacting}
          reconnecting={showIndicator && reconnecting}
          liveTurn={isLiveTail ? (live?.liveTurn ?? null) : null}
          // 「这一轮在不在跑」如实传给包,不再让它从 liveBlocks 的存在性反推:
          // 桌面端的真相就是 liveByMessageId 的成员资格(表里有 key 的消息就在
          // 流式中),而那张表的每一项恒带 liveBlocks 数组 —— 所以这与旧判据
          // 逐帧等价,只是把判据本身说清楚了。
          // 后台 subagent 活动流例外:它在一条早已收尾的消息上画内层块,这条消息
          // 并没有一轮在跑(sess-4932)。
          turnRunning={isLiveTail && !live?.background}
          fallbackModel={fallbackModel}
        />
      );
    },
    [
      fallbackModel,
      lastAssistantId,
      liveByMessageId,
      liveCompacting,
      reconnecting,
      streaming,
    ],
  );

  return { renderCtx, renderRowView };
}
