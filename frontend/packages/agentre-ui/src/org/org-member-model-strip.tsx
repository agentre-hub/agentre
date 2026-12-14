import * as React from "react";
import { AlertTriangle } from "lucide-react";

import {
  BackendLogo,
  LlmModelLogo,
  resolveModelBrand,
} from "../engine/ai-brand-logo";
import { modelDisplayName } from "../engine/model-display-name";
import {
  ModelTargetPicker,
  type ModelTarget,
  type PickerProvider,
} from "../engine/model-target-picker";
import {
  cliModelResolution,
  type CliModelCatalog,
  type CliModelChoice,
  type CliModelPickerState,
} from "../engine/model-target-picker/cli-models";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Select, SelectContent, SelectItem, SelectTrigger } from "../ui/select";

/**
 * 成员详情「执行」栏引擎卡下沿的「模型」「力度」两行（规格 2026-12-10「成员详情『执行』
 * 栏」，布局 B）。只呈现与发回调：存着的覆盖、它适不适用、引擎配置自己的值与可选目录都由
 * 宿主读好递进来；写入（含失败回滚）归宿主。
 */

/** 成员的模型覆盖，与同步契约的 ModelOverride 同形（宿主的 DTO 可原样递进来）。 */
export type OrgMemberModelOverride = {
  /** "provider" = 供应商来源；"cli" = CLI 自身登录来源。 */
  source: string;
  /** 供应商来源：所选供应商与固定模型（modelKey 空 = 该供应商的默认模型）。 */
  providerKey: string;
  modelKey: string;
  /** CLI 来源：选它时的运行时类型与交给 CLI 的模型值（cliModel 空 = CLI 默认）。 */
  runtime: string;
  cliModel: string;
};

/** 成员生效的那份引擎配置：卡下沿两行跟随时写的就是它自己的值。 */
export type OrgMemberModelProfile = {
  name: string;
  runtime: string;
  /** 绑定的供应商；空 = 走 CLI 自身登录。 */
  providerKey: string;
  /** 供应商来源时的模型；空 = 供应商默认。 */
  modelKey: string;
  /** CLI 来源时交给 CLI 的默认模型；空 = CLI 默认。 */
  cliModel: string;
  /** 空 = 没设，显示「默认」。 */
  reasoningEffort: string;
};

export type OrgMemberModelStripProps = {
  /** 成员生效的引擎配置；null = 没有可用配置，整块不显示。 */
  profile: OrgMemberModelProfile | null;
  /**
   * 生效配置的运行时支不支持成员覆盖（宿主取视图上由共享派发规则算好的值）；不支持时整块不显示。
   */
  modelOverrideSupported: boolean;
  /**
   * 生效配置的运行时下不下发思考力度。不下发时力度那一行只在存着力度覆盖时出现，显示为不适用。
   */
  reasoningEffortOverrideSupported: boolean;
  /** 存着的模型覆盖；null = 跟随引擎配置。 */
  modelOverride: OrgMemberModelOverride | null;
  /** 存着的模型覆盖对现在的生效配置适不适用（不适用 = 警告态，运行时按引擎配置跑）。 */
  modelOverrideApplicable: boolean;
  /**
   * 存着的模型覆盖指向的固定模型已停用 / 删除（目标失效）：选择器把它显示为失效目标，
   * 这一轮按引擎配置跑。
   */
  modelOverrideUnavailable: boolean;
  /** 存着的力度覆盖；空 = 跟随引擎配置。 */
  reasoningEffortOverride: string;
  /**
   * 供应商目录。弹层只列引擎配置绑定的那一组；其余组只用来给不适用的旧覆盖写名字。
   */
  catalog: PickerProvider[];
  catalogLoading?: boolean;
  catalogError?: boolean;
  /** CLI 来源的模型目录（含 CLI 默认的解析结果）；供应商来源不用。 */
  cliCatalog?: CliModelCatalog;
  cliCatalogLoading?: boolean;
  /** 刷新 CLI 目录；不给就是刷新按钮什么都不做。 */
  onRefreshCliModels?: () => void;
  /** 选了一项：null = 改回跟随引擎配置。与现状相同的选择不回调。 */
  onModelChange: (next: OrgMemberModelOverride | null) => void;
  /** 选了一档：空 = 改回跟随引擎配置。与现状相同的选择不回调。 */
  onReasoningEffortChange: (next: string) => void;
  disabled?: boolean;
};

const EFFORT_LEVELS = ["low", "medium", "high", "xhigh", "max"] as const;
// heat 色阶与 composer 的思考力度控件同一张表；写成字面量是因为 Tailwind 只扫源码字面量。
const EFFORT_DOT: Record<string, string> = {
  low: "bg-heat-0",
  medium: "bg-heat-1",
  high: "bg-heat-2",
  xhigh: "bg-heat-3",
  max: "bg-heat-4",
};
// Radix Select 不收空串值：「跟随」用一个不会与档位撞名的哨兵。
const FOLLOW_EFFORT = "__follow__";

type Translate = ReturnType<typeof useUiTranslation>["t"];

/** 供应商目录里一个目标的人读名与模型 id（logo 判定用）；解析不到回落原始 key。 */
function providerModel(
  catalog: readonly PickerProvider[],
  providerKey: string,
  modelKey: string,
): { label: string; modelId: string; providerType: string } {
  const provider = catalog.find((p) => p.providerKey === providerKey);
  const model = modelKey
    ? provider?.models.find((m) => m.modelKey === modelKey)
    : provider?.defaultModel;
  return {
    label: model
      ? modelDisplayName(model)
      : modelKey || provider?.name || providerKey,
    modelId: model?.modelId ?? "",
    providerType: provider?.type ?? "",
  };
}

/** CLI 模型值的人读名；空 = CLI 默认（目录报告了解析结果就写它）。 */
function cliModelLabel(
  catalog: CliModelCatalog | undefined,
  value: string,
  t: Translate,
): string {
  if (!catalog) return value || t("org.memberModel.cliDefault");
  const resolved = cliModelResolution(
    catalog,
    value ? { mode: "fixed", value } : { mode: "cli-default" },
  );
  return resolved.label || t("org.memberModel.cliDefault");
}

/** CLI 模型解析出的型号 id，且能认出品牌才返回；否则空，主行退回运行时图标。 */
function cliBrandModelId(
  catalog: CliModelCatalog | undefined,
  value: string,
): string {
  if (!catalog) return "";
  const { modelId } = cliModelResolution(
    catalog,
    value ? { mode: "fixed", value } : { mode: "cli-default" },
  );
  return resolveModelBrand(modelId) ? modelId : "";
}

function sameOverride(
  a: OrgMemberModelOverride,
  b: OrgMemberModelOverride,
): boolean {
  return (
    a.source === b.source &&
    a.providerKey === b.providerKey &&
    a.modelKey === b.modelKey &&
    a.runtime === b.runtime &&
    a.cliModel === b.cliModel
  );
}

export function OrgMemberModelStrip(props: OrgMemberModelStripProps) {
  const { profile } = props;
  if (!profile || !props.modelOverrideSupported) return null;
  return <MemberModelStrip {...props} profile={profile} />;
}

function MemberModelStrip({
  profile,
  reasoningEffortOverrideSupported,
  modelOverride,
  modelOverrideApplicable,
  modelOverrideUnavailable,
  reasoningEffortOverride,
  catalog,
  catalogLoading,
  catalogError,
  cliCatalog,
  cliCatalogLoading,
  onRefreshCliModels,
  onModelChange,
  onReasoningEffortChange,
  disabled,
}: OrgMemberModelStripProps & { profile: OrgMemberModelProfile }) {
  const { t } = useUiTranslation();
  const providerSource = profile.providerKey !== "";
  const applied =
    modelOverride && modelOverrideApplicable ? modelOverride : null;
  // 目标失效：来源对得上但固定模型没了，选择器里它仍是「当前选择」（失效项）。
  const unavailable =
    modelOverride && modelOverrideUnavailable ? modelOverride : null;
  const inapplicable =
    Boolean(modelOverride) && !modelOverrideApplicable && !unavailable;
  const current = applied ?? unavailable;
  // 力度：运行时不下发力度时，存着的覆盖显示为不适用；没存就不显示这一行。
  const effortInapplicable =
    !reasoningEffortOverrideSupported && reasoningEffortOverride !== "";

  const profileModel = providerSource
    ? providerModel(catalog, profile.providerKey, profile.modelKey)
    : null;
  const profileLabel =
    profileModel?.label ?? cliModelLabel(cliCatalog, profile.cliModel, t);

  // 主行：已覆盖 / 不适用写存着的覆盖，跟随写引擎配置自己的值。
  const shown = modelOverride ?? null;
  const shownProvider =
    shown?.source === "provider"
      ? providerModel(catalog, shown.providerKey, shown.modelKey)
      : !shown
        ? profileModel
        : null;
  const shownLabel = shown
    ? (shownProvider?.label ??
      (shown.runtime === profile.runtime
        ? cliModelLabel(cliCatalog, shown.cliModel, t)
        : shown.cliModel || t("org.memberModel.cliDefault")))
    : profileLabel;

  const scopedCatalog = React.useMemo(
    () =>
      providerSource
        ? catalog.filter((p) => p.providerKey === profile.providerKey)
        : [],
    [catalog, profile.providerKey, providerSource],
  );

  const emit = (next: OrgMemberModelOverride | null) => {
    if (next === null) {
      if (modelOverride) onModelChange(null);
      return;
    }
    if (applied && sameOverride(applied, next)) return;
    onModelChange(next);
  };

  const selected: ModelTarget =
    current?.source === "provider"
      ? { providerKey: current.providerKey, modelKey: current.modelKey }
      : { providerKey: "", modelKey: "" };

  const cliChoice: CliModelChoice | undefined =
    applied?.source === "cli"
      ? applied.cliModel
        ? { mode: "fixed", value: applied.cliModel }
        : { mode: "cli-default" }
      : undefined;

  const cliModels: CliModelPickerState | undefined = providerSource
    ? undefined
    : {
        models: cliCatalog?.models ?? [],
        effectiveValue: cliCatalog?.effectiveValue,
        effectiveModelId: cliCatalog?.effectiveModelId,
        error: cliCatalog?.error,
        loading: cliCatalogLoading,
        choice: cliChoice,
        onChange: (choice) =>
          emit({
            source: "cli",
            providerKey: "",
            modelKey: "",
            runtime: profile.runtime,
            cliModel: choice.mode === "fixed" ? choice.value : "",
          }),
        onRefresh: () => onRefreshCliModels?.(),
      };

  // CLI 来源的主行：存着的 CLI 覆盖写覆盖的型号，跟随写引擎配置的 CLI 型号。
  // 别的运行时的 CLI 默认覆盖：「CLI 默认」指那个运行时的目录，不能用当前配置的目录解析。
  const shownCliModel: string | null =
    shown?.source === "cli"
      ? shown.runtime !== profile.runtime && !shown.cliModel
        ? null
        : shown.cliModel
      : !shown && !providerSource
        ? profile.cliModel
        : null;
  const shownCliBrandModelId =
    shownCliModel === null ? "" : cliBrandModelId(cliCatalog, shownCliModel);

  const triggerLabel = (
    <>
      <span aria-hidden="true" className="inline-flex shrink-0">
        {shownProvider ? (
          <LlmModelLogo
            model={shownProvider.modelId}
            providerType={shownProvider.providerType}
            className="size-3.5"
          />
        ) : shownCliBrandModelId ? (
          <LlmModelLogo
            model={shownCliBrandModelId}
            providerType=""
            className="size-3.5"
          />
        ) : (
          <BackendLogo
            backendType={shown?.runtime || profile.runtime}
            className="size-3.5 rounded-sm"
          />
        )}
      </span>
      <span className="truncate font-medium">{shownLabel}</span>
      {!modelOverride ? (
        <FollowBadge>{t("org.memberModel.followEngineBadge")}</FollowBadge>
      ) : null}
    </>
  );

  return (
    <div
      data-slot="org-member-model-strip"
      className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] items-center gap-x-2 gap-y-1 rounded-b-lg bg-field-fill/50 px-2 py-1.5"
    >
      <span aria-hidden="true" className="px-1 text-2xs text-muted-foreground">
        {t("org.memberModel.model")}
      </span>
      <ModelTargetPicker
        scenario="member"
        backendType={profile.runtime}
        catalog={scopedCatalog}
        cliModels={cliModels}
        loading={providerSource && catalogLoading}
        error={providerSource && catalogError}
        selected={selected}
        onChange={(target) =>
          emit(
            target.providerKey === ""
              ? null
              : {
                  source: "provider",
                  providerKey: target.providerKey,
                  modelKey: target.modelKey,
                  runtime: "",
                  cliModel: "",
                },
          )
        }
        invalid={inapplicable || Boolean(unavailable)}
        disabled={disabled}
        compact
        specialSublabel={
          <span className="flex min-w-0 items-center gap-1">
            <span aria-hidden="true">→</span>
            <span className="min-w-0 truncate">
              {t("org.memberModel.followSublabel", {
                profile: profile.name,
                model: profileLabel,
              })}
            </span>
          </span>
        }
        triggerLabel={triggerLabel}
        triggerSub={
          unavailable
            ? t("org.memberModel.unavailable", { model: profileLabel })
            : inapplicable
              ? t("org.memberModel.inapplicable", { model: profileLabel })
              : undefined
        }
        aria-label={t("org.memberModel.model")}
      />
      {reasoningEffortOverrideSupported || effortInapplicable ? (
        <>
          <span
            aria-hidden="true"
            className="px-1 text-2xs text-muted-foreground"
          >
            {t("org.memberModel.effort")}
          </span>
          <MemberEffortSelect
            value={reasoningEffortOverride}
            profileValue={profile.reasoningEffort}
            inapplicable={effortInapplicable}
            onChange={onReasoningEffortChange}
            disabled={disabled}
          />
        </>
      ) : null}
    </div>
  );
}

function MemberEffortSelect({
  value,
  profileValue,
  inapplicable,
  onChange,
  disabled,
}: {
  value: string;
  profileValue: string;
  /** 存着的覆盖不适用于当前运行时：警告态，弹层只剩「跟随引擎配置」一项（选它即清掉）。 */
  inapplicable: boolean;
  onChange: (next: string) => void;
  disabled?: boolean;
}) {
  const { t } = useUiTranslation();
  const following = value === "";
  const effective = value || profileValue;
  const levelText = (level: string) =>
    level || t("org.memberModel.effortDefault");
  return (
    <Select
      value={value || FOLLOW_EFFORT}
      disabled={disabled}
      onValueChange={(next) => {
        const effort = next === FOLLOW_EFFORT ? "" : next;
        if (effort !== value) onChange(effort);
      }}
    >
      <SelectTrigger
        aria-label={t("org.memberModel.effort")}
        className={cn(
          "cursor-pointer rounded-lg px-2 text-xs",
          inapplicable
            ? "h-auto! min-h-9 bg-status-waiting-bg py-1 ring-2 ring-status-waiting"
            : "h-7!",
        )}
      >
        <span className="flex min-w-0 flex-col items-start gap-0.5">
          <span className="flex min-w-0 items-center gap-1.5">
            {inapplicable ? (
              <AlertTriangle
                className="size-3.5 shrink-0 text-status-waiting"
                aria-hidden="true"
              />
            ) : null}
            <EffortDot level={effective} />
            <span
              className={cn(
                "truncate font-mono text-xs",
                inapplicable && "text-status-waiting-text",
              )}
            >
              {levelText(effective)}
            </span>
            {following ? (
              <FollowBadge>{t("org.memberModel.followBadge")}</FollowBadge>
            ) : null}
          </span>
          {inapplicable ? (
            <span className="max-w-full truncate text-2xs text-muted-foreground">
              {t("org.memberModel.inapplicable", {
                model: levelText(profileValue),
              })}
            </span>
          ) : null}
        </span>
      </SelectTrigger>
      <SelectContent>
        <SelectItem value={FOLLOW_EFFORT}>
          <span>{t("org.memberModel.effortFollow")}</span>
          <span className="font-mono text-2xs text-muted-foreground">
            {levelText(profileValue)}
          </span>
        </SelectItem>
        {(inapplicable ? [] : EFFORT_LEVELS).map((level) => (
          <SelectItem key={level} value={level}>
            <EffortDot level={level} />
            <span className="font-mono text-xs">{level}</span>
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

function EffortDot({ level }: { level: string }) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        // 暗色下 heat-0 与底色几乎没有对比：与 composer 控件同一圈 border-strong 描边。
        "size-2 shrink-0 rounded-full border border-transparent dark:border-border-strong",
        EFFORT_DOT[level] ?? "border-border-strong",
      )}
    />
  );
}

function FollowBadge({ children }: { children: React.ReactNode }) {
  return (
    <span className="shrink-0 rounded-sm bg-primary-soft px-1.5 text-2xs text-primary-text">
      {children}
    </span>
  );
}
