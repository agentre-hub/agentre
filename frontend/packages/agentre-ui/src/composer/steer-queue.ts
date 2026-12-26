/** 排队条里一条消息的样子与送达方式。队列本身的状态在 ./message-queue。 */

import { SLASH_COMPACT } from "../chat-input/slash/registry";
import type { TranscriptTurnOrigin } from "../transcript/dto";
import type { ChatImageAttachment } from "./chat-composer";

/** 送达方式：插入当前轮 / 完成后发送 / 立即。与后端 `agentruntime.DeliveryMode` 同值。 */
export type SteerDeliveryMode = "insert" | "after_turn" | "now";

/**
 * 一条还没送达的消息此刻的状态：等当前步骤结束 / 等这一轮结束 / 已交给引擎、还没有
 * 回执说 AI 读到了。与后端 `agentruntime.SteerState` 同值。
 */
export type SteerItemState = "waiting_step" | "after_turn" | "sent";

/** 一条排队消息从哪里来：另一台设备（显示名），或应用、插件、agrctl。 */
export type QueuedItemSource =
  | { device: string }
  | { origin: TranscriptTurnOrigin };

/** 队列里的一条。`id` 是撤回时递给对端的句柄。 */
export type QueuedItem = {
  id: string;
  text: string;
  /** 这条链路上撤不撤得掉（对端自报）。没落定的一律为假。 */
  cancellable: boolean;
  /**
   * 送达方式：执行端收下之前是预计的那一种，之后是实际采用的。省略时排队条不画方式图标。
   */
  mode?: SteerDeliveryMode;
  /** 执行端收下之前省略。 */
  state?: SteerItemState;
  /** 此刻能不能改成「立即」（回执自报）。 */
  canSendNow?: boolean;
  /** 「立即」不会中止正在跑的命令。省略按会中止算。 */
  nowKeepsCommands?: boolean;
  /** 能不能在「插入当前轮」与「完成后发送」之间切换。撤不回的那些恒不能，不必另说。 */
  canSwitchMode?: boolean;
  /** 本来能插入，只因为带着图片、当前轮收不了，才改成完成后发送。 */
  imagesBlockInsert?: boolean;
  images?: ChatImageAttachment[];
  /** 图片张数；只知道张数、手上没有原图时给，省略 = `images` 的张数。 */
  imageCount?: number;
  /** 不是从这个界面所在设备发出时给。 */
  source?: QueuedItemSource;
  /** 由这个页面发出。 */
  own?: boolean;
  /**
   * 改送达方式的请求在途（`"mode"` 切换，`"now"` 立即）。这段时间里这一条的操作都不可
   * 点——连点两次「立即」会发出两份。
   */
  changing?: "mode" | "now";
  /** 正在发送：执行端还没收下，此刻没有可用的操作。 */
  pending?: boolean;
  /**
   * 挂在这条上的一句说明（悬停可见），眼下只有一个来源：撤回被对端拒了，而它给出
   * 的那句已本地化的原话。有它时锁图标讲的是**这一条**为什么撤不动，而不是那句
   * 通用的「已送出，撤不回」。
   */
  note?: string;
  /**
   * 用户点了「撤回到输入框」，正在等对端确认移除。这段时间里这一条的撤回、删除都不可
   * 点——连点会对同一个句柄发两次撤回，第二次必然被拒。确认或被拒之后清掉。
   */
  withdrawing?: boolean;
};

/** 一条被后端取走的插话，来自 `steer_consumed`。 */
export type ConsumedSteerRef = {
  queuedId?: string;
  text?: string;
};

/** 放回输入框的一份：文字按顺序、空一行分隔，图片按顺序接上。 */
export type SteerDraft = { text: string; images: ChatImageAttachment[] };

export function steerDraft(items: readonly QueuedItem[]): SteerDraft {
  return {
    text: items
      .map((q) => q.text)
      .filter(Boolean)
      .join("\n\n"),
    images: items.flatMap((q) => q.images ?? []),
  };
}

/** 一条会话运行中能用哪些送达方式。后端 `DeliveryProfile` 里这里用得到的几项。 */
export type SteerDeliveryProfile = {
  modes: readonly SteerDeliveryMode[];
  nowKeepsCommands: boolean;
  imagesMidTurn: boolean;
};

/** 没点名送达方式的一条用哪一种；运行中发不了消息时为 undefined。 */
const defaultSteerMode = (profile: SteerDeliveryProfile) =>
  (["insert", "after_turn"] as const).find((m) => profile.modes.includes(m));

/** 没点名送达方式的一条会怎么送：回执到达之前先这么显示。 */
export function expectedSteerMode(
  profile: SteerDeliveryProfile | null,
  message: { text: string; images?: readonly unknown[] },
): "insert" | "after_turn" {
  // 压缩命令自己占一轮，插不进去。
  if (message.text.trim() === `/${SLASH_COMPACT}`) return "after_turn";
  if (!profile) return "insert";
  return defaultSteerMode(profile) === "after_turn" ||
    (!!message.images?.length && !profile.imagesMidTurn)
    ? "after_turn"
    : "insert";
}
