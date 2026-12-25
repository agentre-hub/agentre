import * as React from "react";
import { useTranslation } from "react-i18next";

import { splitErrorDetail } from "@/lib/error-detail";
import { projectKey } from "@/lib/new-conversation";
import type { ChatMessage, useChatSession } from "@/hooks/use-chat-session";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { writeLastAgentId } from "@/stores/last-agent-persistence";
import { useChatStreamsStore } from "@/stores/chat-streams-store";
import {
  messageQueueStore,
  useMessageQueue,
  useMessageQueueStore,
} from "@/stores/message-queue-store";
import { useSessionConnectionState } from "@/stores/session-conn-store";

import type { DeliveryProfile } from "../capability/types";
import {
  isChatStopNoActiveError,
  isExactCompactCommand,
  isExactNewCommand,
  parseGoalCommand,
  type GoalCommand,
} from "./commands";
import type { SetChatPanelNotice } from "./notice";
import {
  beginTurn,
  mergeTurnRows,
  optimisticAssistantPlaceholder,
  optimisticUser,
} from "./optimistic";
import { desktopQueueActions } from "./queue-actions-desktop";
import { queueErrorDetail } from "./queue-failure";

import type { ChatComposerHandle, ChatComposerSubmit } from "../chat";

import {
  ClearChatGoal,
  CompactChatSession,
  GetChatGoal,
  GetChatLaunchCommand,
  PeerRunFresh,
  SendChatMessage,
  SetChatGoal,
  StartChatGoal,
  StopChatMessage,
} from "../../../../wailsjs/go/app/App";
import { chat_svc } from "../../../../wailsjs/go/models";

import {
  copyTextWithToast,
  expectedSteerMode,
  noteInterrupted,
  recordRecentCombo,
  useUnansweredClaims,
  type OutgoingMessage,
  type SendSurfaceReplyInput,
  type SteerDeliveryMode,
} from "@agentre-hub/agentre-ui";

type ChatSession = ReturnType<typeof useChatSession>;
type ChatAgentItem = chat_svc.ChatAgentItem;

// 新会话派发结果的种类与设备身份：空会话态首发时据此决定走本地 Send 还是派到另一台桌面端
// （PeerRunFresh）。由新会话设备芯片（NewSessionDeviceHost）报上来。
type NewSessionDispatchTarget = {
  kind: "local" | "desktop" | "daemon";
  deviceId: string;
  deviceName: string;
};

type UseChatActionsOptions = {
  sessionId: number;
  session: ChatSession["session"];
  newSessionAgent?: ChatAgentItem | null;
  newSessionContext?: { projectId?: number };
  /** 仅新建会话生效：未绑定项目但有明确工作目录（如「让 agent 修改」应用目录）时透传给 SendChatMessage。 */
  newSessionCwd?: string;
  messages: readonly ChatMessage[];
  setMessages: ChatSession["setMessages"];
  reloadSession: ChatSession["reload"];
  openStream: ReturnType<typeof useChatStreamsStore.getState>["openStream"];
  followTranscriptBottom: () => void;
  composerRef: React.RefObject<ChatComposerHandle | null>;
  setSendInFlight: React.Dispatch<React.SetStateAction<boolean>>;
  setNotice: SetChatPanelNotice;
  onSessionCreated?: (sessionId: number, agentId: number) => void;
  onPeerSessionCreated?: (peer: {
    fingerprint: string;
    // 派到远端桌面端的那条对话按 conversation_id 寻址，不是本机 chat_sessions.id。
    conversationId: string;
    title: string;
    deviceName: string;
  }) => void;
  onSidebarShouldReload?: () => void;
  streaming: boolean;
  /**
   * 当前会话这一轮还停得下来（chat-panel 的 canStop：本地 stream 或服务端
   * running/waiting）。它落回 false 即回合结束，stopping 随之复位。省略视为 false。
   */
  canStop?: boolean;
  activeBackendType: string;
  /** 当前 runtime 支持生成中插入消息（steer）。false 时不排队，提示等本轮结束。 */
  canSteer: boolean;
  /** 最近一次知道的送达能力；null / 省略 = 还不知道。 */
  delivery?: DeliveryProfile | null;
  /** 重问一次送达能力。 */
  refreshDelivery?: () => Promise<unknown>;
  isModeSwitchable: boolean;
  permissionModeValue: string;
  supportsImageInput: boolean;
  supportsCompactRPC: boolean;
  /** 新会话的派发结果；null = 还没算出来或无处可跑（都走本地 Send，由后端派发）。 */
  newSessionTarget: NewSessionDispatchTarget | null;
  /** 新会话「只影响这一次」手动指定的设备指纹；空 = 自动。仅首发随 Send 透传。 */
  execDevice: string;
  /** 新会话「这次改用」的引擎配置；0 = 成员生效的那份。仅首发随 Send 透传。 */
  engineProfileId: number;
  /**
   * 看板任务「开始会话」的任务 id；仅首发随 Send 透传，后端据此在首轮附上交付审阅的开工
   * 说明。省略或 0 = 普通会话。
   */
  issueId?: number;
  providerKey: string;
  modelKey: string;
  cliModelMode?: string;
  cliModel?: string;
  /**
   * 新会话所用引擎配置的账号级同步身份（本地 ID 在两台桌面端上不同）。派到另一台桌面端时
   * 随首条消息过线，对端复核自己通过后照此执行、不重挑；省略 = 对端按成员生效的那份。
   */
  engineProfileSyncId?: string;
  /** 草稿态选中的思考力度；空串 = 跟随后端配置。仅新建会话随首条消息落库。 */
  reasoningEffort: string;
  /** 新建会话建成（首发 / /goal 起头）后调用：瞬态 ModelTarget 此刻才随会话落库。 */
  recordDraftTarget: () => void;
  /** activeEditing !== null。编辑态下回车走 confirmEdit，不起新一轮。 */
  editing: boolean;
  confirmEdit: (newText: string) => Promise<void>;
};

type ChatActions = {
  doSend: (
    targetSessionId: number,
    agentId: number,
    message: ChatComposerSubmit,
    permissionModeOverride?: string,
  ) => Promise<void>;
  /** 界面插件发出一条用户消息：空闲时开新一轮，运行中排队；没有发出去就 reject。 */
  doSendSurfaceReply: (input: SendSurfaceReplyInput) => Promise<void>;
  doStop: (sid: number) => Promise<void>;
  /** 当前会话已点停止、这一轮还没结束。提交位与顶带的停止键共用这一份。 */
  stopping: boolean;
  doCancelQueued: (sid: number, queuedId: string) => Promise<void>;
  doClearQueued: (sid: number) => Promise<void>;
  doWithdrawQueued: (sid: number, queuedId: string) => Promise<void>;
  doChangeQueuedMode: (
    sid: number,
    queuedId: string,
    mode: SteerDeliveryMode,
  ) => Promise<void>;
  /** 处理「未发送」的消息：恢复到输入框（restore）或丢弃。 */
  doSettleDropped: (restore: boolean) => Promise<void>;
  handleCopyLaunchCommand: (sid: number) => Promise<void>;
  handleComposerSubmit: (message: ChatComposerSubmit | string) => void;
};

/** 对话里最后一条消息的 seq。刚发出、还没重取的行没有 seq，各算作往后一条。 */
function lastSeqOf(messages: readonly ChatMessage[]): number {
  return messages.reduce(
    (last, { seq }) => (seq ? Math.max(last, seq) : last + 1),
    0,
  );
}

// useChatActions 收拢 composer / 头部触发的那一族会话 RPC:首发与续发、压缩、目标
// (goal) 命令、排队与撤销、软中断、复制启动命令,以及把回车分派到它们身上的那段
// 路由。它们共用「fire-and-forget + 失败落成 notice」这一套形状,彼此又互相调用
// (goal set 完接着 doSend、enqueue 撞上轮结束回退成 doSend),拆开只会把闭包摊薄。
function useChatActions({
  sessionId,
  session,
  newSessionAgent,
  newSessionContext,
  newSessionCwd,
  messages,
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
  canStop = false,
  activeBackendType,
  canSteer,
  delivery = null,
  refreshDelivery,
  isModeSwitchable,
  permissionModeValue,
  supportsImageInput,
  supportsCompactRPC,
  newSessionTarget,
  execDevice,
  engineProfileId,
  issueId = 0,
  providerKey,
  modelKey,
  cliModelMode,
  cliModel,
  engineProfileSyncId,
  reasoningEffort,
  recordDraftTarget,
  editing,
  confirmEdit,
}: UseChatActionsOptions): ChatActions {
  const { t } = useTranslation();

  // 点了停止的那个会话。停止 RPC 回来不等于这一轮结束（aborted 事件稍后才到），
  // 所以它一直挂到 canStop 落回 false；按会话记，切到别的会话不会把那边也显示成在停。
  const [stoppingSessionId, setStoppingSessionId] = React.useState<
    number | null
  >(null);
  React.useEffect(() => {
    if (!canStop) setStoppingSessionId(null);
  }, [canStop]);
  const stopping =
    canStop && stoppingSessionId !== null && stoppingSessionId === sessionId;

  // 排队动作交回来的内容，哪个面板显示这条会话就由哪个放进输入框。
  const returnedDraft = useMessageQueueStore((s) => s.drafts.get(sessionId));
  React.useEffect(() => {
    const composer = composerRef.current;
    if (!returnedDraft || !composer) return;
    const draft = useMessageQueueStore.getState().takeDraft(sessionId);
    if (draft) composer.appendDraft(draft.text, draft.images);
  }, [composerRef, returnedDraft, sessionId]);

  // 用户从新建对话页发出的第一条成功了：记下这次的选择，下次打开沿用。
  function recordStarted(agentId: number) {
    recordDraftTarget();
    const projectId = newSessionContext?.projectId ?? 0;
    recordRecentCombo({
      agentId: String(agentId),
      projectId: projectKey(projectId),
    });
    writeLastAgentId(agentId);
  }

  // 失败提示上的「重试」隔了一段时间才点：未建成的对话按那时屏幕上选的 Agent、项目与
  // 设备发，不用失败那一刻的旧选择。
  const retrySendRef = React.useRef<
    (
      targetSessionId: number,
      agentId: number,
      message: ChatComposerSubmit,
      permissionModeOverride?: string,
    ) => void
  >(() => {});
  React.useLayoutEffect(() => {
    retrySendRef.current = (target, agentId, message, mode) =>
      void doSend(
        target,
        target === 0 ? (newSessionAgent?.id ?? agentId) : agentId,
        message,
        mode,
      );
  });

  async function doSend(
    targetSessionId: number,
    agentId: number,
    message: ChatComposerSubmit,
    permissionModeOverride?: string,
  ) {
    const text = message.text.trim();
    const images = message.images ?? [];
    const sendImages = images.map((image) => ({
      name: image.name,
      dataUrl: image.dataUrl,
    }));
    // 发送消息时强制跟随到底部，无论用户当前在哪里
    followTranscriptBottom();
    setSendInFlight(true);
    // 调用点都是 void doSend(...) fire-and-forget；这里必须自吞错误成 notice，
    // 否则 RPC 失败时 UI 完全无声（用户在 composer 干瞪眼）。doEnqueue 的 fallback
    // 也走这里，set notice 后不 rethrow，正好顶替 doEnqueue 原本的 setNotice。
    try {
      // 派到另一台桌面端：空会话态且派发选中的是另一台桌面端（kind=desktop）时，新建
      // 会话走 peer RunFresh（对端真实会话 id 回传），不走本地 Send。agentred 与本机不变。
      if (
        targetSessionId === 0 &&
        newSessionTarget?.kind === "desktop" &&
        newSessionTarget.deviceId
      ) {
        const ack = await PeerRunFresh({
          fingerprint: newSessionTarget.deviceId,
          agentId,
          projectId: newSessionContext?.projectId ?? 0,
          title: text,
          text,
          ...(sendImages.length > 0 ? { images: sendImages } : {}),
          permissionMode:
            permissionModeOverride ??
            (isModeSwitchable ? permissionModeValue : ""),
          ...(providerKey ? { providerKey, modelKey } : {}),
          ...(cliModelMode ? { cliModelMode, cliModel: cliModel ?? "" } : {}),
          // 选定的设备就是 fingerprint；引擎配置与会话级覆盖随同过线，对端复核通过后照此
          // 执行、不通过把原因返回（上面的 catch 把它显示成 notice），绝不重挑。
          ...(engineProfileSyncId ? { engineProfileSyncId } : {}),
          // 派到另一台桌面端的新对话同样只在这一次（恒为新建）随首条消息过线，
          // 与上面那对瞬态 ModelTarget 同一条规则。
          ...(reasoningEffort ? { reasoningEffort } : {}),
        } as Parameters<typeof PeerRunFresh>[0]);
        recordStarted(agentId);
        onPeerSessionCreated?.({
          fingerprint: newSessionTarget.deviceId,
          conversationId: ack?.conversationId ?? "",
          title: text,
          deviceName: newSessionTarget.deviceName,
        });
        onSidebarShouldReload?.();
        return;
      }
      // 新建会话路径：把项目上下文带上（仅 targetSessionId=0 时生效）；
      // 已存在会话续发：projectId 在 Send 端被忽略，传 0 也无害。
      const sendPayload: Record<string, unknown> = {
        sessionId: targetSessionId,
        agentId,
        text,
        projectId:
          targetSessionId === 0 ? (newSessionContext?.projectId ?? 0) : 0,
        permissionMode:
          permissionModeOverride ??
          (isModeSwitchable ? permissionModeValue : ""),
        // 新建会话首发前预选：瞬态 ModelTarget 随 SendRequest.ProviderKey/ModelKey 透传,
        // 与 Session 一同落库（spec 2026-08-11「新建与已有会话流程」）。已有会话后端忽略
        // 该字段（改 target 走 SetChatSessionModelTarget）。
        ...(targetSessionId === 0 && cliModelMode
          ? { cliModelMode, cliModel: cliModel ?? "" }
          : {}),
        ...(targetSessionId === 0 && providerKey
          ? { providerKey, modelKey }
          : {}),
        // 草稿态选中的思考力度：同一条规则（spec 2026-09-01「新建会话」），随首条
        // 消息与 Session 一同落库。空串 = 跟随后端配置，不必发（后端缺省即空）；
        // 已有会话由后端忽略（改档位走 SetChatSessionReasoningEffort）。
        ...(targetSessionId === 0 && reasoningEffort
          ? { reasoningEffort }
          : {}),
        // 新会话「只影响这一次」的设备与「这次改用」的引擎配置：同一条规则，仅新建会话
        // 生效；没选时不传，后端按派发规则选设备、用成员生效的那份引擎配置。
        ...(targetSessionId === 0 && execDevice ? { execDevice } : {}),
        ...(targetSessionId === 0 && engineProfileId > 0
          ? { engineProfileId }
          : {}),
        ...(targetSessionId === 0 && issueId > 0 ? { issueId } : {}),
        ...(targetSessionId === 0 && newSessionCwd
          ? { cwd: newSessionCwd }
          : {}),
      };
      if (sendImages.length > 0) sendPayload.images = sendImages;
      const resp = await SendChatMessage(
        chat_svc.SendRequest.createFrom(sendPayload),
      );
      // 新建会话路径：通知父级把 selectedSessionId 切到新 id。
      if (targetSessionId === 0 && resp.sessionId) {
        recordStarted(agentId);
        onSessionCreated?.(resp.sessionId, agentId);
      }
      setMessages((prev) =>
        mergeTurnRows(prev, [
          optimisticUser(resp.userMessageId, resp.sessionId, text, images),
          optimisticAssistantPlaceholder(
            resp.assistantMessageId,
            resp.sessionId,
          ),
        ]),
      );
      // 乐观写 running: 后端 Send 已把 sess.AgentStatus="running" 落库, 但 turn
      // 起手没 emit session_status 事件, tab / 详情 toolbar 单纯读 store 会停在
      // 上一轮的 idle。这里同步翻成 running, 让所有订阅者一帧内看到运行态。
      beginTurn(openStream, {
        name: resp.stream,
        sessionId: resp.sessionId,
        assistantMessageId: resp.assistantMessageId,
        streamStartedAt: Date.now(),
      });
      // 创建新会话时后端在 RPC 内已写入 AgentStatus="running" 并落库，
      // 立刻 reload 让左侧 sidebar 同步出现新会话 + running 状态，不用等 turn 结束。
      onSidebarShouldReload?.();
    } catch (e: unknown) {
      const { msg, detail } = splitErrorDetail(e);
      console.error("[chat] send failed", e);
      // 发送失败:ChatComposer 已清空输入框,这里把文本 + 图片原样放回(草稿保留),
      // 并给 notice 挂 Retry / Discard 动作。Retry 用同一份 message 重新 doSend;
      // Discard 清掉恢复的草稿。msg(headline)拼进 notice 文本让用户知道为什么失败,
      // cause(detail)按既有规则只在存在时渲染成详情块。
      composerRef.current?.restoreDraft(text, images);
      const retryMessage: ChatComposerSubmit =
        images.length > 0 ? { text, images } : { text };
      setNotice({
        kind: "error",
        text: `${t("chatPanel.sendRetry.restored")} · ${msg}`,
        detail,
        actions: {
          retry: () => {
            setNotice(null);
            retrySendRef.current(
              targetSessionId,
              agentId,
              retryMessage,
              permissionModeOverride,
            );
          },
          discard: () => {
            composerRef.current?.clearDraft();
            setNotice(null);
          },
        },
      });
    } finally {
      setSendInFlight(false);
    }
  }

  async function doCompact(sid: number) {
    if (!sid) return;
    try {
      followTranscriptBottom();
      const resp = await CompactChatSession({ sessionId: sid });
      setMessages((prev) =>
        mergeTurnRows(prev, [
          optimisticAssistantPlaceholder(
            resp.assistantMessageId,
            resp.sessionId,
          ),
        ]),
      );
      beginTurn(openStream, {
        name: resp.stream,
        sessionId: resp.sessionId,
        assistantMessageId: resp.assistantMessageId,
        streamStartedAt: Date.now(),
      });
      onSidebarShouldReload?.();
    } catch (e: unknown) {
      const { msg, detail } = splitErrorDetail(e);
      console.error("[chat] compact failed", e);
      setNotice({
        kind: "error",
        text: t("chatPanel.errors.compact", { msg }),
        detail,
      });
    }
  }

  async function doGoal(sid: number, agentId: number, cmd: GoalCommand) {
    if (!sid) return;
    try {
      if (cmd.kind === "get") {
        const resp = await GetChatGoal({ sessionId: sid });
        const goal = resp.goal;
        setNotice({
          kind: "info",
          text: goal
            ? t("chatPanel.goal.current", {
                objective: goal.objective,
                status: goal.status,
                tokens: goal.tokensUsed ?? 0,
              })
            : t("chatPanel.goal.empty"),
        });
        return;
      }
      if (cmd.kind === "clear") {
        await ClearChatGoal({ sessionId: sid });
        setNotice({ kind: "info", text: t("chatPanel.goal.cleared") });
        return;
      }
      const payload =
        cmd.kind === "set"
          ? { sessionId: sid, objective: cmd.objective, status: "active" }
          : { sessionId: sid, status: cmd.status };
      const resp = await SetChatGoal(payload);
      setNotice({
        kind: "info",
        text: resp.goal
          ? t("chatPanel.goal.updatedWithObjective", {
              objective: resp.goal.objective,
            })
          : t("chatPanel.goal.updated"),
      });
      if (cmd.kind === "set") {
        await doSend(sid, agentId, { text: cmd.objective });
      }
    } catch (e: unknown) {
      const { msg, detail } = splitErrorDetail(e);
      console.error("[chat] goal failed", e);
      setNotice({
        kind: "error",
        text: t("chatPanel.errors.goal", { msg }),
        detail,
      });
    }
  }

  async function doStartGoal(
    agentId: number,
    cmd: Extract<GoalCommand, { kind: "set" }>,
  ) {
    try {
      const resp = await StartChatGoal({
        agentId,
        projectId: newSessionContext?.projectId ?? 0,
        objective: cmd.objective,
        status: "active",
        permissionMode: isModeSwitchable ? permissionModeValue : "",
        // /goal 起头的新会话与首发建出的是同一件事：草稿态的瞬态选择同样只在这一次
        // 随会话落库（与 doSend 的 sendPayload 同一条规则）。
        ...(providerKey ? { providerKey, modelKey } : {}),
        ...(reasoningEffort ? { reasoningEffort } : {}),
      });
      if (resp.sessionId) {
        recordStarted(agentId);
        onSessionCreated?.(resp.sessionId, agentId);
      }
      onSidebarShouldReload?.();
      setNotice({
        kind: "info",
        text: resp.goal
          ? t("chatPanel.goal.updatedWithObjective", {
              objective: resp.goal.objective,
            })
          : t("chatPanel.goal.updated"),
      });
      if (resp.sessionId) {
        await doSend(resp.sessionId, agentId, { text: cmd.objective });
      }
    } catch (e: unknown) {
      const { msg, detail } = splitErrorDetail(e);
      console.error("[chat] start goal failed", e);
      setNotice({
        kind: "error",
        text: t("chatPanel.errors.goal", { msg }),
        detail,
      });
    }
  }

  function notifyCompactNeedsSession() {
    setNotice({
      kind: "info",
      text: t("chatPanel.compact.needsSession"),
    });
  }

  const returnDraft = useMessageQueueStore.getState().returnDraft;
  useUnansweredClaims({
    queue: useMessageQueue(sessionId),
    store: messageQueueStore(sessionId),
    connected: useSessionConnectionState(sessionId) === "connected",
    actions: () => desktopQueueActions(sessionId),
    giveBack: (draft) => returnDraft(sessionId, draft),
  });

  function notifyQueueError(
    e: unknown,
    key: "chatPanel.errors.enqueue" | "chatPanel.errors.cancelQueued",
  ) {
    const { msg, detail } = queueErrorDetail(e);
    console.error("[chat] queued message request failed", e);
    setNotice({ kind: "error", text: t(key, { msg }), detail });
  }

  // submitQueued 把一条消息发进正在跑的这一轮，按引擎默认的方式送达；提交那一刻就进排队条。
  // 交回 false 表示那一轮恰好已经正常结束，要改走开新一轮的路。
  async function submitQueued(
    sid: number,
    message: Pick<OutgoingMessage, "text" | "images" | "surfaceReply">,
    options?: { keepUndelivered?: boolean },
  ): Promise<boolean> {
    void refreshDelivery?.();
    const { status } = await desktopQueueActions(sid).submit(
      {
        ...message,
        mode: expectedSteerMode(delivery, message),
        afterSeq: lastSeqOf(messages),
      },
      options,
    );
    return status !== "turn_ended";
  }

  // doEnqueue：streaming 中按回车走这里。onNoActiveTurn 是这一轮恰好已经正常结束时改走的路。
  async function doEnqueue(
    sid: number,
    { text, images = [] }: ChatComposerSubmit,
    onNoActiveTurn: () => Promise<void>,
  ) {
    try {
      const queued = await submitQueued(sid, { text, images });
      if (!queued) await onNoActiveTurn();
    } catch (e: unknown) {
      // 提交时输入框已经清空，没排上就把内容还回去（接在此刻的草稿后面）。
      returnDraft(sid, { text, images });
      notifyQueueError(e, "chatPanel.errors.enqueue");
    }
  }

  async function doCancelQueued(sid: number, queuedId: string) {
    try {
      await desktopQueueActions(sid).remove(queuedId);
    } catch (e: unknown) {
      notifyQueueError(e, "chatPanel.errors.cancelQueued");
    }
  }

  async function doClearQueued(sid: number) {
    try {
      await desktopQueueActions(sid).clear();
    } catch (e: unknown) {
      notifyQueueError(e, "chatPanel.errors.cancelQueued");
    }
  }

  // doWithdrawQueued 把一条排队消息连图片撤回到输入框。
  async function doWithdrawQueued(sid: number, queuedId: string) {
    try {
      const draft = await desktopQueueActions(sid).withdraw(queuedId);
      if (draft) returnDraft(sid, draft);
    } catch (e: unknown) {
      notifyQueueError(e, "chatPanel.errors.cancelQueued");
    }
  }

  async function doChangeQueuedMode(
    sid: number,
    queuedId: string,
    mode: SteerDeliveryMode,
  ) {
    try {
      await desktopQueueActions(sid).changeMode(queuedId, mode);
    } catch (e: unknown) {
      notifyQueueError(e, "chatPanel.errors.enqueue");
    }
  }

  // doSettleDropped 处理这条会话「未发送」的消息：恢复为草稿或丢弃。
  async function doSettleDropped(restore: boolean) {
    const actions = desktopQueueActions(sessionId);
    try {
      if (!restore) return await actions.discard();
      const draft = await actions.restore();
      if (draft) returnDraft(sessionId, draft);
    } catch (e: unknown) {
      notifyQueueError(e, "chatPanel.errors.cancelQueued");
    }
  }

  // doStop 软中断当前 turn。后端会按 backend 分别走 control_request{interrupt}
  // /turn/interrupt/ctx-cancel，子进程都保留，发个 StreamAborted 事件让 store
  // bump tick → reload 拿 partial 内容。转录不做乐观更新，等 aborted 事件回来；
  // 停止键自己先进 stopping（spinner + 禁用），回合结束或停止失败时才放开。
  async function doStop(sid: number) {
    setStoppingSessionId(sid);
    useMessageQueueStore.getState().update(sid, noteInterrupted);
    try {
      await StopChatMessage({ sessionId: sid });
      // 「重启遗孤」会话(DB 卡在 running/waiting 但本地无活跃 stream):后端已把它
      // reconcile 回 idle,但这类会话没有活跃 stream 不会推 aborted 事件,doneTick
      // effect 也不会触发 reload —— 必须主动 reload 才能让那颗一直亮着的「停止」按钮
      // 回灰。正常活跃 turn 的 abort 仍由 aborted 事件驱动 reload,这里多一次读无害。
      await reloadSession();
    } catch (e: unknown) {
      const { msg, detail } = splitErrorDetail(e);
      // turn 已自然完成与点击 Stop 发生 race —— 后端 activeCancels 已经清掉了，
      // 不算错，静默即可（用户的意图是「让这轮停下」，结果已经停了）。但前端视图可能
      // 还停在 running,reload 一次把 DB 的终态拉回来,避免按钮一直亮着点了没反应。
      setStoppingSessionId(null);
      if (isChatStopNoActiveError(msg)) {
        console.warn("[chat] stop race-lost (turn already finished)");
        await reloadSession();
        return;
      }
      console.error("[chat] stop failed", e);
      setNotice({
        kind: "error",
        text: t("chatPanel.errors.stop", { msg }),
        detail,
      });
    }
  }

  // 引用要稳定：它是「会话信息」工具窗数据（ChatPanel 的 sessionInfoInput）的依赖。
  // 当前会话输出时面板随每段文字重渲染，每次换一个新函数就会让整套工具窗跟着重画。
  const handleCopyLaunchCommand = React.useCallback(
    async (sid: number) => {
      try {
        const resp = await GetChatLaunchCommand({ sessionId: sid });
        await copyTextWithToast(resp.command, {
          errorTitle: t("chatPanel.launchCommand.copyFailed"),
          successTitle: t("chatPanel.launchCommand.copyDone"),
          successDescription: t("chatPanel.launchCommand.copyDescription"),
        });
      } catch (e: unknown) {
        const { msg, detail } = splitErrorDetail(e);
        console.error("[chat] copy launch command failed", e);
        setNotice({
          kind: "error",
          text: t("chatPanel.errors.copyLaunchCommand", { msg }),
          detail,
        });
      }
    },
    [t, setNotice],
  );

  // handleComposerSubmit 是回车的唯一出口:斜杠命令 / 编辑态 / 排队 / 首发 / 续发
  // 在这里分道,分完各走上面那几个 do*。
  function handleComposerSubmit(message: ChatComposerSubmit | string) {
    const submit: ChatComposerSubmit =
      typeof message === "string" ? { text: message } : message;
    const text = submit.text.trim();
    const images = submit.images ?? [];
    if (images.length > 0 && !supportsImageInput) {
      setNotice({
        kind: "error",
        text: t("chatPanel.errors.imageUnsupported"),
      });
      return;
    }
    if (editing) {
      void confirmEdit(text);
      return;
    }
    // `/new`:沿用当前会话(或未首发新 tab)的 agent / 项目,新开一个全新
    // 空白会话 tab 并跳转过去;当前会话完全不受影响(不发消息、不压缩)。
    // 真正的 DB 会话由新 tab 首发消息时惰性创建,与「+ / ⌘N 新建会话」一致。
    if (isExactNewCommand(text)) {
      const newAgentId = session?.agentId ?? newSessionAgent?.id ?? 0;
      if (newAgentId > 0) {
        const newProjectId =
          session?.projectId ?? newSessionContext?.projectId ?? 0;
        useChatTabsStore
          .getState()
          .openNewSession(newProjectId, newAgentId, "");
      }
      return;
    }
    const goalCommand =
      activeBackendType === "codex" ? parseGoalCommand(text) : null;
    if (goalCommand) {
      if (images.length > 0) {
        setNotice({
          kind: "error",
          text: t("chatPanel.goal.imageUnsupported"),
        });
        return;
      }
      if (streaming) {
        setNotice({
          kind: "info",
          text: t("chatPanel.goal.waitForTurn"),
        });
        return;
      }
      if (!sessionId) {
        if (newSessionAgent && goalCommand.kind === "set") {
          void doStartGoal(newSessionAgent.id, goalCommand);
          return;
        }
        setNotice({
          kind: "info",
          text: t("chatPanel.goal.needsSession"),
        });
        return;
      }
      void doGoal(sessionId, session?.agentId ?? 0, goalCommand);
      return;
    }
    if (supportsCompactRPC && isExactCompactCommand(text)) {
      if (!sessionId) {
        notifyCompactNeedsSession();
        return;
      }
      if (images.length > 0) {
        setNotice({
          kind: "error",
          text: t("chatPanel.compact.imageUnsupported"),
        });
        return;
      }
      if (streaming && canSteer) {
        // 排到这一轮结束后单独压缩，排在它后面的等压缩完再发（顺序由后端保证）。
        void doEnqueue(sessionId, { text }, () => doCompact(sessionId));
        return;
      }
      void doCompact(sessionId);
      return;
    }
    // 新建会话首发：targetSessionId=0，由 doSend 内的 RPC 返回真实 sessionId
    // 并通过 onSessionCreated 回填到父 store；此时 composer 不会卸载（结构稳定）。
    if (!sessionId && newSessionAgent) {
      void doSend(0, newSessionAgent.id, submit);
      return;
    }
    if (streaming && sessionId > 0) {
      // runtime 运行中收不了消息时不能假装收下：排进去也永远不会送达。提示用户等本轮
      // 结束再发。
      if (!canSteer) {
        setNotice({
          kind: "info",
          text: t("chatPanel.errors.steerUnsupported"),
        });
        return;
      }
      void doEnqueue(sessionId, { text, images }, () =>
        doSend(sessionId, session?.agentId ?? 0, { text, images }),
      );
      return;
    }
    void doSend(sessionId, session?.agentId ?? 0, submit);
  }

  /**
   * 界面插件发出的用户消息。运行中按既有规则排队，那一轮刚好结束就直接开新一轮；任何失败都
   * 要向调用方 reject（页面据此恢复可操作态），且不动输入框里用户可能正在编辑的草稿。
   */
  async function doSendSurfaceReply({
    sessionId: targetSessionId,
    reply,
  }: SendSurfaceReplyInput): Promise<void> {
    const agentId = session?.agentId ?? 0;
    const { text } = reply;
    if (!targetSessionId || !agentId || !text) {
      throw new Error(t("common.operationFailed"));
    }
    const sendDirect = async () => {
      followTranscriptBottom();
      setSendInFlight(true);
      try {
        const resp = await SendChatMessage(
          chat_svc.SendRequest.createFrom({
            sessionId: targetSessionId,
            agentId,
            text,
            projectId: 0,
            permissionMode: isModeSwitchable ? permissionModeValue : "",
            surfaceReplies: [reply],
          }),
        );
        setMessages((prev) =>
          mergeTurnRows(prev, [
            optimisticUser(resp.userMessageId, resp.sessionId, text, [], reply),
            optimisticAssistantPlaceholder(
              resp.assistantMessageId,
              resp.sessionId,
            ),
          ]),
        );
        beginTurn(openStream, {
          name: resp.stream,
          sessionId: resp.sessionId,
          assistantMessageId: resp.assistantMessageId,
          streamStartedAt: Date.now(),
        });
        onSidebarShouldReload?.();
      } finally {
        setSendInFlight(false);
      }
    };

    if (streaming) {
      if (!canSteer) {
        throw new Error(t("chatPanel.errors.steerUnsupported"));
      }
      // 没送进去就抛错让页面恢复，不把它的文字留在「未发送」里。
      const queued = await submitQueued(
        targetSessionId,
        { text, images: [], surfaceReply: reply },
        { keepUndelivered: false },
      );
      if (queued) return;
    }

    await sendDirect();
  }

  return {
    doSend,
    doSendSurfaceReply,
    doStop,
    stopping,
    doCancelQueued,
    doClearQueued,
    doWithdrawQueued,
    doChangeQueuedMode,
    doSettleDropped,
    handleCopyLaunchCommand,
    handleComposerSubmit,
  };
}

export { useChatActions };
