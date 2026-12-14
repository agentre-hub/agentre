// 审阅列表页（共享）：60px 标题行（标题 + 计数 / 项目范围 / 新建审阅）+ 状态筛选行 + 列表。
import {
  AlertCircle,
  GitPullRequestArrow,
  MessageSquare,
  Plus,
  SearchX,
} from "lucide-react";
import * as React from "react";

import { ProjectScopePicker } from "../board/project-scope-picker";
import type { ProjectScope, ScopeProjectNode } from "../board/query-types";
import { useUiTranslation } from "../i18n";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
import { ProjectGlyph } from "../session-index/project-glyph";
import { Alert, AlertDescription } from "../ui/alert";
import { Button } from "../ui/button";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";

import {
  BranchPair,
  HostChip,
  PersonAvatar,
  StatusIcon,
  TaskChip,
} from "./bits";
import { NewReviewDialog } from "./new-review-dialog";
import type {
  ReviewNav,
  ReviewPorts,
  ReviewStatus,
  ReviewSummary,
} from "./types";
import { usePortsData } from "./use-ports-data";

type Filter = ReviewStatus | "all";
const FILTERS: Filter[] = [
  "all",
  "pending",
  "changes",
  "approved",
  "merged",
  "closed",
];

export interface ReviewListPageProps {
  ports: ReviewPorts;
  nav: ReviewNav;
  /** 宿主顶栏已经画出页名（如网页端）时隐藏标题，仅保留计数。 */
  hideTitle?: boolean;
  className?: string;
}

export function ReviewListPage({
  ports,
  nav,
  hideTitle,
  className,
}: ReviewListPageProps) {
  const { t } = useUiTranslation();
  const list = usePortsData(ports, () => ports.list(), []);
  const projects = usePortsData(ports, () => ports.projects(), []);
  const [selectedProjectId, setSelectedProjectId] = React.useState<
    string | null
  >(null);
  const [filter, setFilter] = React.useState<Filter>("all");
  const [creating, setCreating] = React.useState(false);

  const projectList = projects.data ?? [];
  const rows = list.data ?? [];
  const inScope = rows.filter(
    (r) => !selectedProjectId || r.project.id === selectedProjectId,
  );
  const shown = inScope.filter((r) => filter === "all" || r.status === filter);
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

  const mine = rows.filter((r) => r.needsMe).length;
  const open = rows.filter(
    (r) => r.status !== "merged" && r.status !== "closed",
  ).length;
  const [now] = React.useState(() => Date.now());

  return (
    <div
      data-testid="review-list-page"
      className={cn("flex min-h-0 min-w-0 flex-1 flex-col", className)}
    >
      <header className="flex min-h-[60px] shrink-0 flex-wrap items-center gap-3 px-5 py-3 min-[861px]:h-[60px] min-[861px]:flex-nowrap min-[861px]:py-0">
        <div className="flex min-w-0 flex-col gap-0.5">
          {hideTitle ? null : (
            <h1 className="truncate text-base font-semibold tracking-normal">
              {t("review.title")}
            </h1>
          )}
          <p className="truncate text-2xs text-muted-foreground">
            {t("review.summary", { mine, open })}
          </p>
        </div>
        <div className="min-w-0 flex-1 max-[860px]:hidden" />
        <ProjectScopePicker
          scope={scope}
          projects={scopeProjects}
          onScopeChange={(next) => {
            if (next.kind === "project") {
              const p = projectList[next.projectId - 1];
              setSelectedProjectId(p?.id ?? null);
            } else {
              setSelectedProjectId(null);
            }
          }}
          className="max-[860px]:order-last max-[860px]:w-full max-[860px]:max-w-none"
        />
        <div className="min-w-0 flex-1 max-[860px]:hidden" />
        <Button
          type="button"
          size="sm"
          className="h-[30px] cursor-pointer max-[860px]:ml-auto"
          data-testid="review-new"
          onClick={() => setCreating(true)}
        >
          <Plus data-icon="inline-start" aria-hidden="true" />
          {t("review.newReview")}
        </Button>
      </header>

      <div className="flex min-h-12 shrink-0 items-center gap-2 overflow-x-auto px-5 py-2">
        <SegmentedControl
          value={filter}
          onValueChange={(v) => setFilter(v as Filter)}
          aria-label={t("review.statusFilter")}
        >
          {FILTERS.map((f) => (
            <SegmentedControlItem
              key={f}
              value={f}
              data-testid={`review-filter-${f}`}
              className="h-7 cursor-pointer gap-1.5 px-2.5 text-xs"
            >
              {t(`review.status.${f}`)}
              <span className="font-mono text-3xs font-normal text-muted-foreground tabular-nums">
                {count(f)}
              </span>
            </SegmentedControlItem>
          ))}
        </SegmentedControl>
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto px-3 pb-4">
        {list.error ? (
          <div className="px-2 py-4">
            <Alert variant="destructive" data-testid="review-list-error">
              <AlertCircle aria-hidden="true" />
              <AlertDescription className="flex items-center justify-between gap-2">
                <span data-selectable-text="true">{list.error}</span>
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
                onClick={() => {
                  setFilter("all");
                  setSelectedProjectId(null);
                }}
              >
                {t("review.empty.clear")}
              </Button>
            )}
          </div>
        ) : (
          <ul role="list" className="flex flex-col gap-0.5">
            {shown.map((r) => (
              <ReviewRow
                key={r.id}
                r={r}
                now={now}
                onOpen={() => nav.toDetail(r.id)}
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

function ReviewRow({
  r,
  now,
  onOpen,
}: {
  r: ReviewSummary;
  now: number;
  onOpen: () => void;
}) {
  const { t } = useUiTranslation();
  const primaryReviewer = r.reviewers[0] ?? { kind: "me" as const };
  const reviewerName = r.reviewers
    .map((p) => (p.kind === "me" ? t("review.me") : p.name))
    .join("、");
  return (
    <li>
      <button
        type="button"
        data-testid="review-row"
        data-review-id={r.id}
        onClick={onOpen}
        className="group/row flex w-full cursor-pointer items-center gap-3 rounded-lg px-3 py-2.5 text-left transition-colors hover:bg-accent/60 hover:on-accent focus-visible:focus-outline"
      >
        <StatusIcon status={r.status} />
        <span className="flex min-w-0 flex-1 flex-col gap-1">
          <span className="flex min-w-0 items-baseline gap-2">
            <span
              className={cn(
                "truncate text-sm font-medium",
                r.needsMe && "font-semibold",
              )}
            >
              {r.title}
            </span>
            {r.number != null ? (
              <span className="shrink-0 font-mono text-3xs text-muted-foreground">
                #{r.number}
              </span>
            ) : null}
            {r.needsMe ? (
              <span
                aria-label={t("review.navBadge", { count: 1 })}
                className="size-1.5 shrink-0 self-center rounded-full bg-primary"
              />
            ) : null}
          </span>
          <span className="flex min-w-0 items-center gap-2 text-2xs text-muted-foreground">
            <span className="inline-flex min-w-0 shrink-0 items-center gap-1">
              <ProjectGlyph
                project={{
                  name: r.project.name,
                  color: r.project.color,
                  icon: r.project.icon,
                }}
                className="size-3.5 shrink-0 rounded-[4px]"
              />
              <span className="truncate">{r.project.name}</span>
            </span>
            {r.code ? (
              <BranchPair source={r.code.source} base={r.code.base} />
            ) : null}
            <span className="shrink-0">
              {t(`review.status.${r.status}`)} ·{" "}
              {t("review.round", { n: r.round })}
            </span>
            {r.task ? <TaskChip task={r.task} /> : null}
          </span>
        </span>
        {r.unresolved > 0 ? (
          <span
            className="inline-flex shrink-0 items-center gap-1 font-mono text-2xs text-muted-foreground"
            title={t("review.unresolved", { count: r.unresolved })}
          >
            <MessageSquare className="size-3.5" aria-hidden="true" />
            {r.unresolved}
          </span>
        ) : null}
        {r.host ? (
          <HostChip host={r.host} className="max-[960px]:hidden" />
        ) : null}
        <span
          title={`${t("review.reviewer")}: ${reviewerName}`}
          className="shrink-0"
        >
          <PersonAvatar person={primaryReviewer} />
        </span>
        <span className="w-16 shrink-0 text-right text-2xs text-muted-foreground">
          {formatRelativeTime(r.updatedAt, now, t)}
        </span>
      </button>
    </li>
  );
}
