import * as React from "react";
import { Plus, X } from "lucide-react";

import { DeviceLabel, deviceLabels } from "../device/device-label";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";

/**
 * 成员的「在哪跑」约束（规格 2026-11-25「成员详情『执行』栏」3）：任意设备 / 带标签（设备须
 * 带全部所选标签）/ 指定设备（可多选）。候选标签与设备由宿主给；只有完整的约束才交给宿主
 * 保存 —— 带标签至少一个标签、指定设备至少一台，切过去还没选时只在本地停着并说明。
 */

export type OrgExecConstraintMode = "any" | "labels" | "devices";

export type OrgExecConstraint = {
  mode: OrgExecConstraintMode;
  labels: string[];
  /** 设备指纹。 */
  devices: string[];
};

export type OrgConstraintDevice = {
  fingerprint: string;
  /** 设备名；本机没有账号名时为空，写「本机」。 */
  name: string;
  kind?: string;
  isSelf?: boolean;
};

export type OrgExecConstraintFieldProps = {
  value: OrgExecConstraint;
  /** 设备上已有的标签（去重前后都行）。 */
  labelCandidates: readonly string[];
  /** 参与派发的设备，按设备顺序。 */
  devices: readonly OrgConstraintDevice[];
  onChange: (next: OrgExecConstraint) => void;
  disabled?: boolean;
};

function isComplete(c: OrgExecConstraint): boolean {
  if (c.mode === "labels") return c.labels.length > 0;
  if (c.mode === "devices") return c.devices.length > 0;
  return true;
}

function normalize(mode: OrgExecConstraintMode, draft: OrgExecConstraint) {
  return {
    mode,
    labels: mode === "labels" ? draft.labels : [],
    devices: mode === "devices" ? draft.devices : [],
  };
}

export function OrgExecConstraintField({
  value,
  labelCandidates,
  devices,
  onChange,
  disabled,
}: OrgExecConstraintFieldProps) {
  const { t } = useUiTranslation();
  const headingId = React.useId();
  // 本地草稿：切到带标签 / 指定设备还没选时，库里仍是上一份完整约束。宿主换来新值
  // （保存落地、别处改了）时以它为准。
  const [draft, setDraft] = React.useState<OrgExecConstraint>(value);
  const [syncedValue, setSyncedValue] = React.useState(value);
  if (!sameConstraint(syncedValue, value)) {
    setSyncedValue(value);
    setDraft(value);
  }
  const [labelMenuOpen, setLabelMenuOpen] = React.useState(false);

  const commit = (next: OrgExecConstraint) => {
    setDraft(next);
    if (isComplete(next) && !sameConstraint(next, value)) onChange(next);
  };

  const selfLabel = t("org.execConstraint.self");
  const labels = deviceLabels(devices, (device) => ({
    fingerprint: device.fingerprint,
    name: device.name || selfLabel,
    kind: device.kind,
  }));

  const remainingLabels = [...new Set(labelCandidates)].filter(
    (l) => l.trim() !== "" && !draft.labels.includes(l),
  );

  return (
    <section
      aria-labelledby={headingId}
      data-slot="org-exec-constraint"
      className="flex min-w-0 flex-col gap-2"
    >
      <h4
        id={headingId}
        className="font-mono text-2xs font-semibold uppercase tracking-wide text-muted-foreground"
      >
        {t("org.execConstraint.title")}
      </h4>
      <SegmentedControl
        value={draft.mode}
        onValueChange={(mode) =>
          commit(normalize(mode as OrgExecConstraintMode, draft))
        }
        aria-labelledby={headingId}
      >
        <SegmentedControlItem value="any" disabled={disabled}>
          {t("org.execConstraint.any")}
        </SegmentedControlItem>
        <SegmentedControlItem value="labels" disabled={disabled}>
          {t("org.execConstraint.labels")}
        </SegmentedControlItem>
        <SegmentedControlItem value="devices" disabled={disabled}>
          {t("org.execConstraint.devices")}
        </SegmentedControlItem>
      </SegmentedControl>

      {draft.mode === "labels" && (
        <div className="flex flex-col gap-1.5">
          <div className="flex flex-wrap items-center gap-1.5">
            {draft.labels.map((label) => (
              <span
                key={label}
                className="inline-flex max-w-full min-w-0 items-center gap-1 rounded-md bg-secondary px-2 py-0.5 font-mono text-2xs"
              >
                <span className="min-w-0 truncate">{label}</span>
                <button
                  type="button"
                  disabled={disabled}
                  aria-label={t("org.execConstraint.removeLabel", { label })}
                  onClick={() =>
                    commit({
                      ...draft,
                      labels: draft.labels.filter((l) => l !== label),
                    })
                  }
                  className="text-muted-foreground hover:text-foreground"
                >
                  <X className="size-3" aria-hidden="true" />
                </button>
              </span>
            ))}
            <Popover open={labelMenuOpen} onOpenChange={setLabelMenuOpen}>
              <PopoverTrigger asChild>
                <button
                  type="button"
                  disabled={disabled}
                  aria-label={t("org.execConstraint.addLabel")}
                  className="inline-flex items-center gap-1 rounded-md bg-primary-soft px-2 py-0.5 font-mono text-2xs font-semibold text-primary-text"
                >
                  <Plus className="size-3" aria-hidden="true" />
                  {t("org.execConstraint.addLabel")}
                </button>
              </PopoverTrigger>
              <PopoverContent align="start" className="w-48 p-1">
                {remainingLabels.length === 0 ? (
                  <p className="px-2 py-1.5 text-2xs text-muted-foreground">
                    {t("org.execConstraint.noLabelCandidates")}
                  </p>
                ) : (
                  <div role="menu">
                    {remainingLabels.map((label) => (
                      <button
                        type="button"
                        role="menuitem"
                        key={label}
                        onClick={() => {
                          setLabelMenuOpen(false);
                          commit({
                            ...draft,
                            labels: [...draft.labels, label],
                          });
                        }}
                        className="flex w-full rounded-sm px-2 py-1 text-left font-mono text-2xs hover:bg-accent focus-visible:focus-outline"
                      >
                        {label}
                      </button>
                    ))}
                  </div>
                )}
              </PopoverContent>
            </Popover>
          </div>
          <p className="text-2xs text-muted-foreground">
            {draft.labels.length === 0
              ? t("org.execConstraint.pickLabel")
              : t("org.execConstraint.labelsHint")}
          </p>
        </div>
      )}

      {draft.mode === "devices" && (
        <div className="flex flex-col gap-1.5">
          {devices.length === 0 ? (
            <p className="text-2xs text-muted-foreground">
              {t("org.execConstraint.noDevices")}
            </p>
          ) : (
            <div className="flex flex-wrap items-center gap-1.5">
              {devices.map((d) => {
                const picked = draft.devices.includes(d.fingerprint);
                return (
                  <button
                    type="button"
                    key={d.fingerprint}
                    disabled={disabled}
                    aria-pressed={picked}
                    onClick={() =>
                      commit({
                        ...draft,
                        devices: picked
                          ? draft.devices.filter((f) => f !== d.fingerprint)
                          : [...draft.devices, d.fingerprint],
                      })
                    }
                    className={cn(
                      "inline-flex max-w-full min-w-0 items-center rounded-md px-2 py-0.5 text-2xs transition-colors focus-visible:focus-outline",
                      picked
                        ? "bg-primary-soft font-medium text-primary-text"
                        : "bg-button-fill text-muted-foreground hover:bg-button-fill-hover",
                    )}
                  >
                    <DeviceLabel
                      parts={labels(d)}
                      suffixClassName="text-muted-foreground"
                    />
                  </button>
                );
              })}
            </div>
          )}
          {draft.devices.length === 0 && devices.length > 0 && (
            <p className="text-2xs text-muted-foreground">
              {t("org.execConstraint.pickDevice")}
            </p>
          )}
        </div>
      )}
    </section>
  );
}

function sameConstraint(a: OrgExecConstraint, b: OrgExecConstraint): boolean {
  return (
    a.mode === b.mode &&
    a.labels.join("\n") === b.labels.join("\n") &&
    a.devices.join("\n") === b.devices.join("\n")
  );
}
