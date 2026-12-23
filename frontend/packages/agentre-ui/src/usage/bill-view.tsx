import { ChevronLeft, ChevronRight } from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { Skeleton } from "../ui/skeleton";
import { useTouch } from "../ui/touch";
import { LoadFailed, LoadingRows, NothingToShow, UsageCard } from "./card";
import {
  formatDollarTick,
  formatMoney,
  formatUsage,
  useDayFormat,
} from "./format";
import { DAY_MS, formatDay, parseDay } from "./heat-grid";
import { axisTicks, metricValue } from "./overview";
import { PriceTag, SeriesPattern } from "./price-tag";
import { RankList } from "./rank-list";
import { useProviderNameOf, useRankNameOf } from "./rank-names";
import {
  type BarSeries,
  SeriesSwatch,
  StackedBars,
  STACKED_BARS_HEIGHT,
} from "./stacked-bars";
import type {
  BillGroup,
  BillRow,
  PriceFocus,
  UsageBill,
  UsageMoney,
} from "./types";
import type { BillState } from "./use-bill";

/** 金额可以小到零头，刻度最细到万分之一美元。 */
const FINEST_TICK = 0.0001;

/**
 * 账单视图：三个数字、每日费用、按供应商分组的明细、各个费用排行。金额全部由数据来源算好，
 * 这里只显示。
 *
 * 状态由 `useBill` 持有并从外面传入：月份的控件由放置它的页面摆。
 */
export function BillView({
  bill: state,
  onUnpriced,
  devices = false,
  notEnabled = null,
}: {
  bill: BillState;
  /** 看的是整个账号：多一个设备排行。 */
  devices?: boolean;
  /** 点了「未定价」：带用户去填这个模型的单价。 */
  onUnpriced: (target: PriceFocus) => void;
  /** 账号没有开启活跃统计时显示的内容；不看账号的宿主用不到。 */
  notEnabled?: React.ReactNode;
}) {
  if (state.status === "error") return <LoadFailed onRetry={state.retry} />;
  if (state.status === "notEnabled") return notEnabled;
  const { bill, switching } = state;
  return (
    <div
      data-testid="usage-bill"
      aria-busy={bill === null || switching}
      className={cn(
        "@container flex min-w-0 flex-col gap-3",
        // 翻了月、新数据还没到：旧数字先留着，但看得出不是这个月的。
        switching &&
          "opacity-60 transition-opacity delay-150 motion-reduce:transition-none",
      )}
    >
      <Totals bill={bill} />
      <DailyCostCard bill={bill} />
      <DetailCard bill={bill} onUnpriced={onUnpriced} />
      <div className="grid gap-3 @2xl:grid-cols-2">
        <CostRankCard dimension="agents" bill={bill} />
        <CostRankCard dimension="projects" bill={bill} />
        {devices ? (
          // 第三张独占一行，不在旁边空出半行。
          <div className="min-w-0 @2xl:col-span-2">
            <CostRankCard dimension="devices" bill={bill} />
          </div>
        ) : null}
      </div>
    </div>
  );
}

/**
 * 翻月。能翻到哪由数据来源说了算：不到将来，也不到最早有用量的月份之前。没有开启活跃统计时不
 * 显示。
 */
export function BillMonthPicker({
  bill: { status, month, previous, next },
  className,
}: {
  bill: BillState;
  className?: string;
}) {
  const { t } = useUiTranslation();
  const dayFormat = useDayFormat();
  const touch = useTouch();
  if (status === "notEnabled") return null;
  const button = (label: string, icon: React.ReactNode, go: typeof next) => (
    <Button
      type="button"
      variant="ghost"
      size="icon-sm"
      className={cn(touch && "size-11")}
      aria-label={label}
      disabled={!go}
      onClick={go ?? undefined}
    >
      {icon}
    </Button>
  );
  return (
    <div className={cn("flex items-center gap-1", className)}>
      {button(t("usage.bill.previousMonth"), <ChevronLeft />, previous)}
      <span
        aria-live="polite"
        className="min-w-28 text-center text-sm font-medium tabular-nums"
      >
        {month ? (
          dayFormat.yearMonth(month)
        ) : (
          <Skeleton className="mx-auto h-4 w-20 bg-button-fill" />
        )}
      </span>
      {button(t("usage.bill.nextMonth"), <ChevronRight />, next)}
    </div>
  );
}

type SectionProps = {
  /** null = 还在加载。 */
  bill: UsageBill | null;
};

function Totals({ bill }: SectionProps) {
  const { t } = useUiTranslation();
  return (
    // 每张至少容得下自己的金额，不截断。三张排不下时合计独占一行，另两张并排；手机上总是这样。
    <div data-testid="bill-totals" className="flex flex-wrap gap-3">
      <TotalCard
        label={t("usage.bill.total")}
        money={bill?.total}
        className="basis-full @sm:basis-0"
      />
      {/* 起点是两张卡片的内边距加中间那道缝，再分两份余量：三张一样宽。 */}
      <div className="flex min-w-fit grow-2 basis-15 gap-3 @2xl:basis-19">
        <TotalCard
          label={t("usage.bill.providers")}
          money={bill?.providers}
          className="basis-0"
        />
        <TotalCard
          label={t("usage.provider.none")}
          money={bill?.unbound}
          className="basis-0"
        />
      </div>
    </div>
  );
}

function TotalCard({
  label,
  money,
  className,
}: {
  label: string;
  money: UsageMoney | undefined;
  className: string;
}) {
  return (
    <dl
      className={cn(
        "min-w-fit grow rounded-lg bg-field-fill px-3 py-3 whitespace-nowrap @2xl:px-4",
        className,
      )}
    >
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className="mt-0.5 flex h-8 items-center text-xl font-semibold @2xl:text-2xl">
        {money ? (
          formatMoney(money)
        ) : (
          <Skeleton className="h-6 w-20 bg-button-fill" />
        )}
      </dd>
    </dl>
  );
}

/** 这个月每一天都有一根，没有用量的那天是空的。 */
function dailyCosts({ from, to, days }: UsageBill) {
  const byDay = new Map(days.map((d) => [d.day, d]));
  const out: { day: string; spent: UsageBill["days"][number] | undefined }[] =
    [];
  for (let ts = parseDay(from); ts <= parseDay(to); ts += DAY_MS) {
    const day = formatDay(ts);
    out.push({ day, spent: byDay.get(day) });
  }
  return out;
}

const ZERO = { usd: "0", cents: 0, underOneCent: false };

function DailyCostCard({ bill }: SectionProps) {
  const { t } = useUiTranslation();
  const dayFormat = useDayFormat();
  const providers: BarSeries = {
    name: t("usage.bill.providers"),
    fillClass: "fill-primary",
    swatchClass: "bg-primary",
  };
  const unbound: BarSeries = {
    name: t("usage.provider.none"),
    fillClass: "fill-usage-unbound",
    swatchClass: "bg-usage-unbound",
  };
  const title = t("usage.bill.daily");

  let body = (
    <Skeleton
      className="rounded-md bg-button-fill"
      style={{ height: STACKED_BARS_HEIGHT }}
    />
  );
  if (bill) {
    const bars = dailyCosts(bill).map(({ day, spent }) => {
      const lower = spent?.providers ?? ZERO;
      const upper = spent?.unbound ?? ZERO;
      const barTitle = dayFormat.medium(day);
      const lowerText = formatMoney(lower);
      const upperText = formatMoney(upper);
      return {
        key: day,
        axisLabel: dayFormat.short(day),
        title: barTitle,
        description: t("usage.bill.bar", {
          date: barTitle,
          providers: lowerText,
          unbound: upperText,
        }),
        lower: Number(lower.usd),
        upper: Number(upper.usd),
        lowerText,
        upperText,
      };
    });
    const highest = Math.max(...bars.map((b) => b.lower + b.upper));
    body =
      highest > 0 ? (
        <StackedBars
          label={title}
          ticks={axisTicks(highest, FINEST_TICK).map((value) => ({
            value,
            label: formatDollarTick(value),
          }))}
          lower={providers}
          upper={unbound}
          bars={bars}
        />
      ) : (
        <NothingToShow height={STACKED_BARS_HEIGHT}>
          <NoCostReason bill={bill} />
        </NothingToShow>
      );
  }
  return (
    <UsageCard
      title={title}
      extra={
        <span className="flex flex-wrap justify-end gap-x-4 text-xs text-muted-foreground">
          {[providers, unbound].map((series) => (
            <span key={series.name} className="flex items-center gap-1.5">
              <SeriesSwatch className={series.swatchClass} />
              {series.name}
            </span>
          ))}
        </span>
      }
    >
      {body}
    </UsageCard>
  );
}

/** 没有金额可画：是没有用量，还是有用量但都没定价（或免费）。 */
function NoCostReason({ bill }: { bill: UsageBill }) {
  const { t } = useUiTranslation();
  return bill.groups.length === 0
    ? t("usage.bill.noUsage")
    : t("usage.bill.noCost");
}

const TOKEN_COLUMNS = ["input", "output", "cacheRead", "cacheWrite"] as const;

/** 宽的时候四格各一列，窄的时候合成一列合计。 */
const WIDE_ONLY = "hidden @2xl:table-cell";
const NARROW_ONLY = "@2xl:hidden";

function NumberCell({
  className,
  children,
}: {
  className?: string;
  children?: React.ReactNode;
}) {
  return (
    <td
      className={cn(
        "py-2 pl-3 text-right align-baseline whitespace-nowrap tabular-nums",
        className,
      )}
    >
      {children}
    </td>
  );
}

function DetailCard({
  bill,
  onUnpriced,
}: SectionProps & { onUnpriced: (target: PriceFocus) => void }) {
  const { t } = useUiTranslation();
  const columnLabels = {
    input: t("usage.metric.input"),
    output: t("usage.metric.output"),
    cacheRead: t("usage.metric.cacheRead"),
    cacheWrite: t("usage.metric.cacheWrite"),
  };
  const head = "pb-1 pl-3 text-right font-normal whitespace-nowrap";

  let body: React.ReactNode;
  if (!bill) {
    body = <LoadingRows count={6} />;
  } else if (bill.groups.length === 0) {
    body = <NothingToShow>{t("usage.bill.noUsage")}</NothingToShow>;
  } else {
    body = (
      <table className="w-full text-xs">
        <thead>
          <tr className="text-muted-foreground">
            <th scope="col" className="pb-1 text-left font-normal">
              {t("usage.bill.model")}
            </th>
            {TOKEN_COLUMNS.map((column) => (
              <th key={column} scope="col" className={cn(head, WIDE_ONLY)}>
                {columnLabels[column]}
              </th>
            ))}
            <th scope="col" className={cn(head, NARROW_ONLY)}>
              {t("usage.bill.tokens")}
            </th>
            <th scope="col" className={head}>
              {t("usage.bill.cost")}
            </th>
          </tr>
        </thead>
        {bill.groups.map((group) => (
          <DetailGroup
            key={`${group.provider.kind}:${group.provider.key}`}
            group={group}
            onUnpriced={onUnpriced}
          />
        ))}
      </table>
    );
  }
  return <UsageCard title={t("usage.bill.detail")}>{body}</UsageCard>;
}

function DetailGroup({
  group,
  onUnpriced,
}: {
  group: BillGroup;
  onUnpriced: (target: PriceFocus) => void;
}) {
  const { t } = useUiTranslation();
  const nameOf = useProviderNameOf();
  return (
    <tbody>
      <tr>
        <th
          scope="rowgroup"
          className="pt-4 pb-1 text-left align-baseline text-sm font-semibold wrap-anywhere"
        >
          {nameOf(group.provider)}
          {group.provider.kind === "none" ? (
            <span className="ml-2 inline-block text-xs font-normal text-muted-foreground">
              {t("usage.bill.atOfficialPrice")}
            </span>
          ) : null}
        </th>
        <td className={WIDE_ONLY} colSpan={TOKEN_COLUMNS.length} />
        <td className={NARROW_ONLY} />
        <NumberCell className="pt-4 pb-1 text-sm font-semibold">
          {formatMoney(group.cost)}
        </NumberCell>
      </tr>
      {group.rows.map((row) => (
        <DetailRow
          key={row.model}
          row={row}
          onUnpriced={() =>
            onUnpriced({
              providerKey: group.provider.key,
              name: row.model,
              provider: group.provider,
            })
          }
        />
      ))}
    </tbody>
  );
}

const tokenText = (n: number) => (n === 0 ? "–" : formatUsage(n));

function DetailRow({
  row,
  onUnpriced,
}: {
  row: BillRow;
  onUnpriced: () => void;
}) {
  const { t } = useUiTranslation();
  const touch = useTouch();
  return (
    <tr>
      <th scope="row" className="py-2 text-left align-baseline font-normal">
        <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
          {row.model ? (
            <span className="font-mono wrap-anywhere">{row.model}</span>
          ) : (
            <span className="text-muted-foreground">
              {t("usage.rank.unknownModel")}
            </span>
          )}
          {row.source === "custom" ? (
            <PriceTag>{t("usage.bill.customPrice")}</PriceTag>
          ) : null}
          {row.series ? (
            <PriceTag>
              <SeriesPattern pattern={row.series} />
            </PriceTag>
          ) : null}
        </span>
      </th>
      {TOKEN_COLUMNS.map((column) => (
        <NumberCell key={column} className={WIDE_ONLY}>
          {tokenText(row.tokens[column])}
        </NumberCell>
      ))}
      <NumberCell className={NARROW_ONLY}>
        {tokenText(metricValue(row.tokens, "total"))}
      </NumberCell>
      <NumberCell>
        {row.source !== "unpriced" ? (
          formatMoney(row.cost)
        ) : row.model ? (
          <Button
            type="button"
            variant="link"
            className={cn(
              "h-auto p-0 text-xs font-normal",
              touch && "min-h-11 min-w-11 justify-end",
            )}
            aria-label={t("usage.bill.setPrice", { model: row.model })}
            onClick={onUnpriced}
          >
            {t("usage.price.unpriced")}
          </Button>
        ) : (
          // 后端没报模型名，没有东西可以定价。
          <span className="text-muted-foreground">
            {t("usage.price.unpriced")}
          </span>
        )}
      </NumberCell>
    </tr>
  );
}

function CostRankCard({
  dimension,
  bill,
}: SectionProps & { dimension: "agents" | "projects" | "devices" }) {
  const { t } = useUiTranslation();
  const nameOf = useRankNameOf(dimension, bill?.[dimension]);
  const titles = {
    agents: t("usage.rank.agents"),
    projects: t("usage.rank.projects"),
    devices: t("usage.rank.devices"),
  };
  let body: React.ReactNode;
  if (!bill) {
    body = <LoadingRows count={4} />;
  } else {
    const rows = (bill[dimension] ?? [])
      .map((row) => ({ row, value: Number(row.cost.usd) }))
      .filter((r) => r.value > 0);
    body =
      rows.length === 0 ? (
        <NothingToShow>
          <NoCostReason bill={bill} />
        </NothingToShow>
      ) : (
        <RankList
          rows={rows}
          textOf={({ row }) => formatMoney(row.cost)}
          nameOf={nameOf}
          avatar={dimension === "agents"}
        />
      );
  }
  return <UsageCard title={titles[dimension]}>{body}</UsageCard>;
}
