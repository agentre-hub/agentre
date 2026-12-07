import * as React from "react";
import { useTranslation } from "react-i18next";

import { splitErrorDetail } from "@/lib/error-detail";
import { useChatStreamsStore } from "@/stores/chat-streams-store";

import type { SetChatPanelNotice } from "./notice";
import {
  beginTurn,
  optimisticAssistantPlaceholder,
  optimisticUser,
  textOfChatMessage,
  type SvcChatMessage,
} from "./optimistic";

import { deleteChatSession } from "../session-index/delete-chat-session";

import {
  EditChatMessage,
  ForkChatSession,
  RegenerateChatMessage,
  RenameChatSession,
} from "../../../../wailsjs/go/app/App";
import type { chat_svc } from "../../../../wailsjs/go/models";
import { useChatTabsStore } from "../../../stores/chat-tabs-store";

type PendingRename = {
  id: number;
  draft: string;
};

// 「编辑用户消息」：点编辑后把目标消息文本直接载入 Composer。带 sessionId 在切换会话
// 时自动失效，免得弄个 useEffect 在会话切换时手动 setState 一遍。
type EditingMessage = {
  sessionId: number;
  messageId: number;
  text: string;
};

type UseMessageActionsOptions = {
  sessionId: number;
  messages: SvcChatMessage[];
  setMessages: React.Dispatch<React.SetStateAction<SvcChatMessage[]>>;
  isModeSwitchable: boolean;
  permissionModeValue: string;
  followTranscriptBottom: () => void;
  openStream: ReturnType<typeof useChatStreamsStore.getState>["openStream"];
  onSessionDeleted?: () => void;
  onSidebarShouldReload?: () => void;
  setNotice: SetChatPanelNotice;
};

type MessageActions = {
  pendingRegenId: number | null;
  setPendingRegenId: React.Dispatch<React.SetStateAction<number | null>>;
  handleRegenerate: (messageId: number) => void;
  confirmRegenerate: () => Promise<void>;
  pendingForkId: number | null;
  setPendingForkId: React.Dispatch<React.SetStateAction<number | null>>;
  forkInFlight: boolean;
  handleFork: (messageId: number) => void;
  confirmFork: () => Promise<void>;
  handleRetryTurn: (messageId: number) => void;
  pendingDeleteId: number | null;
  setPendingDeleteId: React.Dispatch<React.SetStateAction<number | null>>;
  handleDelete: (id: number) => void;
  confirmDelete: () => Promise<void>;
  pendingRename: PendingRename | null;
  setPendingRename: React.Dispatch<React.SetStateAction<PendingRename | null>>;
  confirmRename: () => Promise<void>;
  activeEditing: EditingMessage | null;
  setEditingMessage: React.Dispatch<
    React.SetStateAction<EditingMessage | null>
  >;
  handleEdit: (messageId: number) => void;
  confirmEdit: (newText: string) => Promise<void>;
};

// useMessageActions 收拢转录里针对单条消息 / 单个会话的那几个破坏性动作:重生成、
// 编辑、删除、改名。三者共用「确认弹窗 state + RPC + 乐观截断重排」这一套形状。
function useMessageActions({
  sessionId,
  messages,
  setMessages,
  isModeSwitchable,
  permissionModeValue,
  followTranscriptBottom,
  openStream,
  onSessionDeleted,
  onSidebarShouldReload,
  setNotice,
}: UseMessageActionsOptions): MessageActions {
  const { t } = useTranslation();

  const [pendingRegenId, setPendingRegenId] = React.useState<number | null>(
    null,
  );
  // 分叉弹窗的待确认消息；forkInFlight 让确认键在 RPC 在途时保持禁用。
  const [pendingForkId, setPendingForkId] = React.useState<number | null>(null);
  const [forkInFlight, setForkInFlight] = React.useState(false);
  const [pendingDeleteId, setPendingDeleteId] = React.useState<number | null>(
    null,
  );
  // pendingRename 取代旧 window.prompt：null = 未弹窗；非空 = 显示 Dialog + Input。
  // draft 跟随用户在 Input 里的输入；提交时调 RenameChatSession，关闭时清空。
  const [pendingRename, setPendingRename] =
    React.useState<PendingRename | null>(null);
  const [editingMessage, setEditingMessage] =
    React.useState<EditingMessage | null>(null);
  const activeEditing =
    editingMessage && editingMessage.sessionId === sessionId
      ? editingMessage
      : null;

  // replaceFrom 把转录截到 kept，后面换成新的一轮。这一轮的行可能已经在表里（它的终态先于
  // 响应到达），那样的行带着失败原因，比占位新。
  function replaceFrom(
    kept: SvcChatMessage[],
    resp: chat_svc.SendResponse,
    userText: string,
  ) {
    const rows = [
      optimisticUser(resp.userMessageId, resp.sessionId, userText),
      optimisticAssistantPlaceholder(resp.assistantMessageId, resp.sessionId),
    ];
    setMessages((prev) => [
      ...kept,
      ...rows.map((row) => prev.find((m) => m.id === row.id) ?? row),
    ]);
  }

  function handleRegenerate(messageId: number) {
    if (!sessionId) return;
    setPendingRegenId(messageId);
  }

  async function confirmRegenerate() {
    const messageId = pendingRegenId;
    setPendingRegenId(null);
    if (messageId == null) return;
    await regenerate(messageId);
  }

  function handleFork(messageId: number) {
    if (!sessionId) return;
    setPendingForkId(messageId);
  }

  // 分叉不改写原对话：后端复制到这条回复为止的转录并开一条新会话，这里只负责把
  // 新会话开成新 tab 并切过去，原 tab 留着不动。新 tab 一打开就把焦点交给它的输入框
  // （spec 2026-12-04「分叉流程」3），失败不建 tab，错误提示写后端原因。
  async function confirmFork() {
    const messageId = pendingForkId;
    if (messageId == null || !sessionId) return;
    setForkInFlight(true);
    try {
      const resp = await ForkChatSession({ sessionId, messageId });
      setPendingForkId(null);
      useChatTabsStore
        .getState()
        .openSessionInNewTab(resp.sessionId, { focusComposer: true });
      onSidebarShouldReload?.();
    } catch (e: unknown) {
      console.error("[chat] fork failed", e);
      const { msg, detail } = splitErrorDetail(e);
      setPendingForkId(null);
      setNotice({
        kind: "error",
        text: t("chatPanel.errors.fork", { msg }),
        detail,
      });
    } finally {
      setForkInFlight(false);
    }
  }

  // 瞬态失败（过载 / 限流 / 网络）的「重试这一轮」：同一条用户消息原样再跑一次。
  // 失败的是最后一轮时，被替换的只有那条失败的回复，不弹「永久丢失」确认；
  // 它后面还有对话时，重试会一并丢掉它们，仍走确认。
  function handleRetryTurn(messageId: number) {
    if (messages.at(-1)?.id !== messageId) {
      handleRegenerate(messageId);
      return;
    }
    void regenerate(messageId);
  }

  async function regenerate(messageId: number) {
    if (!sessionId) return;
    const snapshot = messages;
    const targetIdx = snapshot.findIndex((m) => m.id === messageId);
    if (targetIdx < 0) return;
    let userIdx = -1;
    for (let i = targetIdx - 1; i >= 0; i--) {
      if (snapshot[i].role === "user") {
        userIdx = i;
        break;
      }
    }
    if (userIdx < 0) return;
    const userText = textOfChatMessage(snapshot[userIdx]);

    try {
      followTranscriptBottom();
      const resp = await RegenerateChatMessage({
        sessionId,
        messageId,
        permissionMode: isModeSwitchable ? permissionModeValue : "",
      });
      beginTurn(openStream, {
        name: resp.stream,
        sessionId: resp.sessionId,
        assistantMessageId: resp.assistantMessageId,
        streamStartedAt: Date.now(),
      });
      replaceFrom(snapshot.slice(0, userIdx), resp, userText);
      onSidebarShouldReload?.();
    } catch (e: unknown) {
      console.error("[chat] regenerate failed", e);
      const { msg, detail } = splitErrorDetail(e);
      setNotice({
        kind: "error",
        text: t("chatPanel.errors.regenerate", { msg }),
        detail,
      });
    }
  }

  async function confirmRename() {
    if (!pendingRename) return;
    const next = pendingRename.draft.trim();
    if (!next) {
      setPendingRename(null);
      return;
    }
    const id = pendingRename.id;
    setPendingRename(null);
    try {
      await RenameChatSession({ sessionId: id, title: next });
      onSidebarShouldReload?.();
    } catch (e: unknown) {
      const { msg, detail } = splitErrorDetail(e);
      console.error("[chat] rename failed", e);
      setNotice({
        kind: "error",
        text: t("chatPanel.errors.rename", { msg }),
        detail,
      });
    }
  }

  function handleDelete(id: number) {
    setPendingDeleteId(id);
  }

  async function confirmDelete() {
    const id = pendingDeleteId;
    if (id == null) return;
    setPendingDeleteId(null);
    await deleteChatSession(id);
    onSessionDeleted?.();
    onSidebarShouldReload?.();
  }

  function handleEdit(messageId: number) {
    if (!sessionId) return;
    const target = messages.find((m) => m.id === messageId);
    if (!target || target.role !== "user") return;
    setEditingMessage({
      sessionId,
      messageId,
      text: textOfChatMessage(target),
    });
  }

  async function confirmEdit(newText: string) {
    const pending = activeEditing;
    if (pending == null || !sessionId) {
      setEditingMessage(null);
      return;
    }
    const trimmed = newText.trim();
    if (!trimmed) {
      setEditingMessage(null);
      return;
    }
    setEditingMessage(null);

    const snapshot = messages;
    const targetIdx = snapshot.findIndex((m) => m.id === pending.messageId);
    if (targetIdx < 0) return;

    try {
      followTranscriptBottom();
      const resp = await EditChatMessage({
        sessionId,
        messageId: pending.messageId,
        text: trimmed,
        permissionMode: isModeSwitchable ? permissionModeValue : "",
      });
      beginTurn(openStream, {
        name: resp.stream,
        sessionId: resp.sessionId,
        assistantMessageId: resp.assistantMessageId,
        streamStartedAt: Date.now(),
      });
      replaceFrom(snapshot.slice(0, targetIdx), resp, trimmed);
      onSidebarShouldReload?.();
    } catch (e: unknown) {
      console.error("[chat] edit failed", e);
      const { msg, detail } = splitErrorDetail(e);
      setNotice({
        kind: "error",
        text: t("chatPanel.errors.edit", { msg }),
        detail,
      });
    }
  }

  return {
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
  };
}

export { useMessageActions };
export type { EditingMessage, MessageActions, PendingRename };
