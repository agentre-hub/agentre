import * as React from "react";
import { Check, ChevronsUpDown, Plus } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";

/**
 * 引擎卡 + 选择弹层：成员详情「执行」栏的第一块与部门「成员默认引擎」共用（规格 2026-11-25
 * 「成员详情『执行』栏」1、「部门」）。只呈现与发回调：引用哪份配置、继承链落到哪份，都由
 * 宿主读好递进来；写入（含失败）归宿主。
 */

/** 一份引擎配置在卡与弹层上要画的那几维。 */
export type OrgEngineProfileOption = {
  id: number;
  name: string;
  /** 运行时类型（claudecode / codex / …），文案取共享的类型标签。 */
  runtime: string;
  /** 绑定的供应商名；空 = 走 CLI 自身登录态。 */
  providerName?: string;
  /** 供应商下的模型名；空 = 供应商默认模型。 */
  modelName?: string;
  reasoningEffort?: string;
  /** 直接引用它的成员数。 */
  agentCount?: number;
};

/** 「跟随」那一项跟随的是谁。 */
export type OrgEngineFollow =
  | { kind: "department"; name: string }
  | { kind: "parentDepartment" }
  | { kind: "accountDefault" };

/**
 * 卡上画哪份配置：自己引用的那份还在就是它；没引用、或引用的配置已不在，回落到继承来
 * 的那份 —— 与后端继承链对失效引用的处理一致（失效的一级视为没设）。
 */
export function resolveOrgEngineCard(
  value: number,
  profiles: readonly OrgEngineProfileOption[],
  inherited: OrgEngineProfileOption | null,
): { profile: OrgEngineProfileOption | null; following: boolean } {
  const own = value > 0 ? profiles.find((p) => p.id === value) : undefined;
  if (own) return { profile: own, following: false };
  return { profile: inherited, following: true };
}

export type OrgEngineFieldProps = {
  /** 谁的引擎：成员（标题「引擎」）或部门（标题「成员默认引擎」）。 */
  scope: "member" | "department";
  /** 自己引用的配置 id；0 = 跟随。 */
  value: number;
  profiles: readonly OrgEngineProfileOption[];
  /** 「跟随」会落到的配置；null = 一路都没有。 */
  inherited: OrgEngineProfileOption | null;
  follow: OrgEngineFollow;
  /** 选了一项：0 = 跟随，否则为配置 id。 */
  onChange: (engineProfileId: number) => void;
  /** 宿主能打开「新建引擎配置」时给；不给就没有这一项。 */
  onCreateProfile?: () => void;
  disabled?: boolean;
};

export function OrgEngineField({
  scope,
  value,
  profiles,
  inherited,
  follow,
  onChange,
  onCreateProfile,
  disabled,
}: OrgEngineFieldProps) {
  const { t } = useUiTranslation();
  const [open, setOpen] = React.useState(false);
  const headingId = React.useId();
  const { profile, following } = resolveOrgEngineCard(
    value,
    profiles,
    inherited,
  );
  const followText = followLabel(follow, t);
  const pick = (id: number) => {
    setOpen(false);
    if (id !== value) onChange(id);
  };

  return (
    <section
      aria-labelledby={headingId}
      data-slot="org-engine-field"
      className="flex min-w-0 flex-col gap-2"
    >
      <h4
        id={headingId}
        className="font-mono text-2xs font-semibold uppercase tracking-wide text-muted-foreground"
      >
        {scope === "member"
          ? t("org.engine.memberTitle")
          : t("org.engine.departmentTitle")}
      </h4>
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <button
            type="button"
            disabled={disabled}
            aria-haspopup="menu"
            className="flex w-full min-w-0 items-start gap-2 rounded-lg bg-field-fill px-3 py-2 text-left transition-colors hover:bg-field-fill-hover focus-visible:focus-outline disabled:cursor-not-allowed disabled:opacity-60"
          >
            {profile ? (
              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="flex min-w-0 items-center gap-1.5">
                  <span className="truncate text-sm font-semibold">
                    {profile.name}
                  </span>
                  {following && (
                    <span className="shrink-0 rounded-sm bg-primary-soft px-1.5 text-2xs text-primary-text">
                      {followText}
                    </span>
                  )}
                </span>
                <span className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 font-mono text-2xs text-muted-foreground">
                  <span>{runtimeLabel(profile.runtime, t)}</span>
                  <span aria-hidden="true">·</span>
                  <span className="min-w-0 truncate">
                    {modelSourceLabel(profile, t)}
                  </span>
                  {profile.reasoningEffort ? (
                    <>
                      <span aria-hidden="true">·</span>
                      <span>
                        {t(
                          `engineProfiles.reasoning.options.${profile.reasoningEffort}`,
                          { defaultValue: profile.reasoningEffort },
                        )}
                      </span>
                    </>
                  ) : null}
                </span>
              </span>
            ) : (
              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="truncate text-sm text-muted-foreground">
                  {t("org.engine.noneAvailable")}
                </span>
                <span className="text-2xs text-muted-foreground">
                  {followText}
                </span>
              </span>
            )}
            <ChevronsUpDown
              className="mt-0.5 size-3.5 shrink-0 text-muted-foreground"
              aria-hidden="true"
            />
          </button>
        </PopoverTrigger>
        <PopoverContent align="start" className="w-72 p-1">
          <div role="menu" aria-label={t("org.engine.pick")}>
            <EngineOption
              checked={following}
              onSelect={() => pick(0)}
              primary={t("org.engine.followOption", {
                follow: followText,
                name: inherited?.name ?? t("org.engine.noneResolved"),
              })}
            />
            {profiles.map((p) => (
              <EngineOption
                key={p.id}
                checked={!following && p.id === value}
                onSelect={() => pick(p.id)}
                primary={p.name}
                secondary={`${runtimeLabel(p.runtime, t)} · ${t(
                  "org.engine.referenceCount",
                  { count: p.agentCount ?? 0 },
                )}`}
              />
            ))}
            {onCreateProfile && (
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  setOpen(false);
                  onCreateProfile();
                }}
                className="mt-1 flex w-full items-center gap-2 rounded-sm px-2 py-1.5 text-left text-xs text-primary-text hover:bg-accent focus-visible:focus-outline"
              >
                <Plus className="size-3.5" aria-hidden="true" />
                {t("org.engine.create")}
              </button>
            )}
          </div>
        </PopoverContent>
      </Popover>
    </section>
  );
}

function EngineOption({
  checked,
  onSelect,
  primary,
  secondary,
}: {
  checked: boolean;
  onSelect: () => void;
  primary: string;
  secondary?: string;
}) {
  return (
    <button
      type="button"
      role="menuitemradio"
      aria-checked={checked}
      onClick={onSelect}
      className="flex w-full items-start gap-2 rounded-sm px-2 py-1.5 text-left hover:bg-accent focus-visible:focus-outline"
    >
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="truncate text-xs font-medium">{primary}</span>
        {secondary && (
          <span className="truncate font-mono text-2xs text-muted-foreground">
            {secondary}
          </span>
        )}
      </span>
      <Check
        className={cn(
          "mt-0.5 size-3.5 shrink-0 text-primary-text",
          !checked && "invisible",
        )}
        aria-hidden="true"
      />
    </button>
  );
}

type Translate = ReturnType<typeof useUiTranslation>["t"];

function followLabel(follow: OrgEngineFollow, t: Translate): string {
  switch (follow.kind) {
    case "department":
      return t("org.engine.followDepartment", { name: follow.name });
    case "parentDepartment":
      return t("org.engine.followParent");
    default:
      return t("org.engine.followAccountDefault");
  }
}

/** 运行时的短名（Claude Code / Codex…）；没有短名的类型回落到完整类型标签。 */
export function orgRuntimeLabel(runtime: string, t: Translate): string {
  return t(`engineProfiles.backendType.${runtime}.shortLabel`, {
    defaultValue: t(`engineProfiles.backendType.${runtime}.label`, {
      defaultValue: runtime,
    }),
  });
}

const runtimeLabel = orgRuntimeLabel;

function modelSourceLabel(p: OrgEngineProfileOption, t: Translate): string {
  // OpenClaw 用网关自己的模型、Hermes 自带模型配置：既不走 CLI 登录也不绑供应商
  // （与引擎配置列表行同一套措辞）。
  if (p.runtime === "openclaw")
    return t("engineProfiles.openclaw.modelGatewayDefault");
  if (p.runtime === "hermes") return t("engineProfiles.row.bindingHermes");
  if (!p.providerName) return t("engineProfiles.row.bindingCliLogin");
  // 没固定模型 = 用供应商的默认模型：只写供应商名。
  if (!p.modelName) return p.providerName;
  return t("org.engine.providerModel", {
    provider: p.providerName,
    model: p.modelName,
  });
}
