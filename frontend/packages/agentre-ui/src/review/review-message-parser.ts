// 解析 pkg/syncwire/review/message.go 发到会话里的审阅消息首行（带 8 位短标识）。
// 仅依赖纯正则匹配，与 Go 侧模板保持严格一致；使用正则字面量而非字符串拼接，避免触发 i18n 字符串守卫。

export type ReviewMessageKind =
  | "changes"
  | "commentReply"
  | "comment"
  | "merged"
  | "approved"
  | "reviewerPrompt"
  | "nextRound"
  | "mention"
  | "resumeReview"
  | "resumeFix";

export interface ParsedReviewMessage {
  kind: ReviewMessageKind;
  /** 审阅 8 位短标识（ShortID）。 */
  reviewShortId: string;
  title: string;
  round?: number;
  /** 对话串 8 位短标识（仅 commentReply / 带对话串的 mention 有值）。 */
  threadShortId?: string;
  /** 提及操作者展示名（仅 mention 有值）。 */
  actor?: string;
  /** 首行原文。 */
  firstLine: string;
}

const MENTION_THREAD_LINE_RE = /^对话串\s+\[([A-Za-z0-9_-]{4,32})\]/;

function splitTitleAndRound(inner: string): { title: string; round?: number } {
  const m = inner.match(/^([\s\S]+)，第\s*(\d+)\s*轮$/);
  if (m) {
    return { title: m[1], round: Number(m[2]) };
  }
  return { title: inner };
}

const PATTERNS: {
  kind: ReviewMessageKind;
  re: RegExp;
  extract: (
    m: RegExpMatchArray,
    lines: string[],
  ) => Omit<ParsedReviewMessage, "kind" | "firstLine">;
}[] = [
  // 1. ChangesMessage: 审阅 <id>（<title>[，第 <N> 轮]）需要修改。
  {
    kind: "changes",
    re: /^审阅\s+([A-Za-z0-9_-]{4,32})（(.+)）需要修改。$/,
    extract: (m) => {
      const { title, round } = splitTitleAndRound(m[2]);
      return { reviewShortId: m[1], title, round };
    },
  },
  // 2. CommentMessage (thread reply): 审阅 <id>（<title>）对话串 [<tid>] 有新回复：
  {
    kind: "commentReply",
    re: /^审阅\s+([A-Za-z0-9_-]{4,32})（(.+)）对话串\s+\[([A-Za-z0-9_-]{4,32})\]\s+有新回复：$/,
    extract: (m) => ({
      reviewShortId: m[1],
      title: m[2],
      threadShortId: m[3],
    }),
  },
  // 3. CommentMessage (plain comment): 审阅 <id>（<title>）有新评论：
  {
    kind: "comment",
    re: /^审阅\s+([A-Za-z0-9_-]{4,32})（(.+)）有新评论：$/,
    extract: (m) => ({
      reviewShortId: m[1],
      title: m[2],
    }),
  },
  // 4. MergedMessage: 审阅 <id>（<title>）已合并。
  {
    kind: "merged",
    re: /^审阅\s+([A-Za-z0-9_-]{4,32})（(.+)）已合并。$/,
    extract: (m) => ({
      reviewShortId: m[1],
      title: m[2],
    }),
  },
  // 5. ApprovedMessage: 审阅 <id>（<title>[，第 <N> 轮]）已通过。
  {
    kind: "approved",
    re: /^审阅\s+([A-Za-z0-9_-]{4,32})（(.+)）已通过。$/,
    extract: (m) => {
      const { title, round } = splitTitleAndRound(m[2]);
      return { reviewShortId: m[1], title, round };
    },
  },
  // 6. ReviewerPrompt: 请审阅 <id>（<title>[，第 <N> 轮]）。
  {
    kind: "reviewerPrompt",
    re: /^请审阅\s+([A-Za-z0-9_-]{4,32})（(.+)）。$/,
    extract: (m) => {
      const { title, round } = splitTitleAndRound(m[2]);
      return { reviewShortId: m[1], title, round };
    },
  },
  // 7. NextRoundPrompt: 审阅 <id>（<title>）已交付第 <N> 轮，请继续审阅。
  {
    kind: "nextRound",
    re: /^审阅\s+([A-Za-z0-9_-]{4,32})（(.+)）已交付第\s*(\d+)\s*轮，请继续审阅。$/,
    extract: (m) => ({
      reviewShortId: m[1],
      title: m[2],
      round: Number(m[3]),
    }),
  },
  // 8. MentionPrompt: <actor> 在审阅 <id>（<title>[，第 <N> 轮]）中提到了你，请你参与审阅：
  {
    kind: "mention",
    re: /^(.+?)\s+在审阅\s+([A-Za-z0-9_-]{4,32})（(.+)）中提到了你，请你参与审阅：$/,
    extract: (m, lines) => {
      const { title, round } = splitTitleAndRound(m[3]);
      let threadShortId: string | undefined;
      if (lines.length > 1) {
        const tm = lines[1].trim().match(MENTION_THREAD_LINE_RE);
        if (tm) threadShortId = tm[1];
      }
      return {
        actor: m[1],
        reviewShortId: m[2],
        title,
        round,
        threadShortId,
      };
    },
  },
  // 9. ResumePrompt (review): 请继续完成审阅 <id>（<title>[，第 <N> 轮]）。
  {
    kind: "resumeReview",
    re: /^请继续完成审阅\s+([A-Za-z0-9_-]{4,32})（(.+)）。$/,
    extract: (m) => {
      const { title, round } = splitTitleAndRound(m[2]);
      return { reviewShortId: m[1], title, round };
    },
  },
  // 10. ResumePrompt (fix): 请继续处理审阅 <id>（<title>[，第 <N> 轮]）的修改意见。
  {
    kind: "resumeFix",
    re: /^请继续处理审阅\s+([A-Za-z0-9_-]{4,32})（(.+)）的修改意见。$/,
    extract: (m) => {
      const { title, round } = splitTitleAndRound(m[2]);
      return { reviewShortId: m[1], title, round };
    },
  },
];

/**
 * 识别一段会话消息是否来自 pkg/syncwire/review 的审阅消息模板。
 * 未匹配时返回 null，宿主按普通消息渲染。
 */
export function parseReviewMessage(text: string): ParsedReviewMessage | null {
  if (!text) return null;
  const lines = text.split(/\r?\n/);
  const firstLine = lines[0]?.trim() ?? "";
  if (!firstLine) return null;

  for (const p of PATTERNS) {
    const m = firstLine.match(p.re);
    if (m) {
      return {
        kind: p.kind,
        firstLine,
        ...p.extract(m, lines),
      };
    }
  }
  return null;
}
