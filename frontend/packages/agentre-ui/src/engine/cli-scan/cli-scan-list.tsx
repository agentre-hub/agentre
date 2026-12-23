import { useUiTranslation as useTranslation } from "../../i18n";
import { cn } from "../../lib/utils";
import { Checkbox } from "../../ui/checkbox";
import { BackendLogo } from "../ai-brand-logo";
import { newEngineProfileDefaults } from "../engine-profile-defaults";
import type { CLIScanRow, ScannableRuntime } from "./scan";

// 这一行会写进去的权限，原样列出字面值，不翻译。
function permissionSummary(type: ScannableRuntime): string {
  const d = newEngineProfileDefaults(type);
  return [
    d.defaultPermissionMode,
    d.sandbox,
    d.approval,
    ...d.env.map((e) => `${e.key}=${e.value}`),
  ]
    .filter((part) => part !== "")
    .join(" · ");
}

export function CLIScanList({
  rows,
  isSelected,
  onToggle,
  disabled,
  failures,
}: {
  rows: CLIScanRow[];
  isSelected: (type: ScannableRuntime) => boolean;
  onToggle: (type: ScannableRuntime) => void;
  disabled: boolean;
  /** 刚才没建成的运行时 → 原因。 */
  failures: Partial<Record<ScannableRuntime, string>>;
}) {
  const { t } = useTranslation();
  return (
    <div className="space-y-1">
      {rows.map((row) => {
        const addable = row.status === "new";
        const label = t(`engineProfiles.backendType.${row.type}.label`);
        const permission = addable ? permissionSummary(row.type) : "";
        return (
          <div
            key={row.type}
            className="flex flex-wrap items-center gap-2.5 rounded-md bg-field-fill px-2.5 py-2 sm:flex-nowrap"
          >
            <Checkbox
              checked={addable && isSelected(row.type)}
              disabled={!addable || disabled}
              onCheckedChange={() => onToggle(row.type)}
              aria-label={label}
            />
            <BackendLogo
              backendType={row.type}
              className={cn("size-4", row.status === "missing" && "opacity-40")}
            />
            <div className="flex min-w-0 flex-1 flex-col gap-0.5 text-2xs text-muted-foreground">
              <span
                className={cn(
                  "truncate text-xs font-medium",
                  row.status !== "missing" && "text-foreground",
                )}
              >
                {label}
              </span>
              {row.status === "missing" ? (
                <span>
                  {t("engineProfiles.scan.notOnPath", { binary: row.binary })}
                </span>
              ) : (
                <span className="flex min-w-0 flex-wrap items-center gap-x-1.5">
                  {row.devices.map((device, i) => (
                    <span
                      key={`${device.name}-${i}`}
                      className="flex min-w-0 items-center gap-x-1.5"
                    >
                      {i > 0 ? (
                        <span
                          className="text-decorative-foreground"
                          aria-hidden="true"
                        >
                          ·
                        </span>
                      ) : null}
                      {/* 真实设备名可以很长：手机上换行，不顶到右边的状态。 */}
                      <span
                        className={
                          device.isLocal ? "shrink-0" : "min-w-0 wrap-anywhere"
                        }
                      >
                        {device.isLocal
                          ? t("engineProfiles.scan.thisComputer")
                          : device.name}
                      </span>
                      {device.path ? (
                        <span
                          className="min-w-0 truncate font-mono"
                          title={device.path}
                        >
                          {device.path}
                        </span>
                      ) : null}
                    </span>
                  ))}
                </span>
              )}
              {failures[row.type] ? (
                <span className="text-destructive-text">
                  {t("engineProfiles.scan.rowFailed", {
                    reason: failures[row.type],
                  })}
                </span>
              ) : null}
            </div>
            {permission ? (
              <span className="shrink-0 font-mono text-2xs text-muted-foreground max-sm:order-last max-sm:basis-full">
                {permission}
              </span>
            ) : null}
            <span
              className={cn(
                "shrink-0 rounded-sm px-1.5 py-0.5 text-2xs",
                addable
                  ? "bg-primary-soft text-primary-text"
                  : "bg-muted text-muted-foreground",
              )}
              title={row.status === "existing" ? row.existingName : undefined}
            >
              {t(`engineProfiles.scan.status.${row.status}`)}
            </span>
          </div>
        );
      })}
    </div>
  );
}
