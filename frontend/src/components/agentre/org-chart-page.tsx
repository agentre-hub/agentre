// 组织架构页:部门/agent 树 + 右侧详情 + 两个新建对话框。
//
// 两个对话框本体在 org-chart/new-*-dialog.tsx,详情渲染在 org-chart/detail.tsx。

import * as React from "react";
import { FolderPlus, Plus } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useLocation } from "react-router-dom";

import { Button, buildDepartmentTree } from "@agentre-hub/agentre-ui";
import { useChatAgents } from "@/hooks/use-chat-agents";
import { readOrgLinkState } from "@/lib/agent-setup-link";
import { useNewAgentIntentStore } from "@/stores/new-agent-intent-store";

import { agent_svc, department_svc } from "../../../wailsjs/go/models";
import { type OrgAgent, type OrgDepartment } from "./org/types";
import { OrgIndex } from "./org/org-index";
import { useOrgData } from "./org/use-org-data";
import { useOrgIndexView } from "./org/use-org-index-view";
import { toastFailure } from "./failure-toast";

import { renderDetail } from "./org-chart/detail";
import { NewAgentDialog } from "./org-chart/new-agent-dialog";
import { NewDepartmentDialog } from "./org-chart/new-department-dialog";

export function OrgChartPage() {
  const { t } = useTranslation();
  const {
    loading,
    error,
    departments,
    agents,
    engineProfiles,
    availableTools,
    moveAgent,
    moveDepartment,
    reorderAgents,
    updateDepartment,
    deleteDepartment,
    updateAgent,
    deleteAgent,
    uploadAgentAvatar,
    deleteAgentAvatar,
    setAgentUIEnabled,
    setMemberEngine,
    setMemberExecConstraint,
    setMemberSkillGrants,
    setMemberModelOverride,
    setMemberReasoningEffortOverride,
    setDepartmentEngine,
    createDepartment,
    createAgent,
    retryLoad,
  } = useOrgData();
  const view = useOrgIndexView();
  // setSelected 单独解出来再进依赖：写成 `view.setSelected` 时 exhaustive-deps 看到的
  // 是成员访问，只能要求整个 `view` 进依赖（而 view.selected 每次选中都变，那会让这个
  // effect 在每次选中后重跑一遍，把 location.state 里的旧选择又写回去）。
  const { setSelected, setNeedsSetup } = view;
  const location = useLocation();

  // 「缺配置」深链的落点意图（@/lib/agent-setup-link）：选中某个 Agent，或预选「待配置」。
  React.useEffect(() => {
    const { selection, needsSetup } = readOrgLinkState(location.state);
    if (selection) setSelected(selection);
    if (needsSetup) setNeedsSetup(true);
  }, [location.state, setSelected, setNeedsSetup]);

  // 「待配置」= 现在不能对话的 Agent；与对话侧同一份 ListChatAgents，不另开 RPC。
  // 原因只有一种（没有生效的引擎配置），用「暂不能对话」弹窗的短文案。
  const { agents: chatAgents } = useChatAgents();
  const needsSetupReasons = React.useMemo(
    () =>
      new Map(
        chatAgents
          .filter((a) => !a.chattable)
          .map((a) => [
            a.id,
            t("chatPage.notChattable.reasons.noBackend.short"),
          ]),
      ),
    [chatAgents, t],
  );

  const [newDeptOpen, setNewDeptOpen] = React.useState(false);
  const [newAgentOpen, setNewAgentOpen] = React.useState(false);
  const [newAgentFromIntent, setNewAgentFromIntent] = React.useState(false);
  // 当从 DeptEditDrawer 的 “+ 添加 Agent 或子部门” 触发时，预选目标部门。
  const [newAgentParentDeptId, setNewAgentParentDeptId] =
    React.useState<number>(0);
  const [newSubDeptParentId, setNewSubDeptParentId] = React.useState<number>(0);
  React.useEffect(() => {
    const openFromIntent = () => {
      if (!useNewAgentIntentStore.getState().consume()) return;
      setNewAgentParentDeptId(0);
      setNewAgentFromIntent(true);
      setNewAgentOpen(true);
    };
    openFromIntent();
    // 只认「又来了一条 request」：consume 清 pending 时不叫醒这个 effect。
    return useNewAgentIntentStore.subscribe(
      (state) => state.revision,
      openFromIntent,
    );
  }, []);

  const agentById = React.useMemo(
    () =>
      Object.fromEntries(agents.map((a) => [a.id, a])) as Record<
        number,
        OrgAgent
      >,
    [agents],
  );
  const departmentById = React.useMemo(
    () =>
      Object.fromEntries(departments.map((d) => [d.id, d])) as Record<
        number,
        OrgDepartment
      >,
    [departments],
  );

  const summaryText = React.useMemo(() => {
    // 父链成环时没有 parentId == 0 的部门，顶层数也得按修好的树算，否则整页写着
    // 「0 部门 · 6 子部门」。
    const top = buildDepartmentTree(departments).roots.length;
    return t("org.chart.summary", {
      agents: agents.length,
      departments: top,
      subDepartments: departments.length - top,
    });
  }, [departments, agents, t]);

  if (loading) {
    return (
      <div
        className="flex min-h-0 min-w-0 flex-1 items-center justify-center text-muted-foreground"
        data-slot="org-chart-loading"
      >
        {t("org.chart.loading")}
      </div>
    );
  }

  if (error) {
    return (
      <div
        className="flex min-h-0 min-w-0 flex-1 flex-col items-center justify-center gap-3"
        data-slot="org-chart-error"
      >
        <span className="text-sm text-destructive-text" title={error}>
          {t("org.chart.loadFailed")}
        </span>
        <Button variant="outline" size="sm" onClick={retryLoad}>
          {t("common.retry")}
        </Button>
      </div>
    );
  }

  const detailContent = renderDetail({
    selected: view.selected,
    agentById,
    departmentById,
    departments,
    agents,
    engineProfiles,
    availableTools,
    onSelect: view.setSelected,
    onClose: () => view.setSelected(null),
    updateDepartment,
    moveDepartment,
    deleteDepartment,
    updateAgent,
    moveAgent,
    deleteAgent,
    uploadAgentAvatar,
    deleteAgentAvatar,
    setAgentUIEnabled,
    engineWrites: {
      setMemberEngine,
      setMemberExecConstraint,
      setMemberSkillGrants,
      setMemberModelOverride,
      setMemberReasoningEffortOverride,
    },
    setDepartmentEngine,
    t,
    onAddAgent: (deptId) => {
      setNewAgentFromIntent(false);
      setNewAgentParentDeptId(deptId);
      setNewAgentOpen(true);
    },
    onAddSubDepartment: (deptId) => {
      setNewSubDeptParentId(deptId);
      setNewDeptOpen(true);
    },
  });

  return (
    <main
      className="flex min-h-0 min-w-0 flex-1 flex-col"
      data-slot="org-chart-page"
    >
      <header
        className="flex h-[60px] shrink-0 items-center gap-3 px-5"
        data-slot="org-header"
      >
        <div className="flex flex-col">
          <span className="text-base font-semibold">
            {t("org.chart.title")}
          </span>
          <span className="font-mono text-2xs text-muted-foreground">
            {summaryText}
          </span>
        </div>
        <div className="flex-1" />
        <Button
          variant="outline"
          size="sm"
          onClick={() => {
            setNewSubDeptParentId(0);
            setNewDeptOpen(true);
          }}
        >
          <FolderPlus className="size-3.5 mr-1" />
          {t("org.chart.actions.newDepartment")}
        </Button>
        <Button
          size="sm"
          disabled={departments.length === 0 && agents.length === 0}
          title={
            departments.length === 0 && agents.length === 0
              ? t("org.chart.empty.noMountNodes")
              : undefined
          }
          onClick={() => {
            setNewAgentFromIntent(false);
            setNewAgentParentDeptId(0);
            setNewAgentOpen(true);
          }}
        >
          <Plus className="size-3.5 mr-1" />
          {t("org.chart.actions.newAgent")}
        </Button>
      </header>

      {/* 索引收成左边固定宽的一列，详情吃掉主区：三栏详情要的是主区那么宽的容器，
          380px 的右抽屉里放不下（规格「详情出现在主区，分三栏」）。 */}
      <div className="relative flex min-h-0 min-w-0 flex-1 overflow-hidden">
        <div
          className="flex w-[300px] shrink-0 overflow-hidden"
          data-slot="org-index-pane"
          data-testid="org-index-pane"
        >
          <OrgIndex
            departments={departments}
            agents={agents}
            engineProfiles={engineProfiles}
            selected={view.selected}
            onSelect={view.setSelected}
            needsSetupReasons={needsSetupReasons}
            needsSetup={view.needsSetup}
            onNeedsSetupChange={setNeedsSetup}
            onMoveAgent={(id, placement) => {
              moveAgent({
                id,
                newDepartmentId: placement.departmentId,
                newParentAgentId: placement.parentAgentId,
                newSortOrder: 0,
              }).catch((err: unknown) =>
                toastFailure(t("org.chart.errors.moveFailed"), err),
              );
            }}
            onMoveDepartment={(id, parentId) => {
              moveDepartment({
                id,
                newParentId: parentId,
                newSortOrder: 0,
              }).catch((err: unknown) =>
                toastFailure(t("org.chart.errors.moveFailed"), err),
              );
            }}
            onReorderAgent={(departmentId, parentAgentId, orderedIds) => {
              reorderAgents(departmentId, parentAgentId, orderedIds).catch(
                (err: unknown) =>
                  toastFailure(t("org.chart.errors.reorderFailed"), err),
              );
            }}
            onCreateDepartment={() => {
              setNewSubDeptParentId(0);
              setNewDeptOpen(true);
            }}
            onCreateAgent={
              departments.length > 0 || agents.length > 0
                ? () => {
                    setNewAgentFromIntent(false);
                    setNewAgentParentDeptId(0);
                    setNewAgentOpen(true);
                  }
                : undefined
            }
          />
        </div>

        <div
          className="content-sheet relative flex min-h-0 min-w-0 flex-1 flex-col"
          data-slot="org-detail-panel"
          data-testid="org-detail-main"
        >
          {detailContent}
        </div>
      </div>

      <NewDepartmentDialog
        open={newDeptOpen}
        departments={departments}
        agents={agents}
        defaultParentId={newSubDeptParentId}
        // 失败原样交给对话框：它留着、把话说在页脚。建成才关窗并选中新部门（索引
        // 负责展开祖先、滚到它）。
        onSubmit={async (req) => {
          const res = await createDepartment(
            department_svc.CreateDepartmentRequest.createFrom(req),
          );
          setNewDeptOpen(false);
          if (res.item) setSelected({ kind: "department", id: res.item.id });
        }}
        onClose={() => setNewDeptOpen(false)}
      />
      <NewAgentDialog
        open={newAgentOpen}
        departments={departments}
        agents={agents}
        defaultDepartmentId={newAgentParentDeptId}
        onSubmit={async (req) => {
          const res = await createAgent(
            agent_svc.CreateAgentRequest.createFrom(req),
          );
          setNewAgentOpen(false);
          setNewAgentFromIntent(false);
          if (res.item) setSelected({ kind: "agent", id: res.item.id });
        }}
        fromIntent={newAgentFromIntent}
        onClose={() => {
          setNewAgentOpen(false);
          setNewAgentFromIntent(false);
        }}
      />
    </main>
  );
}
