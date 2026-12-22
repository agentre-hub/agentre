import { CheckCircle2, X } from "lucide-react";

import { useUiTranslation as useTranslation } from "../../i18n";
import { Button } from "../../ui/button";
import type { AutoAddResult } from "./auto-add";
import { deviceNames } from "./device-names";

/** 自动添加之后清单顶部的一条事实。 */
export function AutoAddedNotice({
  result,
  onOpenScan,
  onDismiss,
}: {
  result: AutoAddResult;
  onOpenScan?: () => void;
  onDismiss: () => void;
}) {
  const { t } = useTranslation();
  const names = result.added.join(t("engineProfiles.scan.nameSeparator"));
  const scanned = result.devices.filter((d) => d.status === "scanned");
  return (
    <div
      role="status"
      className="flex items-center gap-2 bg-primary-soft px-4 py-2 text-xs text-primary-text"
    >
      <CheckCircle2 className="size-3.5 shrink-0" aria-hidden="true" />
      <span className="min-w-0 flex-1">
        {scanned.every((d) => d.isLocal)
          ? t("engineProfiles.scan.autoAddedLocal", { names })
          : t("engineProfiles.scan.autoAdded", {
              names,
              devices: deviceNames(scanned, t),
            })}
      </span>
      {onOpenScan ? (
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="h-6 px-2 text-2xs text-primary-text"
          onClick={onOpenScan}
        >
          {t("engineProfiles.scan.details")}
        </Button>
      ) : null}
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        aria-label={t("engineProfiles.flash.close")}
        onClick={onDismiss}
      >
        <X aria-hidden="true" />
      </Button>
    </div>
  );
}
