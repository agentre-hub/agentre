// 排队消息请求（本机会话与对端会话）抛的错：分类，以及能给人看的那一句。

import type { MessageQueueFailure } from "@agentre-hub/agentre-ui";

import { errorText, parseCodedError } from "@/lib/app-error";
import { splitErrorDetail } from "@/lib/error-detail";

import { isChatSteerNoActiveError, isSteerNotFoundError } from "./commands";

/** 业务码见 `internal/pkg/code`。 */
const KIND_BY_CODE: Record<number, MessageQueueFailure["kind"]> = {
  17050: "no_turn", // ChatSteerNoActive
  17054: "gone", // ChatCancelNotFound
  20502: "lost", // RemoteRunnerConnectionLost
};

/** 剥掉 `agentre-code:<码>` 前缀后的句子与原始细节。 */
export function queueErrorDetail(e: unknown): {
  msg: string;
  detail?: string;
} {
  const raw = errorText(e);
  return splitErrorDetail(parseCodedError(raw)?.message ?? raw);
}

export function queueFailure(err: unknown): MessageQueueFailure {
  const coded = parseCodedError(errorText(err));
  const kind = coded && KIND_BY_CODE[coded.code];
  if (kind) return { kind };
  // 本机的绑定大多不带码，按那两句认。
  const { msg } = queueErrorDetail(err);
  if (isChatSteerNoActiveError(msg)) return { kind: "no_turn" };
  if (isSteerNotFoundError(msg)) return { kind: "gone" };
  return { kind: "rejected" };
}
