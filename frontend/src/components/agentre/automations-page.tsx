// 桌面端「自动化」页：消费共享包 AutomationPage / AutomationEditor，把 Wails 绑定、
// 项目 / Agent / 引擎配置 / 设备 / 模型胶囊与会话打开接进来。

import * as React from "react";

import {
  AutomationEditor,
  AutomationPage,
  followsMemberEngine,
  type BoardAgentOption,
  type ExecPillContext,
  type PermissionMode,
  type ScopeProjectNode,
} from "@agentre-hub/agentre-ui";

import { useChatAgents, type AgentSlim } from "@/hooks/use-chat-agents";
import { useProjectList } from "@/hooks/use-project-list";

import { decodeModelTarget, encodeModelTarget } from "./automations-page-model";
import { BoardDevicePill } from "./board/device-pill";
import { BoardEnginePill } from "./board/engine-pill";
import { BoardModelPill } from "./board/model-pill";
import { useEngineProfiles } from "./chat-panel/use-engine-profiles";
import { useAutomationsPage } from "./use-automations-page";

export function AutomationsPage() {
  const { agents } = useChatAgents();
  const { projects } = useProjectList();
  const { profiles, loaded: profilesLoaded } = useEngineProfiles(true);
  const page = useAutomationsPage(agents);

  const agentByID = React.useMemo(
    () => new Map(agents.map((agent) => [agent.id, agent])),
    [agents],
  );

  const agentOptions = React.useMemo<BoardAgentOption[]>(
    () =>
      agents.map((agent) => ({
        id: agent.id,
        name: agent.name,
        color: agent.avatarColor,
        avatarIcon: agent.avatarIcon,
        avatarDataUrl: agent.avatarDataUrl,
      })),
    [agents],
  );

  const scopeProjects = React.useMemo<ScopeProjectNode[]>(
    () =>
      projects.map((project) => ({
        id: project.id,
        name: project.name,
        depth: project.depth ?? 0,
        color: project.color,
        icon: project.icon,
        unfinished: 0,
      })),
    [projects],
  );

  const draft = page.draft;
  const setDraft = page.setDraft;
  const draftEngineProfileId = draft?.engineProfileId ?? null;
  const draftAgentId = draft?.agentId ?? null;

  const selectedEngine = React.useMemo(
    () =>
      draftEngineProfileId
        ? profiles.find((profile) => profile.id === draftEngineProfileId)
        : undefined,
    [draftEngineProfileId, profiles],
  );

  // 解析「跟随引擎配置」时实际生效的默认权限模式：优先选定的引擎配置，否则成员绑定，再退账号默认。
  const defaultPermissionMode = React.useMemo<
    PermissionMode | undefined
  >(() => {
    if (selectedEngine?.defaultPermissionMode) {
      return selectedEngine.defaultPermissionMode;
    }
    const agent = draftAgentId
      ? (agentByID.get(draftAgentId) as
          | (AgentSlim & { engineProfileId?: number })
          | undefined)
      : undefined;
    const memberEngine = agent?.engineProfileId
      ? profiles.find((profile) => profile.id === agent.engineProfileId)
      : undefined;
    if (memberEngine?.defaultPermissionMode) {
      return memberEngine.defaultPermissionMode;
    }
    const accountDefault = profiles.find((profile) => profile.isAccountDefault);
    return accountDefault?.defaultPermissionMode || undefined;
  }, [agentByID, draftAgentId, profiles, selectedEngine]);

  const enginePort = React.useCallback(
    (ctx: ExecPillContext) => {
      if (!draft) return null;
      return (
        <BoardEnginePill
          className={ctx.className}
          profiles={profiles}
          loaded={profilesLoaded}
          value={draft.engineProfileId}
          onChange={(engineProfileId) =>
            setDraft({ ...draft, engineProfileId })
          }
          disabled={ctx.disabled}
        />
      );
    },
    [draft, profiles, profilesLoaded, setDraft],
  );

  const devicePort = React.useCallback(
    (ctx: ExecPillContext) => {
      if (!draft) return null;
      return (
        <BoardDevicePill
          className={ctx.className}
          agentId={ctx.agentId}
          projectId={ctx.projectId}
          engineProfileId={draft.engineProfileId}
          value={draft.deviceFingerprint}
          onChange={(deviceFingerprint) =>
            setDraft({ ...draft, deviceFingerprint })
          }
          disabled={ctx.disabled}
        />
      );
    },
    [draft, setDraft],
  );

  const modelTargetPort = React.useCallback(
    (ctx: ExecPillContext) => {
      if (!draft) return null;
      const agent = agentByID.get(ctx.agentId) as
        | (AgentSlim & { llmModelKey?: string; engineProfileId?: number })
        | undefined;
      const usesMemberEngine = followsMemberEngine(
        selectedEngine?.id,
        agent?.engineProfileId,
      );
      const { providerKey, modelKey } = decodeModelTarget(draft.modelTarget);
      return (
        <BoardModelPill
          className={ctx.className}
          backendType={selectedEngine?.type ?? agent?.backendType ?? ""}
          boundProviderKey={
            selectedEngine
              ? selectedEngine.llmProviderKey
              : agent?.llmProviderKey
          }
          boundModelKey={
            usesMemberEngine ? agent?.llmModelKey : selectedEngine?.llmModelKey
          }
          providerKey={providerKey}
          modelKey={modelKey}
          onChange={(target) =>
            setDraft({
              ...draft,
              modelTarget: encodeModelTarget(
                target.providerKey,
                target.modelKey,
              ),
            })
          }
          disabled={ctx.disabled}
        />
      );
    },
    [agentByID, draft, selectedEngine, setDraft],
  );

  return (
    <AutomationPage
      loadState={page.loadState}
      loadError={page.loadError}
      onRetryLoad={page.retryLoad}
      automations={page.automations}
      selectedId={page.selectedId}
      activeAutomation={page.activeAutomation}
      query={page.query}
      onQueryChange={page.setQuery}
      onCreate={page.onCreate}
      onSelect={page.onSelect}
      onRunNow={page.onRunNow}
      onSave={page.onSave}
      onToggle={page.onToggle}
      onDelete={page.onDelete}
      onOpenSession={page.onOpenSession}
      tab={page.tab}
      onTabChange={page.setTab}
      runs={page.runsState}
      dirty={page.dirty}
      saving={page.saving}
      running={page.running}
      busy={page.busy}
      discardConfirm={page.discardConfirm}
      renderSettings={() =>
        draft ? (
          <AutomationEditor
            draft={draft}
            onChange={setDraft}
            onSave={page.onSave}
            saving={page.saving}
            busy={page.busy || page.running}
            errors={page.fieldErrors}
            execDevices={page.execDevices}
            cronValid={page.cronValid}
            interpreters={page.interpreters}
            projects={scopeProjects}
            agentOptions={agentOptions}
            enginePort={enginePort}
            devicePort={devicePort}
            modelTargetPort={modelTargetPort}
            defaultPermissionMode={defaultPermissionMode}
            webhook={page.webhookPort}
            dryRun={page.dryRunPort}
            secretsEditable={page.isCurrentExecDevice}
            nextRunAt={page.selectedItem?.nextRunAt ?? 0}
            lastCheckedAt={page.selectedItem?.lastCheckedAt ?? 0}
          />
        ) : null
      }
    />
  );
}
