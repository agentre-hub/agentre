import * as React from "react";

import { useUiTranslation } from "../i18n";
import { useTouch } from "../ui/touch";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";
import { BillMonthPicker, BillView } from "./bill-view";
import { UsageNotEnabledNotice } from "./card";
import { PriceView } from "./price-view";
import { TokenUsageView, UsageRangePicker } from "./token-usage-view";
import type { BillPort, PriceFocus, PricePort, UsageDataPort } from "./types";
import { useBill } from "./use-bill";
import { usePrices } from "./use-prices";
import { useTokenUsage } from "./use-token-usage";

type View = "tokens" | "bill" | "prices";
type Scope = "local" | "account";

/** 「整个账号」的数据来源。 */
export interface UsageAccount {
  port: UsageDataPort;
  billPort: BillPort;
  /** 账号没有开启活跃统计时，去控制台开启。 */
  onOpenSettings: () => void;
}

/**
 * 「设置 → 用量」整页：标题、三个视图的切换与各自的时间控件。自己有页签与地址的页面（控制台
 * 「总览」）不用它，直接摆各视图、它们的控件与 `useTokenUsage` / `useBill` / `usePrices`。
 *
 * 给了 `account`（登录着）就能切到「整个账号」，它对 Token 与账单有效；单价随账号同步，两边是
 * 同一份。`account` 没了（登出）回到本机，再有也从本机开始。
 */
export function UsagePage({
  port,
  billPort,
  pricePort,
  account,
}: {
  port: UsageDataPort;
  billPort: BillPort;
  pricePort: PricePort;
  account?: UsageAccount;
}) {
  const { t } = useUiTranslation();
  const touch = useTouch();
  const panelId = React.useId();
  const [view, setView] = React.useState<View>("tokens");
  const [target, setTarget] = React.useState<PriceFocus | null>(null);
  // 第一次打开时才取数，之后一直跟着更新：来回切换不重新加载，也留着翻到的月份。
  const [visited, setVisited] = React.useState({ bill: false, prices: false });
  const [scope, setScope] = React.useState<Scope>("local");
  if (scope === "account" && !account) setScope("local");
  const remote = scope === "account" ? account : undefined;
  const usage = useTokenUsage(remote?.port ?? port);
  const bill = useBill(remote?.billPort ?? billPort, visited.bill);
  const prices = usePrices(pricePort, visited.prices);

  const show = (next: View, priceTarget: PriceFocus | null = null) => {
    setView(next);
    setTarget(priceTarget);
    setVisited((v) => ({
      bill: v.bill || next === "bill",
      prices: v.prices || next === "prices",
    }));
  };

  const tabs: { value: View; label: string }[] = [
    { value: "tokens", label: t("usage.view.tokens") },
    { value: "bill", label: t("usage.view.bill") },
    { value: "prices", label: t("usage.view.prices") },
  ];
  const notEnabled = account ? (
    <UsageNotEnabledNotice
      message={t("usage.notEnabled.message")}
      action={t("usage.notEnabled.openConsole")}
      onAction={account.onOpenSettings}
    />
  ) : null;
  return (
    <div className="flex min-w-0 flex-col gap-5">
      <div className="flex min-h-8 flex-wrap items-center justify-between gap-3">
        <h1 className="text-2xl font-semibold tracking-normal">
          {t("usage.title")}
        </h1>
        {account && view !== "prices" ? (
          <SegmentedControl
            aria-label={t("usage.scope.label")}
            value={scope}
            onValueChange={(value) => setScope(value as Scope)}
          >
            {(["local", "account"] as const).map((value) => (
              <SegmentedControlItem
                key={value}
                value={value}
                aria-controls={panelId}
                className={touch ? "h-11" : undefined}
              >
                {value === "local"
                  ? t("usage.scope.local")
                  : t("usage.scope.account")}
              </SegmentedControlItem>
            ))}
          </SegmentedControl>
        ) : null}
      </div>
      <div className="flex min-h-8 flex-wrap items-center justify-between gap-3">
        <SegmentedControl
          aria-label={t("usage.view.label")}
          value={view}
          onValueChange={(value) => show(value as View)}
        >
          {tabs.map(({ value, label }) => (
            <SegmentedControlItem
              key={value}
              value={value}
              aria-controls={panelId}
              className={touch ? "h-11" : undefined}
            >
              {label}
            </SegmentedControlItem>
          ))}
        </SegmentedControl>
        {view === "tokens" ? <UsageRangePicker usage={usage} /> : null}
        {view === "bill" ? <BillMonthPicker bill={bill} /> : null}
      </div>
      <div
        id={panelId}
        role="tabpanel"
        aria-label={tabs.find((tab) => tab.value === view)!.label}
        className="min-w-0"
      >
        {view === "tokens" ? (
          <TokenUsageView
            usage={usage}
            devices={scope === "account"}
            notEnabled={notEnabled}
          />
        ) : view === "bill" ? (
          <BillView
            bill={bill}
            onUnpriced={(model) => show("prices", model)}
            devices={scope === "account"}
            notEnabled={notEnabled}
          />
        ) : (
          <PriceView
            prices={prices}
            target={target}
            onChanged={() => void bill.refresh()}
          />
        )}
      </div>
    </div>
  );
}
