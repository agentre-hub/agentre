import * as React from "react";
import { useTranslation } from "react-i18next";

import {
  MemberPluginsBlock,
  OrgEngineField,
  OrgExecConstraintField,
  OrgMemberAvailability,
  OrgMemberModelStrip,
  type OrgExecConstraint,
  type OrgMemberModelOverride,
} from "@agentre-hub/agentre-ui";

import { openSettings } from "@/stores/settings-dialog-store";

import type {
  engine_profile_svc,
  department_svc,
} from "../../../../wailsjs/go/models";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";

import { createDesktopPluginsPort } from "../plugins-page/plugins-port-desktop";
import { openDeviceInSettings } from "../settings/device-focus";
import { openEngineProfileCreate } from "../settings/engine-profile-create";
import {
  effectiveOption,
  engineProfileOption,
  memberFollow,
  memberModelProfile,
  type MemberEngineWrites,
} from "./member-engine";
import { MemberSkillsBlock } from "./member-skills-block";
import type { OrgAgent, OrgDepartment } from "./types";
import { useMemberExecution } from "./use-member-execution";
import { useMemberModelCatalog } from "./use-member-model-catalog";

type Wrap = <R>(fn: () => Promise<R>) => Promise<R | null>;

const PLUGIN_SUPPORTED_RUNTIMES = new Set([
  "claudecode",
  "codex",
  "piagent",
  "acp",
]);

function fallbackPluginBackendSupported(
  runtimeType: string | undefined,
): boolean {
  const normalized = (runtimeType ?? "").trim().toLowerCase();
  if (!normalized) return true;
  return PLUGIN_SUPPORTED_RUNTIMES.has(normalized);
}

/**
 * 三栏里的「执行」栏（规格 2026-11-25「成员详情『执行』栏」）：自上而下 引擎（卡下沿接
 * 「模型」「力度」两行，规格 2026-12-10）/ 技能 / 在哪跑 / 现在能跑在。每一块改动立刻写
 * （经 wrap 走成员页的自动保存状态），写完的执行设置就地换上，派发判定与技能目录跟着重读。
 */
export function OrgDetailAgentExecution({
  agent,
  departments,
  engineProfiles,
  writes,
  wrap,
}: {
  agent: OrgAgent;
  departments: OrgDepartment[];
  engineProfiles: engine_profile_svc.EngineProfileItem[];
  writes: MemberEngineWrites;
  wrap: Wrap;
}) {
  const { t } = useTranslation();
  const refreshKey = [
    agent.updatetime,
    agent.departmentId,
    agent.effectiveEngine?.engineProfileId ?? 0,
  ].join(":");
  const exec = useMemberExecution(agent.id, refreshKey);
  const { view, applyView, reloadAvailability, reloadCatalog } = exec;

  const pluginsPort = React.useMemo(() => createDesktopPluginsPort(), []);
  const [pluginRefreshKey, setPluginRefreshKey] = React.useState(0);
  const prevExecRefreshKeyRef = React.useRef(refreshKey);
  React.useEffect(() => {
    if (prevExecRefreshKeyRef.current !== refreshKey) {
      prevExecRefreshKeyRef.current = refreshKey;
      setPluginRefreshKey((n) => n + 1);
    }
  }, [refreshKey]);

  React.useEffect(() => {
    const bump = () => setPluginRefreshKey((n) => n + 1);
    const offs: Array<() => void> = [];
    for (const eventName of [
      "plugins:changed",
      "config:changed",
      "sync:applied",
    ]) {
      try {
        const off = EventsOn(eventName, bump);
        if (typeof off === "function") offs.push(off);
      } catch {
        // 无 Wails runtime（例如脱离外壳的单测环境）时跳过事件订阅。
      }
    }
    return () => {
      for (const off of offs) off();
    };
  }, []);

  const options = React.useMemo(
    () => engineProfiles.map(engineProfileOption),
    [engineProfiles],
  );
  // 执行设置没读到之前，引擎卡按 LoadOrg 带的引用与生效配置画。
  const value = view?.engineProfileId ?? agent.engineProfileId ?? 0;
  const inherited = view
    ? effectiveOption(view.inherited, options)
    : value === 0
      ? effectiveOption(agent.effectiveEngine, options)
      : null;
  const grants = view?.skillGrants ?? [];
  const invalid = view?.invalidSkillGrants ?? [];
  const constraint: OrgExecConstraint = {
    mode: (view?.constraint?.mode as OrgExecConstraint["mode"]) || "any",
    labels: view?.constraint?.labels ?? [],
    devices: view?.constraint?.devices ?? [],
  };

  // 卡下沿两行画的是成员生效的那份配置；执行设置没读到之前不知道覆盖，整块先不画。
  const effectiveProfile = view?.effective
    ? (engineProfiles.find((p) => p.id === view.effective?.engineProfileId) ??
      null)
    : null;
  const modelOverride = view?.modelOverride ?? null;
  const models = useMemberModelCatalog(
    effectiveProfile,
    modelOverride?.source === "provider" ? modelOverride.providerKey : "",
  );

  const labelCandidates = React.useMemo(() => {
    const seen = new Set<string>();
    for (const d of exec.devices) for (const l of d.labels ?? []) seen.add(l);
    return [...seen];
  }, [exec.devices]);

  const setEngine = (engineProfileId: number) =>
    void wrap(() =>
      writes.setMemberEngine({ agentId: agent.id, engineProfileId }),
    ).then((v) => {
      applyView(v);
      void reloadAvailability();
      void reloadCatalog(false);
    });

  const setModelOverride = (model: OrgMemberModelOverride | null) =>
    void wrap(() =>
      writes.setMemberModelOverride({ agentId: agent.id, model }),
    ).then(applyView);

  const setEffortOverride = (reasoningEffort: string) =>
    void wrap(() =>
      writes.setMemberReasoningEffortOverride({
        agentId: agent.id,
        reasoningEffort,
      }),
    ).then(applyView);

  const setConstraint = (next: OrgExecConstraint) =>
    void wrap(() =>
      writes.setMemberExecConstraint({ agentId: agent.id, constraint: next }),
    ).then((v) => {
      applyView(v);
      void reloadAvailability();
    });

  const setSkills = (skills: department_svc.AgentSkillDTO[]) =>
    void wrap(() =>
      writes.setMemberSkillGrants({ agentId: agent.id, skills }),
    ).then((v) => {
      applyView(v);
      void reloadCatalog(false);
    });

  return (
    <section
      aria-label={t("org.detail.columns.execution")}
      data-slot="org-detail-col-execution"
      className="flex min-w-0 flex-col gap-5"
    >
      <h3 className="font-mono text-2xs font-semibold uppercase tracking-wide text-muted-foreground">
        {t("org.detail.columns.execution")}
      </h3>
      {/* 布局 B：两行贴着引擎卡的下沿（1px 缝），读作卡的一部分。 */}
      <div className="flex min-w-0 flex-col gap-px">
        <OrgEngineField
          scope="member"
          value={value}
          profiles={options}
          inherited={inherited}
          follow={memberFollow(
            agent.departmentId ?? 0,
            departments,
            agent.departmentName,
          )}
          onChange={setEngine}
          onCreateProfile={openEngineProfileCreate}
        />
        <OrgMemberModelStrip
          profile={effectiveProfile && memberModelProfile(effectiveProfile)}
          modelOverrideSupported={view?.modelOverrideSupported ?? false}
          reasoningEffortOverrideSupported={
            view?.reasoningEffortOverrideSupported ?? false
          }
          modelOverride={modelOverride}
          modelOverrideApplicable={view?.modelOverrideApplicable ?? false}
          modelOverrideUnavailable={view?.modelOverrideUnavailable ?? false}
          reasoningEffortOverride={view?.reasoningEffortOverride ?? ""}
          catalog={models.catalog}
          catalogLoading={models.catalogLoading}
          catalogError={models.catalogError}
          cliCatalog={models.cliCatalog}
          cliCatalogLoading={models.cliCatalogLoading}
          onRefreshCliModels={models.refreshCliModels}
          onModelChange={setModelOverride}
          onReasoningEffortChange={setEffortOverride}
        />
      </div>
      <MemberSkillsBlock
        grants={grants}
        invalid={invalid}
        catalog={exec.catalog}
        loading={exec.catalogLoading}
        error={exec.catalogError}
        onLoad={reloadCatalog}
        onChange={setSkills}
      />
      <MemberPluginsBlock
        port={pluginsPort}
        agentSyncId={agent.syncId ?? ""}
        backendSupported={fallbackPluginBackendSupported(
          agent.effectiveEngine?.runtimeType,
        )}
        refreshKey={pluginRefreshKey}
      />
      <OrgExecConstraintField
        value={constraint}
        labelCandidates={labelCandidates}
        devices={exec.devices.map((d) => ({
          fingerprint: d.fingerprint,
          name: d.name,
          kind: d.kind,
          isSelf: d.isSelf,
        }))}
        onChange={setConstraint}
      />
      <OrgMemberAvailability
        state={exec.availability}
        providerName={exec.providerName}
        onOpenDevice={openDeviceInSettings}
        onReorder={() => openSettings("remote-devices")}
        onRetry={() => void reloadAvailability()}
      />
    </section>
  );
}
