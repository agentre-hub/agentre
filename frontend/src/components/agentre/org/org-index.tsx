// 组织架构页左侧的索引树:部门分组 + 组内 agent,可拖拽排序与跨组移动。
//
// 树的那些零件在 org/ 下,与既有的 org-detail-* 同名风格一致:
// org-index-filter / org-index-group-header / org-index-agent-row / org-index-empty。

import * as React from "react";
import { DndContext } from "@dnd-kit/core";
import { CircleAlert, CornerDownRight, Cpu, Search, X } from "lucide-react";
import { useTranslation } from "react-i18next";

import {
  Button,
  Input,
  buildOrgIndex,
  buildOrgReportsToOptions,
  buildDepartmentTree,
  type OrgIndexGroup,
} from "@agentre-hub/agentre-ui";

import type { engine_profile_svc } from "../../../../wailsjs/go/models";
import { type OrgAgent, type OrgDepartment, type OrgSelection } from "./types";
import { type DragState } from "./org-index-units";
import { useOrgIndexDrag } from "./use-org-index-drag";

import { AgentRow } from "./org-index-agent-row";
import { EmptyDepartments } from "./org-index-empty";
import { FilterEntry } from "./org-index-filter";
import { GroupHeader, InsertLine } from "./org-index-group-header";

export type OrgIndexProps = {
  departments: OrgDepartment[];
  agents: OrgAgent[];
  /** 引擎配置清单：「按引擎配置筛选」那一维的选项。 */
  engineProfiles: engine_profile_svc.EngineProfileItem[];
  selected: OrgSelection;
  onSelect: (sel: OrgSelection) => void;
  onMoveAgent: (
    id: number,
    placement: { departmentId: number; parentAgentId: number },
  ) => void;
  onMoveDepartment: (id: number, parentId: number) => void;
  onReorderAgent: (
    departmentId: number,
    parentAgentId: number,
    orderedIds: number[],
  ) => void;
  onCreateDepartment: () => void;
  /**
   * 没有任何可挂载节点时不给这条出路（新 Agent 挂不上去）。
   *
   * 带部门 id：组头上的 ＋ 说的是「往**这个**部门加」，空态那个说的是「随便加一个」
   * （给 0）。调用方忽略这个参数也合法，只是新建对话框不会预选部门。
   */
  onCreateAgent?: (departmentId: number) => void;
  /**
   * 「待配置」那一维：不能对话的 Agent → 它缺的那一环（宿主从 ListChatAgents 的
   * blockReason 翻译好）。键是筛选名单，值进该行的缺口点与可读名。不给就没有这一维。
   * 开关受控于宿主 —— 深链会预选它（见 @/lib/agent-setup-link）。
   */
  needsSetupReasons?: ReadonlyMap<number, string>;
  needsSetup?: boolean;
  onNeedsSetupChange?: (needsSetup: boolean) => void;
};

export function OrgIndex(props: OrgIndexProps) {
  const { t } = useTranslation();
  const { agents, departments, engineProfiles, needsSetupReasons } = props;
  const needsSetupAgentIds = React.useMemo(
    () => (needsSetupReasons ? [...needsSetupReasons.keys()] : undefined),
    [needsSetupReasons],
  );
  const needsSetup = Boolean(needsSetupAgentIds && props.needsSetup);
  const setNeedsSetup = (on: boolean) => props.onNeedsSetupChange?.(on);

  const [search, setSearch] = React.useState("");
  const [engineId, setEngineId] = React.useState(0);
  const [reportsToId, setReportsToId] = React.useState(0);
  const [drag, setDrag] = React.useState<DragState | null>(null);
  const [announcement, setAnnouncement] = React.useState("");
  // 收起哪些部门归宿主（共享包的组头只画三角、发回调）。默认全展开：一进来就看见
  // 全貌，收起是用户自己做的减法。
  const [collapsed, setCollapsed] = React.useState<ReadonlySet<number>>(
    () => new Set<number>(),
  );

  const filters = React.useMemo(
    () => ({
      search,
      // 共享投影的这一维按 engineProfileId 过滤；桌面端喂的是生效引擎配置 id（见下）。
      engineProfileId: engineId,
      reportsToId,
      needsSetupAgentIds: needsSetup ? needsSetupAgentIds : undefined,
    }),
    [search, engineId, reportsToId, needsSetup, needsSetupAgentIds],
  );
  // 引擎配置口径（规格 2026-11-25「组织索引」）：行尾写 LoadOrg 解析好的生效配置名，
  // 跟随时同样写名字；解析不到给 null（不画行尾）。成员不再因没有执行目标而告警。
  // 有适用的模型覆盖时（LoadOrg 只给适用的，型号名也已解析好）后接型号，规格 2026-12-10；
  // 「CLI 默认」的命名归共享行，这里只递进人读名与来源。
  const indexAgents = React.useMemo(
    () =>
      agents.map((a) => ({
        ...a,
        // 包的 OrgAgentModel.engineProfileId 是索引那一维筛选的视图契约，由宿主喂：
        // 桌面端按生效引擎配置筛。
        engineProfileId: a.effectiveEngine?.engineProfileId ?? 0,
        engine: a.effectiveEngine
          ? {
              name: a.effectiveEngine.engineProfileName,
              model: a.modelOverride ? a.modelOverride.label : undefined,
              modelSource: a.modelOverride
                ? a.modelOverride.source === "cli"
                  ? ("cli" as const)
                  : ("provider" as const)
                : undefined,
            }
          : null,
      })),
    [agents],
  );
  const model = React.useMemo(
    () => buildOrgIndex({ agents: indexAgents, departments, filters }),
    [indexAgents, departments, filters],
  );
  // 收起一个部门连它的子部门一起收走：组是 DFS 前序 + depth，遇到收起的那一个就把
  // 后面所有更深的组跳掉 —— 只收一层会让子部门浮在收起的父部门下面。
  const visibleGroups = React.useMemo(() => {
    const out: OrgIndexGroup[] = [];
    let hiddenBelow = -1;
    for (const group of model.groups) {
      if (hiddenBelow >= 0 && group.depth > hiddenBelow) continue;
      hiddenBelow = -1;
      out.push(group);
      if (collapsed.has(group.department.id)) hiddenBelow = group.depth;
    }
    return out.map((group) =>
      collapsed.has(group.department.id) ? { ...group, rows: [] } : group,
    );
  }, [model.groups, collapsed]);
  // 选中的那一行要真的露出来（规格 B3「祖先展开并滚动到可见」）：新建成功、深链、
  // 详情里点成员都只改选中态。新节点要等那次重拉落地才进数据，所以「还找不到」时
  // 不算数、等下一次数据；每个选中只露一次，之后用户自己再收起就不去顶它。
  const bodyRef = React.useRef<HTMLDivElement>(null);
  const revealedKey = React.useRef<string | null>(null);
  const selectedKind = props.selected?.kind;
  const selectedId = props.selected?.id;
  React.useEffect(() => {
    if (!selectedKind || !selectedId) return;
    const key = `${selectedKind}:${selectedId}`;
    if (revealedKey.current === key) return;
    const ancestors = ancestorsInIndex(
      selectedKind,
      selectedId,
      model,
      departments,
    );
    if (!ancestors) return;
    const toExpand = ancestors.filter((id) => collapsed.has(id));
    if (toExpand.length > 0) {
      setCollapsed((prev) => {
        const next = new Set(prev);
        for (const id of toExpand) next.delete(id);
        return next;
      });
      return;
    }
    const selector =
      selectedKind === "agent"
        ? `[data-slot="org-index-row"][data-agent-id="${selectedId}"]`
        : `[data-slot="org-group-header"][data-department-id="${selectedId}"]`;
    const node = bodyRef.current?.querySelector(selector);
    if (!node) return;
    revealedKey.current = key;
    node.scrollIntoView?.({ block: "nearest" });
  }, [selectedKind, selectedId, model, departments, collapsed]);
  const toggleCollapsed = React.useCallback((departmentId: number) => {
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (!next.delete(departmentId)) next.add(departmentId);
      return next;
    });
  }, []);
  const {
    units,
    sensors,
    handleDragStart,
    handleDragEnd,
    handleDragKeyDown,
    currentUnitIndex,
    validityOf,
  } = useOrgIndexDrag(props, {
    topRows: model.topRows,
    groups: visibleGroups,
    drag,
    setDrag,
    setAnnouncement,
  });
  const reportsToOptions = React.useMemo(
    () => buildOrgReportsToOptions(agents, departments),
    [agents, departments],
  );

  // ── 顶栏的两个筛选 + 命中后的 chip ──
  const engineName = engineProfiles.find((p) => p.id === engineId)?.name ?? "";
  const reportsToName =
    reportsToOptions.find((a) => a.id === reportsToId)?.name ?? "";
  const conditions = [
    search.trim()
      ? {
          key: "search",
          label: t("org.index.filters.searchLabel", { value: search.trim() }),
          clear: () => setSearch(""),
        }
      : null,
    engineId > 0
      ? {
          key: "engine",
          label: t("org.index.filters.engineLabel", { name: engineName }),
          clear: () => setEngineId(0),
        }
      : null,
    reportsToId > 0
      ? {
          key: "reportsTo",
          label: t("org.index.filters.reportsToLabel", { name: reportsToName }),
          clear: () => setReportsToId(0),
        }
      : null,
    needsSetup
      ? {
          key: "setup",
          label: t("org.index.filters.needsSetup"),
          clear: () => setNeedsSetup(false),
        }
      : null,
  ].filter((c): c is { key: string; label: string; clear: () => void } =>
    Boolean(c),
  );
  const clearAll = () => {
    setSearch("");
    setEngineId(0);
    setReportsToId(0);
    setNeedsSetup(false);
  };
  // chip 只替**筛选**说话：搜索词已经摆在搜索框里了，再长一枚 chip 是复述
  // （规格「顶栏只有搜索框与筛选入口；筛选命中后才在下方长出可清除的 chip」）。
  const filterChips = conditions.filter((c) => c.key !== "search");
  const noMatch = model.matchedAgents === 0 && conditions.length > 0;

  return (
    <div
      className="flex h-full min-h-0 min-w-0 flex-1 flex-col"
      data-slot="org-index"
    >
      <div
        className="flex shrink-0 items-center gap-2 px-5 py-2.5"
        data-slot="org-index-toolbar"
      >
        <div className="relative min-w-0 flex-1">
          <Search
            aria-hidden="true"
            className="pointer-events-none absolute left-2 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground"
          />
          <Input
            aria-label={t("org.index.search.aria")}
            placeholder={t("org.index.search.placeholder")}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            className="h-8 w-full pl-7 text-xs"
          />
        </div>

        <FilterEntry
          activeCount={filterChips.length}
          sections={[
            {
              key: "engine",
              heading: t("org.index.filters.engineAria"),
              icon: <Cpu className="size-3.5" aria-hidden="true" />,
              value: String(engineId),
              onValueChange: (value) => setEngineId(Number(value)),
              options: engineProfiles.map((p) => ({ id: p.id, label: p.name })),
            },
            {
              key: "reportsTo",
              heading: t("org.index.filters.reportsToAria"),
              icon: <CornerDownRight className="size-3.5" aria-hidden="true" />,
              value: String(reportsToId),
              onValueChange: (value) => setReportsToId(Number(value)),
              options: reportsToOptions.map((a) => ({
                id: a.id,
                label: a.name,
              })),
            },
            ...(needsSetupAgentIds
              ? [
                  {
                    key: "setup",
                    heading: t("org.index.filters.needsSetupAria"),
                    icon: (
                      <CircleAlert className="size-3.5" aria-hidden="true" />
                    ),
                    value: needsSetup ? "1" : "0",
                    onValueChange: (value: string) =>
                      setNeedsSetup(value === "1"),
                    options: [
                      { id: 1, label: t("org.index.filters.needsSetup") },
                    ],
                  },
                ]
              : []),
          ]}
        />
      </div>

      {filterChips.length > 0 && (
        <div
          className="flex shrink-0 flex-wrap items-center gap-1.5 px-5 py-1.5"
          data-slot="org-index-chips"
          data-testid="org-index-chips"
        >
          {filterChips.map((condition) => (
            <button
              key={condition.key}
              type="button"
              aria-label={t("org.index.filters.clear", {
                label: condition.label,
              })}
              onClick={condition.clear}
              className="inline-flex items-center gap-1 rounded-full bg-primary-soft px-2 py-0.5 font-mono text-2xs text-primary-text"
            >
              <span>{condition.label}</span>
              <X className="size-3" aria-hidden="true" />
            </button>
          ))}
        </div>
      )}

      <p
        role="status"
        aria-live="polite"
        data-testid="org-index-announcer"
        className="sr-only"
      >
        {announcement}
      </p>

      {/* 行与组头是**内缩的圆角块**而不是通栏条，所以左右内缩由这一层给
          （mockup `.rows { padding: 2px 6px 8px }`）——包里的行只管自己那点内边距。 */}
      <div
        ref={bodyRef}
        className="min-h-0 flex-1 overflow-y-auto px-1.5 pb-2 pt-0.5"
        data-slot="org-index-body"
      >
        {noMatch ? (
          <div className="flex h-full flex-col items-center justify-center gap-2 p-8 text-center">
            <span className="text-sm text-muted-foreground">
              {t("org.index.noMatch.title")}
            </span>
            <span
              className="font-mono text-2xs text-muted-foreground"
              data-testid="org-index-no-match-conditions"
            >
              {t("org.index.noMatch.conditions", {
                conditions: conditions.map((c) => c.label).join(" · "),
              })}
            </span>
            <Button variant="outline" size="sm" onClick={clearAll}>
              {t("org.index.filters.clearAll")}
            </Button>
          </div>
        ) : (
          <DndContext
            sensors={sensors}
            onDragStart={handleDragStart}
            onDragEnd={handleDragEnd}
            onDragCancel={() => setDrag(null)}
          >
            {units.map((unit, unitIndex) => {
              const valid = validityOf(unit.target);
              const current = unitIndex === currentUnitIndex;
              if (unit.kind === "insert") {
                return (
                  <InsertLine
                    key={unit.key}
                    id={unit.key}
                    target={unit.target}
                    valid={valid}
                    current={current}
                  />
                );
              }
              if (unit.kind === "header") {
                return (
                  <GroupHeader
                    key={unit.key}
                    group={unit.group}
                    target={unit.target}
                    valid={valid}
                    current={current}
                    selected={
                      props.selected?.kind === "department" &&
                      props.selected.id === unit.group.department.id
                    }
                    onSelect={props.onSelect}
                    onDragKeyDown={handleDragKeyDown}
                    expanded={!collapsed.has(unit.group.department.id)}
                    onToggleExpanded={toggleCollapsed}
                    onCreateAgent={props.onCreateAgent}
                  />
                );
              }
              return (
                <AgentRow
                  key={unit.key}
                  row={unit.row}
                  indent={unit.indent}
                  target={unit.target}
                  valid={valid}
                  current={current}
                  selected={
                    props.selected?.kind === "agent" &&
                    props.selected.id === unit.row.agent.id
                  }
                  gap={needsSetupReasons?.get(unit.row.agent.id)}
                  onSelect={props.onSelect}
                  onDragKeyDown={handleDragKeyDown}
                />
              );
            })}

            {departments.length === 0 && (
              <EmptyDepartments
                onCreateDepartment={props.onCreateDepartment}
                onCreateAgent={props.onCreateAgent}
              />
            )}
          </DndContext>
        )}
      </div>
    </div>
  );
}

/**
 * 要展开哪些部门，选中的那个节点才露得出来；它还不在（这次筛选下的）索引里时为 null。
 * 部门自己收起不算挡住它的组头，只看它的上级链。
 */
function ancestorsInIndex(
  kind: "agent" | "department",
  id: number,
  model: ReturnType<typeof buildOrgIndex>,
  departments: OrgDepartment[],
): number[] | null {
  const tree = buildDepartmentTree(departments);
  const chainAbove = (departmentId: number) => {
    // 树的上级链已经把环断开了，走到根就停。
    const out: number[] = [];
    let parent = tree.parentOf.get(departmentId) ?? 0;
    while (parent > 0) {
      out.push(parent);
      parent = tree.parentOf.get(parent) ?? 0;
    }
    return out;
  };
  if (kind === "department") {
    return model.groups.some((g) => g.department.id === id)
      ? chainAbove(id)
      : null;
  }
  if (model.topRows.some((row) => row.agent.id === id)) return [];
  const group = model.groups.find((g) =>
    g.rows.some((row) => row.agent.id === id),
  );
  return group
    ? [group.department.id, ...chainAbove(group.department.id)]
    : null;
}
