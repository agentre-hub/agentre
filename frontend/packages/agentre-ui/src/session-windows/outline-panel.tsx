import * as React from "react";
import { CircleX, Pencil } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import type { OutlineItem, OutlineSource } from "./outline";

export interface OutlineViewProps {
  items: readonly OutlineItem[];
  activeMessageId: string | null;
  onSelect: (messageId: string) => void;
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
}: OutlineViewProps) {
  const { t } = useUiTranslation();

  if (items.length === 0) {
    return (
      <div className="px-3 py-6 text-center text-xs text-muted-foreground">
        {t("sessionWindows.outline.empty")}
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-0.5 px-2 py-2.5">
      {items.map((it) => {
        const active = it.messageId === activeMessageId;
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
            <div
              data-testid="outline-time-row"
              className={cn(
                "flex items-center gap-1.5 font-mono text-3xs",
                active ? "text-primary-text" : "text-muted-foreground/80",
              )}
            >
              <span>{formatTime(it.time)}</span>
              <span className="text-border-strong">·</span>
              <span>{t("sessionWindows.outline.turn", { turn: it.turn })}</span>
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

  return (
    <div ref={scrollRef} className="min-h-0 flex-1 overflow-auto">
      <OutlineView
        items={source.items}
        activeMessageId={source.activeMessageId}
        onSelect={source.onSelect}
      />
    </div>
  );
}
