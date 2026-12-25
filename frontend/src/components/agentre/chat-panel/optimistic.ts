import type { SurfaceReply } from "@agentre-hub/agentre-ui";

import { turnEnded, useChatStreamsStore } from "@/stores/chat-streams-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

import type { ChatImageAttachment } from "../chat";
import type { AgentStatus } from "../types";
import type { Actions } from "@/stores/chat-streams/types";

import type { chat_svc } from "../../../../wailsjs/go/models";

type SvcChatMessage = chat_svc.ChatMessage;

// ─── Optimistic message helpers ─────────────────────────────────────────────

function textOfChatMessage(m: SvcChatMessage): string {
  for (const b of m.blocks ?? []) {
    if ((b as { type?: string }).type === "text") {
      return (b as { text?: string }).text ?? "";
    }
  }
  return "";
}

function optimisticUser(
  id: number,
  sid: number,
  text: string,
  images: ChatImageAttachment[] = [],
  surfaceReply?: SurfaceReply,
): SvcChatMessage {
  const blocks: Array<Record<string, unknown>> = [];
  if (text) blocks.push({ type: "text", text });
  for (const image of images) {
    blocks.push({
      type: "image",
      image: {
        dataUrl: image.dataUrl,
        mediaType: image.mediaType,
        name: image.name,
      },
    });
  }
  return {
    id,
    sessionId: sid,
    role: "user",
    blocks,
    ...(surfaceReply ? { surfaceReplies: [surfaceReply] } : {}),
    model: "",
    promptTokens: 0,
    completionTokens: 0,
    durationMs: 0,
    errorText: "",
    seq: 0,
    createtime: Date.now(),
  } as unknown as SvcChatMessage;
}

// markSessionStatus 乐观补一刀 session 状态 —— 后端在这两条路上都没有
// session_status 事件可跟, 不补的话 tab / toolbar / sidebar 读
// session-status-store 会一直停在上一状态:
//   - "running": 一轮起手(beginTurn)。后端落库已经是 running,
//     但 turn 起手不 emit session_status, 不补就停在 idle。
//   - "error": 自主续轮落库失败时后端只把 error 落了库、经会话级流推一条 error
//     事件(那条轮压根没有 per-turn 流), 不补就停在 running 空转。
// permissionMode 取 store 当前值, 避免覆盖刚 set 的 plan/default 等。
function markSessionStatus(sessionId: number, agentStatus: AgentStatus): void {
  if (!sessionId) return;
  const prev = useSessionStatusStore.getState().statuses.get(sessionId);
  useSessionStatusStore.getState().upsert(sessionId, {
    agentStatus,
    needsAttention: false,
    permissionMode: prev?.permissionMode,
  });
}

// beginTurn 接上刚起的一轮的流，并把会话翻成 running。这一轮可能已经收口 —— 一开始就失败的
// 一轮，终态会先于 Send 的响应到达 —— 那时什么都不做：状态已经是它的终态。
function beginTurn(
  openStream: Actions["openStream"],
  stream: Parameters<Actions["openStream"]>[0],
): void {
  const { sessionId, assistantMessageId } = stream;
  if (turnEnded(useChatStreamsStore.getState(), sessionId, assistantMessageId))
    return;
  markSessionStatus(sessionId, "running");
  openStream(stream);
}

// mergeTurnRows 把一轮的行放进转录。已经在表里的行原样保留（失败原因、重取回来的正文都比
// 占位新）；缺的插在它后面那一行之前，那一行也没有就追加。
function mergeTurnRows(
  messages: SvcChatMessage[],
  rows: SvcChatMessage[],
): SvcChatMessage[] {
  const next = [...messages];
  let at = next.length;
  for (const row of [...rows].reverse()) {
    const idx = next.findIndex((m) => m.id === row.id);
    if (idx >= 0) at = idx;
    else next.splice(at, 0, row);
  }
  return next.length === messages.length ? messages : next;
}

function optimisticAssistantPlaceholder(
  id: number,
  sid: number,
): SvcChatMessage {
  return {
    id,
    sessionId: sid,
    role: "assistant",
    blocks: [],
    model: "",
    promptTokens: 0,
    completionTokens: 0,
    durationMs: 0,
    errorText: "",
    seq: 0,
    createtime: Date.now(),
  } as unknown as SvcChatMessage;
}

export {
  beginTurn,
  markSessionStatus,
  mergeTurnRows,
  optimisticAssistantPlaceholder,
  optimisticUser,
  textOfChatMessage,
};
export type { SvcChatMessage };
