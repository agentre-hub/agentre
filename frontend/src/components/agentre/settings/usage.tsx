import * as React from "react";
import {
  UsagePage,
  whileVisible,
  type BillPort,
  type PriceList,
  type PricePort,
  type PriceProblem,
  type PriceSaveResult,
  type SeriesPreview,
  type UsageAccount,
  type UsageBill,
  type UsageDataPort,
  type UsageNotEnabled,
  type UsageOverview,
} from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";
import { errorText, parseCodedError } from "@/lib/app-error";
import { splitErrorDetail } from "@/lib/error-detail";

import {
  AccountUsageBill,
  AccountUsageOverview,
  ClearModelPrice,
  PreviewPriceSeries,
  RefreshModelCatalog,
  SetModelPrice,
  SyncNow,
  UsageBill as LoadUsageBill,
  UsageOverview as LoadUsageOverview,
  UsagePrices,
} from "../../../../wailsjs/go/app/App";
import { BrowserOpenURL, EventsOn } from "../../../../wailsjs/runtime/runtime";
import { useServerLogin } from "../remote-devices/use-server-login";

/** 后端记下新用量时推的事件，与 usage_view_svc.ChangedEvent 同名。 */
const USAGE_CHANGED_EVENT = "usage:changed";
/** 账号 server 有了新数据，与 usage_svc.AccountUsageChangedEvent 同名。 */
const ACCOUNT_USAGE_CHANGED_EVENT = "usage.account.changed";
/** 别的设备改了单价或供应商、本机改了供应商，也会让账单与单价变。 */
const PRICING_EVENTS = [USAGE_CHANGED_EVENT, "sync:applied", "config:changed"];

const onEvents =
  (names: string[]) =>
  (onChange: () => void): (() => void) => {
    const offs = names.map((name) => EventsOn(name, () => onChange()));
    return () => offs.forEach((off) => off());
  };
const onPricingChange = onEvents(PRICING_EVENTS);

/** 本机的用量：这台桌面端里的全部会话，按本机时区分日。 */
const localUsagePort: UsageDataPort = {
  loadOverview: async (range) =>
    (await LoadUsageOverview({ range })) as UsageOverview,
  subscribe: (onChange) => EventsOn(USAGE_CHANGED_EVENT, () => onChange()),
};

const localBillPort: BillPort = {
  loadBill: async (month) =>
    (await LoadUsageBill({ month: month ?? "" })) as UsageBill,
  subscribe: onPricingChange,
};

/** 在这台机器上改了几次单价，以及已经送到账号的是第几次。 */
const priceEdits = { made: 0, sent: 0 };

/** 账号的账单由 server 重算：刚改的单价还没送到的话先送过去，否则重算的还是旧价。 */
async function sendPriceEdits() {
  const { made, sent } = priceEdits;
  if (made === sent) return;
  try {
    await SyncNow();
    priceEdits.sent = made;
  } catch {
    // 没送到：照样去读，读得到就先显示旧价算的，下一次读之前再送。
  }
}

const NOT_ENABLED: UsageNotEnabled = { notEnabled: true };

/** 整个账号的用量：由 server 汇总，按 server 的时区分日。每读一次 server 就顺带去各台设备取新的。 */
function accountUsage(serverURL: string): UsageAccount {
  const live = (events: string[]) => (onChange: () => void) =>
    whileVisible(onChange, onEvents(events));
  return {
    port: {
      loadOverview: async (range) => {
        const { notEnabled, overview } = await AccountUsageOverview({ range });
        return notEnabled ? NOT_ENABLED : (overview as UsageOverview);
      },
      subscribe: live([ACCOUNT_USAGE_CHANGED_EVENT]),
    },
    billPort: {
      loadBill: async (month) => {
        await sendPriceEdits();
        const { notEnabled, bill } = await AccountUsageBill({
          month: month ?? "",
        });
        return notEnabled ? NOT_ENABLED : (bill as UsageBill);
      },
      subscribe: live([ACCOUNT_USAGE_CHANGED_EVENT, "sync:applied"]),
    },
    onOpenSettings: () =>
      BrowserOpenURL(`${serverURL.replace(/\/+$/, "")}/settings?tab=privacy`),
  };
}

/**
 * 写入失败的原因：带业务码的那句是写给用户看的；不带码的是机器原话，不进界面 —— 单价只写本机
 * 的库，字段问题又另有答复，剩下的就是本机没写成。
 */
function writeFailure(error: unknown): PriceSaveResult {
  const coded = parseCodedError(errorText(error).trim());
  const message = coded && splitErrorDetail(coded.message).msg.trim();
  return {
    ok: false,
    message: message || i18n.t("settings.usage.writeFailed"),
  };
}

const localPricePort: PricePort = {
  loadPrices: async () => (await UsagePrices()) as PriceList,
  previewSeries: async (providerKey, pattern, model) =>
    (await PreviewPriceSeries({
      providerKey,
      pattern,
      model,
    })) as SeriesPreview,
  savePrice: async (request) => {
    try {
      const problem = await SetModelPrice(
        // 空着的格子传 null；绑定生成的类型把它写成可省略。
        request as unknown as Parameters<typeof SetModelPrice>[0],
      );
      if (problem) return { ok: false, problem: problem as PriceProblem };
      priceEdits.made++;
      return { ok: true };
    } catch (error) {
      return writeFailure(error);
    }
  },
  clearPrice: async (providerKey, name) => {
    try {
      await ClearModelPrice(providerKey, name);
      priceEdits.made++;
      return { ok: true };
    } catch (error) {
      return writeFailure(error);
    }
  },
  subscribe: onPricingChange,
};

/** 设置 → 用量。 */
export function UsageSettings() {
  const { state, loggedIn } = useServerLogin();
  // 按账号分开：换了账号就是另一个来源，不会先显示上一个账号的数字。
  const serverURL = state?.ServerURL ?? "";
  const userID = state?.ServerUserID ?? 0;
  const account = React.useMemo(
    () => (loggedIn && userID ? accountUsage(serverURL) : undefined),
    [loggedIn, serverURL, userID],
  );
  React.useEffect(() => {
    // 取不到就继续用已有的资料；取到新的由后端发 usage:changed，页面据此重取。
    const refresh = () => void RefreshModelCatalog().catch(() => {});
    refresh();
    return whileVisible(refresh);
  }, []);
  return (
    <UsagePage
      port={localUsagePort}
      billPort={localBillPort}
      pricePort={localPricePort}
      account={account}
    />
  );
}
