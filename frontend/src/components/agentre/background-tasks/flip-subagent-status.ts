import type { chat_svc } from "../../../../wailsjs/go/models";
import {
  applySubagentMeta,
  isAgrctlSubagentMeta,
} from "../../../stores/chat-block-reducers";

type ChatBlockSubagentData = Omit<chat_svc.ChatBlockSubagent, "convertValues">;

// flipSubagentStatusInMessages 在已持久化的 messages 里就地翻转 tool_use block 的
// subagent.status(+ summary)。后台任务的完成是跨轮的(autonomous 轮携带
// completedTask):完成事件到达时,发起它的主轮早已结束,那条 tool_use block 已从
// liveBlocks 落进 messages —— 所以只改 liveBlocks(mergeSubagentMeta)翻不到它,面板
// 与行内 pill 会永远 spin。这里按 toolUseId 命中 messages 里的块并翻状态,免整会话
// 重载即可停转。
//
// 不可变更新:命中才返回新数组/新消息/新块引用,未命中(或空参)原样返回同一引用,
// 让 React setState 跳过无谓 re-render。
export function flipSubagentStatusInMessages(
  messages: chat_svc.ChatMessage[],
  toolUseId: string,
  status: string,
  summary?: string,
): chat_svc.ChatMessage[] {
  if (!status) return messages;
  return mergeSubagentMetaInMessages(messages, toolUseId, {
    status,
    ...(summary ? { summary } : {}),
  } as chat_svc.ChatBlockSubagent);
}

// mergeSubagentMetaInMessages 把一份 subagent meta 合并进 messages 里命中 toolUseId 的
// tool_use block。后台 subagent 在会话空闲态跑的那段时间,CLI 一直吐 task_progress,而它
// 的派遣卡早已从 liveBlocks 落进 messages —— store 的 mergeSubagentMeta 只翻 liveBlocks,
// 合并必然落空,卡片上的工具数 / token 会一直停在派遣那一刻。
//
// 合并语义与 store 侧一致:runs 是完整快照，出现时整段替换；undefined/省略时保留旧值。
//
// 事件不带块的归属:同一会话里几张卡共用 toolUseId 时只改 pickSharedCard 挑出的那一张。
//
// 不可变更新:命中才返回新数组/新消息/新块引用,未命中(或空参)原样返回同一引用,
// 让 React setState 跳过无谓 re-render。
export function mergeSubagentMetaInMessages(
  messages: chat_svc.ChatMessage[],
  toolUseId: string,
  meta: ChatBlockSubagentData,
): chat_svc.ChatMessage[] {
  if (!toolUseId || !meta) return messages;

  // agrctl 升级事件可能落在还没有 overlay 的 shell 块上(后台调用早已落库、此前从没有
  // 过 task 帧):此时按 toolUseId 命中即原地升级;其它事件仍要求块已有 overlay。
  const upgrade = isAgrctlSubagentMeta(meta);
  const hosts: { mi: number; bi: number }[] = [];
  for (let mi = messages.length - 1; mi >= 0; mi--) {
    const blocks = messages[mi].blocks ?? [];
    for (let bi = blocks.length - 1; bi >= 0; bi--) {
      const b = blocks[bi];
      if (
        b.type === "tool_use" &&
        b.toolUseId === toolUseId &&
        (b.subagent || upgrade)
      ) {
        hosts.push({ mi, bi });
      }
    }
  }
  const picked = pickSharedCard(
    hosts.map(({ mi, bi }) => messages[mi].blocks[bi].subagent?.status ?? ""),
    meta.status ?? "",
  );
  if (picked < 0) return messages;

  const { mi, bi } = hosts[picked];
  const target = messages[mi];
  const blocks = target.blocks.slice();
  blocks[bi] = {
    ...blocks[bi],
    subagent: applySubagentMeta(blocks[bi].subagent, meta),
  } as chat_svc.ChatBlock;
  const next = messages.slice();
  next[mi] = { ...target, blocks } as chat_svc.ChatMessage;
  return next;
}

// pickSharedCard 在共用一个 toolUseId 的几张卡里(statuses 新卡在前)挑出状态为 update 的一次
// 改写该落到的那张,交回下标;没有一张能合法接住它时交回 -1。只有一张卡时总是它。优先最新的
// 还没有结果的卡;否则最新的一张能接住它的卡:不带结果的改写(进度、重新叫起)哪张都能接,
// 明确的结果(已完成、失败)只替换「已停止」「结果未知」,收尾一类的结果不改写已有结果的卡
// (规格 2026-12-01「之后又收到消息」)。
//
// 与库里那一侧 internal/pkg/transcript/handlers/subagent_settle.go 的 RouteSharedCard 同一规则
// (仓储按 tool_call_id 的读写与 agentred 发来的卡片改动都按它挑):界面与库改的是同一张。
function pickSharedCard(statuses: string[], update: string): number {
  if (statuses.length <= 1) return statuses.length - 1;
  const inFlight = (s: string) => s === "running" || s === "waiting";
  const open = statuses.findIndex(inFlight);
  if (open >= 0) return open;
  return statuses.findIndex((card) => {
    if (update === "" || inFlight(update)) return true;
    if (update === "completed" || update === "failed") {
      return card === "canceled" || card === "unknown";
    }
    return false;
  });
}
