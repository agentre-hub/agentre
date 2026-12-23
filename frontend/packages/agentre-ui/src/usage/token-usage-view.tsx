import { BarChart3 } from "lucide-react";
import { RadioGroup as RadioGroupPrimitive } from "radix-ui";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { RadioGroup } from "../ui/radio-group";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";
import { Skeleton } from "../ui/skeleton";
import { useTouch } from "../ui/touch";
import { LoadFailed, LoadingRows, NothingToShow, UsageCard } from "./card";
import { formatUsage, useDayFormat } from "./format";
import { Heatmap, HeatmapLegend, useHeatmapWeeks } from "./heatmap";
import { axisTicks, heatDays, rankRows, sumDays, trendBars } from "./overview";
import { RANK_PREVIEW, RankList } from "./rank-list";
import { useRankNameOf } from "./rank-names";
import {
  type BarSeries,
  SeriesSwatch,
  StackedBars,
  STACKED_BARS_HEIGHT,
} from "./stacked-bars";
import {
  USAGE_METRICS,
  USAGE_RANGES,
  type UsageMetric,
  type UsageOverview,
  type UsageRange,
} from "./types";
import type { TokenUsageState } from "./use-token-usage";

/**
 * Token 视图：五个数字（同时是口径开关）、每日热力图、趋势、各个排行。
 *
 * 状态由 `useTokenUsage` 持有并从外面传入：时间范围的控件在页面标题旁边，由放置它的页面摆。
 */
export function TokenUsageView({
  usage,
  devices = false,
  notEnabled = null,
}: {
  usage: TokenUsageState;
  /** 看的是整个账号：多一个设备排行。 */
  devices?: boolean;
  /** 账号没有开启活跃统计时显示的内容；不看账号的宿主用不到。 */
  notEnabled?: React.ReactNode;
}) {
  const { t } = useUiTranslation();
  const [metric, setMetric] = React.useState<UsageMetric>("total");
  const { status, overview } = usage;

  if (status === "error") return <LoadFailed onRetry={usage.retry} />;
  if (status === "notEnabled") return notEnabled;
  if (overview?.empty) {
    return (
      <div className="flex min-h-[420px] flex-col items-center justify-center gap-2 text-center">
        <BarChart3
          aria-hidden="true"
          className="size-6 text-muted-foreground"
        />
        <p className="text-sm font-medium">{t("usage.empty.title")}</p>
        <p className="text-xs text-muted-foreground">
          {t("usage.empty.description")}
        </p>
      </div>
    );
  }

  const switching = overview !== null && usage.overviewRange !== usage.range;
  return (
    <div
      data-testid="token-usage"
      aria-busy={status === "loading" || switching}
      className={cn(
        "@container flex min-w-0 flex-col gap-3",
        // 切换范围、新数据还没到：旧数字先留着，但看得出不是最新的。
        switching &&
          "opacity-60 transition-opacity delay-150 motion-reduce:transition-none",
      )}
    >
      <MetricCards overview={overview} metric={metric} onMetric={setMetric} />
      <DailyCard overview={overview} metric={metric} />
      <TrendCard
        overview={overview}
        range={usage.overviewRange}
        metric={metric}
      />
      <div
        className={cn(
          "grid gap-3",
          devices ? "@2xl:grid-cols-2" : "@2xl:grid-cols-3",
        )}
      >
        <RankCard dimension="agents" overview={overview} metric={metric} />
        <RankCard dimension="projects" overview={overview} metric={metric} />
        <RankCard dimension="models" overview={overview} metric={metric} />
        {devices ? (
          <RankCard dimension="devices" overview={overview} metric={metric} />
        ) : null}
      </div>
    </div>
  );
}

/** 时间范围。还没有任何记录、没有开启活跃统计时不显示。 */
export function UsageRangePicker({
  usage,
  className,
}: {
  usage: TokenUsageState;
  className?: string;
}) {
  const { t } = useUiTranslation();
  const touch = useTouch();
  if (usage.overview?.empty || usage.status === "notEnabled") return null;
  const labels: Record<UsageRange, string> = {
    "7d": t("usage.range.7d"),
    "30d": t("usage.range.30d"),
    all: t("usage.range.all"),
  };
  return (
    <SegmentedControl
      aria-label={t("usage.range.label")}
      value={usage.range}
      onValueChange={(value) => usage.setRange(value as UsageRange)}
      className={className}
    >
      {USAGE_RANGES.map((range) => (
        <SegmentedControlItem
          key={range}
          value={range}
          className={touch ? "h-11" : undefined}
        >
          {labels[range]}
        </SegmentedControlItem>
      ))}
    </SegmentedControl>
  );
}

function useMetricLabels(): Record<UsageMetric, string> {
  const { t } = useUiTranslation();
  return {
    total: t("usage.metric.total"),
    input: t("usage.metric.input"),
    output: t("usage.metric.output"),
    cacheRead: t("usage.metric.cacheRead"),
    cacheWrite: t("usage.metric.cacheWrite"),
  };
}

type SectionProps = {
  /** null = 还在加载。 */
  overview: UsageOverview | null;
  metric: UsageMetric;
};

function MetricCards({
  overview,
  metric,
  onMetric,
}: SectionProps & { onMetric: (metric: UsageMetric) => void }) {
  const { t } = useUiTranslation();
  const labels = useMetricLabels();
  return (
    <RadioGroup
      aria-label={t("usage.metric.label")}
      value={metric}
      onValueChange={(value) => onMetric(value as UsageMetric)}
      className="grid-cols-3 gap-3 @2xl:grid-cols-5"
    >
      {USAGE_METRICS.map((m) => (
        <RadioGroupPrimitive.Item
          key={m}
          value={m}
          className="min-w-0 rounded-lg bg-field-fill px-4 py-3 text-left transition-colors outline-none hover:bg-field-fill-hover focus-visible:focus-outline data-[state=checked]:bg-primary-soft"
        >
          <span className="block truncate text-xs text-muted-foreground">
            {labels[m]}
          </span>{" "}
          <span className="mt-0.5 flex h-8 items-center text-2xl font-semibold">
            {overview ? (
              formatUsage(sumDays(overview.days, m).total)
            ) : (
              <Skeleton className="h-6 w-16 bg-button-fill" />
            )}
          </span>
        </RadioGroupPrimitive.Item>
      ))}
    </RadioGroup>
  );
}

/** 本机的今天。只在数据还没到时用来先画出空格子。 */
function localToday(): string {
  const now = new Date();
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`;
}

function DailyCard({ overview, metric }: SectionProps) {
  const { t } = useUiTranslation();
  const { ref, weeks } = useHeatmapWeeks();
  const days = React.useMemo(
    () => overview && heatDays(overview.heatmap, metric),
    [overview, metric],
  );
  const today = days?.find((d) => d.day === overview?.today)?.count ?? 0;
  const title = t("usage.heatmap.title");
  return (
    <UsageCard
      title={title}
      extra={
        overview ? (
          <span className="text-xs text-muted-foreground">
            {t("usage.heatmap.today")}{" "}
            <span className="font-semibold text-foreground tabular-nums">
              {formatUsage(today)}
            </span>
          </span>
        ) : null
      }
    >
      <div ref={ref} className="min-w-0">
        <Heatmap
          label={title}
          to={overview?.today ?? localToday()}
          weeks={weeks}
          days={days ?? undefined}
          formatCount={formatUsage}
        />
        <HeatmapLegend className="mt-2.5 justify-end" />
      </div>
    </UsageCard>
  );
}

function TrendCard({
  overview,
  range,
  metric,
}: SectionProps & { range: UsageRange }) {
  const { t } = useUiTranslation();
  const dayFormat = useDayFormat();
  const labels = useMetricLabels();
  const main: BarSeries = {
    name: t("usage.trend.main"),
    fillClass: "fill-primary",
    swatchClass: "bg-primary",
  };
  const subagent: BarSeries = {
    name: t("usage.trend.subagent"),
    fillClass: "fill-usage-subagent",
    swatchClass: "bg-usage-subagent",
  };
  const sums = overview && sumDays(overview.days, metric);
  const title = t("usage.trend.title", { metric: labels[metric] });

  let body = (
    <Skeleton
      className="rounded-md bg-button-fill"
      style={{ height: STACKED_BARS_HEIGHT }}
    />
  );
  if (overview && sums?.total === 0) {
    body = (
      <NothingToShow height={STACKED_BARS_HEIGHT}>
        {t("usage.empty.inRange")}
      </NothingToShow>
    );
  } else if (overview) {
    const bars = trendBars(overview, range, metric);
    body = (
      <StackedBars
        label={title}
        ticks={axisTicks(Math.max(...bars.map((b) => b.main + b.subagent))).map(
          (value) => ({
            value,
            label: formatUsage(value).replace(".0", ""),
          }),
        )}
        lower={main}
        upper={subagent}
        bars={bars.map((bar) => {
          const barTitle = dayFormat.range(bar.from, bar.to);
          const lowerText = formatUsage(bar.main);
          const upperText = formatUsage(bar.subagent);
          return {
            key: bar.from,
            axisLabel: dayFormat.short(bar.from),
            title: barTitle,
            description: t("usage.trend.bar", {
              range: barTitle,
              main: lowerText,
              subagent: upperText,
            }),
            lower: bar.main,
            upper: bar.subagent,
            lowerText,
            upperText,
          };
        })}
      />
    );
  }
  return (
    <UsageCard
      title={title}
      extra={
        <span className="flex flex-wrap justify-end gap-x-4 text-xs text-muted-foreground">
          {[
            { series: main, value: sums?.main },
            { series: subagent, value: sums?.subagent },
          ].map(({ series, value }) => (
            <span key={series.name} className="flex items-center gap-1.5">
              <SeriesSwatch className={series.swatchClass} />
              {series.name}
              {value === undefined ? null : (
                <span className="text-foreground tabular-nums">
                  {formatUsage(value)}
                </span>
              )}
            </span>
          ))}
        </span>
      }
    >
      {body}
    </UsageCard>
  );
}

function RankCard({
  dimension,
  overview,
  metric,
}: SectionProps & { dimension: "agents" | "projects" | "models" | "devices" }) {
  const { t } = useUiTranslation();
  const nameOf = useRankNameOf(dimension, overview?.[dimension]);
  const titles = {
    agents: t("usage.rank.agents"),
    projects: t("usage.rank.projects"),
    models: t("usage.rank.models"),
    devices: t("usage.rank.devices"),
  };

  let body: React.ReactNode;
  if (!overview) {
    body = <LoadingRows count={RANK_PREVIEW} />;
  } else {
    const rows = rankRows(overview[dimension] ?? [], metric);
    body =
      rows.length === 0 ? (
        <NothingToShow>{t("usage.empty.inRange")}</NothingToShow>
      ) : (
        <RankList
          rows={rows}
          textOf={(ranked) => formatUsage(ranked.value)}
          nameOf={nameOf}
          avatar={dimension === "agents"}
          mono={dimension === "models"}
        />
      );
  }
  return <UsageCard title={titles[dimension]}>{body}</UsageCard>;
}
