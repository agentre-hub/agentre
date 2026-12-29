import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";

import { BoardColumn } from "./board-column";
import { BoardEmptyState } from "./board-empty-state";
import { BoardSkeleton } from "./board-skeleton";
import { useBoardColumns } from "./use-board-columns";
import { BOARD_STAGE_META } from "./stages";
import { BOARD_STAGES } from "./types";
import type {
  BoardDragBindings,
  BoardPorts,
  BoardStage,
  BoardViewModel,
} from "./types";

/** 横着划多远算换一个阶段；屏幕边缘这一条留给系统的侧滑返回。 */
const SWIPE_MIN_PX = 56;
const SWIPE_EDGE_PX = 24;

export interface IssueBoardProps {
  viewModel: BoardViewModel;
  ports: BoardPorts;
  /** 拖拽手势由宿主接（包里没有 dnd-kit），这里只收算好的视觉态。 */
  drag?: BoardDragBindings;
  /** 相对时间的「现在」；不给就取 `Date.now()`。 */
  nowMs?: number;
  className?: string;
  /**
   * `stage`：手机档 —— 顶部四个阶段标签（带条数），一次只画选中的那一列，卡片
   * 满宽，不接拖拽（移动走卡片菜单）。不传（`columns`）时与桌面一致。
   */
  layout?: "columns" | "stage";
  /**
   * 点名定位一张卡（如 `?issue=<id>`）：折叠在「更多已完成」里的先展开，阶段档切到
   * 它所在的阶段，卡片滚入视野并短暂高亮。找不到就什么都不做。
   */
  focusCardId?: number | null;
  /** 不在卡片上显示 `#N`（宿主的编号对用户没有意义时）。不传时与桌面一致。 */
  hideCardNumber?: boolean;
  /**
   * 触屏卡片菜单的受控开合（返回键历史层用）：`openCardMenuId` 指到哪张卡就开哪张，
   * `null` = 都关；`onCardMenuOpenChange` 带卡号回调每次开合。都不传时各卡自管。
   */
  openCardMenuId?: number | null;
  onCardMenuOpenChange?: (cardId: number, open: boolean) => void;
}

/**
 * 看板本体：四列固定、每列自己纵向滚、列头常驻，整块板横向可滚。
 *
 * 宿主中立 —— 数据从 `viewModel` 进、动作从 `ports` 出，桌面端（Wails）与
 * agentre-server（HTTP）画的是同一块板。
 */
export function IssueBoard({
  viewModel,
  ports,
  drag,
  nowMs,
  className,
  layout = "columns",
  focusCardId,
  hideCardNumber,
  openCardMenuId,
  onCardMenuOpenChange,
}: IssueBoardProps) {
  const { t } = useUiTranslation();
  const [activeStage, setActiveStage] = React.useState<BoardStage>("todo");
  // 宿主若喂一个走动的 nowMs（相对时间要跳秒），这里跟着它走；不给才退回挂载那一
  // 刻。渲染期直接调 Date.now() 是不纯的——同一次渲染两次调用给出两个答案。
  const [mountedNow] = React.useState(Date.now);
  const resolvedNow = nowMs ?? mountedNow;
  const { columns, isEmpty, expandDone } = useBoardColumns(viewModel);

  const focusStage =
    focusCardId == null
      ? undefined
      : BOARD_STAGES.find((stage) =>
          viewModel.columns[stage]?.cards.some((c) => c.id === focusCardId),
        );
  const focusHidden =
    focusStage !== undefined &&
    !columns
      .find((column) => column.stage === focusStage)
      ?.cards.some((c) => c.id === focusCardId);
  React.useEffect(() => {
    if (focusStage === undefined) return;
    if (focusHidden) expandDone();
    setActiveStage(focusStage);
  }, [focusStage, focusHidden, focusCardId, expandDone]);

  const stageLayout = layout === "stage";
  // 只在松手时判一次，不拦纵向滚动：横向位移够远、且明显比纵向大，才换阶段。
  const swipeFrom = React.useRef<{ x: number; y: number } | null>(null);
  const onTouchStart = (event: React.TouchEvent) => {
    const touch = event.touches[0];
    swipeFrom.current =
      event.touches.length === 1 && touch.clientX > SWIPE_EDGE_PX
        ? { x: touch.clientX, y: touch.clientY }
        : null;
  };
  const onTouchEnd = (event: React.TouchEvent) => {
    const from = swipeFrom.current;
    swipeFrom.current = null;
    const touch = event.changedTouches[0];
    if (!from || !touch) return;
    const dx = touch.clientX - from.x;
    const dy = touch.clientY - from.y;
    if (Math.abs(dx) < SWIPE_MIN_PX || Math.abs(dx) < Math.abs(dy) * 1.5)
      return;
    const next =
      BOARD_STAGES[BOARD_STAGES.indexOf(activeStage) + (dx < 0 ? 1 : -1)];
    if (next) setActiveStage(next);
  };
  const shown = stageLayout
    ? columns.filter((column) => column.stage === activeStage)
    : columns;

  return (
    <section
      aria-label={t("board.aria")}
      data-testid="issue-board"
      onTouchStart={stageLayout ? onTouchStart : undefined}
      onTouchEnd={stageLayout ? onTouchEnd : undefined}
      onTouchCancel={stageLayout ? () => (swipeFrom.current = null) : undefined}
      className={cn(
        "flex min-h-0 flex-1 items-stretch gap-3",
        // 阶段档就是手机整页，与页头同一张白底；列档的外框色把四列托出来。
        stageLayout
          ? "flex-col bg-sheet px-4 pt-1"
          : "overflow-x-auto bg-sidebar px-5 py-3.5",
        className,
      )}
    >
      {stageLayout && !viewModel.loading && !isEmpty ? (
        <div
          role="tablist"
          aria-label={t("board.aria")}
          data-testid="board-stage-tabs"
          className="flex shrink-0 gap-1.5"
        >
          {columns.map((column) => {
            const selected = column.stage === activeStage;
            return (
              <button
                key={column.stage}
                type="button"
                role="tab"
                aria-selected={selected}
                data-testid={`board-stage-tab-${column.stage}`}
                onClick={() => setActiveStage(column.stage)}
                className={cn(
                  // 与对话页的筛选胶囊同一个样子：看得见的是 32px，点按区上下各撑到 44px。
                  "relative inline-flex h-8 cursor-pointer items-center gap-1 rounded-full px-3 text-sm transition-colors before:absolute before:-inset-x-[3px] before:-inset-y-1.5",
                  "focus-visible:focus-outline",
                  selected
                    ? "bg-primary-soft font-medium text-primary-text"
                    : "bg-field-fill text-muted-foreground",
                )}
              >
                {t(BOARD_STAGE_META[column.stage].labelKey)}
                <span className="text-xs tabular-nums">
                  {viewModel.filtering
                    ? `${column.matched}/${column.total}`
                    : column.total}
                </span>
              </button>
            );
          })}
        </div>
      ) : null}
      {viewModel.loading ? (
        <BoardSkeleton />
      ) : isEmpty ? (
        <BoardEmptyState
          kind={viewModel.filtering ? "noMatches" : "noTasks"}
          scope={viewModel.emptyScope}
          onCreateTask={ports.onCreateTask}
          onClearFilters={ports.onClearFilters}
        />
      ) : (
        shown.map((column) => (
          <BoardColumn
            key={column.stage}
            state={column}
            filtering={viewModel.filtering}
            keyword={viewModel.keyword}
            ports={ports}
            layout={layout}
            drag={stageLayout ? undefined : drag?.column?.(column.stage)}
            cardDrag={stageLayout ? undefined : drag?.card}
            onExpand={expandDone}
            nowMs={resolvedNow}
            focusCardId={focusCardId}
            hideCardNumber={hideCardNumber}
            openCardMenuId={openCardMenuId}
            onCardMenuOpenChange={onCardMenuOpenChange}
          />
        ))
      )}
    </section>
  );
}
