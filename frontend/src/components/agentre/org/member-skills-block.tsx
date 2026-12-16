import * as React from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import {
  Button,
  OrgSkillGrants,
  buildOrgSkillChips,
  orgRuntimeLabel,
  useUiTranslation,
} from "@agentre-hub/agentre-ui";

import type { department_svc, skill_svc } from "../../../../wailsjs/go/models";
import type { AppError } from "@/lib/app-error";

import type { TriState } from "../capability/catalog";
import { CapabilityPicker } from "../capability/capability-picker";
import { FailureBody } from "../failure-body";
import { failureDescription } from "../failure-toast";

import {
  AGENTRE_SKILL_PACK_ID,
  LEGACY_AGRCTL_SKILL_PACK_ID,
  skillPackDisplayName,
  skillPacksToCatalog,
} from "./skill-catalog";

/**
 * 成员「技能」一块的桌面端宿主：芯片由共享包画，目录（按生效运行时从一台能跑它的在线设备
 * 读，本机优先）与管理弹层归这里。授权按「继承 / 强制开 / 强制关」三态，规则与既有授权相同；
 * 每次改动整份写回。
 */
export function MemberSkillsBlock({
  grants,
  invalid,
  catalog,
  loading,
  error,
  onLoad,
  onChange,
}: {
  grants: department_svc.AgentSkillDTO[];
  invalid: department_svc.AgentSkillDTO[];
  catalog: skill_svc.MemberSkillCatalogDTO | null;
  loading: boolean;
  error: AppError | null;
  onLoad: (refresh: boolean) => Promise<AppError | null>;
  onChange: (next: department_svc.AgentSkillDTO[]) => void;
}) {
  const { t } = useTranslation();
  const { t: tUi } = useUiTranslation();
  const [pickerOpen, setPickerOpen] = React.useState(false);

  const packs = React.useMemo(() => catalog?.packs ?? [], [catalog]);
  const chips = React.useMemo(
    () =>
      buildOrgSkillChips({
        grants,
        packs: packs.map((p) => ({
          id: p.id,
          name: skillPackDisplayName(p, t),
          count: p.skills?.length,
          globallyEnabled: p.globallyEnabled,
        })),
        missing: (catalog?.missingPacks ?? []).map((m) => ({
          packId: m.packId,
          deviceNames: (m.devices ?? []).map(
            (d) => d.name || t("org.agent.localMachine"),
          ),
        })),
      }),
    [grants, packs, catalog, t],
  );

  const stateOf = (id: string): TriState => {
    const g = grants.find((x) => x.id === id);
    if (g) return g.enabled ? "on" : "off";
    if (id === AGENTRE_SKILL_PACK_ID) {
      const legacy = grants.find((x) => x.id === LEGACY_AGRCTL_SKILL_PACK_ID);
      if (legacy && !legacy.enabled) return "off";
    }
    return "inherit";
  };
  const setState = (id: string, next: TriState) => {
    const rest = grants.filter(
      (g) =>
        g.id !== id &&
        !(id === AGENTRE_SKILL_PACK_ID && g.id === LEGACY_AGRCTL_SKILL_PACK_ID),
    );
    onChange(
      next === "inherit" ? rest : [...rest, { id, enabled: next === "on" }],
    );
  };

  // 弹层盖住了块内的错误行，弹层里触发的那次读取失败就地用 toast 说。
  const loadFromPicker = (refresh: boolean) => {
    void onLoad(refresh).then((failure) => {
      if (!failure) return;
      toast.error(t("org.agent.skills.loadFailed"), {
        description: failureDescription(failure),
        action: {
          label: t("common.retry"),
          onClick: () => loadFromPicker(refresh),
        },
      });
    });
  };

  const runtime = catalog?.runtime ?? "";
  const runtimeName = runtime ? orgRuntimeLabel(runtime, tUi) : "";
  const counts = {
    inherit: chips.filter((c) => c.tone === "inherit").length,
    on: chips.filter((c) => c.tone === "on").length,
    off: chips.filter((c) => c.tone === "off").length,
  };

  return (
    <>
      <OrgSkillGrants
        chips={chips}
        invalid={invalid.map((g) => ({
          id: g.id,
          label: g.id.split("@")[0] || g.id,
        }))}
        unsupportedRuntime={catalog && !catalog.supported ? runtime : undefined}
        onRemove={(id) => onChange(grants.filter((g) => g.id !== id))}
        onManage={() => setPickerOpen(true)}
        // 目录还没到时无从知道运行时，先不开管理弹层。
        manageDisabled={!catalog}
        onRemoveInvalid={() => onChange(grants)}
      >
        {error && (
          <div className="flex flex-col gap-1 text-2xs">
            <div className="flex items-center gap-2">
              <span className="text-destructive-text">
                {t("org.agent.skills.loadFailed")}
              </span>
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="ml-auto"
                onClick={() => void onLoad(false)}
              >
                {t("common.retry")}
              </Button>
            </div>
            <div className="text-muted-foreground">
              <FailureBody message={error.message} detail={error.detail} />
            </div>
          </div>
        )}
      </OrgSkillGrants>

      <CapabilityPicker
        open={pickerOpen}
        title={t("org.agent.skillPicker.title")}
        subtitle={
          catalog?.sourceDevice
            ? t("org.agent.skillPicker.subtitleForMember", {
                runtime: runtimeName,
                device: catalog.sourceDeviceName || t("org.agent.localMachine"),
              })
            : t("org.agent.skillPicker.subtitleNoDevice", {
                runtime: runtimeName,
              })
        }
        searchPlaceholder={t("org.agent.skillPicker.searchPlaceholder")}
        items={skillPacksToCatalog(packs, t).map((it) => ({
          ...it,
          state: it.state ? stateOf(it.id) : undefined,
        }))}
        loading={loading}
        triLabels={{
          inherit: t("capability.triState.inherit"),
          on: t("capability.triState.on"),
          off: t("capability.triState.off"),
        }}
        footerSummary={t("org.agent.skills.count", counts)}
        footerNote={t("org.agent.skillPicker.personalNote")}
        onToggle={() => {}}
        onSetState={setState}
        onConfirm={() => setPickerOpen(false)}
        onCancel={() => setPickerOpen(false)}
        onRescan={() => loadFromPicker(true)}
      />
    </>
  );
}
