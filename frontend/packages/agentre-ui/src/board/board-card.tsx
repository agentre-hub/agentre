import * as React from "react";
import { AlignLeft, CornerDownRight } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
import { ProjectGlyph } from "../session-index/project-glyph";
import { StatusDot } from "../ui/status-dot";

import { BoardCardLabels } from "./card-labels";
import { BoardCardMenu } from "./card-menu";
import { matchExcerpt } from "./card-excerpt";
import { MatchHighlight } from "./match-highlight";
import { BoardCardReviewChip, pickCardReview } from "./review-chip";
import { splitMatch } from "./scope-tree";
import type { BoardCardDragBinding, BoardCardView, BoardPorts } from "./types";

export interface BoardCardProps {
  card: BoardCardView;
  ports: BoardPorts;
  /** 此刻生效的关键词；命中片段高亮，命中落在描述里时多摘一行。 */
  keyword?: string;
  drag?: BoardCardDragBinding;
  /** 相对时间的「现在」；不给就取 `Date.now()`。 */
  nowMs?: number;
  /** 触屏档：菜单常显、换底部弹层，长按卡片同样打开。不传时与桌面一致。 */
  touch?: boolean;
  /** 被「定位到这张」点名：滚到可视区并短暂高亮。 */
  focused?: boolean;
  /** 不显示 `#N`。不传时与桌面一致。 */
  hideCardNumber?: boolean;
  /**
   * 触屏档卡片菜单（底部弹层）的受控开合：宿主的返回键历史层靠它从外面关掉（传
   * `false`）。只管触屏档；不传时自管，与桌面一致。
   */
  menuOpen?: boolean;
  /** 触屏档菜单每次开、合都会回调（含长按打开）。 */
  onMenuOpenChange?: (open: boolean) => void;
}

/** 定位高亮停留多久。 */
const FOCUS_FLASH_MS = 2000;

/** 长按多久算「长按」。 */
const LONG_PRESS_MS = 500;

/**
 * 看板上的一张卡。
 *
 * 卡体是按钮（点开编辑），菜单触发器是它的**兄弟**而不是子节点 —— 按钮套按钮
 * 既不合法，读屏也会把菜单念成卡片名字的一部分。
 */
export function BoardCard({
  card,
  ports,
  keyword,
  drag,
  nowMs,
  touch = false,
  focused = false,
  hideCardNumber = false,
  menuOpen: menuOpenProp,
  onMenuOpenChange,
}: BoardCardProps) {
  const { t } = useUiTranslation();
  const articleRef = React.useRef<HTMLElement | null>(null);
  // 高亮是「被点名」的瞬时态：点名那一刻亮起，FOCUS_FLASH_MS 后自己熄灭。
  const [flash, setFlash] = React.useState(focused);
  const [seenFocused, setSeenFocused] = React.useState(focused);
  if (focused !== seenFocused) {
    setSeenFocused(focused);
    setFlash(focused);
  }
  React.useEffect(() => {
    if (!focused) return;
    articleRef.current?.scrollIntoView?.({ block: "center" });
    const timer = setTimeout(() => setFlash(false), FOCUS_FLASH_MS);
    return () => clearTimeout(timer);
  }, [focused]);
  const [innerMenuOpen, setInnerMenuOpen] = React.useState(false);
  const menuOpen = menuOpenProp ?? innerMenuOpen;
  const setMenuOpen = (next: boolean) => {
    setInnerMenuOpen(next);
    onMenuOpenChange?.(next);
  };
  const pressTimer = React.useRef<ReturnType<typeof setTimeout> | null>(null);
  // 长按触发后，随后那一下 click 不该再当成「点开编辑」。
  const longPressed = React.useRef(false);
  const cancelPress = () => {
    if (pressTimer.current) clearTimeout(pressTimer.current);
    pressTimer.current = null;
  };
  React.useEffect(() => cancelPress, []);
  const dragState = drag?.state;
  // 与 IssueBoard 同一条：宿主的 nowMs 优先，不给才退回挂载那一刻（渲染期调
  // Date.now() 是不纯的）。看板里这个值本来就由 IssueBoard 统一递下来。
  const [mountedNow] = React.useState(Date.now);
  const time = card.updatedAt
    ? formatRelativeTime(card.updatedAt, nowMs ?? mountedNow, t)
    : "";
  const excerpt = matchExcerpt(card.description, keyword);
  // 宿主不给打开入口就不画胶囊：一个点了没反应的入口比没有更糟。
  const review = ports.onOpenReview ? pickCardReview(card.reviews) : undefined;

  return (
    <article
      ref={(node) => {
        articleRef.current = node;
        drag?.setNodeRef?.(node);
      }}
      style={drag?.style}
      data-testid={`board-card-${card.id}`}
      data-drag-state={dragState}
      data-focused={flash ? "true" : undefined}
      className={cn(
        "group/card relative rounded-md",
        flash && "ring-2 ring-primary",
      )}
    >
      <div className="relative">
        <button
          {...drag?.attributes}
          {...drag?.listeners}
          type="button"
          data-testid={`board-card-body-${card.id}`}
          onPointerDown={
            touch
              ? (event) => {
                  drag?.listeners?.onPointerDown?.(event);
                  if (event.pointerType === "mouse") return;
                  longPressed.current = false;
                  cancelPress();
                  pressTimer.current = setTimeout(() => {
                    pressTimer.current = null;
                    longPressed.current = true;
                    setMenuOpen(true);
                  }, LONG_PRESS_MS);
                }
              : drag?.listeners?.onPointerDown
          }
          onPointerUp={touch ? cancelPress : undefined}
          onPointerCancel={touch ? cancelPress : undefined}
          onPointerLeave={touch ? cancelPress : undefined}
          onContextMenu={touch ? (event) => event.preventDefault() : undefined}
          onClick={() => {
            if (longPressed.current) {
              longPressed.current = false;
              return;
            }
            ports.onEdit(card.id);
          }}
          className={cn(
            "flex w-full cursor-pointer flex-col gap-2 rounded-md px-3 py-2.5 text-left transition-colors",
            "focus-visible:focus-outline",
            dragState === "ghost"
              ? // 原位残影：卡还在这儿占着位置，但内容已经被拿走了。
                "bg-field-fill opacity-60 shadow-none"
              : "bg-field-fill hover:bg-field-fill-hover",
            dragState === "lifted" &&
              "rotate-2 bg-sheet shadow-overlay ring-1 ring-primary",
          )}
        >
          <span
            className={cn(
              "flex items-center gap-1.5",
              touch ? "pr-11" : "pr-6",
            )}
          >
            {hideCardNumber ? null : (
              <span className="font-mono text-2xs font-semibold text-primary-text">
                {`#${card.id}`}
              </span>
            )}
            {card.project ? (
              <span className="flex min-w-0 items-center gap-1">
                {card.project.nested ? (
                  <CornerDownRight
                    className="size-3 shrink-0 text-muted-foreground"
                    aria-hidden="true"
                  />
                ) : null}
                <ProjectGlyph
                  project={card.project}
                  testId={`board-card-project-${card.id}`}
                />
                <span className="truncate text-2xs text-muted-foreground">
                  {card.project.name}
                </span>
              </span>
            ) : null}
          </span>
          {/* break-words:标题可能是没有空格的长串(测试名 / 路径 / URL),不折行会被
            line-clamp 的 overflow:hidden 从词中间裁掉。 */}
          <h3 className="line-clamp-2 text-xs leading-normal font-semibold break-words">
            <MatchHighlight
              segments={splitMatch(card.title, keyword ?? "")}
              slot="board-card-match"
            />
          </h3>
          {excerpt ? (
            // 命中落在描述里时才有这一行，且**只有一行**：卡片不是正文的容器。
            <p
              data-testid={`board-card-excerpt-${card.id}`}
              className="truncate text-2xs text-muted-foreground"
            >
              <MatchHighlight segments={excerpt} slot="board-card-match" />
            </p>
          ) : null}
          <BoardCardLabels labels={card.labels} />
          {card.hasDescription || time || review ? (
            // 有审阅时这一行总要在：右端让给审阅小签（它是卡体按钮的兄弟，套不进按钮里）。
            <span
              className={cn(
                "flex min-h-4 items-center gap-1.5 text-2xs text-muted-foreground",
                review ? "pr-36" : undefined,
              )}
            >
              {card.hasDescription ? (
                <AlignLeft
                  data-testid="board-card-has-description"
                  className="size-3 shrink-0"
                  aria-label={t("board.hasDescription")}
                  role="img"
                />
              ) : null}
              {time ? <span data-testid="board-card-time">{time}</span> : null}
            </span>
          ) : null}
        </button>
        {review ? (
          <BoardCardReviewChip
            review={review}
            onOpen={() => ports.onOpenReview?.(review.id)}
          />
        ) : null}
      </div>
      {card.sessions && card.sessions.length > 0 ? (
        <ul
          data-testid={`board-card-sessions-${card.id}`}
          className="mt-1 flex flex-col gap-0.5 rounded-md bg-field-fill px-1 py-1"
        >
          {card.sessions.map((session) => (
            <li key={session.id}>
              <button
                type="button"
                onClick={() => ports.onOpenSession?.(session.id)}
                className={cn(
                  "flex w-full cursor-pointer items-center gap-1.5 rounded px-2 py-1 text-left text-2xs",
                  "hover:bg-field-fill-hover focus-visible:focus-outline",
                )}
              >
                <StatusDot status={session.status} size="xs" />
                <span className="min-w-0 flex-1 truncate">{session.title}</span>
                {session.agentName ? (
                  <span className="max-w-[40%] shrink-0 truncate text-muted-foreground">
                    {session.agentName}
                  </span>
                ) : null}
              </button>
            </li>
          ))}
        </ul>
      ) : null}
      <BoardCardMenu
        cardId={card.id}
        stage={card.stage}
        ports={ports}
        title={card.title}
        className={
          touch ? "absolute top-0 right-0" : "absolute top-1.5 right-1.5"
        }
        touch={touch}
        open={touch ? menuOpen : undefined}
        onOpenChange={touch ? setMenuOpen : undefined}
      />
    </article>
  );
}
