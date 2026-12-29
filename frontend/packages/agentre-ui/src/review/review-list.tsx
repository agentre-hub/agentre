// 审阅列表页（共享）：
// - 标题行只留标题和「新建审阅」；状态筛选与项目筛选放同一行。
// - 分「等你处理 · N」（needsMe，含等待我回答的 agent 会话）与「其他 · N」两段，各按更新时间从新到旧；没有待处理时不分段。
// - 每行：状态图标、标题、「项目 · 交付人 · 第 N 轮 · 没看的清单条数 / 未解决讨论数」、agent 活动、非「我」审阅人头像、更新时间；
//   编号、分支、宿主、关联任务、附件数放在悬停提示里。
import { AlertCircle, GitPullRequestArrow, Plus, SearchX } from "lucide-react";
import * as React from "react";

import { ProjectScopePicker } from "../board/project-scope-picker";
import type { ProjectScope, ScopeProjectNode } from "../board/query-types";
import { useUiTranslation } from "../i18n";
import { type HostState, useHostState } from "../lib/host-state";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
import { Alert, AlertDescription } from "../ui/alert";
import { Button } from "../ui/button";
import { PageHeaderAction, usePageHeaderSlot } from "../ui/page-header-slot";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";
import { useTouch } from "../ui/touch";

import { WorkMark, useWorkText } from "./agent-work";
import { PersonAvatar, StatusIcon, personName, useHostLabel } from "./bits";
import { FailureText, useDescribeFailure } from "./failure";
import { NewReviewDialog } from "./new-review-dialog";
import type {
  AgentWork,
  ReviewNav,
  ReviewPorts,
  ReviewStatus,
  ReviewSummary,
} from "./types";
import { useLiveSessions, usePortsData } from "./use-ports-data";
import { collectWorkConversations, deriveWork, needsMe } from "./work";

type Filter = ReviewStatus | "all";
const FILTERS: Filter[] = [
  "all",
  "pending",
  "changes",
  "approved",
  "merged",
  "closed",
];

export interface ReviewListFilters {
  status: Filter;
  /** null = 全部项目。 */
  projectId: string | null;
}
const NO_FILTERS: ReviewListFilters = { status: "all", projectId: null };

export interface ReviewListPageProps {
  ports: ReviewPorts;
  nav: ReviewNav;
  /** 宿主顶栏已经画出页名（如网页端）时隐藏标题；提供了页头插槽的宿主不用传。 */
  hideTitle?: boolean;
  /** 宿主要在切页之后留住筛选时给；不给就由这一页自己记。 */
  filterState?: HostState<ReviewListFilters>;
  className?: string;
}

export function ReviewListPage({
  ports,
  nav,
  hideTitle,
  filterState,
  className,
}: ReviewListPageProps) {
  const { t } = useUiTranslation();
  const headerSlot = usePageHeaderSlot();
  const isTouch = useTouch();
  const describeFailure = useDescribeFailure(ports);
  const list = usePortsData(ports, () => ports.list(), []);
  const projects = usePortsData(ports, () => ports.projects(), []);
  const [filters, setFilters] = useHostState(filterState, NO_FILTERS);
  const { status: filter, projectId: selectedProjectId } = filters;
  const [creating, setCreating] = React.useState(false);

  const projectList = projects.data ?? [];
  const rows = React.useMemo(() => list.data ?? [], [list.data]);

  const conversations = React.useMemo(() => {
    const seen = new Set<string>();
    for (const r of rows) {
      for (const c of collectWorkConversations(r)) seen.add(c);
    }
    return [...seen];
  }, [rows]);
  const live = useLiveSessions(ports, conversations);

  const inScope = React.useMemo(
    () =>
      rows.filter(
        (r) => !selectedProjectId || r.project.id === selectedProjectId,
      ),
    [rows, selectedProjectId],
  );
  const shown = React.useMemo(
    () => inScope.filter((r) => filter === "all" || r.status === filter),
    [inScope, filter],
  );
  const count = (f: Filter) =>
    inScope.filter((r) => f === "all" || r.status === f).length;

  // ProjectScopePicker 接收数值 id，这里按项目列表 1-based 下标桥接 string sync id。
  const scopeProjects: ScopeProjectNode[] = projectList.map((p, idx) => ({
    id: idx + 1,
    name: p.name,
    depth: p.depth ?? 0,
    color: p.color,
    icon: p.icon,
    unfinished: rows.filter(
      (r) =>
        r.project.id === p.id && r.status !== "merged" && r.status !== "closed",
    ).length,
  }));
  const scopeIdx = selectedProjectId
    ? projectList.findIndex((p) => p.id === selectedProjectId) + 1
    : 0;
  const scope: ProjectScope =
    scopeIdx > 0 ? { kind: "project", projectId: scopeIdx } : { kind: "all" };

  const enriched = React.useMemo(() => {
    const byRecent = [...shown].sort((a, b) => b.updatedAt - a.updatedAt);
    return byRecent.map((r) => {
      const work = ports.liveSessions ? deriveWork(r, live) : (r.work ?? []);
      return { r, work, needsMe: needsMe(r, work) };
    });
  }, [shown, ports.liveSessions, live]);

  const needsMeRows = enriched.filter((e) => e.needsMe);
  const otherRows = enriched.filter((e) => !e.needsMe);
  const showSections = needsMeRows.length > 0;
  const [now] = React.useState(() => Date.now());

  return (
    <div
      data-testid="review-list-page"
      className={cn("flex min-h-0 min-w-0 flex-1 flex-col", className)}
    >
      {/* 标题行：只留标题和「新建审阅」；手机宿主用自己的页头画。 */}
      {headerSlot ? (
        headerSlot({
          title: t("review.title"),
          actions: (
            <PageHeaderAction
              data-testid="review-new"
              aria-label={t("review.newReview")}
              onClick={() => setCreating(true)}
            >
              <Plus aria-hidden="true" />
            </PageHeaderAction>
          ),
        })
      ) : (
        <header className="flex h-12 shrink-0 items-center justify-between gap-3 px-5">
          {hideTitle ? (
            <span />
          ) : (
            <h1 className="truncate text-base font-semibold tracking-normal">
              {t("review.title")}
            </h1>
          )}
          <Button
            type="button"
            size="sm"
            className="h-[30px] shrink-0 cursor-pointer"
            data-testid="review-new"
            onClick={() => setCreating(true)}
          >
            <Plus data-icon="inline-start" aria-hidden="true" />
            {t("review.newReview")}
          </Button>
        </header>
      )}

      {/* 状态筛选与项目筛选同一行 */}
      <div
        className={cn(
          "flex shrink-0 items-center gap-2",
          // 手机上一行放下：项目在前，状态胶囊横着滑到屏幕边。
          headerSlot
            ? "flex-row-reverse justify-end pb-1 pl-4"
            : "flex-wrap px-5 pb-2",
        )}
      >
        <div
          className={cn(
            "max-w-full overflow-x-auto",
            headerSlot && "scrollbar-none min-w-0 flex-1 pr-4",
          )}
        >
          <SegmentedControl
            className={headerSlot ? "gap-1.5" : undefined}
            value={filter}
            onValueChange={(v) =>
              setFilters({ ...filters, status: v as Filter })
            }
            aria-label={t("review.statusFilter")}
          >
            {FILTERS.map((f) => (
              <SegmentedControlItem
                key={f}
                value={f}
                data-testid={`review-filter-${f}`}
                className={cn(
                  "h-7 cursor-pointer gap-1.5 px-2.5 text-xs",
                  headerSlot &&
                    "group/chip px-0 data-[state=active]:bg-transparent data-[state=inactive]:hover:bg-transparent",
                )}
              >
                <FilterFace chip={Boolean(headerSlot)}>
                  {t(`review.status.${f}`)}
                  <span
                    className={cn(
                      "font-normal tabular-nums",
                      headerSlot
                        ? "text-xs"
                        : "font-mono text-2xs text-muted-foreground",
                    )}
                  >
                    {count(f)}
                  </span>
                </FilterFace>
              </SegmentedControlItem>
            ))}
          </SegmentedControl>
        </div>
        {headerSlot ? null : (
          <div className="min-w-2 flex-1 max-[720px]:hidden" />
        )}
        <ProjectScopePicker
          scope={scope}
          projects={scopeProjects}
          sheet={isTouch}
          // 胶囊前面的项目名不再上底色：一排里只有可切换的状态是块。
          className={
            headerSlot
              ? "max-w-[42%] shrink-0 bg-transparent px-0 hover:bg-transparent"
              : undefined
          }
          onScopeChange={(next) => {
            const picked =
              next.kind === "project" ? projectList[next.projectId - 1] : null;
            setFilters({ ...filters, projectId: picked?.id ?? null });
          }}
        />
      </div>

      {/* 列表内容 */}
      <div
        className={cn(
          "min-h-0 flex-1 overflow-y-auto pb-6",
          // 行自带 12px 内边距，手机上合起来正文落在 16px。
          headerSlot ? "px-1 pt-2" : "px-3",
        )}
      >
        {list.error ? (
          <div className="px-2 py-4">
            <Alert variant="destructive" data-testid="review-list-error">
              <AlertCircle aria-hidden="true" />
              <AlertDescription className="flex items-center justify-between gap-2">
                <FailureText failure={describeFailure(list.cause, "list")} />
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  data-testid="review-list-retry"
                  className="h-7 shrink-0 cursor-pointer text-2xs"
                  onClick={list.reload}
                >
                  {t("review.retry")}
                </Button>
              </AlertDescription>
            </Alert>
          </div>
        ) : list.data === null ? null : shown.length === 0 ? (
          <div
            data-testid="review-empty"
            className="flex w-full flex-col items-center justify-center gap-3 py-16 text-center"
          >
            {rows.length === 0 ? (
              <GitPullRequestArrow
                className="size-6 text-decorative-foreground"
                aria-hidden="true"
              />
            ) : (
              <SearchX
                className="size-6 text-decorative-foreground"
                aria-hidden="true"
              />
            )}
            <p className="text-xs text-muted-foreground">
              {rows.length === 0
                ? t("review.empty.none")
                : t("review.empty.noMatches")}
            </p>
            {rows.length === 0 ? (
              <Button
                type="button"
                size="sm"
                className="cursor-pointer"
                onClick={() => setCreating(true)}
              >
                {t("review.newReview")}
              </Button>
            ) : (
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="cursor-pointer"
                onClick={() => setFilters(NO_FILTERS)}
              >
                {t("review.empty.clear")}
              </Button>
            )}
          </div>
        ) : showSections ? (
          <div className="flex flex-col gap-5">
            <section data-testid="review-group-needs-me">
              <h2 className="mb-1 px-3 text-xs font-medium text-muted-foreground">
                {t("review.list.needsMe")} · {needsMeRows.length}
              </h2>
              <ul role="list" className="flex flex-col gap-0.5">
                {needsMeRows.map((e) => (
                  <ReviewRow
                    key={e.r.id}
                    r={e.r}
                    workList={e.work}
                    isNeedsMe={e.needsMe}
                    now={now}
                    onOpen={() => nav.toDetail(e.r.id)}
                  />
                ))}
              </ul>
            </section>
            {otherRows.length > 0 ? (
              <section data-testid="review-group-other">
                <h2 className="mb-1 px-3 text-xs font-medium text-muted-foreground">
                  {t("review.list.other")} · {otherRows.length}
                </h2>
                <ul role="list" className="flex flex-col gap-0.5">
                  {otherRows.map((e) => (
                    <ReviewRow
                      key={e.r.id}
                      r={e.r}
                      workList={e.work}
                      isNeedsMe={e.needsMe}
                      now={now}
                      onOpen={() => nav.toDetail(e.r.id)}
                    />
                  ))}
                </ul>
              </section>
            ) : null}
          </div>
        ) : (
          <ul role="list" className="flex flex-col gap-0.5">
            {enriched.map((e) => (
              <ReviewRow
                key={e.r.id}
                r={e.r}
                workList={e.work}
                isNeedsMe={e.needsMe}
                now={now}
                onOpen={() => nav.toDetail(e.r.id)}
              />
            ))}
          </ul>
        )}
      </div>

      <NewReviewDialog
        open={creating}
        onOpenChange={setCreating}
        ports={ports}
        defaultProjectId={selectedProjectId ?? undefined}
        onCreated={(id) => nav.toDetail(id)}
      />
    </div>
  );
}

/** 手机上筛选项的样子：看得见的是 32px 胶囊，按钮本身留足 44px。 */
function FilterFace({
  chip,
  children,
}: {
  chip: boolean;
  children: React.ReactNode;
}) {
  if (!chip) return <>{children}</>;
  return (
    <span className="inline-flex h-8 items-center gap-1 rounded-full bg-field-fill px-3 text-sm font-normal text-muted-foreground group-data-[state=active]/chip:bg-primary-soft group-data-[state=active]/chip:font-medium group-data-[state=active]/chip:text-primary-text">
      {children}
    </span>
  );
}

function ReviewRow({
  r,
  workList,
  isNeedsMe,
  now,
  onOpen,
}: {
  r: ReviewSummary;
  workList: readonly AgentWork[];
  isNeedsMe: boolean;
  now: number;
  onOpen: () => void;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const hostLabel = useHostLabel();
  const workText = useWorkText();

  const author =
    r.origin.kind === "session"
      ? personName(r.origin.agent, t("review.me"))
      : r.origin.kind === "agent"
        ? personName(r.origin.agent, t("review.me"))
        : t("review.me");

  const metaParts: string[] = [
    r.project.name,
    author,
    t("review.round", { n: r.round }),
  ];
  const progressParts: string[] = [];
  if ((r.unreviewedChecklist ?? 0) > 0) {
    progressParts.push(
      t("review.list.unreviewed", { count: r.unreviewedChecklist! }),
    );
  }
  if (r.unresolved > 0) {
    progressParts.push(t("review.list.discussions", { count: r.unresolved }));
  }
  if (progressParts.length > 0) {
    metaParts.push(progressParts.join(" / "));
  }

  const work = workList.find((w) => w.state === "waiting") ?? workList[0];
  const agentReviewers = r.reviewers.filter((p) => p.kind === "agent");

  // 悬停提示补充：编号、分支、宿主、关联任务、附件数。
  const tipParts: string[] = [
    r.number !== undefined ? `#${r.number} ${r.title}` : r.title,
  ];
  if (r.code) tipParts.push(`${r.code.source} → ${r.code.base}`);
  if (r.code && r.host) tipParts.push(hostLabel(r.host));
  if (r.task) {
    tipParts.push(
      r.task.number !== undefined
        ? `#${r.task.number} ${r.task.title}`
        : r.task.title,
    );
  }
  if ((r.deliverable?.totalAttachments ?? 0) > 0) {
    tipParts.push(
      t("review.deliverable.summaryAttachments", {
        count: r.deliverable!.totalAttachments,
      }),
    );
  }

  return (
    <li>
      <button
        type="button"
        data-testid="review-row"
        data-review-id={r.id}
        data-needs-me={isNeedsMe ? "true" : "false"}
        title={tipParts.join(" · ")}
        onClick={onOpen}
        className={cn(
          "group/row flex w-full cursor-pointer items-center gap-3 rounded-lg px-3 py-2.5 text-left transition-colors hover:bg-accent/60 hover:on-accent focus-visible:focus-outline",
          isTouch && "min-h-11",
        )}
      >
        <StatusIcon status={r.status} />
        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
          <span
            className={cn(
              "truncate text-sm text-foreground",
              isNeedsMe && "font-medium",
            )}
          >
            {r.title}
          </span>
          <span className="truncate text-xs text-muted-foreground">
            {metaParts.join(" · ")}
          </span>
        </span>
        {work ? (
          <span
            data-testid="review-row-work"
            data-state={work.state}
            className={cn(
              "inline-flex shrink-0 items-center gap-1.5 text-xs max-[640px]:[&>span:last-child]:hidden",
              work.state === "waiting"
                ? "text-status-waiting-text"
                : "text-muted-foreground",
            )}
          >
            <WorkMark w={work} className="size-3.5" />
            <span>
              {work.agent.name} {workText(work)}
            </span>
          </span>
        ) : null}
        {agentReviewers.length > 0 ? (
          <span className="flex shrink-0 items-center gap-1">
            {agentReviewers.map((rev) => (
              <span
                key={rev.id}
                data-testid="review-row-reviewer-avatar"
                title={t("review.labelValue", {
                  label: t("review.reviewer"),
                  value: rev.name,
                })}
                className="flex shrink-0 items-center"
              >
                <PersonAvatar
                  person={rev}
                  className="size-5 rounded-[5px] text-2xs"
                />
              </span>
            ))}
          </span>
        ) : null}
        <span
          className={cn(
            "shrink-0 text-right text-xs text-muted-foreground",
            // 桌面给时间一列定宽；手机上省下来的宽度给第二行。
            !isTouch && "w-20",
          )}
        >
          {formatRelativeTime(r.updatedAt, now, t)}
        </span>
      </button>
    </li>
  );
}
