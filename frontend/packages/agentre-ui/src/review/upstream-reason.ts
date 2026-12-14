// 审阅保存的上游推送失败原因是一条 `code: detail`（Go 侧 review.UpstreamReason 拼出），这里拆回来。
import type { UpstreamErrorCode } from "./types";

const CODES: Record<string, UpstreamErrorCode> = {
  diverged: "diverged",
  auth_failed: "authFailed",
  network: "network",
  rejected: "rejected",
};

/** 拆成错误码与详情；开头不是已知错误码时整条都当详情。 */
export function parseUpstreamReason(stored?: string): {
  code?: UpstreamErrorCode;
  reason?: string;
} {
  const text = stored?.trim() ?? "";
  if (!text) return {};
  const [head] = text.split(":", 1);
  const code = Object.hasOwn(CODES, head) ? CODES[head] : undefined;
  if (!code) return { reason: text };
  const reason = text.slice(head.length + 1).trim();
  return reason ? { code, reason } : { code };
}
