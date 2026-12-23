import { useUiTranslation } from "../i18n";
import { deviceLabels, deviceLabelText } from "../device/device-label";
import type { UsageProvider, UsageRankIdentity } from "./types";

/**
 * 排行里一行显示的名字：具名的就是它的名字，折在一起的几类各有叫法。同名的设备与设备页同一条
 * 规则加后缀，因此要给出整个排行 `rows`。
 */
export function useRankNameOf(
  dimension: "agents" | "projects" | "models" | "devices",
  rows?: readonly UsageRankIdentity[] | null,
): (row: UsageRankIdentity) => string {
  const { t } = useUiTranslation();
  if (dimension === "devices") {
    const labelOf = deviceLabels(rows ?? [], (row) => ({
      name: row.name,
      kind: row.device?.kind,
      fingerprint: row.key,
    }));
    return (row) => deviceLabelText(labelOf(row), t);
  }
  return (row) => {
    if (row.kind === "deleted") {
      return dimension === "agents"
        ? t("usage.rank.deletedAgent")
        : t("usage.rank.deletedProject");
    }
    if (row.kind === "none") {
      return dimension === "models"
        ? t("usage.rank.unknownModel")
        : t("usage.rank.noProject");
    }
    return row.name;
  };
}

export function useProviderNameOf(): (provider: UsageProvider) => string {
  const { t } = useUiTranslation();
  return ({ kind, name }) => {
    if (kind === "none") return t("usage.provider.none");
    if (kind === "deleted") return t("usage.provider.deleted");
    return name;
  };
}
