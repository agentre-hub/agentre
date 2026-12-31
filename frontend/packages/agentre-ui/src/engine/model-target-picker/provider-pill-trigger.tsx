// composer 里那颗模型 pill 的**触发器**：用户一眼看到的那一格。
//
// 它与选择器主体（ModelTargetPicker）分开，是因为两端共享的边界正好落在这里：
//   - 触发器与解析副行是**纯展示**——四态怎么写、跟随态副行写到什么程度，两端必须
//     一模一样，否则同一条对话在桌面端与浏览器里说的是两句话；
//   - 而拿到这份视图模型的过程（Wails 绑定 / HTTP、会话持久化、同步供应商的弹窗）
//     是宿主的事，留在各自宿主。
//
// 入参是一个平坦的视图模型（ProviderPillState），不含任何宿主类型。
import { Loader2, RefreshCw, UserRound } from "lucide-react";
import * as React from "react";

import { useUiTranslation as useTranslation } from "../../i18n";
import { BackendLogo, LlmModelLogo, LlmProviderLogo } from "../ai-brand-logo";
import {
  ICON_CONTROL_DROP,
  ICON_CONTROL_TEXT,
} from "../../lib/composer-icon-controls";
import { cn } from "../../lib/utils";
import { resolveProviderPillLogoTier } from "./pill-state";

/**
 * 这颗 pill 此刻处在四态里的哪一个，以及它解析到了什么。
 *
 * cliLogin 只有在**确知**该 Agent 后端没绑供应商时才为真：`undefined` / `null`
 * （会话详情或新建目标还没到）是「还不知道」，绝不能当成「没绑」——否则加载中的
 * 一瞬会闪成「CLI 登录态」。
 */
export type ProviderPillState = {
  mode:
    | "follow-agent"
    | "provider-default"
    | "cli-default"
    | "fixed"
    | "invalid";
  loading?: boolean;
  nativeCLI?: boolean;
  pending?: { label: string; mode: "follow-agent" | "cli-default" | "fixed" };
  providerLabel: string;
  providerType: string;
  /** 模型展示名（没填展示名回落模型 ID；失效且解析不到时是原始 key）。 */
  modelLabel: string;
  /** 品牌标识按它判定——展示名猜不出品牌。解析不到模型时为空。 */
  modelId: string;
  resolutionLabel: string;
  dynamic: boolean;
  cliLogin: boolean;
  /**
   * 这一轮执行的 CLI 后端类型（claudecode / codex / piagent）。
   *
   * 只参与跟随态图标的回落链第三格（模型 → 供应商 → 后端 → 人形），宿主不知道时
   * 留空即可 —— 所以是可选字段，既有消费方的视图模型不必改。
   */
  backendType?: string | null;
};

/**
 * ProviderPillTrigger 是 ModelTargetPicker 的 `triggerLabel` 内容。
 *
 * 脸上写的是「**实际会跑哪个模型**」：解析出模型就写它的展示名，只解析
 * 到供应商（新建会话没有 agent model key）就退回供应商人读名；确知没绑供应商就写
 * 「CLI 自身登录态」——那才是这一轮真正的模型来源。三者都不成立 = 还不知道，不写。
 *
 * 模式不写成一行字，而是由图标（人形 / 品牌标识 / 失效态的警示三角由 Picker 画）
 * 加 ↻（跟随默认才有）表达，省下来的一行让「实际会跑哪个模型」直接上脸。
 *
 * 跟随态也画**解析到的模型**的品牌标识（spec 决策 8）：品牌比人形更快认出模型。
 * 回落链见 `resolveProviderPillLogoTier`——模型 → 供应商 → 后端 → 人形，不留空位。
 */
export function ProviderPillTrigger({
  state,
  followLabel,
  followIcon,
  shortName,
  face,
}: {
  state: ProviderPillState;
  /**
   * 跟随态那句话的宿主覆盖（缺省「跟随 Agent 绑定」）。一排里还有别的「跟随 Agent」
   * pill 时（看板任务页的机器 / 模型），宿主写成带字段名的「模型 · 跟随 Agent」，
   * 两颗才分得清。解析到的模型照样跟在后面。
   */
  followLabel?: React.ReactNode;
  /** 跟随态回落链最末一格（缺省人形）的宿主覆盖：品牌标识解析得到时仍画品牌。 */
  followIcon?: React.ReactNode;
  /**
   * 模型短名（如「Sonnet」）。给了就**代替**图标画在脸上（触屏工具条：人形图标认不出
   * 是哪个模型，短名一眼可认），完整的模型名仍在 sr-only 里供读屏念。短名由宿主从模型名
   * 提炼；省略时脸不变。加载中仍画转圈。
   */
  shortName?: string;
  /** `"model"` = 跟随态也只写实际会用的那个模型，不带「跟随 Agent 绑定」；解析不到时仍写那句。 */
  face?: "model";
}) {
  const { t } = useTranslation();
  const followText = followLabel ?? t("modelTargetPicker.special.chat");

  const logoClass = "size-3.5";
  const providerLogo = state.providerType ? (
    <LlmProviderLogo
      providerType={state.providerType}
      providerName={state.providerLabel}
      className={logoClass}
    />
  ) : null;
  const modelLogo = state.modelId ? (
    <LlmModelLogo
      model={state.modelId}
      providerType={state.providerType}
      providerName={state.providerLabel}
      className={logoClass}
    />
  ) : (
    providerLogo
  );

  // 跟随态的脸：模型标识 → 供应商标识 → 后端标识 → 人形。宁可和今天一样画人形，
  // 也不许空出一格。
  const followAgentIcon = (() => {
    const tier = resolveProviderPillLogoTier({
      modelId: state.modelId,
      providerType: state.providerType,
      backendType: state.backendType,
    });
    if (tier === "model") return modelLogo;
    if (tier === "provider") return providerLogo;
    if (tier === "backend" && state.backendType) {
      return (
        <BackendLogo backendType={state.backendType} className={logoClass} />
      );
    }
    if (followIcon) return followIcon;
    return (
      <UserRound
        data-testid="follow-agent-icon"
        className="size-3.5 shrink-0 text-muted-foreground"
        aria-hidden="true"
      />
    );
  })();

  const resolvedTarget =
    state.modelLabel ||
    state.providerLabel ||
    (state.cliLogin && !state.nativeCLI && state.mode !== "cli-default"
      ? t("modelTargetPicker.special.backend")
      : null);

  const triggerIcon =
    state.mode === "follow-agent"
      ? followAgentIcon
      : state.mode === "invalid"
        ? null
        : // 失效态的警示三角由 Picker 的 invalid 分支画,这里不重复挂图标。
          modelLogo;

  const modeMarker = state.dynamic ? (
    <RefreshCw
      data-testid="provider-pill-dynamic-icon"
      className={cn("size-3 shrink-0 text-primary-text", ICON_CONTROL_DROP)}
      aria-hidden="true"
    />
  ) : null;

  const triggerText =
    state.mode === "follow-agent" && !(face === "model" && resolvedTarget) ? (
      <>
        {followText}
        {resolvedTarget ? (
          <>
            {" · "}
            {resolvedTarget}
          </>
        ) : null}
      </>
    ) : state.mode === "invalid" ? (
      <>
        {resolvedTarget}
        {" · "}
        {t("providerPill.mode.invalid")}
      </>
    ) : (
      resolvedTarget
    );

  return (
    <>
      {state.loading ? (
        <Loader2 className="size-3.5 animate-spin" aria-hidden="true" />
      ) : shortName ? (
        <span
          data-testid="provider-pill-short-name"
          aria-hidden="true"
          className="max-w-[7ch] shrink-0 truncate in-data-[controls=fit]:@max-[420px]/composer:max-w-[4ch] text-xs font-medium text-foreground"
        >
          {shortName}
        </span>
      ) : (
        triggerIcon
      )}
      {/* 触屏卡片底栏只留图标档：模型名收进 sr-only，脸上只剩标识（见 composer-icon-controls）。 */}
      <span className={cn("min-w-0 truncate", ICON_CONTROL_TEXT)}>
        {state.pending ? (
          <>
            {resolvedTarget || t("modelTargetPicker.cli.decides")} →{" "}
            {/* 新模型用 primary 色，与「本轮仍在用」的旧模型区分（spec 会话 pill 脸）。 */}
            <span className="text-primary-text">
              {state.pending.label ||
                t(
                  state.pending.mode === "follow-agent"
                    ? "modelTargetPicker.special.chat"
                    : "modelTargetPicker.cli.followDefault",
                )}
            </span>
          </>
        ) : (
          triggerText || followText
        )}
      </span>
      {modeMarker}
    </>
  );
}

/**
 * ProviderPillResolution 是弹层顶部「跟随 Agent 绑定」那一项的解析副行：箭头点出
 * 「解析到」，品牌标识让绑定的供应商一眼可认，模型写展示名。
 *
 * 解析不出供应商时回落纯文字（fallbackLabel）——宁可少画一个标识，也不画半个空标识。
 */
export function ProviderPillResolution({
  boundProviderType,
  boundProviderLabel,
  boundModelLabel,
  boundCliLogin,
  fallbackLabel,
}: {
  boundProviderType: string;
  boundProviderLabel: string;
  boundModelLabel: string;
  /** 确知该后端没绑供应商 → 下一轮由 CLI 自身的登录账号决定模型。 */
  boundCliLogin: boolean;
  fallbackLabel?: string;
}): React.ReactNode {
  const { t } = useTranslation();

  if (boundProviderType) {
    return (
      <span
        data-testid="special-resolution"
        className="flex min-w-0 items-center gap-1"
      >
        <span aria-hidden="true">→</span>
        <LlmProviderLogo
          providerType={boundProviderType}
          providerName={boundProviderLabel}
          className="size-3.5"
        />
        <span className="min-w-0 truncate">
          {boundProviderLabel}
          {boundModelLabel ? ` · ${boundModelLabel}` : null}
        </span>
      </span>
    );
  }

  if (boundCliLogin) {
    // 确知没绑供应商:箭头保留(它解析成的就是「CLI 自身的登录账号」),但没有供应商
    // 可认领,不画标识。
    return (
      <span
        data-testid="special-resolution"
        className="flex min-w-0 items-center gap-1"
      >
        <span aria-hidden="true">→</span>
        <span className="min-w-0 truncate">
          {fallbackLabel || t("modelTargetPicker.special.backendSublabel")}
        </span>
      </span>
    );
  }

  return fallbackLabel || undefined;
}
