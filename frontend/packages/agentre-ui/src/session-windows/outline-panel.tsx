import * as React from "react";
import { CircleX, Pencil } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import type { OutlineEarlier, OutlineItem, OutlineSource } from "./outline";

export interface OutlineViewProps {
  items: readonly OutlineItem[];
  activeMessageId: string | null;
  onSelect: (messageId: string) => void;
  earlier?: OutlineEarlier;
}

export interface OutlinePanelProps {
  source: OutlineSource;
}

function formatTime(ms: number): string {
  if (!ms) return "";
  const d = new Date(ms);
  return (
    d.getHours().toString().padStart(2, "0") +
    ":" +
    d.getMinutes().toString().padStart(2, "0")
  );
}

export function OutlineView({
  items,
  activeMessageId,
  onSelect,
  earlier,
}: OutlineViewProps) {
  const { t } = useUiTranslation();

  if (items.length === 0 && !earlier) {
    return (
      <div className="px-3 py-6 text-center text-xs text-muted-foreground">
        {t("sessionWindows.outline.empty")}
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-0.5 px-2 py-2.5">
      {earlier ? (
        <>
          <button
            type="button"
            data-outline-load-earlier=""
            disabled={earlier.loading}
            aria-busy={earlier.loading ? "true" : undefined}
            onClick={earlier.onLoad}
            className="flex w-full items-center justify-center rounded-md px-2.5 py-2 text-xs text-muted-foreground outline-none transition-colors hover:bg-accent/60 hover:on-accent focus-visible:focus-outline disabled:cursor-default disabled:opacity-60"
          >
            {earlier.loading
              ? t("sessionWindows.outline.loadingEarlier")
              : earlier.failed
                ? t("sessionWindows.outline.retryEarlier")
                : t("sessionWindows.outline.loadEarlier")}
          </button>
          <span role="status" className="sr-only">
            {earlier.loading ? t("sessionWindows.outline.loadingEarlier") : ""}
          </span>
        </>
      ) : null}
      {items.map((it) => {
        const active = it.messageId === activeMessageId;
        const timeText = formatTime(it.time);
        const hasTurn = it.turn !== undefined;
        return (
          <button
            key={it.messageId}
            type="button"
            onClick={() => onSelect(it.messageId)}
            aria-current={active ? "true" : undefined}
            data-active={active}
            data-outline-message-id={it.messageId}
            className={cn(
              "flex flex-col gap-1 rounded-md px-2.5 py-2 text-left text-xs transition-colors",
              // 当前条目是外框上的选中项：抬起色，不再画左侧品牌色竖线。
              active
                ? "bg-raised text-foreground"
                : "text-muted-foreground hover:bg-accent/60 hover:on-accent",
            )}
          >
            {timeText || hasTurn || it.edits > 0 ? (
              <div
                data-testid="outline-time-row"
                className={cn(
                  "flex items-center gap-1.5 font-mono text-3xs",
                  active ? "text-primary-text" : "text-muted-foreground/80",
                )}
              >
                {timeText ? <span>{timeText}</span> : null}
                {timeText && hasTurn ? (
                  <span aria-hidden="true" className="text-border-strong">
                    ·
                  </span>
                ) : null}
                {hasTurn ? (
                  <span>
                    {t("sessionWindows.outline.turn", { turn: it.turn })}
                  </span>
                ) : null}
                {/* 改动数并进时间行右端：「✎ N」，不再单独占一行带框的小块。 */}
                {it.edits > 0 ? (
                  <span
                    data-testid="outline-edits"
                    className="ml-auto inline-flex items-center gap-0.5 text-muted-foreground"
                  >
                    <Pencil className="size-2.5" aria-hidden="true" />
                    {it.edits}
                    <span className="sr-only">
                      {" "}
                      {t("sessionWindows.outline.edits")}
                    </span>
                  </span>
                ) : null}
              </div>
            ) : null}
            <p
              className={cn(
                // break-words: 侧栏定宽，无空格长路径/URL 不折行会撑破行盒并被 line-clamp 裁断。
                "line-clamp-2 leading-snug break-words",
                active ? "font-medium" : "",
              )}
            >
              {it.text}
            </p>
            {it.err ? (
              <div className="flex items-center gap-1.5">
                <span className="inline-flex items-center gap-1 rounded-sm bg-destructive/10 px-1.5 py-0.5 text-3xs font-medium text-destructive-text">
                  <CircleX className="size-2.5" aria-hidden="true" />
                  {t("sessionWindows.outline.failed")}
                </span>
              </div>
            ) : null}
          </button>
        );
      })}
    </div>
  );
}

/** 「大纲」共享工具窗：按轮列出用户消息，点击跳到那一轮，高亮跟随转录。 */
export function OutlinePanel({ source }: OutlinePanelProps) {
  const scrollRef = React.useRef<HTMLDivElement>(null);
  const anchorRef = React.useRef<{
    firstId: string | undefined;
    scrollHeight: number;
  } | null>(null);
  const earlierFocusedRef = React.useRef(false);
  const hadEarlierRef = React.useRef(false);

  // 向上加载把条目插到顶部时，补回新增高度，保持当前看到的条目原地不动。
  React.useLayoutEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    const firstId = source.items[0]?.messageId;
    const prev = anchorRef.current;
    if (prev && prev.firstId !== firstId) {
      const oldFirstIndex = source.items.findIndex(
        (it) => it.messageId === prev.firstId,
      );
      if (oldFirstIndex > 0) {
        el.scrollTop += el.scrollHeight - prev.scrollHeight;
      }
    }
    anchorRef.current = { firstId, scrollHeight: el.scrollHeight };
  }, [source.items]);

  React.useLayoutEffect(() => {
    const hasEarlier = source.earlier != null;
    const hadEarlier = hadEarlierRef.current;
    hadEarlierRef.current = hasEarlier;
    if (!hadEarlier || hasEarlier || !earlierFocusedRef.current) return;
    earlierFocusedRef.current = false;
    const el = scrollRef.current;
    if (!el) return;
    const active = document.activeElement;
    if (active && el.contains(active)) return;
    const firstRow = el.querySelector<HTMLElement>("[data-outline-message-id]");
    (firstRow ?? el).focus({ preventScroll: true });
  }, [source.earlier]);

  React.useEffect(() => {
    if (source.activeMessageId == null) return;
    const rows = scrollRef.current?.querySelectorAll<HTMLElement>(
      "[data-outline-message-id]",
    );
    if (!rows) return;
    for (const row of rows) {
      if (
        row.getAttribute("data-outline-message-id") === source.activeMessageId
      ) {
        row.scrollIntoView({ block: "end", inline: "nearest" });
        break;
      }
    }
  }, [source.activeMessageId]);

  const isLoadButton = (target: EventTarget | null) =>
    target instanceof HTMLElement &&
    target.hasAttribute("data-outline-load-earlier");

  return (
    <div
      ref={scrollRef}
      tabIndex={-1}
      onFocus={(e) => {
        if (isLoadButton(e.target)) earlierFocusedRef.current = true;
      }}
      onBlur={(e) => {
        if (isLoadButton(e.target)) earlierFocusedRef.current = false;
      }}
      className="min-h-0 flex-1 overflow-auto outline-none"
    >
      <OutlineView
        items={source.items}
        activeMessageId={source.activeMessageId}
        onSelect={source.onSelect}
        earlier={source.earlier}
      />
    </div>
  );
}
