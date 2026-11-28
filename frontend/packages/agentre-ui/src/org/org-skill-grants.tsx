import * as React from "react";
import { AlertTriangle, Boxes, Plus, X } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";

import { orgRuntimeLabel } from "./org-engine-field";

/**
 * 成员详情「技能」（规格 2026-11-25「成员详情『执行』栏」2）：技能授权芯片（继承 / 强制开 /
 * 强制关，规则与既有授权相同）加「管理技能」。授权的包在某台参与派发的设备上没装时芯片带
 * 警示色并写「<设备名> 未装」；运行时不支持技能包时只显示一行原因；对另一种运行时做的授权
 * 列为失效、可一键移除。目录怎么取、管理弹层长什么样都归宿主，这里只画芯片与发回调。
 */

export type OrgSkillTone = "inherit" | "on" | "off";

export type OrgSkillChip = {
  id: string;
  label: string;
  /** 包里的技能数；不知道就不写。 */
  count?: number;
  tone: OrgSkillTone;
  /** 授权开着、但在这些设备上没装的设备名。 */
  missingOn: string[];
};

export type OrgSkillPackInput = {
  id: string;
  name?: string;
  count?: number;
  /** 全局已开 —— 成员没覆盖时按「继承」画出来。 */
  globallyEnabled?: boolean;
};

const packLabel = (id: string, name?: string) => name || id.split("@")[0] || id;

/**
 * 芯片顺序：继承（全局开着、成员没覆盖）› 强制开 › 强制关，与既有技能块一致。
 */
export function buildOrgSkillChips({
  grants,
  packs,
  missing,
}: {
  grants: readonly { id: string; enabled: boolean }[];
  packs: readonly OrgSkillPackInput[];
  missing: readonly { packId: string; deviceNames: string[] }[];
}): OrgSkillChip[] {
  const packById = new Map(packs.map((p) => [p.id, p]));
  const missingById = new Map(missing.map((m) => [m.packId, m.deviceNames]));
  const overridden = new Set(grants.map((g) => g.id));
  const chip = (id: string, tone: OrgSkillTone): OrgSkillChip => {
    const pack = packById.get(id);
    return {
      id,
      label: packLabel(id, pack?.name),
      count: pack?.count,
      tone,
      missingOn: missingById.get(id) ?? [],
    };
  };
  return [
    ...packs
      .filter((p) => p.globallyEnabled && !overridden.has(p.id))
      .map((p) => chip(p.id, "inherit")),
    ...grants.filter((g) => g.enabled).map((g) => chip(g.id, "on")),
    ...grants.filter((g) => !g.enabled).map((g) => chip(g.id, "off")),
  ];
}

export type OrgSkillGrantsProps = {
  chips: readonly OrgSkillChip[];
  /** 对另一种运行时做的授权。 */
  invalid: readonly { id: string; label: string }[];
  /** 生效运行时不支持技能包时给它的类型；给了就只写一行原因。 */
  unsupportedRuntime?: string;
  /** 去掉一条覆盖（回到继承）。 */
  onRemove: (id: string) => void;
  /** 宿主打开自己的技能管理弹层；不给就没有「管理技能」。 */
  onManage?: () => void;
  manageDisabled?: boolean;
  onRemoveInvalid?: () => void;
  /** 宿主的状态行（读取失败、离线说明等）。 */
  children?: React.ReactNode;
};

export function OrgSkillGrants({
  chips,
  invalid,
  unsupportedRuntime,
  onRemove,
  onManage,
  manageDisabled,
  onRemoveInvalid,
  children,
}: OrgSkillGrantsProps) {
  const { t } = useUiTranslation();
  const headingId = React.useId();
  const heading = (
    <h4
      id={headingId}
      className="font-mono text-2xs font-semibold uppercase tracking-wide text-muted-foreground"
    >
      {t("org.agent.skills.title")}
    </h4>
  );
  if (unsupportedRuntime) {
    return (
      <section
        aria-labelledby={headingId}
        data-slot="org-skill-grants"
        className="flex min-w-0 flex-col gap-2"
      >
        {heading}
        <p className="text-2xs text-muted-foreground">
          {t("org.skills.unsupported", {
            runtime: orgRuntimeLabel(unsupportedRuntime, t),
          })}
        </p>
      </section>
    );
  }
  return (
    <section
      aria-labelledby={headingId}
      data-slot="org-skill-grants"
      className="flex min-w-0 flex-col gap-2"
    >
      {heading}
      <div className="flex flex-wrap items-center gap-1.5">
        {chips.length === 0 && (
          <span className="text-2xs text-muted-foreground">
            {t("org.skills.empty")}
          </span>
        )}
        {chips.map((chip) => {
          const missing = chip.missingOn.length > 0;
          return (
            <span
              key={chip.id}
              data-skill-chip
              data-tone={chip.tone}
              data-missing={missing ? "true" : undefined}
              className={cn(
                "inline-flex max-w-full min-w-0 items-center gap-1.5 rounded-md px-2 py-1",
                missing
                  ? "bg-status-waiting-bg text-status-waiting-text"
                  : chip.tone === "inherit"
                    ? "bg-button-fill text-muted-foreground"
                    : chip.tone === "off"
                      ? "bg-destructive-soft text-destructive-text"
                      : "bg-sheet",
              )}
            >
              {missing ? (
                <AlertTriangle className="size-3" aria-hidden="true" />
              ) : (
                <Boxes
                  className={cn(
                    "size-3",
                    chip.tone === "off"
                      ? "text-destructive"
                      : "text-primary-text",
                  )}
                  aria-hidden="true"
                />
              )}
              {/* 包 id 是一串不可断的路径：窄栏下必须能收缩。 */}
              <span
                className={cn(
                  "min-w-0 truncate font-mono text-2xs font-medium",
                  chip.tone === "off" && "line-through",
                )}
                title={chip.label}
              >
                {chip.label}
              </span>
              {typeof chip.count === "number" && (
                <span className="rounded bg-secondary px-1 font-mono text-2xs text-muted-foreground">
                  {chip.count}
                </span>
              )}
              {missing && (
                <span className="min-w-0 truncate text-2xs">
                  {t("org.skills.missingOn", {
                    devices: chip.missingOn.join(", "),
                  })}
                </span>
              )}
              {chip.tone !== "inherit" && (
                <button
                  type="button"
                  aria-label={t("org.skills.remove", { name: chip.label })}
                  onClick={() => onRemove(chip.id)}
                  className="text-muted-foreground hover:text-foreground"
                >
                  <X className="size-3" aria-hidden="true" />
                </button>
              )}
            </span>
          );
        })}
        {onManage && (
          <button
            type="button"
            disabled={manageDisabled}
            onClick={onManage}
            className={cn(
              "inline-flex items-center gap-1 rounded-md px-2 py-1 font-mono text-2xs font-semibold",
              manageDisabled
                ? "cursor-not-allowed bg-button-fill text-muted-foreground"
                : "bg-primary-soft text-primary-text",
            )}
          >
            <Plus className="size-3" aria-hidden="true" />
            {t("org.skills.manage")}
          </button>
        )}
      </div>
      {invalid.length > 0 && (
        <div
          role="group"
          aria-label={t("org.skills.invalidTitle")}
          className="flex flex-col gap-1 rounded-md bg-status-waiting-bg px-2 py-1.5"
        >
          <span className="text-2xs text-status-waiting-text">
            {t("org.skills.invalidTitle")}
          </span>
          <div className="flex flex-wrap items-center gap-1.5">
            {invalid.map((g) => (
              <span
                key={g.id}
                className="rounded-sm bg-button-fill px-1.5 font-mono text-2xs text-muted-foreground line-through"
              >
                {g.label}
              </span>
            ))}
            {onRemoveInvalid && (
              <button
                type="button"
                onClick={onRemoveInvalid}
                className="ml-auto text-2xs font-medium text-status-waiting-text underline-offset-2 hover:underline"
              >
                {t("org.skills.removeInvalid")}
              </button>
            )}
          </div>
        </div>
      )}
      {children}
    </section>
  );
}
