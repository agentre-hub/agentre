// @ agent：输入框里打 @ 选人（支持键盘、鼠标与输入法组合态安全），正文里通过 MarkdownText decorator 渲染成一枚签。
import * as React from "react";

import { SuggestionPopover } from "../chat-input/suggestion-popover";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { MarkdownText } from "../transcript/markdown-text";
import { useTouch } from "../ui/touch";

import { PersonAvatar } from "./bits";
import type { ReviewAgent } from "./types";

export type MentionScope = {
  agents: ReviewAgent[];
  /** 交付这份审阅的 agent：@ 它是说话，不是请它审。 */
  authorId?: string;
  reviewerIds: string[];
};

export const MentionContext = React.createContext<MentionScope>({
  agents: [],
  reviewerIds: [],
});

const QUERY = /(?:^|[\s，。；：、（(])@([^\s@]{0,20})$/;

const PREV_WORD_OR_EMAIL_RE = /[A-Za-z0-9_.+-]/;
const ASCII_WORD_RE = /[A-Za-z0-9_]/;

/**
 * 从发送时的正文中提取被 `@name` 提及的 agent ID 列表（按出现顺序去重）：
 * - 最长名字优先；
 * - 不匹配单词内部或邮箱地址（`@` 前不能是字母/数字/下划线/`.+-`，词尾后不能紧跟词字符）；
 * - 同名 agent 优先取用户在候选菜单里选中的那一个。
 */
export function extractMentionAgentIds(
  text: string,
  agents: readonly ReviewAgent[],
  pickedByName?: ReadonlyMap<string, string>,
): string[] {
  if (!text || agents.length === 0) return [];

  // 去重后的候选名，按长度降序排列（最长名字优先）。
  const uniqueNames = [...new Set(agents.map((a) => a.name).filter(Boolean))];
  uniqueNames.sort((a, b) => b.length - a.length);
  if (uniqueNames.length === 0) return [];

  const result: string[] = [];
  const seen = new Set<string>();

  for (let i = 0; i < text.length; i++) {
    if (text[i] !== "@") continue;
    if (i > 0 && PREV_WORD_OR_EMAIL_RE.test(text[i - 1])) continue;

    let matchedName: string | null = null;
    for (const name of uniqueNames) {
      if (!text.startsWith(name, i + 1)) continue;
      const afterIdx = i + 1 + name.length;
      const endsWithAsciiWord = ASCII_WORD_RE.test(name[name.length - 1]);
      if (
        endsWithAsciiWord &&
        afterIdx < text.length &&
        ASCII_WORD_RE.test(text[afterIdx])
      ) {
        continue;
      }
      matchedName = name;
      break;
    }

    if (!matchedName) continue;

    const pickedId = pickedByName?.get(matchedName);
    const resolved =
      (pickedId
        ? agents.find((a) => a.id === pickedId && a.name === matchedName)
        : undefined) ?? agents.find((a) => a.name === matchedName);
    if (resolved && !seen.has(resolved.id)) {
      seen.add(resolved.id);
      result.push(resolved.id);
    }
    i += matchedName.length;
  }

  return result;
}

export function useMentionPicker(
  ref: React.RefObject<HTMLTextAreaElement | null>,
  value: string,
  onChange: (v: string) => void,
  onPickAgent?: (agent: ReviewAgent) => void,
) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const scope = React.useContext(MentionContext);
  const [query, setQuery] = React.useState<string | null>(null);
  const [index, setIndex] = React.useState(0);
  const [editorEl, setEditorEl] = React.useState<HTMLTextAreaElement | null>(
    null,
  );
  const [rect, setRect] = React.useState<{
    left: number;
    top: number;
    bottom: number;
  } | null>(null);

  const hits =
    query === null
      ? []
      : scope.agents.filter((a) =>
          a.name.toLowerCase().includes(query.toLowerCase()),
        );
  const open = query !== null && hits.length > 0;

  const sync = React.useCallback(() => {
    const el = ref.current;
    setEditorEl(el);
    if (!el || scope.agents.length === 0) return;
    const before = el.value.slice(0, el.selectionStart ?? el.value.length);
    const m = QUERY.exec(before);
    setQuery(m ? m[1] : null);
    if (!m) return;
    setIndex(0);
    const box = el.getBoundingClientRect();
    const line = Math.min(before.split("\n").length - 1, 6);
    const top = box.top + 4 + line * 22 - el.scrollTop;
    const maxLeft =
      typeof window !== "undefined" ? window.innerWidth - 260 : box.left + 8;
    setRect({
      left: Math.min(
        box.left +
          8 +
          Math.min((before.split("\n").at(-1) ?? "").length * 9, 320),
        maxLeft,
      ),
      top,
      bottom: top + 20,
    });
  }, [ref, scope.agents.length]);

  const choose = React.useCallback(
    (a: ReviewAgent) => {
      const el = ref.current;
      if (!el) return;
      const at = el.selectionStart ?? value.length;
      const start = Math.max(0, at - (query?.length ?? 0) - 1);
      const next = `${value.slice(0, start)}@${a.name} ${value.slice(at)}`;
      onPickAgent?.(a);
      onChange(next);
      setQuery(null);
      const caret = start + a.name.length + 2;
      window.requestAnimationFrame(() => {
        el.focus();
        el.setSelectionRange(caret, caret);
      });
    },
    [ref, value, query, onChange, onPickAgent],
  );

  /** 返回 true 表示按键已被菜单用掉（输入法组合态下不拦截）。 */
  const onKeyDown = (e: React.KeyboardEvent): boolean => {
    if (!open || e.nativeEvent.isComposing || e.keyCode === 229) return false;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      setIndex(
        (i) =>
          (i + (e.key === "ArrowDown" ? 1 : hits.length - 1)) % hits.length,
      );
    } else if (
      (e.key === "Enter" && !e.metaKey && !e.ctrlKey) ||
      e.key === "Tab"
    ) {
      const picked = hits[index];
      if (picked) choose(picked);
    } else if (e.key === "Escape") {
      setQuery(null);
    } else {
      return false;
    }
    e.preventDefault();
    e.stopPropagation();
    return true;
  };

  const popover = (
    <SuggestionPopover
      open={open}
      anchorRect={rect}
      selectedIndex={index}
      itemCount={hits.length}
      ariaLabel={t("review.mention.label")}
      testId="mention-picker"
      onDismiss={() => setQuery(null)}
      editorElement={editorEl}
    >
      {(activeRef) =>
        hits.map((a, i) => (
          <button
            key={a.id}
            ref={i === index ? activeRef : undefined}
            type="button"
            role="option"
            aria-selected={i === index}
            data-testid={`mention-option-${a.id}`}
            onMouseEnter={() => setIndex(i)}
            onMouseDown={(e) => {
              e.preventDefault();
              choose(a);
            }}
            className={cn(
              "flex w-full cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm",
              i === index && "bg-accent text-accent-foreground",
              isTouch && "min-h-11",
            )}
          >
            <PersonAvatar
              person={a}
              className="size-5 rounded-[5px] text-2xs"
            />
            <span className="min-w-0 flex-1 truncate">{a.name}</span>
            <span className="shrink-0 text-xs text-muted-foreground">
              {a.id === scope.authorId
                ? t("review.box.author")
                : scope.reviewerIds.includes(a.id)
                  ? t("review.reviewer")
                  : t("review.mention.invite")}
            </span>
          </button>
        ))
      }
    </SuggestionPopover>
  );

  return { sync, onKeyDown, popover, open };
}

type MentionToken = { kind: "mention"; name: string } | { kind: "break" };

type MentionSegment =
  | { type: "text"; value: string }
  | { type: "token"; data: MentionToken };

/** 只装行内内容的元素：其中的纯换行文本节点是正文软换行，而不是块级元素之间的分隔。 */
const PHRASING_PARENTS = new Set([
  "p",
  "h1",
  "h2",
  "h3",
  "h4",
  "h5",
  "h6",
  "a",
  "strong",
  "em",
  "del",
  "span",
  "td",
  "th",
]);

/** 审阅评论 / 回复 / 整体意见 / 交付说明按 GitHub 评论习惯保留单个换行（其余聊天 markdown 不启用）。 */
function pushLineBreakSegments(out: MentionSegment[], text: string) {
  for (const part of text.split(/(\r?\n)/)) {
    if (!part) continue;
    if (part === "\n" || part === "\r\n") {
      out.push({ type: "token", data: { kind: "break" } });
    } else {
      out.push({ type: "text", value: part });
    }
  }
}

export function MentionText({ text }: { text: string }) {
  const { agents } = React.useContext(MentionContext);
  const decorator = React.useMemo(() => {
    const names = agents
      .map((a) => a.name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"))
      .sort((a, b) => b.length - a.length);
    const re =
      names.length > 0 ? new RegExp(`(@(?:${names.join("|")}))`) : null;
    return {
      tokenize: (s: string, parentTag?: string): MentionSegment[] => {
        // 块级元素之间的空白文本节点（只含换行）不是正文软换行，原样保留；否则会变成多余的 <br>，甚至插进 ul / table / tbody 等非法嵌套位置。
        // 按所在元素判断：段落等行内内容里夹在两个行内元素（`a` / **b** / 链接）之间的纯换行节点是正文软换行。
        // 必须对整段 hast 文本节点判断：两个 mention 之间的换行去掉 mention 后也是纯空白，但它是正文软换行。
        if (!s.trim() && !(parentTag && PHRASING_PARENTS.has(parentTag))) {
          return [{ type: "text", value: s }];
        }
        const out: MentionSegment[] = [];
        const chunks = re ? s.split(re).filter(Boolean) : [s];
        for (const chunk of chunks) {
          if (re && re.test(chunk)) {
            out.push({
              type: "token",
              data: { kind: "mention", name: chunk },
            });
          } else {
            pushLineBreakSegments(out, chunk);
          }
        }
        return out;
      },
      render: (x: unknown) => {
        const token = x as MentionToken;
        if (token.kind === "break") return <br />;
        return (
          <span
            data-testid="mention"
            className="rounded bg-primary-soft px-1 font-medium text-primary-text"
          >
            {token.name}
          </span>
        );
      },
    };
  }, [agents]);

  return <MarkdownText text={text} decorator={decorator} />;
}
