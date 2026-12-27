import type { SessionUsageTotals } from "@agentre-hub/agentre-ui";

import type { chat_svc } from "../../../../wailsjs/go/models";

export type { SessionUsageTotals };

/**
 * 本会话至今花掉的 token：输入（不含命中缓存的部分）、输出、缓存命中，含子代理。
 *
 * 取后端账本的合计，不把各条消息上的数字相加 —— 那些数字表示「最后一次调用看到多大的
 * 上下文」，还会随重新生成而消失。没有任何记录时返回 null，调用方据此不画这一行。
 */
export function sessionUsage(
  session: chat_svc.ChatSessionDetail | null | undefined,
): SessionUsageTotals | null {
  const input = session?.usageInput ?? 0;
  const output = session?.usageOutput ?? 0;
  const cacheHits = session?.usageCacheRead ?? 0;
  if (input === 0 && output === 0 && cacheHits === 0) return null;
  return { input, output, cacheHits };
}
