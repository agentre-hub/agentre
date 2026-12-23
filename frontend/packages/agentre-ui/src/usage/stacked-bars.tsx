import * as React from "react";

import { cn } from "../lib/utils";

/**
 * 两段堆叠的柱状图：一天（或一周）一根，下段贴着基线、上段圆角。悬停或用左右方向键移到一根，
 * 浮层给出这一根的日期与两个数值。
 */

export interface StackedBar {
  key: string;
  /** 横轴上的字；放不下时隔几根写一个。 */
  axisLabel: string;
  /** 浮层标题。 */
  title: string;
  /** 读屏软件报的整句。 */
  description: string;
  lower: number;
  upper: number;
  /** 浮层里两段各自的读数。 */
  lowerText: string;
  upperText: string;
}

export interface AxisTick {
  value: number;
  label: string;
}

export interface BarSeries {
  name: string;
  /** SVG 填充的类名，如 `fill-primary`。 */
  fillClass: string;
  /** 图例与浮层里的色块类名，如 `bg-primary`。 */
  swatchClass: string;
}

const PLOT_HEIGHT = 168;
const TOP = 8;
const AXIS_HEIGHT = 24;
const GUTTER = 48;
/** 图的总高。加载时的占位条用同一个数，取到数时页面不跳动。 */
export const STACKED_BARS_HEIGHT = TOP + PLOT_HEIGHT + AXIS_HEIGHT;
/** 横轴上一个日期（「12/20」）的半宽。 */
const LABEL_HALF_WIDTH = 16;
/** 还量不到容器宽度时先按这个宽画。 */
const FALLBACK_WIDTH = 640;
/** 两段之间的缝，靠它而不只靠颜色分开两段。 */
const SEGMENT_GAP = 2;

const BAR_KEYS: Record<string, (i: number, last: number) => number> = {
  ArrowLeft: (i) => i - 1,
  ArrowRight: (i) => i + 1,
  Home: () => 0,
  End: (_, last) => last,
};

/** 上端圆角、下端平的一段。 */
function cappedBar(x: number, y: number, width: number, height: number) {
  const r = Math.min(4, height, width / 2);
  return `M${x},${y + height}V${y + r}Q${x},${y} ${x + r},${y}H${x + width - r}Q${x + width},${y} ${x + width},${y + r}V${y + height}Z`;
}

function useMeasuredWidth() {
  const [width, setWidth] = React.useState(0);
  const ref = React.useCallback((node: HTMLElement | null) => {
    if (!node) return;
    const measure = () => setWidth(node.clientWidth);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    return () => observer.disconnect();
  }, []);
  return { ref, width: width || FALLBACK_WIDTH };
}

export function SeriesSwatch({ className }: { className: string }) {
  return (
    <span
      aria-hidden="true"
      className={cn("size-2 shrink-0 rounded-[2px]", className)}
    />
  );
}

export function StackedBars({
  label,
  bars,
  ticks,
  lower,
  upper,
}: {
  /** 读屏软件报的名字。 */
  label: string;
  bars: StackedBar[];
  /** 纵轴刻度，从 0 起升序，最后一个不低于最高的那根。 */
  ticks: AxisTick[];
  lower: BarSeries;
  upper: BarSeries;
}) {
  const { ref, width } = useMeasuredWidth();
  const [activeKey, setActiveKey] = React.useState<string | null>(null);
  const [byKeyboard, setByKeyboard] = React.useState(false);
  const activeIndex = bars.findIndex((b) => b.key === activeKey);
  const active = activeIndex < 0 ? null : bars[activeIndex];

  const top = ticks[ticks.length - 1].value;
  const band = Math.max(0, width - GUTTER) / Math.max(1, bars.length);
  const barWidth = Math.min(24, band * 0.68);
  const labelEvery = Math.ceil(56 / Math.max(1, band));
  const heightOf = (value: number) => (value / top) * PLOT_HEIGHT;
  const yOf = (value: number) => TOP + PLOT_HEIGHT - heightOf(value);

  const clear = () => {
    setActiveKey(null);
    setByKeyboard(false);
  };

  return (
    <div
      ref={ref}
      role="group"
      aria-label={label}
      tabIndex={0}
      className="relative rounded-sm outline-none focus-visible:focus-outline"
      style={{ height: STACKED_BARS_HEIGHT }}
      onMouseLeave={clear}
      onBlur={clear}
      onFocus={(event) => {
        // 只认键盘带来的焦点，从最近的一根开始。
        if (!event.target.matches(":focus-visible")) return;
        setByKeyboard(true);
        setActiveKey((key) => key ?? bars[bars.length - 1]?.key ?? null);
      }}
      onKeyDown={(event) => {
        const move = BAR_KEYS[event.key];
        if (!move || bars.length === 0) return;
        event.preventDefault();
        const last = bars.length - 1;
        const next = move(activeIndex < 0 ? last : activeIndex, last);
        setByKeyboard(true);
        setActiveKey(bars[Math.min(last, Math.max(0, next))].key);
      }}
    >
      <svg
        aria-hidden="true"
        width={width}
        height={STACKED_BARS_HEIGHT}
        className="absolute inset-0 text-2xs tabular-nums"
      >
        {ticks.map((tick) => (
          <g key={tick.value}>
            <line
              x1={GUTTER}
              x2={width}
              y1={yOf(tick.value)}
              y2={yOf(tick.value)}
              className="stroke-foreground"
              strokeOpacity={tick.value === 0 ? 0.2 : 0.08}
            />
            <text
              x={GUTTER - 8}
              y={yOf(tick.value) + 4}
              textAnchor="end"
              className="fill-muted-foreground"
            >
              {tick.label}
            </text>
          </g>
        ))}
        {bars.map((bar, i) => {
          const x = GUTTER + i * band + (band - barWidth) / 2;
          const lowerHeight = heightOf(bar.lower);
          const upperHeight = heightOf(bar.upper);
          // 上段薄到只剩缝时不留缝，否则它会整个消失。
          const gap =
            lowerHeight > 0 && upperHeight > SEGMENT_GAP + 1 ? SEGMENT_GAP : 0;
          return (
            <g
              key={bar.key}
              data-testid="usage-bar"
              data-key={bar.key}
              opacity={active && active.key !== bar.key ? 0.45 : 1}
            >
              {bar.lower > 0 ? (
                <path
                  data-segment="lower"
                  className={lower.fillClass}
                  d={
                    bar.upper > 0
                      ? `M${x},${yOf(bar.lower)}h${barWidth}v${lowerHeight}h${-barWidth}Z`
                      : cappedBar(x, yOf(bar.lower), barWidth, lowerHeight)
                  }
                />
              ) : null}
              {bar.upper > 0 ? (
                <path
                  data-segment="upper"
                  className={upper.fillClass}
                  d={cappedBar(
                    x,
                    yOf(bar.lower + bar.upper),
                    barWidth,
                    upperHeight - gap,
                  )}
                />
              ) : null}
              {/* 命中区是整个槽位，不只是画出来的那一根。 */}
              <rect
                x={GUTTER + i * band}
                y={0}
                width={band}
                height={TOP + PLOT_HEIGHT}
                fill="transparent"
                onMouseEnter={() => {
                  setByKeyboard(false);
                  setActiveKey(bar.key);
                }}
              />
            </g>
          );
        })}
        {bars.map((bar, i) => {
          if (i % labelEvery !== 0) return null;
          // 最右一根的字居中会伸出画布，改为与右缘对齐。
          const center = GUTTER + (i + 0.5) * band;
          const clipped = center + LABEL_HALF_WIDTH > width;
          return (
            <text
              key={bar.key}
              x={clipped ? width : center}
              y={STACKED_BARS_HEIGHT - 6}
              textAnchor={clipped ? "end" : "middle"}
              className="fill-muted-foreground"
            >
              {bar.axisLabel}
            </text>
          );
        })}
      </svg>
      {active ? (
        <BarTooltip
          x={GUTTER + (activeIndex + 0.5) * band}
          width={width}
          bar={active}
          lower={lower}
          upper={upper}
        />
      ) : null}
      <span role="status" className="sr-only">
        {byKeyboard && active ? active.description : ""}
      </span>
    </div>
  );
}

/** 挂在这一根的旁边：左半边的往右、右半边的往左，不盖住它自己，也不会伸出卡片。 */
function BarTooltip({
  x,
  width,
  bar,
  lower,
  upper,
}: {
  x: number;
  width: number;
  bar: StackedBar;
  lower: BarSeries;
  upper: BarSeries;
}) {
  const offset = 20;
  return (
    <div
      data-testid="usage-bar-tooltip"
      aria-hidden="true"
      className="pointer-events-none absolute top-2 z-10 rounded-md bg-popover px-2.5 py-2 text-xs whitespace-nowrap text-popover-foreground shadow-md"
      style={
        x > width / 2 ? { right: width - x + offset } : { left: x + offset }
      }
    >
      <div className="mb-1 font-medium">{bar.title}</div>
      {/* 与柱子同序：上段在上。 */}
      {[
        { series: upper, text: bar.upperText },
        { series: lower, text: bar.lowerText },
      ].map(({ series, text }) => (
        <div key={series.name} className="flex items-center gap-1.5">
          <SeriesSwatch className={series.swatchClass} />
          <span className="text-muted-foreground">{series.name}</span>
          <span className="ml-auto pl-4 font-medium tabular-nums">{text}</span>
        </div>
      ))}
    </div>
  );
}
