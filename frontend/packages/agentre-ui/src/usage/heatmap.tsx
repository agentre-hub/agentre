import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { useTouch } from "../ui/touch";
import { useDayFormat } from "./format";
import {
  buildHeatGrid,
  DAY_MS,
  formatDay,
  parseDay,
  type HeatCell,
  type HeatDay,
  type HeatGrid,
  type HeatLevel,
} from "./heat-grid";

/** 一年 = 53 列。列数的上限，不是默认值。 */
export const HEATMAP_DESKTOP_WEEKS = 53;
/** 还量不到容器宽度时的列数：连星期栏放得进 390 宽手机上的卡片（守卫见 heat-grid.test.ts）。 */
export const HEATMAP_MOBILE_WEEKS = 18;
/** 触屏档的同一个数。列数更少，换来手指按得准的格子。 */
export const HEATMAP_TOUCH_WEEKS = 13;

/** 格子几何。类名必须是完整的字面量（Tailwind 靠扫源码生成），所以数字与类名并排写在一处。 */
interface HeatGeometry {
  cellPx: number;
  gapPx: number;
  cellClass: string;
  gapClass: string;
  weekdayRowClass: string;
}
const DESKTOP_GEOMETRY: HeatGeometry = {
  cellPx: 13,
  gapPx: 3,
  cellClass: "size-[13px] shrink-0 rounded-[2px]",
  gapClass: "gap-[3px]",
  weekdayRowClass: "h-[13px] w-6 text-3xs leading-[13px] text-muted-foreground",
};
const TOUCH_GEOMETRY: HeatGeometry = {
  cellPx: 20,
  gapPx: 2,
  cellClass: "size-[20px] shrink-0 rounded-[3px]",
  gapClass: "gap-[2px]",
  weekdayRowClass: "h-[20px] w-6 text-3xs leading-[20px] text-muted-foreground",
};
const geometryFor = (touch: boolean) =>
  touch ? TOUCH_GEOMETRY : DESKTOP_GEOMETRY;
/** 一列的步距：格 + 缝隙。 */
const pitchOf = (g: HeatGeometry) => g.cellPx + g.gapPx;
/** 星期栏吃掉的宽：`w-6` (24) + `mr-1.5` (6) + 网格行的一个缝隙。 */
const gutterOf = (g: HeatGeometry) => 24 + 6 + g.gapPx;

/** 整张网格实际占的宽（含星期栏）。 */
export function heatmapWidthPx(weeks: number, touch = false): number {
  const g = geometryFor(touch);
  return gutterOf(g) + weeks * pitchOf(g) - g.gapPx;
}

/**
 * `available` 这么宽的地方放得下几列。`available <= 0` 是「还没量到」，不是「一列都放不下」：
 * 退回最窄一档也放得下的列数。
 */
export function heatmapColumnsFor(available: number, touch = false): number {
  const g = geometryFor(touch);
  if (available <= 0) return touch ? HEATMAP_TOUCH_WEEKS : HEATMAP_MOBILE_WEEKS;
  const fit = Math.floor((available - gutterOf(g) + g.gapPx) / pitchOf(g));
  return Math.max(1, Math.min(HEATMAP_DESKTOP_WEEKS, fit));
}

/**
 * 把 `ref` 挂到决定「网格能占多宽」的那个盒子上，拿回该画几列。
 *
 * 量的是容器而不是视口：侧栏收起、旁边那一栏在不在、容器封顶都会改这个宽度，却都不体现在
 * 视口宽上。回调 ref 跑在提交阶段，第一次量到的列数当帧就绘出来；之后由 ResizeObserver 接住。
 * 不会来回跳：列数只让网格变窄，容器的宽度不由网格反推。
 */
export function useHeatmapWeeks(touch?: boolean): {
  ref: (node: HTMLElement | null) => void;
  weeks: number;
} {
  const isTouch = useTouch(touch);
  const [weeks, setWeeks] = React.useState(() => heatmapColumnsFor(0, isTouch));
  const observerRef = React.useRef<ResizeObserver | null>(null);
  const ref = React.useCallback(
    (node: HTMLElement | null) => {
      observerRef.current?.disconnect();
      observerRef.current = null;
      if (!node) return;
      const measure = () =>
        setWeeks(heatmapColumnsFor(node.clientWidth, isTouch));
      measure();
      observerRef.current = new ResizeObserver(measure);
      observerRef.current.observe(node);
    },
    [isTouch],
  );
  return { ref, weeks };
}

/**
 * 五档色阶。heat-0 取相对前景的按钮填充，随脚下的卡片明暗；固定色 --heat-0 落在填充卡片上，
 * 深色主题里会消失。
 */
const LEVEL_CLASS: Record<HeatLevel, string> = {
  0: "bg-button-fill",
  1: "bg-heat-1",
  2: "bg-heat-2",
  3: "bg-heat-3",
  4: "bg-heat-4",
};

/**
 * 去掉放不下的月份标签。「Sep」「12月」都是三个字，text-2xs (11px) 下每个字不超过 1em。
 * 只有最左边那只会撞上（第一列往往落在某个月的尾巴上），丢前面那只残月。
 */
function visibleMonths<T extends { column: number }>(
  months: T[],
  g: HeatGeometry,
): T[] {
  const minColumns = Math.ceil((3 * 11 + g.gapPx) / pitchOf(g));
  return months.filter((m, i) => {
    const next = months[i + 1];
    return !next || next.column - m.column >= minColumns;
  });
}

function findDay(grid: HeatGrid, day: string | null) {
  if (day === null) return null;
  for (const [column, cells] of grid.weeks.entries()) {
    const row = cells.findIndex((cell) => cell.day === day);
    if (row >= 0) return { column, row, cell: cells[row] };
  }
  return null;
}

/** 方向键走多少天；行是星期、列是周。 */
const KEY_STEPS: Record<string, number> = {
  ArrowLeft: -7,
  ArrowRight: 7,
  ArrowUp: -1,
  ArrowDown: 1,
  Home: Number.NEGATIVE_INFINITY,
  End: Number.POSITIVE_INFINITY,
};

export type HeatmapProps = {
  /** 读屏软件报的名字。 */
  label: string;
  /** 最后一格是哪天（`YYYY-MM-DD`）。 */
  to: string;
  /** 由 `useHeatmapWeeks` 按容器实测宽度给出。 */
  weeks: number;
  /** 省略 = 还没取到数：网格照常铺满空格子，取到数再上色，页面不跳动。 */
  days?: HeatDay[];
  /** 某一天的读数，如「12 个对话」；0 也会传进来。 */
  formatCount: (count: number) => string;
  /** 省略时随 `TouchProvider`。 */
  touch?: boolean;
  /** 带上图例：触屏时与当天读数同一行，桌面在图下方靠右。 */
  legend?: boolean;
  className?: string;
};

/**
 * 每日热力图，一格一天。悬停或用方向键移到一格显示当天的读数；触屏没有悬停，手指又会挡住
 * 浮层，改为点一格、在图下方固定的一行显示。
 */
export function Heatmap({
  label,
  to,
  weeks,
  days,
  formatCount,
  touch,
  legend = false,
  className,
}: HeatmapProps) {
  const { t } = useUiTranslation();
  const dayFormat = useDayFormat();
  const isTouch = useTouch(touch);
  const geo = geometryFor(isTouch);
  const pitch = pitchOf(geo);
  const grid = React.useMemo(
    () => buildHeatGrid({ to, weeks, days }),
    [to, weeks, days],
  );
  /**
   * 正在读哪一天。只记日子，数值从网格里现读：数据后到、列数变了或截止日往后走，读数都跟着
   * 变；那天已经不在网格里就没有读数。
   */
  const [activeDay, setActiveDay] = React.useState<string | null>(null);
  const [byKeyboard, setByKeyboard] = React.useState(false);
  const active = findDay(grid, activeDay);

  const describe = (cell: HeatCell) =>
    `${dayFormat.medium(cell.day ?? to)} · ${formatCount(cell.count)}`;

  const clear = () => {
    if (isTouch) return;
    setActiveDay(null);
    setByKeyboard(false);
  };
  const onKeyDown = (event: React.KeyboardEvent) => {
    const step = KEY_STEPS[event.key];
    if (step === undefined) return;
    event.preventDefault();
    const first = parseDay(grid.weeks[0][0].day ?? to);
    const from = parseDay(active?.cell.day ?? to);
    setByKeyboard(true);
    setActiveDay(
      formatDay(Math.min(parseDay(to), Math.max(first, from + step * DAY_MS))),
    );
  };

  const weekdayRows: Record<number, string> = {
    1: t("usage.heatmap.weekday.mon"),
    3: t("usage.heatmap.weekday.wed"),
    5: t("usage.heatmap.weekday.fri"),
  };

  return (
    <div
      data-testid="heatmap-grid"
      className={cn("flex min-w-0 flex-col gap-1.5", className)}
    >
      {/* 月份标签绝对定位在列步距上："Sep" 比一列宽，排成一行等宽槽位会把整行撑开。 */}
      <div
        aria-hidden="true"
        className="relative h-[15px] shrink-0"
        style={{ marginLeft: gutterOf(geo) }}
      >
        {visibleMonths(grid.months, geo).map((m) => (
          <span
            key={`${m.year}-${m.month}`}
            className="absolute top-0 text-2xs whitespace-nowrap text-muted-foreground"
            style={{ left: m.column * pitch }}
          >
            {dayFormat.month(m.year, m.month)}
          </span>
        ))}
      </div>

      <div
        data-testid="heat-cells"
        role="group"
        aria-label={label}
        tabIndex={isTouch ? undefined : 0}
        className={cn(
          "relative flex w-fit rounded-sm outline-none focus-visible:focus-outline",
          geo.gapClass,
        )}
        onMouseLeave={clear}
        onKeyDown={isTouch ? undefined : onKeyDown}
        onFocus={(event) => {
          // 只认键盘带来的焦点：鼠标点一下不该把读数跳到今天。
          if (isTouch || !event.target.matches(":focus-visible")) return;
          setByKeyboard(true);
          setActiveDay((day) => day ?? to);
        }}
        onBlur={clear}
      >
        {/* 只标一 / 三 / 五：七行全标会把这一列撑到比网格还高。 */}
        <div className={cn("mr-1.5 flex shrink-0 flex-col", geo.gapClass)}>
          {Array.from({ length: 7 }, (_, row) => (
            <span key={row} aria-hidden="true" className={geo.weekdayRowClass}>
              {weekdayRows[row] ?? ""}
            </span>
          ))}
        </div>
        {grid.weeks.map((column, index) => (
          <div
            key={index}
            data-testid="heat-week"
            aria-hidden="true"
            className={cn("flex shrink-0 flex-col", geo.gapClass)}
          >
            {column.map((cell, row) => {
              const day = cell.day;
              // to 之后的日子留一个等大的空位但不上色：涂成 heat-0 等于说那天什么都没有。
              if (day === null) {
                return (
                  <span
                    key={row}
                    data-testid="heat-cell"
                    data-level="0"
                    className={geo.cellClass}
                  />
                );
              }
              const outlined = isTouch || byKeyboard;
              return (
                <span
                  key={row}
                  data-testid="heat-cell"
                  data-day={day}
                  data-level={String(cell.level)}
                  onMouseEnter={
                    isTouch
                      ? undefined
                      : () => {
                          setByKeyboard(false);
                          setActiveDay(day);
                        }
                  }
                  onClick={isTouch ? () => setActiveDay(day) : undefined}
                  className={cn(
                    geo.cellClass,
                    LEVEL_CLASS[cell.level],
                    outlined &&
                      active?.cell.day === day &&
                      "ring-2 ring-primary",
                  )}
                />
              );
            })}
          </div>
        ))}
        {!isTouch && active ? (
          <HeatTooltip
            column={active.column}
            row={active.row}
            weeks={weeks}
            text={describe(active.cell)}
          />
        ) : null}
      </div>
      {isTouch ? (
        <div className="flex min-h-5 items-center justify-between gap-3">
          <p
            data-testid="heatmap-readout"
            aria-live="polite"
            className="min-w-0 truncate text-2xs text-muted-foreground"
          >
            {active?.cell.day
              ? `${t("usage.heatmap.tappedDay", {
                  date: dayFormat.medium(active.cell.day),
                  weekday: dayFormat.weekday(active.cell.day),
                })} · ${formatCount(active.cell.count)}`
              : null}
          </p>
          {legend ? <HeatmapLegend className="shrink-0" /> : null}
        </div>
      ) : (
        <>
          <span role="status" className="sr-only">
            {byKeyboard && active ? describe(active.cell) : ""}
          </span>
          {legend ? <HeatmapLegend className="mt-1 justify-end" /> : null}
        </>
      )}
    </div>
  );
}

/**
 * 悬停读数。位置全部由列 / 行号算出来，不在渲染期读布局。头尾各三列与那一列对齐、中间居中：
 * 一律居中会在两端伸出网格，而网格右缘可能就贴着卡片边。
 */
function HeatTooltip({
  column,
  row,
  weeks,
  text,
}: {
  column: number;
  row: number;
  weeks: number;
  text: string;
}) {
  // 浮层只在桌面档出现。
  const g = DESKTOP_GEOMETRY;
  const cellLeft = gutterOf(g) + column * pitchOf(g);
  const nearStart = column <= 2;
  const nearEnd = !nearStart && column >= weeks - 3;
  const top = row * pitchOf(g) - 6;
  return (
    <span
      data-testid="heat-tooltip"
      aria-hidden="true"
      className={cn(
        "pointer-events-none absolute z-10 -translate-y-full rounded-md bg-popover px-2 py-1 text-2xs whitespace-nowrap text-popover-foreground shadow-md",
        !nearStart && !nearEnd && "-translate-x-1/2",
      )}
      style={
        nearEnd
          ? { right: heatmapWidthPx(weeks) - (cellLeft + g.cellPx), top }
          : { left: nearStart ? cellLeft : cellLeft + g.cellPx / 2, top }
      }
    >
      {text}
    </span>
  );
}

/** 五档色阶的图例，少 → 多。 */
export function HeatmapLegend({ className }: { className?: string }) {
  const { t } = useUiTranslation();
  return (
    <div
      data-testid="heat-legend"
      className={cn("flex items-center gap-1.5", className)}
    >
      <span className="text-2xs text-muted-foreground">
        {t("usage.heatmap.less")}
      </span>
      {([0, 1, 2, 3, 4] as HeatLevel[]).map((level) => (
        <span
          key={level}
          data-testid="heat-legend-swatch"
          data-level={String(level)}
          aria-hidden="true"
          className={cn("size-[11px] rounded-[2px]", LEVEL_CLASS[level])}
        />
      ))}
      <span className="text-2xs text-muted-foreground">
        {t("usage.heatmap.more")}
      </span>
    </div>
  );
}
