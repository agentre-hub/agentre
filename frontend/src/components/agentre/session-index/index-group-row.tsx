// frontend/src/components/agentre/session-index/index-group-row.tsx
//
// 索引里的**一个组**。四种组头（项目 / Agent / 随手对话 / 时间轴的无头平铺）共用同一个
// SessionGroup 容器 —— 折叠动画、attention 气泡、「查看全部 N」溢出、与气泡去重、空态
// 都在包里，这里只负责挑组头、投影行、接线。
import * as React from "react";
import { useTranslation } from "react-i18next";
import {
  FreeGroupHeader,
  ImportLocalSessionMenu,
  MachineGroupHeader,
  ProjectSessionGroup,
  RowLeadingSlot,
  RowSecondaryLine,
  deviceLabelText,
  useUiTranslation,
  type ImportDialogPrefill,
  type ProjectGlyphInfo,
} from "@agentre-hub/agentre-ui";

import type { SessionMeta } from "@/stores/session-meta-store";
import { strongestAttentionTone } from "@/lib/attention-display";
import type { NewConversationEntry } from "@/lib/new-conversation";
import type { IndexAxis } from "@/lib/session-axis";

import { AgentGroup } from "../agent-list";
import type { AgentSession } from "../agent-list";
import type { AgentSlim } from "@/hooks/use-chat-agents";
import type { app } from "../../../../wailsjs/go/models";

import type { MachineRosterEntry } from "./machine-roster";

import { ProjectGroupHeader } from "./project-group-header";
import type { IndexGroup } from "./use-index-groups";
import { DecorateCache } from "./decorate-cache";
import { useGroupRows, useMetaSlice } from "./use-group-rows";

export type IndexGroupHandlers = {
  onSessionSelect: (sessionID: number, opts?: { newTab?: boolean }) => void;
  onOpenInNewTab: (sessionID: number) => void;
  onRenameSession: (sessionID: number, title: string) => void;
  onDeleteSession: (sessionID: number) => void;
  /** 组头 `＋`：分组已经填好了一维，直接开这一维下的新会话。 */
  /** 打开新建对话页；只给知道的那一项，projectId: 0 = 明确「无项目」。 */
  onNewSession: (entry: NewConversationEntry) => void;
  onOpenNotChattable: (agent: AgentSlim) => void;
  onTogglePin: (agentID: number, pinned: boolean) => void;
  onOpenSettings: (
    projectID: number,
    /** 直落设置弹窗的某一节；组头菜单的「成员…」「机器与路径…」用它。 */
    focus?: "members" | "paths",
  ) => void;
  onAddSubProject: (parentID: number) => void;
  onOpenTerminal: (
    projectID: number,
    deviceID: string,
    deviceName: string,
  ) => void;
  onMergeInto: (projectID: number, name: string) => void;
  onDeleteProject: (projectID: number, name: string) => void;
  /**
   * 打开「导入本地会话」对话框，按这一维预填（决策 13）。
   *
   * **可选 = 能力开关**：不给这条 handler，四个组头上的那条菜单条目整条不出现。
   */
  onImportLocalSession?: (prefill: ImportDialogPrefill) => void;
  renderSessionsPopover?: (
    group: IndexGroup,
    close: () => void,
  ) => React.ReactNode;
};

export type IndexGroupRowProps = {
  group: IndexGroup;
  axis: IndexAxis;
  selectedSessionID: number;
  /** 命中筛选 / 搜索的会话 id；null = 当前没有筛选，全放行。 */
  visibleSessionIDs: ReadonlySet<number> | null;
  /**
   * 本组**连同后代**的会话 id（仅项目轴有意义，其余传 group.sessionIDs 即可）。
   * 折叠父项目时它是唯一的出口：气泡要冒后代的 running/审批/未读，组头的计数也要
   * 含后代，否则「折起来就看不见了」。
   */
  subtreeSessionIDs: readonly number[];
  project?: app.ProjectItem;
  agent?: AgentSlim;
  /** 这一组对应的机器（仅机器轴）。名单归 index-page，这里只画。 */
  machine?: MachineRosterEntry;
  allLocalPathsMissing: boolean;
  dragListeners?: Record<string, unknown>;
  /** 拖拽的键盘锚点（见 ProjectGroupHeader）。 */
  dragActivatorRef?: (node: HTMLElement | null) => void;
  /** 这一组是刚建出来、正被亮给用户看的那个项目。 */
  revealed?: boolean;
  /** 当前打开但不在本组已加载首屏里的会话 id；追加在已加载行之后、「查看全部」之前。 */
  extraSessionID?: number;
  /** 本组中正处于定位瞬时高亮的会话 id；0 / undefined = 无。 */
  revealedSessionID?: number;
  /**
   * 项目 id → 画一枚项目字形所需的三件事（名字 / 颜色 / 图标）。返回 null =
   * 认不出这个项目。三件事一起取而不是三个各自的取值函数：它们只在一处一起用，
   * 拆开只会让「同一个项目在组头和行里长得不一样」重新有机可乘。
   */
  projectInfoOf: (projectID: number) => ProjectGlyphInfo | null;
  /**
   * agent id → 名称 / 颜色 / 完整身份（图标 key 与上传图片）。**不能只读
   * meta.agentName** —— 索引 RPC 的载荷里没有这些字段（只有 agentId），只有
   * ListChatAgents 那条路会顺带写。凡是落在某个 agent 前 5 条窗口之外的会话，
   * 读 meta 会拿到空名字 + 默认色，正好把决策 4 的行首字形与决策 5 的第二行打空。
   * 图标与上传图片同理：meta 里根本没有它们（规格 2026-11-02 决策 17）。
   */
  agentInfoOf: (agentID: number) => {
    name: string;
    color: string;
    avatarIcon?: string;
    avatarDataUrl?: string;
  };
  handlers: IndexGroupHandlers;
  /** 子项目递归插槽（仅项目轴）。 */
  children?: React.ReactNode;
};

export function IndexGroupRow({
  group,
  axis,
  selectedSessionID,
  visibleSessionIDs,
  subtreeSessionIDs,
  project,
  agent,
  machine,
  allLocalPathsMissing,
  dragListeners,
  dragActivatorRef,
  revealed,
  extraSessionID,
  revealedSessionID,
  projectInfoOf,
  agentInfoOf,
  handlers,
  children,
}: IndexGroupRowProps) {
  const { t } = useTranslation();
  const { t: uiT } = useUiTranslation();

  // 常规列表只铺「最近会话」（agent 轴 = 前 5 条，recentIDs）；attention 池单独喂气泡。
  // 否则池里已读的 error 会漏进常规列表（sess-1819 那类：读过也永远挂着）。
  // 若当前对话不在本组已加载行里，由宿主通过 extraSessionID 追加在常规列表末尾，
  // 不改写 group.total；若已在气泡里，SessionGroup 会自动按 attentionIds 去重。
  const sessionIDs = React.useMemo(() => {
    const base = !visibleSessionIDs
      ? group.sessionIDs
      : group.sessionIDs.filter((id) => visibleSessionIDs.has(id));
    if (extraSessionID && !base.includes(extraSessionID)) {
      return [...base, extraSessionID];
    }
    return base;
  }, [group.sessionIDs, visibleSessionIDs, extraSessionID]);
  const recentIDs = React.useMemo(() => {
    const raw = group.recentIDs ?? group.sessionIDs;
    const base = !visibleSessionIDs
      ? raw
      : raw.filter((id) => visibleSessionIDs.has(id));
    if (extraSessionID && !base.includes(extraSessionID)) {
      return [...base, extraSessionID];
    }
    return base;
  }, [group.recentIDs, group.sessionIDs, visibleSessionIDs, extraSessionID]);

  const { sessions, attentionSessions } = useGroupRows(
    recentIDs,
    selectedSessionID,
    t,
    { attentionPoolIDs: sessionIDs },
  );
  // 折叠态专用气泡：整棵子树的 attention。展开时包会改用上面那份（只有自己的），
  // 避免与下方递归渲染出来的子项目行重复。
  const subtreeIDs = React.useMemo(() => {
    if (!visibleSessionIDs) return subtreeSessionIDs;
    return subtreeSessionIDs.filter((id) => visibleSessionIDs.has(id));
  }, [subtreeSessionIDs, visibleSessionIDs]);
  const subtree = useGroupRows(subtreeIDs, selectedSessionID, t);
  // 装饰只看本组出现过的行（常规 + 气泡池 + 子树）的 meta，不订阅整张表。
  const decorateIDs = React.useMemo(
    () => Array.from(new Set([...sessionIDs, ...recentIDs, ...subtreeIDs])),
    [sessionIDs, recentIDs, subtreeIDs],
  );
  const metas = useMetaSlice(decorateIDs);

  // 行首那一维（决策 4）与时间轴的第二行（决策 5）。两者都只是「分组没说的那一维」，
  // 所以在同一处按 axis 决定，避免两套投影再次分叉。
  // 装饰结果按 (行对象, meta) 缓存（见 DecorateCache）。
  const decorateUncached = React.useCallback(
    (row: AgentSession, meta: SessionMeta): AgentSession => {
      const projectID = meta.projectId ?? 0;
      const resolved = agentInfoOf(meta.agentId ?? 0);
      const agentName = resolved.name || (meta.agentName ?? "");
      const agentColor = resolved.color || meta.agentColor || "agent-1";
      const project = projectID > 0 ? projectInfoOf(projectID) : null;
      // 行首与第二行都画**完整身份**（规格 2026-11-02 决策 17）：颜色之外还带上
      // 图标 key 与上传图片，否则这里只能永远是首字母。
      const agentMark = {
        name: agentName,
        color: agentColor,
        avatarIcon: resolved.avatarIcon,
        avatarDataUrl: resolved.avatarDataUrl,
      };
      if (axis === "time") {
        return {
          ...row,
          secondaryLabel: (
            <RowSecondaryLine
              axis={axis}
              agent={agentMark}
              project={project}
              origin={meta.origin}
              // 自由会话报「随手对话」而不是空 —— 它有去处，只是那个去处不是项目。
              freeLabel={t("sessionIndex.free.name")}
            />
          ),
        };
      }
      return {
        ...row,
        leading: (
          <RowLeadingSlot axis={axis} agent={agentMark} project={project} />
        ),
        ...(meta.origin
          ? {
              secondaryLabel: (
                <RowSecondaryLine axis={axis} origin={meta.origin} />
              ),
            }
          : {}),
      };
    },
    [axis, projectInfoOf, agentInfoOf, t],
  );

  const [decorateCache] = React.useState(
    () => new DecorateCache<AgentSession>(),
  );
  const decorate = React.useCallback(
    (row: AgentSession): AgentSession => {
      const meta = metas.get(Number(row.id));
      if (!meta) return row;
      return decorateCache.get(
        row,
        meta,
        [axis, projectInfoOf, agentInfoOf, t],
        () => decorateUncached(row, meta),
      );
    },
    [
      axis,
      metas,
      projectInfoOf,
      agentInfoOf,
      t,
      decorateUncached,
      decorateCache,
    ],
  );

  const revealedIDStr =
    revealedSessionID && revealedSessionID > 0 ? String(revealedSessionID) : "";
  const applyRevealed = React.useCallback(
    (rows: AgentSession[]): AgentSession[] =>
      revealedIDStr
        ? rows.map((row) =>
            row.id === revealedIDStr ? { ...row, revealed: true } : row,
          )
        : rows,
    [revealedIDStr],
  );

  const decoratedSessions = React.useMemo(
    () => applyRevealed(sessions.map(decorate)),
    [sessions, decorate, applyRevealed],
  );
  const decoratedAttention = React.useMemo(
    () => applyRevealed(attentionSessions.map(decorate)),
    [attentionSessions, decorate, applyRevealed],
  );

  const collapsedAttention = React.useMemo(
    () => applyRevealed(subtree.attentionSessions.map(decorate)),
    [subtree.attentionSessions, decorate, applyRevealed],
  );
  // 计数与取色都含后代 —— 折叠的父项目也要显示子项目里有几条在等你、是哪一档。
  // 两者同一个集合：数出来是 3 却按另一批行取色，就是此前「绿色的 3 下面全是琥珀点」
  // 那种对不上。`selected` 不是需要关注的理由，只是个锚点，两边都排除它。
  const attentionRows = React.useMemo(
    () =>
      subtree.attentionSessions.filter((s) => s.attentionRank !== "selected"),
    [subtree.attentionSessions],
  );
  const attentionCount = attentionRows.length;
  const attentionTone = React.useMemo(
    () => strongestAttentionTone(attentionRows.map((s) => s.status)),
    [attentionRows],
  );
  // 「查看全部 N」只在真的还有没加载的会话时出现；**状态 chip** 生效时不出现 ——
  // 翻页拉回来的是未过滤的下一页，混进过滤后的列表只会让人以为筛选漏了。
  //
  // 搜索不在此列：关键词是取数 scope 的一部分，翻页拿回来的下一页同样是命中项，
  // group.total 也是命中总数。此前搜索时一并藏掉这个入口，等于把首屏窗口之外的
  // 命中彻底锁死。
  const overflow =
    !visibleSessionIDs && group.total > group.sessionIDs.length
      ? group.total
      : undefined;
  // 「自己的会话」组头写的是**这个项目有几条会话**，不是首屏拉回来几条：后者只是
  // GROUP_PAGE_SIZE 那个窗口，会让 44 条的项目顶着「会话 5」，与紧挨着它的
  // 「查看全部 44」自相矛盾。筛选生效时回到「筛出来几条」—— 那时总数不是屏幕上
  // 这一段的口径（与上面的 overflow 同一条理由）。
  const ownSessionsCount = visibleSessionIDs
    ? sessions.length
    : Math.max(group.total, (group.recentIDs ?? group.sessionIDs).length);

  // Shared 组件把行的**原始字符串身份**交回来（规格 2026-09-16 决策 3）；
  // desktop 只在这一处 adapter 边界转回本地数字主键，包内不再做身份强转。
  const rowHandlers = {
    onSessionSelect: (id: string, opts?: { newTab?: boolean }) =>
      handlers.onSessionSelect(Number(id), opts),
    onOpenInNewTab: (id: string) => handlers.onOpenInNewTab(Number(id)),
    onRenameSession: (id: string, title: string) =>
      handlers.onRenameSession(Number(id), title),
    onDeleteSession: (id: string) => handlers.onDeleteSession(Number(id)),
  };

  const selectedSessionIDStr =
    selectedSessionID > 0 ? String(selectedSessionID) : undefined;

  const sessionsPopover = handlers.renderSessionsPopover
    ? (close: () => void) => handlers.renderSessionsPopover!(group, close)
    : undefined;

  if (group.kind === "agent") {
    if (!agent) return null;
    return (
      <AgentGroup
        persistenceKey={group.key}
        name={agent.name}
        color={(agent.avatarColor || "agent-1") as never}
        // 组头记号也画完整身份（规格 2026-11-02 决策 17）：meta 没有图标 / 上传图片。
        avatarIcon={agent.avatarIcon || ""}
        avatarDataUrl={agent.avatarDataUrl || ""}
        activeCount={attentionCount}
        notChattable={!agent.chattable}
        pinned={agent.pinned}
        pinToggleLabel={t(agent.pinned ? "agentList.unpin" : "agentList.pin", {
          name: agent.name,
        })}
        onTogglePin={() => handlers.onTogglePin(agent.id, !agent.pinned)}
        // 组头点击 = 打开最近活动的那条会话，把「选 agent → 选会话」压成一步。
        // 没有会话时退化成开新会话；不可聊则弹原因（与 ＋ 同一分支）。
        onHeaderClick={() => {
          if (!agent.chattable) {
            handlers.onOpenNotChattable(agent);
            return;
          }
          const recent = sessionIDs[0];
          if (recent) handlers.onSessionSelect(recent);
          else handlers.onNewSession({ agentId: agent.id });
        }}
        onNewSession={() => {
          if (!agent.chattable) {
            handlers.onOpenNotChattable(agent);
            return;
          }
          handlers.onNewSession({ agentId: agent.id });
        }}
        headerActions={
          <ImportLocalSessionMenu
            label={agent.name}
            testId={`import-menu-agent-${agent.id}`}
            onImport={
              handlers.onImportLocalSession
                ? // Agent 组头预选导入目标：backend / provider / model 跟着它定，
                  // 底部那一步只剩 cwd 要确认（板 E3）。
                  () =>
                    handlers.onImportLocalSession?.({
                      scopeLabel: agent.name,
                      agentId: String(agent.id),
                    })
                : undefined
            }
          />
        }
        selectedSessionId={selectedSessionIDStr}
        sessions={decoratedSessions}
        attentionSessions={decoratedAttention}
        totalSessions={overflow}
        renderSessionsPopover={sessionsPopover}
        {...rowHandlers}
      />
    );
  }

  const renderHeader = ({
    expanded,
    toggle,
  }: {
    expanded: boolean;
    toggle: () => void;
  }): React.ReactNode => {
    if (group.kind === "machine" && machine) {
      const machineName = machine.label
        ? deviceLabelText(machine.label, uiT)
        : machine.name;
      return (
        <MachineGroupHeader
          machine={machine}
          label={machine.label}
          expanded={expanded}
          onToggle={toggle}
          attentionCount={attentionCount}
          attentionTone={attentionTone}
          actions={
            <ImportLocalSessionMenu
              label={machineName}
              testId={`import-menu-machine-${machine.deviceId}`}
              onImport={
                handlers.onImportLocalSession
                  ? // 机器组头进入即锁定那台机器：导的是**那台**机器磁盘上的会话，
                    // 导完续跑也在那台机器上。
                    () =>
                      handlers.onImportLocalSession?.({
                        scopeLabel: machineName,
                        deviceId: String(machine.deviceId),
                      })
                  : undefined
              }
            />
          }
        />
      );
    }
    if (group.kind === "free") {
      return (
        <FreeGroupHeader
          expanded={expanded}
          onToggle={toggle}
          attentionCount={attentionCount}
          attentionTone={attentionTone}
          // 随手对话的 `＋` 不带项目上下文：projectID 传 0，agent 由命令面板挑。
          onNewSession={() => handlers.onNewSession({ projectId: 0 })}
          actions={
            <ImportLocalSessionMenu
              label={t("sessionIndex.free.name")}
              testId="import-menu-free"
              onImport={
                // 自由会话这一档不预填任何一维（板 E）。
                handlers.onImportLocalSession
                  ? () => handlers.onImportLocalSession?.({})
                  : undefined
              }
            />
          }
        />
      );
    }
    if (group.kind === "project" && project) {
      return (
        <ProjectGroupHeader
          project={project}
          depth={group.depth}
          expanded={expanded}
          onToggle={toggle}
          attentionCount={attentionCount}
          attentionTone={attentionTone}
          allLocalPathsMissing={allLocalPathsMissing}
          dragListeners={dragListeners}
          dragActivatorRef={dragActivatorRef}
          revealed={revealed}
          onOpenSettings={handlers.onOpenSettings}
          onAddSubProject={handlers.onAddSubProject}
          onNewSession={(projectId) => handlers.onNewSession({ projectId })}
          onOpenTerminal={handlers.onOpenTerminal}
          onMergeInto={handlers.onMergeInto}
          onDelete={handlers.onDeleteProject}
          onImportLocalSession={
            handlers.onImportLocalSession
              ? // 项目组头预填该项目的本机路径：路径已知 → 候选默认只列这个 cwd 的，
                // 零筛选；导入后这条会话也归到这个项目。
                () =>
                  handlers.onImportLocalSession?.({
                    scopeLabel: project.name,
                    cwdPrefix: project.path,
                    projectId: String(project.id),
                  })
              : undefined
          }
        />
      );
    }
    // 时间轴：无组头（决策 5）。两维已经落在行的第二行里。
    return null;
  };

  // 父项目同时有自己的会话和子项目时，自己的会话下沉进可独立折叠的子分组 ——
  // 判定与布局都在包的 ProjectSessionGroup 里（server 控制台用的同一份）。
  return (
    <ProjectSessionGroup
      persistenceKey={group.kind === "flat" ? undefined : group.key}
      // 项目 / 随手对话 / 时间轴默认展开 —— 合并前项目页就是展开的，改成折叠等于
      // 首次启动看到一棵全关的文件夹树。只有 Agent 组保持折叠（对话页的旧行为）。
      defaultExpanded
      renderHeader={renderHeader}
      selectedSessionId={selectedSessionIDStr}
      sessions={decoratedSessions}
      attentionSessions={decoratedAttention}
      collapsedAttentionSessions={collapsedAttention}
      totalSessions={overflow}
      renderSessionsPopover={sessionsPopover}
      subprojects={group.kind === "project" ? children : undefined}
      ownSessionsName={project?.name ?? ""}
      ownSessionsCount={ownSessionsCount}
      emptyLabel={
        group.kind === "free"
          ? t("sessionIndex.free.empty")
          : // 空机器组照摆（决策 10），组内如实说一句：刚配好的一台 daemon
            // 上没有会话，它也得在索引里看得见。
            group.kind === "machine"
            ? uiT("sessionIndex.machine.empty")
            : undefined
      }
      {...rowHandlers}
    />
  );
}
