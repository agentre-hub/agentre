import { Pencil, RotateCcw, Trash2 } from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { FieldError } from "../ui/field";
import { Skeleton } from "../ui/skeleton";
import { useTouch } from "../ui/touch";
import { LoadFailed, LoadingRows, UsageCard } from "./card";
import { PriceEditor } from "./price-editor";
import { usePriceCellLabels } from "./price-labels";
import { PriceTag, SeriesPattern } from "./price-tag";
import { useProviderNameOf } from "./rank-names";
import {
  PRICE_CELLS,
  type PriceFocus,
  type PriceGroup,
  type PriceRow,
  type PriceSaveResult,
  type PriceTarget,
} from "./types";
import type { PricesState } from "./use-prices";

const idOf = ({ providerKey, name }: PriceTarget) =>
  JSON.stringify([providerKey, name]);

/**
 * 把要展开的那个模型补进列表。列表来自这一端：看整个账号时，账单里的模型可能只在别的设备上用过，
 * 这里没有它，也可能连它的供应商都没有。
 */
function withFocus(
  groups: PriceGroup[],
  focus: PriceFocus | null | undefined,
): PriceGroup[] {
  if (!focus) return groups;
  const { providerKey, name, provider } = focus;
  const row: PriceRow = {
    name,
    series: false,
    covers: 0,
    source: "unpriced",
    pricedBy: "",
    price: null,
    clearable: false,
    afterClear: "",
  };
  const held = groups.find((g) => g.provider.key === providerKey);
  if (held?.rows.some((r) => r.name === name)) return groups;
  if (held) {
    return groups.map((g) =>
      g === held ? { ...g, rows: [...g.rows, row] } : g,
    );
  }
  return provider ? [{ provider, rows: [row] }, ...groups] : groups;
}

/**
 * 单价视图：按供应商分组列出模型与五格单价，原位修改，同时只编辑一行。
 *
 * 状态由 `usePrices` 持有并从外面传入。
 */
export function PriceView({
  prices: state,
  target,
  onChanged,
}: {
  prices: PricesState;
  /** 打开时就展开的那一行，如从账单的「未定价」过来。只在挂载时看一次。 */
  target?: PriceFocus | null;
  /** 单价存好或清除之后调用，好让账单重算。 */
  onChanged?: () => void;
}) {
  const { t } = useUiTranslation();
  const nameOf = useProviderNameOf();
  const [editing, setEditing] = React.useState(target ? idOf(target) : null);
  const { status, prices, port, refresh } = state;

  if (status === "error") return <LoadFailed onRetry={state.retry} />;
  if (!prices) {
    return (
      <div
        data-testid="usage-prices"
        aria-busy="true"
        className="flex flex-col gap-3"
      >
        {[4, 3].map((count) => (
          <div key={count} className="rounded-lg bg-field-fill p-4">
            <Skeleton className="mb-4 h-4 w-28 bg-button-fill" />
            <LoadingRows count={count} />
          </div>
        ))}
      </div>
    );
  }
  const groups = withFocus(prices.groups, target);
  if (groups.length === 0) {
    return (
      <div className="flex min-h-[420px] flex-col items-center justify-center gap-2 text-center">
        <p className="text-sm font-medium">{t("usage.price.emptyTitle")}</p>
        <p className="text-xs text-muted-foreground">
          {t("usage.price.emptyDescription")}
        </p>
      </div>
    );
  }

  const changed = () => {
    onChanged?.();
    return refresh();
  };
  return (
    <div
      data-testid="usage-prices"
      className="@container flex min-w-0 flex-col gap-3"
    >
      <p className="text-xs text-muted-foreground">{t("usage.price.unit")}</p>
      {groups.map(({ provider, rows }) => (
        <UsageCard
          key={`${provider.kind}:${provider.key}`}
          title={nameOf(provider)}
        >
          <ul className="flex flex-col gap-1 text-xs">
            {rows.map((row) => {
              const id = idOf({ providerKey: provider.key, name: row.name });
              const close = () =>
                setEditing((open) => (open === id ? null : open));
              return (
                <PriceRowItem
                  key={row.name}
                  row={row}
                  editor={
                    editing === id ? (
                      <PriceEditor
                        port={port}
                        providerKey={provider.key}
                        row={row}
                        onSaved={() => changed().then(close)}
                        onCancel={close}
                      />
                    ) : null
                  }
                  onEdit={() => setEditing(id)}
                  onClear={async () => {
                    const result = await port.clearPrice(
                      provider.key,
                      row.name,
                    );
                    if (result.ok) await changed();
                    return result;
                  }}
                />
              );
            })}
          </ul>
        </UsageCard>
      ))}
    </div>
  );
}

function PriceRowItem({
  row,
  editor,
  onEdit,
  onClear,
}: {
  row: PriceRow;
  /** 正在编辑时的那一块，取代只读的五格。 */
  editor: React.ReactNode;
  onEdit: () => void;
  onClear: () => Promise<PriceSaveResult>;
}) {
  const { t } = useUiTranslation();
  const touch = useTouch();
  const editRef = React.useRef<HTMLButtonElement>(null);
  const [clearing, setClearing] = React.useState(false);
  const [clearFailure, setClearFailure] = React.useState<{
    message?: string;
  } | null>(null);

  // 收起编辑、或清除按钮随着单价一起消失时，焦点原来所在的东西没了：交还给「修改」，不丢到页首。
  const editing = editor !== null;
  const wasBusy = React.useRef(editing);
  const busy = editing || clearing;
  React.useEffect(() => {
    if (wasBusy.current && !busy && document.activeElement === document.body) {
      editRef.current?.focus();
    }
    wasBusy.current = busy;
  }, [busy]);

  const clear = async () => {
    if (clearing) return;
    setClearing(true);
    setClearFailure(null);
    let result: PriceSaveResult;
    try {
      result = await onClear();
    } catch {
      result = { ok: false };
    }
    setClearing(false);
    if (!result.ok) setClearFailure(result);
  };

  const restores = row.afterClear === "official";
  const clearLabel = restores
    ? t("usage.price.restore", { name: row.name })
    : t("usage.price.clear", { name: row.name });
  const iconButton = cn("size-7", touch && "size-11");
  return (
    <li className="py-1.5">
      <div className="flex min-h-8 items-center gap-2">
        <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1">
          <span className="min-w-0 font-mono wrap-anywhere">{row.name}</span>
          <SourceTag row={row} />
          {row.series ? (
            <span className="text-muted-foreground">
              {t("usage.price.covers", { count: row.covers })}
            </span>
          ) : null}
        </span>
        {row.clearable && !editing ? (
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className={iconButton}
            aria-label={clearLabel}
            title={clearLabel}
            aria-disabled={clearing}
            onClick={() => void clear()}
          >
            {restores ? <RotateCcw /> : <Trash2 />}
          </Button>
        ) : null}
        {editing ? null : (
          <Button
            ref={editRef}
            type="button"
            variant="ghost"
            size="icon"
            className={iconButton}
            aria-label={t("usage.price.edit", { name: row.name })}
            title={t("usage.price.edit", { name: row.name })}
            onClick={() => {
              setClearFailure(null);
              onEdit();
            }}
          >
            <Pencil />
          </Button>
        )}
      </div>
      {editor ?? <PriceCells row={row} />}
      {clearFailure && !editing ? (
        <FieldError className="mt-2 text-xs">
          {clearFailure.message
            ? t("usage.price.clearFailedBecause", {
                reason: clearFailure.message,
              })
            : t("usage.price.clearFailed")}
        </FieldError>
      ) : null}
    </li>
  );
}

function SourceTag({ row }: { row: PriceRow }) {
  const { t } = useUiTranslation();
  if (row.series) return <PriceTag>{t("usage.price.customSeries")}</PriceTag>;
  const labels = {
    custom: t("usage.price.custom"),
    official: t("usage.price.official"),
    unpriced: t("usage.price.unpriced"),
  };
  return (
    <PriceTag>
      {labels[row.source]}
      {row.pricedBy ? (
        <>
          {" · "}
          <SeriesPattern pattern={row.pricedBy} />
        </>
      ) : null}
    </PriceTag>
  );
}

function PriceCells({ row: { price } }: { row: PriceRow }) {
  const { t } = useUiTranslation();
  const labels = usePriceCellLabels();
  return (
    <dl className="mt-1 grid grid-cols-3 gap-x-3 gap-y-2 @2xl:grid-cols-5">
      {PRICE_CELLS.map((cell) => {
        const value = price?.[cell];
        return (
          <div key={cell} className="min-w-0">
            <dt className="text-2xs text-muted-foreground">{labels[cell]}</dt>
            {value != null ? (
              <dd className="tabular-nums">{value}</dd>
            ) : (
              <dd className="text-muted-foreground">
                {price ? t("usage.price.sameAsInput") : "–"}
              </dd>
            )}
          </div>
        );
      })}
    </dl>
  );
}
