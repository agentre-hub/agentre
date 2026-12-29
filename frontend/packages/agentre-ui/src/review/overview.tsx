// 「概览」页签：左边时间线，末尾是状态框与「写意见」；右边信息栏（审阅者、来源、任务、项目与宿主）。
// 窄处（< @4xl）信息栏排到时间线下面；正在看上方时来新动态不动滚动位置，底部浮「N 条新动态」。
import {
  ArrowDown,
  Check,
  CircleDot,
  FilePen,
  GitMerge,
  ListChecks,
  MessageCircle,
  MessageSquare,
  Plus,
  SquareKanban,
  X,
  XCircle,
  type LucideIcon,
} from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { ProjectGlyph } from "../session-index/project-glyph";
import { Button } from "../ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import { useTouch } from "../ui/touch";

import { WorkMark, authorWork, useWorkText } from "./agent-work";
import {
  HostChip,
  PersonAvatar,
  PersonChip,
  notifyDelivery,
  personName,
} from "./bits";
import { checklistCounts } from "./checklist-rows";
import { ReviewConversation } from "./conversation";
import { useDescribeFailure } from "./failure";
import { MentionContext } from "./mentions";
import {
  ActionNotice,
  MergeButton,
  Outcome,
  SubmitForm,
  type MergeState,
  type ReadyState,
  type SubmitState,
} from "./submit-panel";
import type { ThreadUi } from "./thread";
import { samePerson } from "./timeline";
import { TOUCH_ICON_BUTTON } from "./touch-classes";
import type {
  ActionResult,
  AgentWork,
  LiveSessionsMap,
  Person,
  ReviewDetail,
  ReviewFailure,
  ReviewNav,
  ReviewPorts,
  WithdrawResult,
} from "./types";

function countIncomingUpdates(r: ReviewDetail): number {
  const mine = (p: Person) => p.kind === "me";
  return (
    r.timeline.filter((e) => !mine(e.actor)).length +
    r.threads.reduce(
      (n, th) =>
        n + (th.draft ? 0 : th.messages.filter((m) => !mine(m.author)).length),
      0,
    )
  );
}

/** 正在看上面时别人加了新动态：不动滚动位置，底部浮一颗按钮；自己发的、已经在底部的不提示。 */
function useNews(
  scroller: React.RefObject<HTMLDivElement | null>,
  r: ReviewDetail,
) {
  const total = countIncomingUpdates(r);
  const [seen, setSeen] = React.useState(total);
  const count = Math.max(0, total - seen);

  const atEnd = React.useCallback(() => {
    const el = scroller.current;
    const end = el?.querySelector('[data-testid="review-status-box"]');
    if (!el || !end) return false;
    const endRect = end.getBoundingClientRect();
    const elRect = el.getBoundingClientRect();
    // 布局未测量（jsdom 默认 0x0）时视作在底部，除非测试显式 mock 了 rect。
    if (elRect.height === 0 && endRect.height === 0) return true;
    return endRect.top < elRect.bottom;
  }, [scroller]);

  React.useEffect(() => {
    const el = scroller.current;
    if (!el) return;
    const clear = () => {
      if (atEnd()) setSeen(total);
    };
    clear();
    el.addEventListener("scroll", clear, { passive: true });
    return () => el.removeEventListener("scroll", clear);
  }, [scroller, atEnd, total]);

  const jump = () => {
    const reduced =
      typeof window !== "undefined" &&
      typeof window.matchMedia === "function" &&
      window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    scroller.current
      ?.querySelector('[data-testid="review-status-box"]')
      ?.scrollIntoView({
        block: "end",
        behavior: reduced ? "auto" : "smooth",
      });
    setSeen(total);
  };

  return { count, jump };
}

export interface ReviewOverviewProps {
  r: ReviewDetail;
  ports: ReviewPorts;
  nav: ReviewNav;
  ui: ThreadUi;
  s: SubmitState;
  m: MergeState;
  ready?: ReadyState;
  work?: readonly AgentWork[];
  live?: LiveSessionsMap;
  actionError?: ReviewFailure | null;
  onActionError?: (failure: ReviewFailure | null) => void;
  onOpenFile: (name: string) => void;
  onOpenThread: (threadId: string) => void;
  onOpenChecklist: (itemId?: string) => void;
}

export function ReviewOverview({
  r,
  ports,
  nav,
  ui,
  s,
  m,
  ready,
  work,
  live,
  actionError,
  onActionError,
  onOpenFile,
  onOpenThread,
  onOpenChecklist,
}: ReviewOverviewProps) {
  const { t } = useUiTranslation();
  const open = r.status !== "merged" && r.status !== "closed";
  const scroller = React.useRef<HTMLDivElement>(null);
  const news = useNews(scroller, r);
  const activeWork = work ?? r.work ?? [];

  const restore = (restored: WithdrawResult) => {
    const body = typeof restored === "string" ? restored : restored.body;
    const atts =
      typeof restored === "string" ? undefined : restored.attachments;
    if (body) {
      s.setSummary((v) => (v.trim() ? `${body}\n${v}` : body));
    }
    if (atts && atts.length > 0) {
      s.setAttachments((prev) => [...atts, ...prev]);
    }
    window.setTimeout(
      () =>
        scroller.current
          ?.querySelector<HTMLTextAreaElement>(
            '[data-testid="review-composer"] textarea',
          )
          ?.focus(),
      0,
    );
  };

  const showThread = (id: string) => {
    const reduced =
      typeof window !== "undefined" &&
      typeof window.matchMedia === "function" &&
      window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    const escaped =
      typeof CSS !== "undefined" && typeof CSS.escape === "function"
        ? CSS.escape(id)
        : id;
    document
      .querySelector(
        `[data-testid="conversation-thread"][data-thread-id="${escaped}"]`,
      )
      ?.scrollIntoView({
        block: "start",
        behavior: reduced ? "auto" : "smooth",
      });
  };

  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
      <div
        ref={scroller}
        data-testid="review-overview"
        className="@container min-h-0 flex-1 overflow-y-auto px-4 pt-4 pb-12 sm:px-5"
      >
        <div className="flex max-w-[84rem] flex-col gap-8 @4xl:flex-row">
          <div className="min-w-0 flex-1 @3xl:pl-14">
            <ReviewConversation
              review={r}
              ports={ports}
              work={activeWork}
              live={live}
              nav={nav}
              ui={ui}
              onRestoreDraft={restore}
              onActionError={onActionError}
              onOpenFile={onOpenFile}
              onOpenThread={onOpenThread}
              onOpenChecklist={onOpenChecklist}
            />
            <StatusBox
              r={r}
              m={m}
              ready={ready}
              actionError={actionError}
              onOpenThread={showThread}
              onOpenChecklist={onOpenChecklist}
            />
            {open ? (
              <section
                id="review-composer"
                data-testid="review-composer"
                className="relative mt-5"
              >
                <span className="absolute top-0 -left-14 hidden @3xl:block">
                  <PersonAvatar
                    person={{ kind: "me" }}
                    size="sm"
                    className="size-10 rounded-lg text-sm"
                  />
                </span>
                <SubmitForm
                  inline
                  r={r}
                  s={s}
                  work={activeWork}
                  onJump={onOpenThread}
                  onJumpChecklist={onOpenChecklist}
                  onClose={() => {}}
                />
              </section>
            ) : null}
          </div>
          <Sidebar
            r={r}
            ports={ports}
            nav={nav}
            work={activeWork}
            onActionError={onActionError}
          />
        </div>
      </div>
      {news.count > 0 ? (
        <Button
          type="button"
          size="sm"
          data-testid="review-news"
          onClick={news.jump}
          className="absolute bottom-4 left-1/2 h-8 -translate-x-1/2 cursor-pointer rounded-full px-4 text-xs shadow-overlay"
        >
          {t("review.work.news", { count: news.count })}
          <ArrowDown data-icon="inline-end" aria-hidden="true" />
        </Button>
      ) : null}
    </div>
  );
}

function formatPendingTitle(
  r: ReviewDetail,
  t: ReturnType<typeof useUiTranslation>["t"],
  lang: string,
): string {
  const hasVerdict = (p: Person) => {
    if (
      r.timeline.some(
        (e) =>
          e.kind === "submitted" &&
          e.round === r.round &&
          samePerson(e.actor, p),
      )
    ) {
      return true;
    }
    if (p.kind === "agent" && r.reviewerVerdicts?.[p.id]?.round === r.round) {
      return true;
    }
    return false;
  };

  const waiting: Person[] = [];
  for (const p of r.reviewers) {
    if (waiting.some((x) => samePerson(x, p))) continue;
    if (!hasVerdict(p)) waiting.push(p);
  }
  const effective = waiting.length > 0 ? waiting : r.reviewers;
  const meWaiting = effective.some((p) => p.kind === "me");
  const agentNames = effective.flatMap((p) =>
    p.kind === "agent" ? [p.name] : [],
  );

  if (meWaiting && agentNames.length === 0) {
    return t("review.box.waitMe");
  }
  const isZh = lang.toLowerCase().startsWith("zh");
  const joinNames = (names: string[]) => {
    if (names.length <= 1) return names[0] ?? "";
    if (isZh) return names.join("、");
    if (names.length === 2) return `${names[0]} and ${names[1]}`;
    return `${names.slice(0, -1).join(", ")}, and ${names[names.length - 1]}`;
  };

  if (meWaiting) {
    return t("review.box.waitMeAnd", { names: joinNames(agentNames) });
  }
  return t("review.box.waitAgent", { name: joinNames(agentNames) });
}

/** 合并框那一块：现在是什么状态、还差什么、下一步按哪里。 */
function StatusBox({
  r,
  m,
  ready,
  actionError,
  onOpenThread,
  onOpenChecklist,
}: {
  r: ReviewDetail;
  m: MergeState;
  ready?: ReadyState;
  actionError?: ReviewFailure | null;
  onOpenThread: (id: string) => void;
  onOpenChecklist: (id?: string) => void;
}) {
  const { t, i18n } = useUiTranslation();
  const unresolved = r.threads.filter((x) => !x.resolved && !x.draft);
  const counts = checklistCounts(r.checklist ?? []);
  const author =
    r.origin.kind === "me" ? "" : personName(r.origin.agent, t("review.me"));
  const closed = r.status === "merged" || r.status === "closed";
  const staleApproval =
    r.status === "approved" && Boolean(r.code) && (r.newCommitsCount ?? 0) > 0;

  const head: { icon: LucideIcon; tone: string; title: string } =
    r.status === "merged"
      ? {
          icon: GitMerge,
          tone: "bg-primary text-primary-foreground",
          title: t("review.merge.done", { base: r.code?.base ?? "" }),
        }
      : r.status === "closed"
        ? {
            icon: XCircle,
            tone: "bg-secondary text-muted-foreground",
            title: t("review.box.closed"),
          }
        : r.status === "approved"
          ? {
              icon: Check,
              tone: "bg-status-running-bg text-status-running-text",
              title:
                r.code && !staleApproval
                  ? t("review.box.approvedCode")
                  : t("review.box.approved"),
            }
          : r.status === "changes"
            ? {
                icon: FilePen,
                tone: "bg-status-waiting-bg text-status-waiting-text",
                title: author
                  ? t("review.box.changesBy", { name: author })
                  : t("review.box.changes"),
              }
            : {
                icon: CircleDot,
                tone: "bg-primary/12 text-primary-text",
                title: formatPendingTitle(r, t, i18n.language || "en"),
              };

  const Icon = head.icon;

  return (
    <section data-testid="review-status-box" className="relative mt-1">
      <span
        className={cn(
          "absolute top-0 -left-14 hidden size-10 items-center justify-center rounded-lg @3xl:flex",
          head.tone,
        )}
      >
        <Icon className="size-5" aria-hidden="true" />
      </span>
      <div className="rounded-lg bg-field-fill p-4">
        <p className="flex items-center gap-2 text-sm font-semibold">
          <Icon className="size-4 @3xl:hidden" aria-hidden="true" />
          {head.title}
        </p>
        {closed ? (
          // 已合并 / 已关闭：输入框的位置改为显示由谁、什么时候收的尾。
          <div className="mt-2">
            <Outcome r={r} />
          </div>
        ) : (
          <ul className="mt-2 flex flex-col gap-1.5 text-sm">
            {r.threads.some((x) => !x.draft) ? (
              <BoxRow
                icon={unresolved.length > 0 ? MessageSquare : Check}
                ok={unresolved.length === 0}
                action={
                  unresolved.length > 0 ? t("review.box.view") : undefined
                }
                onAction={() => onOpenThread(unresolved[0].id)}
              >
                {unresolved.length > 0
                  ? t("review.box.unresolved", { count: unresolved.length })
                  : t("review.box.allResolved")}
              </BoxRow>
            ) : null}
            {(r.checklist?.length ?? 0) > 0 ? (
              <BoxRow
                icon={
                  counts.unreviewed + counts.changes > 0 ? ListChecks : Check
                }
                ok={counts.unreviewed + counts.changes === 0}
                action={t("review.box.view")}
                onAction={() => onOpenChecklist()}
              >
                {t("review.labelValue", {
                  label: t("review.checklist.title"),
                  value: t("review.checklist.counts", counts),
                })}
              </BoxRow>
            ) : null}
          </ul>
        )}
        {r.status === "approved" && r.code ? (
          <div className="mt-3">
            <MergeButton m={m} disabled={staleApproval} />
          </div>
        ) : null}
        <ActionNotice
          r={r}
          m={m}
          ready={ready}
          actionError={actionError}
          className="mt-3 px-0 pb-0"
        />
      </div>
    </section>
  );
}

function BoxRow({
  icon: Icon,
  ok,
  children,
  action,
  onAction,
}: {
  icon: LucideIcon;
  ok: boolean;
  children: React.ReactNode;
  action?: string;
  onAction?: () => void;
}) {
  const isTouch = useTouch();
  return (
    <li className="flex items-center gap-2 text-muted-foreground">
      <Icon
        className={cn("size-4 shrink-0", ok && "text-status-running-text")}
        aria-hidden="true"
      />
      <span className="min-w-0">{children}</span>
      {action ? (
        <button
          type="button"
          onClick={onAction}
          className={cn(
            "shrink-0 cursor-pointer rounded text-primary-text hover:underline focus-visible:focus-outline",
            isTouch && "min-h-11 min-w-11 px-2",
          )}
        >
          {action}
        </button>
      ) : null}
    </li>
  );
}

/** 每位审阅人这一轮的结论；「＋」请 agent 来审，移开还没给结论的。 */
function Reviewers({
  r,
  ports,
  work,
  onActionError,
}: {
  r: ReviewDetail;
  ports: ReviewPorts;
  work: readonly AgentWork[];
  onActionError?: (failure: ReviewFailure | null) => void;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const { agents, authorId } = React.useContext(MentionContext);
  const workText = useWorkText();
  const describeFailure = useDescribeFailure(ports);
  const [pendingIds, setPendingIds] = React.useState<Set<string>>(
    () => new Set(),
  );
  const open = r.status !== "merged" && r.status !== "closed";
  const people = r.reviewers;
  const candidates = agents.filter(
    (a) => a.id !== authorId && !people.some((p) => samePerson(p, a)),
  );

  const handleSetReviewer = (agentId: string, on: boolean) => {
    if (pendingIds.has(agentId)) return;
    setPendingIds((prev) => new Set(prev).add(agentId));
    onActionError?.(null);
    const clear = () =>
      setPendingIds((prev) => {
        const next = new Set(prev);
        next.delete(agentId);
        return next;
      });
    let req: Promise<void | ActionResult>;
    try {
      req = Promise.resolve(ports.setReviewer(r.id, agentId, on));
    } catch (err) {
      clear();
      onActionError?.(
        describeFailure(err, on ? "addReviewer" : "removeReviewer"),
      );
      return;
    }
    const done = (res: void | ActionResult) => {
      clear();
      if (res) notifyDelivery(res.delivery, t);
    };
    void req.then(done, (err: unknown) => {
      clear();
      onActionError?.(
        describeFailure(err, on ? "addReviewer" : "removeReviewer"),
      );
    });
  };

  return (
    <section data-testid="review-reviewers">
      <div
        className={cn(
          "mb-1 flex h-6 items-center justify-between",
          isTouch && "h-11",
        )}
      >
        <h2 className="text-xs font-semibold text-muted-foreground">
          {t("review.reviewer")}
        </h2>
        {open && candidates.length > 0 ? (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                data-testid="reviewer-add"
                disabled={pendingIds.size > 0}
                aria-label={t("review.mention.add")}
                title={t("review.mention.add")}
                className={cn(
                  "cursor-pointer text-muted-foreground hover:text-foreground",
                  isTouch && TOUCH_ICON_BUTTON,
                )}
              >
                <Plus aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              {candidates.map((a) => (
                <DropdownMenuItem
                  key={a.id}
                  data-testid={`reviewer-add-${a.id}`}
                  disabled={pendingIds.has(a.id)}
                  onSelect={() => handleSetReviewer(a.id, true)}
                >
                  <PersonChip person={a} className="text-sm" />
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>
        ) : null}
      </div>
      <ul className="flex flex-col gap-1.5">
        {people.map((p) => {
          const verdict = [...r.timeline]
            .reverse()
            .find(
              (e) =>
                e.kind === "submitted" &&
                e.round === r.round &&
                samePerson(e.actor, p),
            );
          const w =
            p.kind === "agent"
              ? work.find((x) => x.role === "review" && x.agent.id === p.id)
              : undefined;
          const state =
            verdict?.kind === "submitted"
              ? verdict.verdict
              : p.kind === "agent" &&
                  r.reviewerVerdicts?.[p.id]?.round === r.round
                ? r.reviewerVerdicts[p.id].verdict
                : null;
          const label = w
            ? workText(w)
            : state === "approve"
              ? t("review.status.approved")
              : state === "changes"
                ? t("review.status.changes")
                : t("review.mention.none");

          return (
            <li
              key={p.kind === "me" ? "me" : p.id}
              data-testid="reviewer-row"
              data-state={w ? w.state : (state ?? "none")}
              className={cn(
                "group/rv flex min-h-6 items-center gap-2",
                isTouch && "min-h-11",
              )}
            >
              <PersonChip person={p} className="text-sm" />
              <span title={label} className="inline-flex shrink-0 items-center">
                {w ? (
                  <span data-testid="review-agent-busy">
                    <WorkMark w={w} />
                  </span>
                ) : state === "approve" ? (
                  <Check
                    className="size-4 text-status-running-text"
                    aria-hidden="true"
                  />
                ) : state === "changes" ? (
                  <FilePen
                    className="size-4 text-status-waiting-text"
                    aria-hidden="true"
                  />
                ) : (
                  <CircleDot
                    className="size-4 text-muted-foreground"
                    aria-hidden="true"
                  />
                )}
                <span className="sr-only">{label}</span>
              </span>
              {open && p.kind === "agent" && !state && people.length > 1 ? (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  data-testid={`reviewer-remove-${p.id}`}
                  disabled={pendingIds.has(p.id)}
                  aria-label={t("review.mention.remove", { name: p.name })}
                  title={t("review.mention.remove", { name: p.name })}
                  onClick={() => handleSetReviewer(p.id, false)}
                  className={cn(
                    "ml-auto cursor-pointer text-muted-foreground opacity-0 group-hover/rv:opacity-100 hover:text-foreground focus-visible:opacity-100",
                    // 手指没有悬停：不常显就没人知道能移开。
                    isTouch && cn("opacity-100", TOUCH_ICON_BUTTON),
                  )}
                >
                  <X aria-hidden="true" />
                </Button>
              ) : null}
            </li>
          );
        })}
      </ul>
    </section>
  );
}

function Sidebar({
  r,
  ports,
  nav,
  work,
  onActionError,
}: {
  r: ReviewDetail;
  ports: ReviewPorts;
  nav: ReviewNav;
  work: readonly AgentWork[];
  onActionError?: (failure: ReviewFailure | null) => void;
}) {
  const { t } = useUiTranslation();
  const session = r.origin.kind === "session" ? r.origin : null;
  const fixWork = authorWork(work);

  return (
    <aside
      data-testid="review-sidebar"
      className="grid shrink-0 grid-cols-2 content-start gap-5 text-sm @4xl:flex @4xl:w-60 @4xl:flex-col"
    >
      <Reviewers
        r={r}
        ports={ports}
        work={work}
        onActionError={onActionError}
      />
      <Field label={t("review.box.author")}>
        <PersonChip
          person={r.origin.kind === "me" ? { kind: "me" } : r.origin.agent}
          className="text-sm"
        />
        {fixWork ? <WorkMark w={fixWork} /> : null}
      </Field>
      {session && nav.openSession ? (
        <Field label={t("review.origin")}>
          <SideLink
            testId="review-origin-session"
            icon={MessageCircle}
            title={session.title}
            onClick={() => nav.openSession!(session.sessionId, session)}
          >
            <span className="line-clamp-2 break-words">{session.title}</span>
          </SideLink>
        </Field>
      ) : null}
      {r.task ? (
        <Field label={t("review.task.label")}>
          <SideLink
            testId="review-task-chip"
            icon={SquareKanban}
            taskId={r.task.id}
            title={t("review.task.chipTitle", { title: r.task.title })}
            onClick={nav.openTask ? () => nav.openTask!(r.task!.id) : undefined}
          >
            {r.task.number !== undefined ? `#${r.task.number} ` : ""}
            {r.task.title}
          </SideLink>
          <span className="w-full pl-6 text-xs text-muted-foreground">
            {t(`board.stages.${r.task.stage}`)}
          </span>
        </Field>
      ) : null}
      <Field label={t("review.infoProject")}>
        <ProjectGlyph
          project={{
            name: r.project.name,
            color: r.project.color,
            icon: r.project.icon,
          }}
          className="size-4 shrink-0 rounded-[4px]"
        />
        <span className="min-w-0 truncate">{r.project.name}</span>
        {r.code && r.host ? (
          <span className="w-full">
            <HostChip
              host={r.host}
              className="h-auto bg-transparent px-0 text-xs"
            />
          </span>
        ) : null}
      </Field>
    </aside>
  );
}

function Field({
  label,
  children,
}: {
  label: string;
  children: React.ReactNode;
}) {
  return (
    <section>
      <h2 className="mb-1.5 text-xs font-semibold text-muted-foreground">
        {label}
      </h2>
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        {children}
      </div>
    </section>
  );
}

function SideLink({
  icon: Icon,
  children,
  onClick,
  testId,
  taskId,
  title,
}: {
  icon: LucideIcon;
  children: React.ReactNode;
  onClick?: () => void;
  testId: string;
  taskId?: string;
  title?: string;
}) {
  const isTouch = useTouch();
  return (
    <button
      type="button"
      data-testid={testId}
      data-task-id={taskId}
      title={title}
      disabled={!onClick}
      onClick={onClick}
      className={cn(
        "flex w-full cursor-pointer items-start gap-2 rounded text-left transition-colors enabled:hover:text-primary-text enabled:hover:underline disabled:cursor-default focus-visible:focus-outline",
        isTouch && "min-h-11 items-center",
      )}
    >
      <Icon
        className="mt-0.5 size-4 shrink-0 text-muted-foreground"
        aria-hidden="true"
      />
      <span className="min-w-0 flex-1">{children}</span>
    </button>
  );
}
