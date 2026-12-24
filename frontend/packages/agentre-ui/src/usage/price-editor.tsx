import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { FieldError } from "../ui/field";
import { Input } from "../ui/input";
import { Label } from "../ui/label";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";
import { useTouch } from "../ui/touch";
import { checkPrice, priceTexts, suggestSeries } from "./price-draft";
import { usePriceCellLabels, usePriceProblemText } from "./price-labels";
import {
  PRICE_CELLS,
  type PricePort,
  type PriceRow,
  type PriceSaveResult,
  type SeriesPreview,
} from "./types";

/** 停下输入多久之后去问这个写法会管到谁。 */
export const SERIES_PREVIEW_DELAY_MS = 200;

type Previewed = {
  pattern: string;
  /** null = 没问出来。 */
  preview: SeriesPreview | null;
};

/**
 * 边输入边预览。匹配规则只在数据来源那一侧有一份，这里不自己比；只认最后一次问的结果。
 * 新结果到之前交回的是上一个写法的，用 `pattern` 区分。
 */
function useSeriesPreview(
  port: PricePort,
  providerKey: string,
  pattern: string,
  model: string,
  enabled: boolean,
): Previewed | null {
  const [previewed, setPreviewed] = React.useState<Previewed | null>(null);
  React.useEffect(() => {
    if (!enabled) return;
    let current = true;
    const timer = setTimeout(async () => {
      let preview: SeriesPreview | null = null;
      try {
        preview = await port.previewSeries(providerKey, pattern, model);
      } catch {
        // 问不出来不挡保存：保存时同一套规则还会再查一遍。
      }
      if (current) setPreviewed({ pattern, preview });
    }, SERIES_PREVIEW_DELAY_MS);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [port, providerKey, pattern, model, enabled]);
  return enabled ? previewed : null;
}

type FieldName = (typeof PRICE_CELLS)[number] | "name";

/**
 * 原位编辑一行的单价。没存成时什么都不丢；存成之后由 `onSaved` 换上新数据再收起，所以不会
 * 闪回旧价。
 */
export function PriceEditor({
  port,
  providerKey,
  row,
  onSaved,
  onCancel,
}: {
  port: PricePort;
  providerKey: string;
  row: PriceRow;
  onSaved: () => Promise<void>;
  onCancel: () => void;
}) {
  const { t } = useUiTranslation();
  const touch = useTouch();
  const labels = usePriceCellLabels();
  const problemText = usePriceProblemText();
  const id = React.useId();
  const formRef = React.useRef<HTMLFormElement>(null);

  const [texts, setTexts] = React.useState(() => priceTexts(row.price));
  const [scope, setScope] = React.useState<"model" | "series">("model");
  const [pattern, setPattern] = React.useState(() => suggestSeries(row.name));
  // 必填的框在点过保存之前空着不算错。
  const [submitted, setSubmitted] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [rejected, setRejected] = React.useState<Extract<
    PriceSaveResult,
    { ok: false }
  > | null>(null);

  const toSeries = !row.series && scope === "series";
  const previewed = useSeriesPreview(
    port,
    providerKey,
    pattern,
    row.name,
    toSeries,
  );
  const checked = checkPrice(texts);

  const focusField = (field: FieldName) =>
    formRef.current
      ?.querySelector<HTMLInputElement>(`[data-field="${field}"]`)
      ?.focus();
  // 与表单同一次提交就聚焦：放到绘制之后，框已经出现却还接不住键盘输入。
  React.useLayoutEffect(() => focusField("input"), []);

  /** 改了哪个框，后端对它的说法就作废；没指到框的说法也一样。 */
  const forget = (field: FieldName) =>
    setRejected((r) => (r?.problem && r.problem.field !== field ? r : null));

  const rejection = rejected?.problem;
  const problemOf = (field: FieldName): string | undefined => {
    if (rejection?.field === field) return rejection.reason;
    if (field === "name") return previewed?.preview?.problem || undefined;
    const problem = checked.problems[field];
    return problem === "required" && !submitted ? undefined : problem;
  };
  // 指到写法的问题，在没有写法框的时候也要有地方说。
  const formProblem =
    rejected && (!rejection || (rejection.field === "name" && !toSeries));

  const submit = async (event: React.FormEvent) => {
    event.preventDefault();
    if (saving) return;
    setSubmitted(true);
    const badCell = PRICE_CELLS.find((cell) => checked.problems[cell]);
    if (badCell) return focusField(badCell);
    // 只认针对当前写法的结论；还没问完就交给保存那一侧去查。
    if (
      toSeries &&
      previewed?.pattern === pattern &&
      previewed.preview?.problem
    ) {
      return focusField("name");
    }

    setRejected(null);
    setSaving(true);
    let result: PriceSaveResult;
    try {
      result = await port.savePrice({
        providerKey,
        name: toSeries ? pattern.trim() : row.name,
        price: checked.values,
        add: toSeries,
      });
    } catch {
      result = { ok: false };
    }
    if (result.ok) return onSaved();
    setSaving(false);
    setRejected(result);
    if (result.problem) focusField(result.problem.field);
  };

  const nameProblem = problemOf("name");
  return (
    <form
      ref={formRef}
      noValidate
      aria-label={t("usage.price.edit", { name: row.name })}
      onSubmit={(event) => void submit(event)}
    >
      <div className="mt-1 grid grid-cols-3 gap-x-3 gap-y-2 @2xl:grid-cols-5">
        {PRICE_CELLS.map((cell) => {
          const problem = problemOf(cell);
          const inputId = `${id}-${cell}`;
          const optional = cell !== "input" && cell !== "output";
          return (
            <div key={cell} className="min-w-0">
              <Label
                htmlFor={inputId}
                className="text-2xs leading-normal font-normal text-muted-foreground"
              >
                {labels[cell]}
              </Label>
              <Input
                id={inputId}
                data-field={cell}
                className={cn("mt-1 h-8 text-xs md:text-xs", touch && "h-11")}
                inputMode="decimal"
                placeholder={
                  optional ? t("usage.price.sameAsInput") : undefined
                }
                value={texts[cell]}
                readOnly={saving}
                aria-required={!optional}
                aria-invalid={problem ? true : undefined}
                aria-describedby={problem ? `${inputId}-problem` : undefined}
                onChange={(event) => {
                  const { value } = event.target;
                  setTexts((all) => ({ ...all, [cell]: value }));
                  forget(cell);
                }}
              />
              {problem ? (
                <FieldError id={`${inputId}-problem`} className="mt-1 text-xs">
                  {problemText(problem)}
                </FieldError>
              ) : null}
            </div>
          );
        })}
      </div>

      {row.series ? null : (
        <div className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-2">
          <span id={`${id}-scope`} className="shrink-0 text-muted-foreground">
            {t("usage.price.applyTo")}
          </span>
          <SegmentedControl
            aria-labelledby={`${id}-scope`}
            value={scope}
            onValueChange={(value) => {
              setScope(value as typeof scope);
              forget("name");
            }}
          >
            <SegmentedControlItem value="model" className={cn(touch && "h-11")}>
              {t("usage.price.thisModel")}
            </SegmentedControlItem>
            <SegmentedControlItem
              value="series"
              className={cn(touch && "h-11")}
            >
              {t("usage.price.aSeries")}
            </SegmentedControlItem>
          </SegmentedControl>
          {toSeries ? (
            <>
              <Input
                data-field="name"
                aria-label={t("usage.price.pattern")}
                className={cn(
                  "h-8 w-52 font-mono text-xs md:text-xs",
                  touch && "h-11",
                )}
                value={pattern}
                readOnly={saving}
                aria-invalid={nameProblem ? true : undefined}
                aria-describedby={
                  nameProblem ? `${id}-name-problem` : undefined
                }
                onChange={(event) => {
                  setPattern(event.target.value);
                  forget("name");
                }}
              />
              {nameProblem ? (
                <FieldError
                  id={`${id}-name-problem`}
                  className="w-full text-xs"
                >
                  {problemText(nameProblem)}
                </FieldError>
              ) : (
                <SeriesPreviewText
                  previewed={previewed}
                  stale={previewed?.pattern !== pattern}
                />
              )}
            </>
          ) : null}
        </div>
      )}

      {formProblem ? (
        <FieldError className="mt-3 text-xs">
          {rejected.message
            ? t("usage.price.saveFailedBecause", { reason: rejected.message })
            : rejection
              ? problemText(rejection.reason)
              : t("usage.price.saveFailed")}
        </FieldError>
      ) : null}
      <div className="mt-3 flex justify-end gap-2">
        <Button
          type="button"
          variant="outline"
          size="sm"
          className={cn(touch && "h-11")}
          disabled={saving}
          onClick={onCancel}
        >
          {t("usage.price.cancel")}
        </Button>
        <Button
          type="submit"
          size="sm"
          className={cn(touch && "h-11")}
          disabled={saving}
        >
          {saving ? t("usage.price.saving") : t("usage.price.save")}
        </Button>
      </div>
    </form>
  );
}

/** 写法怎么写，以及它会管到本组的哪些模型。 */
function SeriesPreviewText({
  previewed,
  stale,
}: {
  previewed: Previewed | null;
  stale: boolean;
}) {
  const { t } = useUiTranslation();
  const preview = previewed?.preview;
  const lines = preview
    ? [
        { label: t("usage.price.applies"), models: preview.applies },
        { label: t("usage.price.ownPriced"), models: preview.ownPriced },
        { label: t("usage.price.otherSeries"), models: preview.otherSeries },
      ].filter((line) => line.models.length > 0)
    : [];
  return (
    <div
      data-testid="series-preview"
      role="status"
      aria-busy={stale}
      className="flex max-h-40 w-full flex-col gap-1 overflow-y-auto text-muted-foreground"
    >
      <p>{t("usage.price.patternHint")}</p>
      {preview && preview.applies.length === 0 ? (
        <p>{t("usage.price.appliesToNone")}</p>
      ) : null}
      {previewed && !preview ? <p>{t("usage.price.previewFailed")}</p> : null}
      {lines.map(({ label, models }) => (
        <p key={label} className={cn(stale && "opacity-60")}>
          {label}{" "}
          <span className="font-mono text-foreground wrap-anywhere">
            {models.join(", ")}
          </span>
        </p>
      ))}
    </div>
  );
}
