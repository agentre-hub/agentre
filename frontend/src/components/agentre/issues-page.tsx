import * as React from "react";
import { Plus } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useNavigate, useSearchParams } from "react-router-dom";
import { toast } from "sonner";

import {
  BOARD_STAGES,
  BoardFilterBar,
  Button,
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  EMPTY_BOARD_QUERY,
  IssueBoard,
  LabelManagerPanel,
  ProjectScopePicker,
  TaskFormShell,
  initialTaskFormValue,
  type BoardAgentOption,
  type BoardCardProject,
  type BoardQuery,
  type BoardStage,
  type ExecPillContext,
  type LabelUsageView,
  type ScopeProjectNode,
  type TaskFormValue,
  followsMemberEngine,
} from "@agentre-hub/agentre-ui";

import { useBoard } from "@/hooks/use-board";
import { useChatAgents, type AgentSlim } from "@/hooks/use-chat-agents";
import { useProjectList } from "@/hooks/use-project-list";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { readLastAgentId } from "@/stores/last-agent-persistence";

import { FailureBody } from "./failure-body";
import { scopeShowsGlyphs } from "./board/board-wire";
import { BoardJoinNotice } from "./board/board-join-notice";
import { BoardDevicePill } from "./board/device-pill";
import { BoardEnginePill } from "./board/engine-pill";
import { BoardModelPill } from "./board/model-pill";
import { useEngineProfiles } from "./chat-panel/use-engine-profiles";
import { planStartSession } from "./board/start-session";
import { useBoardDrag } from "./board/use-board-drag";
import { useIssueReviews } from "./board/use-issue-reviews";
import { useIssueSessions } from "./board/use-issue-sessions";

/** 任务表单里的执行字段：共享包的端口只画 pill，值留在宿主这一层。 */
type ExecSelection = {
  engineProfileId: number | null;
  deviceFingerprint: string;
  llmProviderKey: string;
  llmModelKey: string;
};

/** 没有 Agent 就没有引擎配置、设备与模型 —— 一起空着，不留上一位的选择。 */
const EMPTY_EXEC: ExecSelection = {
  engineProfileId: null,
  deviceFingerprint: "",
  llmProviderKey: "",
  llmModelKey: "",
};

function IssuesPage() {
  const { t } = useTranslation();
  const [query, setQuery] = React.useState<BoardQuery>(EMPTY_BOARD_QUERY);
  const [editing, setEditing] = React.useState<TaskFormValue | null>(null);
  const [labelsOpen, setLabelsOpen] = React.useState(false);

  const { projects } = useProjectList();
  const { agents } = useChatAgents();
  const navigate = useNavigate();
  // 关联窗点任务跳来 `/issues?issue=<id>`：看板把那张卡滚进视野并短暂高亮。
  const [searchParams] = useSearchParams();
  const focusParam = Number(searchParams.get("issue"));
  const focusCardId =
    Number.isInteger(focusParam) && focusParam > 0 ? focusParam : null;

  const projectByID = React.useMemo(
    () => new Map(projects.map((project) => [project.id, project])),
    [projects],
  );

  // 卡片上画不画项目字形的判据是「当前范围里是否不止一个项目」；范围是某个含子项目
  // 的父项目时，子项目那些任务额外挂一枚「↳」把层级说出来。
  const showGlyphs = scopeShowsGlyphs(query.scope, projects);
  const board = useBoard(
    query,
    React.useCallback(
      (projectID: number): BoardCardProject | null => {
        if (!showGlyphs) return null;
        const project = projectByID.get(projectID);
        if (!project) return null;
        return {
          name: project.name,
          color: project.color,
          icon: project.icon,
          nested:
            query.scope.kind === "project" &&
            projectID !== query.scope.projectId,
        };
      },
      [projectByID, query.scope, showGlyphs],
    ),
  );

  const scopeProjects = React.useMemo<ScopeProjectNode[]>(
    () =>
      projects.map((project) => ({
        id: project.id,
        name: project.name,
        depth: project.depth ?? 0,
        color: project.color,
        icon: project.icon,
        unfinished: board.projectCountOf(project.id),
      })),
    [board, projects],
  );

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

  const { bindings } = useBoardDrag(
    React.useCallback(
      (id: number, stage: BoardStage, afterID: number) => {
        void board.moveIssue(id, stage, afterID);
      },
      [board],
    ),
  );

  const openTask = React.useCallback(
    (cardId: number) => {
      const task = board.taskOf(cardId);
      if (task) setEditing(task);
    },
    [board],
  );

  const startSession = React.useCallback(
    (cardId: number) => {
      const task = board.taskOf(cardId);
      if (!task) return;
      const plan = planStartSession(task, agents, readLastAgentId());
      if (!plan) {
        toast.error(t("issues.errors.noAgent"));
        return;
      }
      useChatTabsStore
        .getState()
        .openNewSession(plan.projectId, plan.agentId, "", plan.seed);
      navigate("/chat");
    },
    [agents, board, navigate, t],
  );

  const openLinkedSession = React.useCallback(
    (sessionId: number) => {
      useChatTabsStore.getState().openSession(sessionId);
      navigate("/chat");
    },
    [navigate],
  );

  const visibleIssueIds = React.useMemo(
    () =>
      BOARD_STAGES.flatMap((stage) =>
        (board.viewModel.columns[stage]?.cards ?? []).map((card) => card.id),
      ),
    [board.viewModel.columns],
  );
  const sessionsOf = useIssueSessions(visibleIssueIds);
  const reviewsByIssue = useIssueReviews(visibleIssueIds);
  const viewModel = React.useMemo(
    () => ({
      ...board.viewModel,
      columns: Object.fromEntries(
        BOARD_STAGES.map((stage) => {
          const column = board.viewModel.columns[stage];
          return [
            stage,
            column && {
              ...column,
              cards: column.cards.map((card) => {
                const sessions = sessionsOf(card.id);
                const reviews = reviewsByIssue.get(card.id);
                if (!sessions && !reviews) return card;
                return {
                  ...card,
                  ...(sessions ? { sessions } : {}),
                  ...(reviews ? { reviews } : {}),
                };
              }),
            },
          ];
        }),
      ),
    }),
    [board.viewModel, reviewsByIssue, sessionsOf],
  );

  const totals = board.viewModel.columns;
  const totalTasks = BOARD_STAGES.reduce(
    (sum, stage) => sum + (totals[stage]?.total ?? 0),
    0,
  );

  return (
    <main
      className="content-sheet flex min-h-0 min-w-0 flex-1 flex-col"
      data-slot="issues-page"
    >
      <BoardJoinNotice />
      {/* 860px 是最小窗口宽度（`internal/desktop` 那一条）。窄到那里时项目选择器
          整条换到第二行占满宽度：三件东西挤一行会先把它压没。 */}
      <header className="flex min-h-[60px] shrink-0 flex-wrap items-center gap-3 px-5 py-3 min-[861px]:h-[60px] min-[861px]:flex-nowrap min-[861px]:py-0">
        <div className="flex min-w-0 flex-col gap-0.5">
          <h1 className="truncate text-base font-semibold tracking-normal">
            {t("issues.title")}
          </h1>
          <p className="truncate text-2xs text-muted-foreground">
            {t("issues.summary.counts", {
              total: totalTasks,
              doing: totals.doing?.total ?? 0,
            })}
          </p>
        </div>
        <div className="min-w-0 flex-1 max-[860px]:hidden" />
        <ProjectScopePicker
          scope={query.scope}
          projects={scopeProjects}
          unassignedCount={board.unassignedCount}
          onScopeChange={(scope) =>
            setQuery((current) => ({ ...current, scope }))
          }
          className="max-[860px]:order-last max-[860px]:w-full max-[860px]:max-w-none"
        />
        <div className="min-w-0 flex-1 max-[860px]:hidden" />
        <Button
          type="button"
          size="sm"
          className="h-[30px] max-[860px]:ml-auto"
          onClick={() =>
            setEditing(initialTaskFormValue({ scope: query.scope }))
          }
        >
          <Plus data-icon="inline-start" aria-hidden="true" />
          {t("issues.actions.newTask")}
        </Button>
      </header>

      <div className="flex min-h-12 shrink-0 items-center gap-2 overflow-x-auto px-5 py-2">
        <BoardFilterBar
          query={query}
          labels={board.labels}
          projects={scopeProjects}
          matchedCount={
            board.viewModel.filtering ? board.matchedCount : undefined
          }
          searching={board.searching}
          ports={{ onQueryChange: setQuery }}
          onManageLabels={() => setLabelsOpen(true)}
          className="min-w-0 flex-1"
        />
      </div>

      {board.error ? (
        <div
          role="alert"
          className="flex shrink-0 flex-col gap-1 bg-destructive-soft px-5 py-2 text-2xs text-destructive-text"
        >
          <div className="flex items-center justify-between gap-3">
            <p className="font-medium">{board.error.title}</p>
            {board.error.kind === "notFound" ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() => void board.reload()}
              >
                {t("issues.errors.refresh")}
              </Button>
            ) : null}
          </div>
          <FailureBody
            message={board.error.message}
            detail={board.error.detail}
          />
        </div>
      ) : null}

      <IssueBoard
        viewModel={viewModel}
        drag={bindings}
        focusCardId={focusCardId}
        ports={{
          onStartSession: startSession,
          onOpenSession: openLinkedSession,
          onOpenReview: (reviewId) =>
            navigate(`/reviews/${encodeURIComponent(reviewId)}`),
          onEdit: openTask,
          onDelete: (cardId) => void board.deleteTask(cardId),
          onMove: (cardId, stage) => void board.moveIssue(cardId, stage, 0),
          onCreateTask: (stage) =>
            setEditing(initialTaskFormValue({ stage, scope: query.scope })),
          onClearFilters: () => setQuery(EMPTY_BOARD_QUERY),
        }}
      />

      <TaskFormDialog
        value={editing}
        projects={scopeProjects}
        labels={board.labels}
        agentOptions={agentOptions}
        agentByID={agentByID}
        onClose={() => setEditing(null)}
        onSave={async (next) => {
          // 写失败时对话框留在原位：关掉它等于把用户刚填的东西连同那条报错一起丢掉。
          if (await board.saveTask(next)) setEditing(null);
        }}
        onDelete={async (id) => {
          if (await board.deleteTask(id)) setEditing(null);
        }}
      />

      <Dialog open={labelsOpen} onOpenChange={setLabelsOpen}>
        <DialogContent className="max-w-[420px]">
          <DialogHeader>
            <DialogTitle>{t("issues.labelsTitle")}</DialogTitle>
          </DialogHeader>
          <LabelManagerPanel
            labels={board.labels}
            onLabelMutate={board.mutateLabel}
            className="max-h-[60vh]"
          />
        </DialogContent>
      </Dialog>
    </main>
  );
}

type TaskFormDialogProps = {
  value: TaskFormValue | null;
  projects: ScopeProjectNode[];
  labels: LabelUsageView[];
  agentOptions: BoardAgentOption[];
  /** 模型那一颗要 Agent 自己的后端类型与绑定供应商，两者都只有宿主有。 */
  agentByID: Map<number, AgentSlim>;
  onClose: () => void;
  onSave: (value: TaskFormValue) => Promise<void>;
  onDelete: (id: number) => Promise<void>;
};

/**
 * 任务表单的宿主外壳。
 *
 * 壳本体是共享包的 `TaskFormShell`；留在这里的是它按定义要不到的两样东西 ——
 * 执行段的引擎配置、设备与模型三颗 pill（引擎配置清单、派发函数、本机供应商目录），
 * 以及它们选出来的值：端口只负责画，所以这几个执行字段由这一层自己持有，提交时并回
 * 表单的值。
 */
function TaskFormDialog({
  value,
  projects,
  labels,
  agentOptions,
  agentByID,
  onClose,
  onSave,
  onDelete,
}: TaskFormDialogProps) {
  const [exec, setExec] = React.useState<ExecSelection>(EMPTY_EXEC);
  const { profiles, loaded: profilesLoaded } = useEngineProfiles(
    value !== null,
  );
  const engine = exec.engineProfileId
    ? profiles.find((p) => p.id === exec.engineProfileId)
    : undefined;

  // 每次打开都从这条任务已有的值起步：上一条任务选的引擎配置与设备与它无关。
  const formKey = value ? (value.id ?? 0) : null;
  React.useEffect(() => {
    if (!value) return;
    setExec({
      engineProfileId: value.engineProfileId,
      deviceFingerprint: value.deviceFingerprint,
      llmProviderKey: value.llmProviderKey,
      llmModelKey: value.llmModelKey,
    });
    // formKey 就是「这次打开的是哪一条」；value 每次渲染都是新对象。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [formKey]);

  const setEngineProfile = React.useCallback(
    (engineProfileId: number | null) =>
      setExec((current) => ({ ...current, engineProfileId })),
    [],
  );
  const enginePort = React.useCallback(
    (ctx: ExecPillContext) => (
      <BoardEnginePill
        className={ctx.className}
        profiles={profiles}
        loaded={profilesLoaded}
        value={exec.engineProfileId}
        onChange={setEngineProfile}
        disabled={ctx.disabled}
      />
    ),
    [exec.engineProfileId, profiles, profilesLoaded, setEngineProfile],
  );

  const devicePort = React.useCallback(
    (ctx: ExecPillContext) => (
      <BoardDevicePill
        className={ctx.className}
        agentId={ctx.agentId}
        projectId={ctx.projectId}
        engineProfileId={exec.engineProfileId}
        value={exec.deviceFingerprint}
        onChange={(deviceFingerprint) =>
          setExec((current) => ({ ...current, deviceFingerprint }))
        }
        disabled={ctx.disabled}
      />
    ),
    [exec.deviceFingerprint, exec.engineProfileId],
  );

  const modelTargetPort = React.useCallback(
    (ctx: ExecPillContext) => {
      const agent = agentByID.get(ctx.agentId) as
        | (AgentSlim & {
            llmModelKey?: string;
            engineProfileId?: number;
          })
        | undefined;
      const usesMemberEngine = followsMemberEngine(
        engine?.id,
        agent?.engineProfileId,
      );
      return (
        <BoardModelPill
          className={ctx.className}
          // 选了引擎配置就按它的运行时过兼容判据，「跟随成员」时才退回 Agent 自己那个。
          // 拿 Agent 那个一路用到底的话，挑一份 codex 的引擎配置，模型仍按 claudecode 筛。
          backendType={engine?.type ?? agent?.backendType ?? ""}
          boundProviderKey={
            engine ? engine.llmProviderKey : agent?.llmProviderKey
          }
          boundModelKey={
            usesMemberEngine ? agent?.llmModelKey : engine?.llmModelKey
          }
          providerKey={exec.llmProviderKey}
          modelKey={exec.llmModelKey}
          onChange={(target) =>
            setExec((current) => ({
              ...current,
              llmProviderKey: target.providerKey ?? "",
              llmModelKey: target.modelKey ?? "",
            }))
          }
          disabled={ctx.disabled}
        />
      );
    },
    [agentByID, engine, exec.llmModelKey, exec.llmProviderKey],
  );

  if (!value) return null;

  return (
    <Dialog open onOpenChange={(open) => (open ? undefined : onClose())}>
      <DialogContent className="max-w-[640px] p-0" showCloseButton={false}>
        <TaskFormShell
          initial={value}
          projects={projects}
          labels={labels}
          agentOptions={agentOptions}
          enginePort={enginePort}
          devicePort={devicePort}
          modelTargetPort={modelTargetPort}
          onClose={onClose}
          onDelete={
            value.id ? () => void onDelete(value.id as number) : undefined
          }
          // 没有 Agent 时那两颗 pill 是禁用态、端口根本没被调用，此刻的 exec 只
          // 可能是换 Agent 之前留下的：跟着存下去等于记了一件从没成立过的事。
          onSave={(next) =>
            onSave({ ...next, ...(next.assigneeAgentId ? exec : EMPTY_EXEC) })
          }
          className="max-h-[75vh]"
        />
      </DialogContent>
    </Dialog>
  );
}

export { IssuesPage };
