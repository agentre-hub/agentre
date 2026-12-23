import { useUiTranslation } from "../i18n";
import type { PriceCell, PriceReason } from "./types";

export function usePriceCellLabels(): Record<PriceCell, string> {
  const { t } = useUiTranslation();
  return {
    input: t("usage.metric.input"),
    output: t("usage.metric.output"),
    cacheRead: t("usage.metric.cacheRead"),
    cacheWrite5m: t("usage.price.cacheWrite5m"),
    cacheWrite1h: t("usage.price.cacheWrite1h"),
  };
}

/** 原因码 → 框下的说明。认不出的只说不能用，不显示原因码。 */
export function usePriceProblemText(): (reason: string) => string {
  const { t } = useUiTranslation();
  const texts: Record<PriceReason, string> = {
    required: t("usage.price.problem.required"),
    not_finite: t("usage.price.problem.notANumber"),
    out_of_range: t("usage.price.problem.outOfRange"),
    too_many_decimals: t("usage.price.problem.tooManyDecimals"),
    no_wildcard: t("usage.price.problem.noWildcard"),
    too_broad: t("usage.price.problem.tooBroad"),
    never_matches: t("usage.price.problem.neverMatches"),
    duplicate: t("usage.price.problem.duplicate"),
  };
  return (reason) =>
    texts[reason as PriceReason] ?? t("usage.price.problem.other");
}
