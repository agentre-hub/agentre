import type * as React from "react";

import { useUiTranslation } from "../i18n";

/** 单价来源一类的小标注。 */
export function PriceTag({ children }: { children: React.ReactNode }) {
  return (
    <span className="rounded-sm bg-button-fill px-1.5 py-0.5 text-2xs text-muted-foreground">
      {children}
    </span>
  );
}

/** 「系列 claude-opus*」。 */
export function SeriesPattern({ pattern }: { pattern: string }) {
  const { t } = useUiTranslation();
  return (
    <>
      {t("usage.price.series")}{" "}
      <span className="font-mono wrap-anywhere">{pattern}</span>
    </>
  );
}
