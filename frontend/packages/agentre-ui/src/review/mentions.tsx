// @ agent：输入框里打 @ 选人（支持键盘、鼠标与输入法组合态安全），正文里通过 MarkdownText decorator 渲染成一枚签。
import * as React from "react";

import { SuggestionPopover } from "../chat-input/suggestion-popover";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { MarkdownText } from "../transcript/markdown-text";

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

export function useMentionPicker(
  ref: React.RefObject<HTMLTextAreaElement | null>,
  value: string,
  onChange: (v: string) => void,
) {
  const { t } = useUiTranslation();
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
      onChange(next);
      setQuery(null);
      const caret = start + a.name.length + 2;
      window.requestAnimationFrame(() => {
        el.focus();
        el.setSelectionRange(caret, caret);
      });
    },
    [ref, value, query, onChange],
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

export function MentionText({ text }: { text: string }) {
  const { agents } = React.useContext(MentionContext);
  const decorator = React.useMemo(() => {
    if (agents.length === 0) return undefined;
    const names = agents
      .map((a) => a.name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"))
      .sort((a, b) => b.length - a.length);
    const re = new RegExp(`(@(?:${names.join("|")}))`);
    return {
      tokenize: (s: string) =>
        s
          .split(re)
          .filter(Boolean)
          .map((x) =>
            re.test(x)
              ? { type: "token" as const, data: x }
              : { type: "text" as const, value: x },
          ),
      render: (x: unknown) => (
        <span
          data-testid="mention"
          className="rounded bg-primary-soft px-1 font-medium text-primary-text"
        >
          {String(x)}
        </span>
      ),
    };
  }, [agents]);

  return <MarkdownText text={text} decorator={decorator} />;
}
