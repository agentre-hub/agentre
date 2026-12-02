import type { AttentionReason } from "@/stores/attention-store";

export type AttentionBadge = "approval" | "unread" | "error";

/**
 * 这个理由要不要在 tab 上单独提醒你，画哪种记号。只有「需要你动手 / 看一眼」的三种算：
 * 后台子任务只是通报，运行中有 spinner。Tab 的方块角标、标题加深与溢出按钮的计数
 * 都按它判，口径只此一处。
 */
export function attentionBadgeOf(
  reason: AttentionReason | null | undefined,
): AttentionBadge | null {
  if (reason === "needs_attention") return "approval";
  if (reason === "unread") return "unread";
  if (reason === "error") return "error";
  return null;
}
