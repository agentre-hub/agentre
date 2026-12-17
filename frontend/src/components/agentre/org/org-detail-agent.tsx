import * as React from "react";
import { useTranslation } from "react-i18next";

import {
  OrgToolList,
  Switch,
  Textarea,
  resolveOrgReportTo as resolveReportTo,
  type OrgPlacement,
} from "@agentre-hub/agentre-ui";

import { SetAgentUIEnabled } from "../../../../wailsjs/go/app/App";
import {
  agent_svc,
  department_svc,
  type engine_profile_svc,
} from "../../../../wailsjs/go/models";

import { useBackendCapabilities } from "../capability/use-capabilities";
import { safeAgentColor, type OrgAgent, type OrgDepartment } from "./types";
import { useAutoSave } from "./use-auto-save";
import { useMemoryDeleteCount } from "./use-memory-delete-count";
import { AutoSaveStatus } from "./auto-save-status";
import type { MemberEngineWrites } from "./member-engine";
import {
  DeleteAgentDialog,
  OrgDetailAgentHeader,
} from "./org-detail-agent-chrome";
import { OrgDetailAgentIdentity } from "./org-detail-agent-identity";
import { writeFailureOf, type WriteFailure } from "./write-failure-line";
import { OrgDetailAgentExecution } from "./org-detail-agent-execution";

type Props = {
  agent: OrgAgent;
  departments: OrgDepartment[];
  agents: OrgAgent[];
  engineProfiles: engine_profile_svc.EngineProfileItem[];
  engineWrites: MemberEngineWrites;
  isLeadOf: OrgDepartment | null;
  availableTools?: string[];
  onUpdate: (req: agent_svc.UpdateAgentRequest) => Promise<unknown>;
  // onMove 是「归属」下拉唯一的写口：与索引里拖拽落点发出的是同一个写操作，
  // 入参一个字段都不差（agent_svc.MoveAgentRequest）。
  onMove: (req: agent_svc.MoveAgentRequest) => Promise<unknown>;
  onDelete: (req: agent_svc.DeleteAgentRequest) => Promise<unknown>;
  onUploadAvatar: (req: agent_svc.UploadAvatarRequest) => Promise<unknown>;
  onDeleteAvatar: (req: agent_svc.DeleteAvatarRequest) => Promise<unknown>;
  onSetUIEnabled?: (req: { id: number; enabled: boolean }) => Promise<unknown>;
  onClose: () => void;
};

const SYSTEM_BADGE = "DEFAULT";

export function OrgDetailAgent(props: Props) {
  const { t } = useTranslation();
  const isCEO = props.agent.systemBadge === SYSTEM_BADGE;

  const { values, patch, flush, wrap, status, pendingInvalid, retry } =
    useAutoSave({
      initial: {
        name: props.agent.name,
        description: props.agent.description,
        avatarColor: safeAgentColor(props.agent.avatarColor),
        avatarIcon: props.agent.avatarIcon || "",
        prompt: (props.agent.prompt ?? []).join("\n"),
        tools: ((): department_svc.AgentToolDTO[] => {
          const cur = new Map(
            (props.agent.tools ?? []).map((tl) => [tl.key, tl.enabled]),
          );
          return (props.availableTools ?? []).map((key) => ({
            key,
            enabled: cur.get(key) ?? false,
          }));
        })(),
      },
      // 成员不再因「没有执行目标」而不能保存：只要它（或继承到的）引擎配置存在即可，
      // 那一条由后端判定。
      isValid: (v) => v.name.trim() !== "",
      save: (v) =>
        props.onUpdate(
          agent_svc.UpdateAgentRequest.createFrom({
            id: props.agent.id,
            name: v.name,
            description: v.description,
            avatarColor: v.avatarColor,
            avatarIcon: v.avatarIcon,
            prompt: v.prompt.split("\n").filter((s) => s.trim() !== ""),
            tools: v.tools,
          }),
        ),
    });

  const { name, description, avatarColor, avatarIcon, prompt, tools } = values;

  const [deletePromptOpen, setDeletePromptOpen] = React.useState(false);
  const deleteMemoryCount = useMemoryDeleteCount(
    React.useMemo(
      () => [{ kind: "agent", id: props.agent.id }],
      [props.agent.id],
    ),
    deletePromptOpen,
  );

  // 汇报对象走统一解析：显式上级 ▸ 部门 leader（沿父部门链递归） ▸ CEO 兜底。
  const reportToId = resolveReportTo(
    props.agent,
    props.agents,
    props.departments,
  );
  const reportTarget =
    reportToId !== 0
      ? (props.agents.find((a) => a.id === reportToId) ?? null)
      : null;

  // 工具清单按生效引擎配置的运行时判能力。
  const { caps } = useBackendCapabilities(
    props.agent.effectiveEngine?.runtimeType,
  );

  const [uiEnabledOverride, setUiEnabledOverride] = React.useState<
    boolean | null
  >(null);
  const [uiToggleBusy, setUiToggleBusy] = React.useState(false);

  // 成员行上最新值同步回落，切成员时重置覆盖。
  React.useEffect(() => {
    setUiEnabledOverride(null);
  }, [props.agent.id, props.agent.uiEnabled]);

  const effectiveUiEnabled = uiEnabledOverride ?? props.agent.uiEnabled ?? true;

  const handleToggleUIEnabled = async (next: boolean) => {
    if (uiToggleBusy) return;
    const prev = effectiveUiEnabled;
    setUiEnabledOverride(next);
    setUiToggleBusy(true);
    try {
      const res = await wrap(() =>
        props.onSetUIEnabled
          ? props.onSetUIEnabled({ id: props.agent.id, enabled: next })
          : SetAgentUIEnabled(
              agent_svc.SetUIEnabledRequest.createFrom({
                id: props.agent.id,
                enabled: next,
              }),
            ),
      );
      if (res === null) {
        setUiEnabledOverride(prev);
      }
    } finally {
      setUiToggleBusy(false);
    }
  };

  const handleUploadFile = async (file: File) => {
    const dataUrl = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result ?? ""));
      reader.onerror = () => reject(reader.error);
      reader.readAsDataURL(file);
    });
    await wrap(() => props.onUploadAvatar({ id: props.agent.id, dataUrl }));
  };

  const handleDeleteAvatar = async () => {
    await wrap(() => props.onDeleteAvatar({ id: props.agent.id }));
  };

  const [deleteFailure, setDeleteFailure] = React.useState<WriteFailure | null>(
    null,
  );
  const setDeleteDialogOpen = (open: boolean) => {
    setDeleteFailure(null);
    setDeletePromptOpen(open);
  };
  const handleConfirmDeleteAgent = async () => {
    setDeleteFailure(null);
    try {
      await props.onDelete({ id: props.agent.id });
    } catch (err) {
      // 没删掉：确认框留着、话说在它的页脚，用户可以再点一次或取消。
      setDeleteFailure(writeFailureOf(err, t("org.chart.errors.deleteFailed")));
      return;
    }
    setDeletePromptOpen(false);
  };

  const toggleToolGrant = (key: string) =>
    patch(
      {
        tools: tools.map((tl) =>
          tl.key === key ? { ...tl, enabled: !tl.enabled } : tl,
        ),
      },
      { immediate: true },
    );

  const promptCharCount = prompt.replace(/\s/g, "").length;

  // 归属：部门 / 上级 Agent 二选一，实体层的互斥由控件本身表达。
  const parentAgentId = props.agent.parentAgentId ?? 0;
  const placement: OrgPlacement =
    parentAgentId > 0
      ? { kind: "agent", id: parentAgentId }
      : { kind: "department", id: props.agent.departmentId ?? 0 };
  const handlePlacementPick = (next: OrgPlacement) => {
    void wrap(() =>
      props.onMove(
        agent_svc.MoveAgentRequest.createFrom({
          id: props.agent.id,
          newDepartmentId: next.kind === "department" ? next.id : 0,
          newParentAgentId: next.kind === "agent" ? next.id : 0,
          newSortOrder: 0,
        }),
      ),
    );
  };

  return (
    <div
      data-slot="org-detail-agent"
      className="flex h-full min-w-0 flex-col bg-card"
    >
      <OrgDetailAgentHeader
        identity={{
          name,
          description,
          onNameChange: (name) => patch({ name }),
          onNameBlur: flush,
          onDescriptionChange: (description) => patch({ description }),
          onDescriptionBlur: flush,
          mark: {
            iconKey: avatarIcon,
            color: avatarColor,
            avatarDataUrl: props.agent.avatarDataUrl,
            onPickIcon: (avatarIcon) =>
              patch({ avatarIcon }, { immediate: true }),
            onPickColor: (color) =>
              patch(
                { avatarColor: safeAgentColor(color) },
                { immediate: true },
              ),
            upload: {
              onUpload: handleUploadFile,
              onDelete: handleDeleteAvatar,
            },
          },
        }}
        isLeadOf={props.isLeadOf}
        isCEO={isCEO}
        onDelete={() => setDeletePromptOpen(true)}
        onClose={props.onClose}
      />

      {/* 三栏按**容器**宽度分档，不按视口：详情是主区里的一块，视口宽不等于它宽。
          每一栏都 min-w-0 —— 网格项默认 min-width:auto，一串不可断的提示词/路径
          会顶着栏宽不肯收缩，外层滚动容器再把溢出藏起来，谁都不报错。 */}
      <div className="@container min-h-0 min-w-0 flex-1 overflow-y-auto px-5 py-5">
        <div
          className="grid min-w-0 grid-cols-1 items-start gap-6 @xl:grid-cols-2 @3xl:grid-cols-3"
          data-slot="org-detail-columns"
        >
          <OrgDetailAgentIdentity
            agent={props.agent}
            agents={props.agents}
            departments={props.departments}
            placement={placement}
            reportTarget={reportTarget}
            onPlacementPick={handlePlacementPick}
          />

          <section
            aria-label={t("org.detail.columns.behavior")}
            data-slot="org-detail-col-behavior"
            className="flex min-w-0 flex-col gap-4"
          >
            <h3 className="font-mono text-2xs font-semibold uppercase tracking-wide text-muted-foreground">
              {t("org.detail.columns.behavior")}
            </h3>
            <div className="min-w-0 space-y-2" data-slot="agent-section-prompt">
              <div className="flex items-center justify-between gap-2">
                <label className="font-mono text-2xs text-muted-foreground">
                  {t("org.agent.systemPrompt")}
                </label>
                <span className="font-mono text-2xs text-muted-foreground">
                  {t("org.agent.charCount", { count: promptCharCount })}
                </span>
              </div>
              <Textarea
                value={prompt}
                onChange={(e) => patch({ prompt: e.target.value })}
                onBlur={flush}
                aria-label={t("org.agent.systemPrompt")}
                className="min-h-[160px] w-full font-mono text-xs"
              />
            </div>

            {caps?.has("mcp_tools") && (
              <OrgToolList
                toolKeys={props.availableTools ?? []}
                agentTools={tools}
                onToggleGrant={toggleToolGrant}
              />
            )}

            <div
              data-slot="agent-section-ui-cards"
              className="flex items-start justify-between gap-3 rounded-lg bg-field-fill px-3 py-2.5"
            >
              <div className="min-w-0 flex-1 space-y-0.5">
                <label
                  htmlFor={`agent-ui-enabled-${props.agent.id}`}
                  className="block cursor-pointer text-xs font-medium text-foreground"
                >
                  {t("org.agent.uiCards.label")}
                </label>
                <p className="text-2xs text-muted-foreground">
                  {t("org.agent.uiCards.description")}
                </p>
              </div>
              <Switch
                id={`agent-ui-enabled-${props.agent.id}`}
                aria-label={t("org.agent.uiCards.label")}
                checked={effectiveUiEnabled}
                disabled={uiToggleBusy}
                onCheckedChange={(checked) =>
                  void handleToggleUIEnabled(checked)
                }
              />
            </div>
          </section>

          <OrgDetailAgentExecution
            agent={props.agent}
            departments={props.departments}
            engineProfiles={props.engineProfiles}
            writes={props.engineWrites}
            wrap={wrap}
          />
        </div>
      </div>

      <AutoSaveStatus
        status={status}
        pendingInvalid={pendingInvalid}
        onRetry={retry}
      />

      <DeleteAgentDialog
        open={deletePromptOpen}
        agentName={props.agent.name}
        memoryCount={deleteMemoryCount}
        failure={deleteFailure}
        onOpenChange={(o) => !o && setDeleteDialogOpen(false)}
        onCancel={() => setDeleteDialogOpen(false)}
        onConfirm={() => void handleConfirmDeleteAgent()}
      />
    </div>
  );
}
