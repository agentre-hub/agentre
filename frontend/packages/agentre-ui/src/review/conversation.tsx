// 「概览」时间线：从旧到新展示交付卡、提交、提交意见（含其下挂的讨论串）、独立讨论串、
// 普通评论、请人审阅、合并/关闭/上游推送事件，以及末尾的 agent 活动行。
import {
  Check,
  ChevronRight,
  CircleCheckBig,
  CloudOff,
  FileDiff,
  FilePen,
  FileText,
  GitCommitHorizontal,
  GitMerge,
  Image as ImageIcon,
  ListChecks,
  MessageSquare,
  NotebookText,
  RotateCcw,
  Upload,
  UserPlus,
  XCircle,
  type LucideIcon,
} from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { formatRelativeTime } from "../lib/relative-time";
import { cn } from "../lib/utils";
import { FailureDetail } from "../transcript/failure-detail";
import { useTouch } from "../ui/touch";

import { QueuedBadge, WithdrawContext, WorkRow } from "./agent-work";
import {
  AttachmentList,
  AttachmentPortsContext,
  fileIconFor,
} from "./attachments";
import {
  PersonAvatar,
  isKnownUpstreamCode,
  personName,
  shortSha,
} from "./bits";
import { CompactChecklistList } from "./checklist-rows";
import { useDescribeFailure } from "./failure";
import { MentionText } from "./mentions";
import {
  isAttachmentAnchor,
  isThreadOnPrevVersion,
  isThreadOnShownVersion,
  resolveDeliverableThread,
  threadMatchesDeliverable,
} from "./outdated";
import { NOTE_KEY, ThreadCard, type ThreadUi } from "./thread";
import {
  buildTimeline,
  isThreadCollapsed,
  type MinorEvent,
  type TimelineItem,
} from "./timeline";
import type {
  AgentWork,
  DeliverableAttachment,
  DeliverablesResult,
  FilesResult,
  LiveSessionsMap,
  Person,
  ReviewDetail,
  ReviewFailure,
  ReviewNav,
  ReviewPorts,
  ReviewThread,
  WithdrawResult,
} from "./types";
import { usePortsData } from "./use-ports-data";
import { isQueued } from "./work";

export type ConversationProps = {
  review: ReviewDetail;
  ports: ReviewPorts;
  work?: readonly AgentWork[];
  live?: LiveSessionsMap;
  compact?: boolean;
  ui?: ThreadUi;
  nav?: ReviewNav;
  /** 撤回排队的评论后，正文（及可选附件）回到哪个输入框。 */
  onRestoreDraft?: (restored: WithdrawResult) => void;
  onActionError?: (failure: ReviewFailure | null) => void;
  onOpenFile?: (name: string) => void;
  onOpenThread?: (threadId: string) => void;
  onOpenChecklist?: (itemId?: string) => void;
};

/** 竖轴：画在内容列左侧 15px 处，从卡片背后穿过去。 */
const RAIL =
  "relative before:absolute before:inset-y-0 before:left-[15px] before:w-0.5 before:bg-border before:content-['']";

export function ReviewConversation(props: ConversationProps) {
  const { review, ports, compact = false, work, live } = props;
  const items = React.useMemo(() => buildTimeline(review), [review]);
  const files = usePortsData(
    ports,
    () =>
      compact || !review.code
        ? Promise.resolve(null)
        : ports.files(review.id, { kind: "all" }),
    [review.id, review.round, compact, Boolean(review.code)],
  ).data;
  const deliv = usePortsData(
    ports,
    () =>
      compact || !ports.deliverables
        ? Promise.resolve(null)
        : ports.deliverables(review.id, { kind: "all" }),
    [review.id, review.round, compact],
  ).data;

  const activeWork = work ?? review.work ?? [];

  return (
    <ol
      data-testid="review-conversation"
      className={cn(
        "flex min-w-0 flex-col",
        compact && "[&>li:last-child]:before:hidden",
      )}
    >
      {items.map((it) => (
        <ItemView
          key={it.key}
          it={it}
          {...props}
          compact={compact}
          live={live ?? {}}
          files={files}
          deliv={deliv}
        />
      ))}
      {activeWork.map((w) => (
        <WorkRow
          key={`${w.agent.id}-${w.role}`}
          w={w}
          reviewId={review.id}
          ports={ports}
          nav={props.nav}
          rail={RAIL}
          compact={compact}
          onActionError={props.onActionError}
        />
      ))}
    </ol>
  );
}

type ViewProps = ConversationProps & {
  compact: boolean;
  live: LiveSessionsMap;
  files: FilesResult | null;
  deliv: DeliverablesResult | null;
};

function When({ at }: { at: number }) {
  const { t } = useUiTranslation();
  const [now] = React.useState(() => Date.now());
  return (
    <time
      dateTime={new Date(at).toISOString()}
      title={new Date(at).toLocaleString()}
      className="shrink-0"
    >
      {formatRelativeTime(at, now, t)}
    </time>
  );
}

function Prose({ text }: { text: string }) {
  return (
    <div
      data-selectable-text="true"
      className="text-sm leading-relaxed [&_.markdown-body]:text-sm [&_.markdown-body]:leading-relaxed"
    >
      <MentionText text={text} />
    </div>
  );
}

/** 卡片：头像在左（窄处进卡头），深一档的卡头 + 浅底正文。自己写的卡头带一点主色。 */
export function CommentCard({
  person,
  at,
  verb,
  badge,
  children,
  testId,
  compact,
}: {
  person: Person;
  at: number;
  verb: string;
  badge?: React.ReactNode;
  children?: React.ReactNode;
  testId: string;
  compact?: boolean;
}) {
  const { t } = useUiTranslation();
  const mine = person.kind === "me";
  return (
    <li data-testid={testId} className={cn("pb-4", RAIL)}>
      {compact ? null : (
        <span className="absolute top-0 -left-14 hidden @3xl:block">
          <PersonAvatar
            person={person}
            size="sm"
            className="size-10 rounded-lg text-sm"
          />
        </span>
      )}
      <div className="relative overflow-hidden rounded-lg bg-sheet">
        <header
          className={cn(
            "flex min-h-9 flex-wrap items-center gap-x-1.5 gap-y-1 px-3.5 py-1.5 text-xs text-muted-foreground",
            mine ? "bg-primary-soft" : "bg-button-fill",
          )}
        >
          <PersonAvatar
            person={person}
            className={cn(
              "mr-0.5 size-5 rounded-[5px] text-2xs",
              !compact && "@3xl:hidden",
            )}
          />
          <span className="font-semibold text-foreground">
            {personName(person, t("review.me"))}
          </span>
          <span>{verb}</span>
          <When at={at} />
          {badge ? <span className="ml-auto">{badge}</span> : null}
        </header>
        <div className="bg-field-fill/70 px-4 py-3">{children}</div>
      </div>
    </li>
  );
}

const TONES = {
  plain: "bg-secondary text-muted-foreground",
  changes: "bg-status-waiting-bg text-status-waiting-text",
  approve: "bg-status-running-bg text-status-running-text",
  danger: "bg-destructive-soft text-destructive-text",
  done: "bg-primary text-primary-foreground",
} as const;

/** 时间轴上的一行：圆形图标压在竖轴上，右边一句话；下面可以带提交列表或评论卡。 */
function RailRow({
  icon: Icon,
  tone = "plain",
  kind,
  actor,
  at,
  text,
  extra,
  avatar,
  compact,
  children,
}: {
  icon: LucideIcon;
  tone?: keyof typeof TONES;
  kind: string;
  actor: Person;
  at: number;
  text: React.ReactNode;
  extra?: React.ReactNode;
  avatar?: boolean;
  compact?: boolean;
  children?: React.ReactNode;
}) {
  const { t } = useUiTranslation();
  return (
    <li
      data-testid="timeline-item"
      data-kind={kind}
      className={cn("pb-5", RAIL)}
    >
      {avatar && !compact ? (
        <span className="absolute top-0 -left-14 hidden @3xl:block">
          <PersonAvatar
            person={actor}
            size="sm"
            className="size-10 rounded-lg text-sm"
          />
        </span>
      ) : null}
      <div className="relative flex min-w-0 gap-2.5">
        <span className="size-8 shrink-0 rounded-full bg-sheet p-0.5">
          <span
            className={cn(
              "flex size-7 items-center justify-center rounded-full",
              TONES[tone],
            )}
          >
            <Icon className="size-4" aria-hidden="true" />
          </span>
        </span>
        <div className="min-w-0 flex-1">
          <p className="flex min-h-8 flex-wrap items-center gap-x-1.5 text-sm text-muted-foreground">
            <PersonAvatar
              person={actor}
              className={cn(
                "mr-0.5 size-5 rounded-[5px] text-2xs",
                avatar && !compact && "@3xl:hidden",
              )}
            />
            <span className="font-semibold text-foreground">
              {personName(actor, t("review.me"))}
            </span>
            <span>{text}</span>
            <When at={at} />
            {extra}
          </p>
        </div>
      </div>
      {children ? (
        <div className={cn("relative min-w-0", compact ? "mt-1" : "pl-[42px]")}>
          {children}
        </div>
      ) : null}
    </li>
  );
}

function ItemView({ it, ...p }: { it: TimelineItem } & ViewProps) {
  const { t } = useUiTranslation();
  const withdraw = React.useContext(WithdrawContext);
  const describeFailure = useDescribeFailure(p.ports);
  switch (it.type) {
    case "delivery":
      return <DeliveryItem it={it} {...p} />;
    case "commits":
      return (
        <RailRow
          icon={GitCommitHorizontal}
          kind="commits"
          actor={it.actor}
          at={it.at}
          text={t("review.conv.pushed", { count: it.commits.length })}
        >
          <ul className="mt-1.5 flex flex-col gap-1.5">
            {it.commits.map((c) => (
              <li
                key={c.sha}
                className="flex min-w-0 items-center gap-2 text-xs"
              >
                <span
                  data-selectable-text="true"
                  className="min-w-0 flex-1 truncate text-foreground"
                  title={c.subject}
                >
                  {c.subject}
                </span>
                <span
                  data-selectable-text="true"
                  title={c.sha}
                  className="shrink-0 font-mono text-muted-foreground"
                >
                  {shortSha(c.sha)}
                </span>
              </li>
            ))}
          </ul>
        </RailRow>
      );
    case "opinion":
      return <OpinionItem it={it} {...p} />;
    case "threads":
      return (
        <RailRow
          icon={MessageSquare}
          kind="threads"
          actor={it.actor}
          at={it.at}
          text={t("review.conv.leftComments", { count: it.threads.length })}
          compact={p.compact}
          avatar
        >
          {p.compact ? null : <ThreadList threads={it.threads} {...p} />}
        </RailRow>
      );
    case "comment": {
      const queued = isQueued(it.e, p.live);
      return (
        <CommentCard
          testId="conversation-comment"
          person={it.actor}
          at={it.at}
          verb={t("review.conv.commented")}
          compact={p.compact}
          badge={
            queued && withdraw ? (
              <QueuedBadge
                onWithdraw={() => {
                  p.onActionError?.(null);
                  let req: Promise<WithdrawResult>;
                  try {
                    req = Promise.resolve(withdraw(it.e.id));
                  } catch (err) {
                    p.onActionError?.(describeFailure(err, "withdraw"));
                    return;
                  }
                  return req.then(
                    (restored) => {
                      p.onRestoreDraft?.(restored);
                    },
                    (err: unknown) => {
                      p.onActionError?.(describeFailure(err, "withdraw"));
                    },
                  );
                }}
              />
            ) : null
          }
        >
          {it.e.body ? <Prose text={it.e.body} /> : null}
          <AttachmentList
            attachments={it.e.attachments}
            className={it.e.body ? "mt-3" : undefined}
          />
        </CommentCard>
      );
    }
    case "requested":
      return (
        <RailRow
          icon={UserPlus}
          kind="requested"
          actor={it.actor}
          at={it.at}
          text={
            <>
              {t("review.conv.asked")}{" "}
              <span className="font-semibold text-foreground">
                {it.e.to.name}
              </span>{" "}
              {t("review.conv.toReview")}
            </>
          }
        />
      );
    case "minor":
      return <MinorItem e={it.e} base={p.review.code?.base ?? ""} />;
  }
}

const RoundBadge = ({ children }: { children: React.ReactNode }) => (
  <span className="rounded-full bg-button-fill px-2 py-0.5 text-xs text-foreground">
    {children}
  </span>
);

function DeliveryItem({
  it,
  compact,
  deliv,
  review,
  onOpenFile,
  onOpenChecklist,
}: {
  it: Extract<TimelineItem, { type: "delivery" }>;
} & ViewProps) {
  const { t } = useUiTranslation();
  const checklist =
    it.latest && !compact ? (deliv?.checklist ?? review.checklist ?? []) : [];
  const byName = new Map((deliv?.items ?? []).map((x) => [x.name, x]));
  const empty =
    !it.note &&
    it.attachments.length === 0 &&
    checklist.length === 0 &&
    it.files.length === 0;

  return (
    <CommentCard
      testId="conversation-delivery"
      person={it.actor}
      at={it.at}
      compact={compact}
      verb={
        it.round === 1
          ? t("review.conv.opened")
          : t("review.conv.delivered", { round: it.round })
      }
      badge={
        it.round > 1 && it.latest ? (
          <RoundBadge>{t("review.conv.latest")}</RoundBadge>
        ) : null
      }
    >
      {empty ? (
        <p className="text-sm text-muted-foreground">
          {t("review.noDescription")}
        </p>
      ) : null}
      <div className="flex flex-col gap-4 empty:hidden">
        {it.note || it.attachments.length > 0 ? (
          <div>
            {it.note ? <Prose text={it.note} /> : null}
            <AttachmentList
              attachments={it.attachments}
              className={it.note ? "mt-3" : undefined}
            />
          </div>
        ) : null}
        {checklist.length > 0 ? (
          <CompactChecklistList items={checklist} onOpen={onOpenChecklist} />
        ) : null}
        {it.files.length > 0 ? (
          <DeliveredFiles
            names={it.files}
            items={it.latest ? byName : new Map()}
            onOpen={onOpenFile}
          />
        ) : null}
      </div>
    </CommentCard>
  );
}

/** 这一轮更新的附件：图片直接看得到，其他文件一枚签。 */
function DeliveredFiles({
  names,
  items,
  onOpen,
}: {
  names: string[];
  items: Map<string, DeliverableAttachment>;
  onOpen?: (name: string) => void;
}) {
  const isTouch = useTouch();
  const pictured = (n: string) =>
    items.get(n)?.kind === "image" && !!items.get(n)?.url;
  const ordered = [
    ...names.filter(pictured),
    ...names.filter((n) => !pictured(n)),
  ];
  return (
    <ul
      data-testid="conversation-files"
      className="flex flex-wrap items-start gap-2"
    >
      {ordered.map((n, i) => {
        const it = items.get(n);
        const Icon =
          it?.kind === "image" || /\.(png|jpe?g|gif|webp)$/i.test(n)
            ? ImageIcon
            : fileIconFor(n, it?.mime ?? "");
        const label = (
          <span className="flex min-w-0 items-center gap-1.5">
            <Icon
              className="size-3.5 shrink-0 text-muted-foreground"
              aria-hidden="true"
            />
            <span className="truncate">{n}</span>
          </span>
        );
        return (
          <React.Fragment key={n}>
            {i > 0 && pictured(ordered[i - 1]) && !pictured(n) ? (
              <li aria-hidden="true" className="h-0 w-full" />
            ) : null}
            <li className="min-w-0">
              <button
                type="button"
                data-name={n}
                onClick={() => onOpen?.(n)}
                className={cn(
                  "block max-w-[240px] cursor-pointer overflow-hidden rounded-md bg-button-fill text-left text-xs text-foreground transition-colors hover:bg-button-fill-hover focus-visible:focus-outline",
                  isTouch && "min-h-11",
                )}
              >
                {it?.kind === "image" && it.url ? (
                  <img
                    src={it.url}
                    alt=""
                    className="h-28 w-auto max-w-full object-cover object-left-top"
                  />
                ) : null}
                <span className="block px-2.5 py-1.5">{label}</span>
              </button>
            </li>
          </React.Fragment>
        );
      })}
    </ul>
  );
}

function OpinionItem({
  it,
  ...p
}: {
  it: Extract<TimelineItem, { type: "opinion" }>;
} & ViewProps) {
  const { t } = useUiTranslation();
  const { e } = it;
  const approve = e.verdict === "approve";
  const hasBody = !!e.summary || (e.attachments?.length ?? 0) > 0;
  return (
    <RailRow
      kind="submitted"
      icon={approve ? Check : FilePen}
      tone={approve ? "approve" : "changes"}
      actor={e.actor}
      at={e.at}
      avatar
      compact={p.compact}
      text={
        approve ? t("review.conv.approved") : t("review.conv.requestedChanges")
      }
      extra={
        <>
          {e.fixAgent ? (
            <span>
              ·{" "}
              {t("review.tl.fixBy", {
                name: personName(e.fixAgent, t("review.me")),
              })}
            </span>
          ) : null}
          {p.compact && e.count > 0 ? (
            <span>· {t("review.conv.comments", { count: e.count })}</span>
          ) : null}
        </>
      }
    >
      {hasBody || (!p.compact && it.threads.length > 0) ? (
        <div className="flex flex-col gap-3">
          {hasBody ? (
            <div data-testid="opinion-body" className="rounded-lg bg-sheet">
              <div className="rounded-lg bg-field-fill px-4 py-3">
                {e.summary ? <Prose text={e.summary} /> : null}
                <AttachmentList
                  attachments={e.attachments}
                  className={e.summary ? "mt-3" : undefined}
                />
              </div>
            </div>
          ) : null}
          {p.compact ? null : <ThreadList threads={it.threads} {...p} />}
        </div>
      ) : null}
    </RailRow>
  );
}

function MinorItem({ e, base }: { e: MinorEvent; base: string }) {
  const { t } = useUiTranslation();
  const failed = e.kind === "upstream" && !e.ok;
  const icon =
    e.kind === "merged"
      ? GitMerge
      : e.kind === "upstream"
        ? e.ok
          ? Upload
          : CloudOff
        : e.kind === "closed"
          ? XCircle
          : RotateCcw;
  const text =
    e.kind === "merged"
      ? t("review.tl.merged", {
          base,
          method: t(`review.method.${e.method}`),
        })
      : e.kind === "upstream"
        ? e.ok
          ? t("review.tl.upstreamOk")
          : t("review.tl.upstreamFail")
        : e.kind === "closed"
          ? t("review.tl.closed")
          : t("review.tl.reopened");
  return (
    <RailRow
      kind={e.kind}
      icon={icon}
      tone={failed ? "danger" : e.kind === "merged" ? "done" : "plain"}
      actor={e.actor}
      at={e.at}
      text={text}
      extra={
        e.kind === "merged" ? (
          <span
            data-selectable-text="true"
            title={e.sha}
            className="font-mono text-xs"
          >
            {shortSha(e.sha)}
          </span>
        ) : null
      }
    >
      {failed ? (
        <div className="text-xs text-destructive-text">
          {isKnownUpstreamCode(e.code) ? (
            <p data-selectable-text="true">{t(`review.upstream.${e.code}`)}</p>
          ) : null}
          <FailureDetail detail={e.reason} />
        </div>
      ) : null}
    </RailRow>
  );
}

function ThreadList({
  threads,
  ...p
}: { threads: ReviewThread[] } & ViewProps) {
  return (
    <div className="flex flex-col gap-3">
      {threads.map((th) => (
        <AnchoredThread key={th.id} th={th} {...p} />
      ))}
    </div>
  );
}

function anchorMeta(
  th: ReviewThread,
  noteTitle: string,
): {
  icon: LucideIcon;
  name: string;
  mono: boolean;
} {
  const a = th.anchor;
  if (a.kind === "attachmentLine" && a.attachmentId === NOTE_KEY) {
    return { icon: NotebookText, name: noteTitle, mono: false };
  }
  if (a.kind === "codeLine") {
    return { icon: FileDiff, name: a.path, mono: true };
  }
  if (a.kind === "checklistItem") {
    return { icon: ListChecks, name: a.title, mono: false };
  }
  if (a.kind === "imagePin") {
    return { icon: ImageIcon, name: a.name, mono: true };
  }
  return { icon: FileText, name: a.name, mono: true };
}

function AnchoredThread({
  th,
  review,
  ports,
  ui,
  live,
  files,
  deliv,
  onOpenThread,
}: { th: ReviewThread } & ViewProps) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const attPorts = React.useContext(AttachmentPortsContext);
  const {
    icon: Icon,
    name,
    mono,
  } = anchorMeta(th, t("review.deliverable.noteTitle"));
  const collapsed = isThreadCollapsed(th, ui?.expanded ?? new Set());
  const open = !collapsed;
  const readOnly = review.status === "merged" || review.status === "closed";
  const a = th.anchor;
  const isDelivAtt = isAttachmentAnchor(a) && a.attachmentId !== "__note__";
  const matchedDeliv =
    isDelivAtt && deliv
      ? deliv.items.find((x) => threadMatchesDeliverable(th, x))
      : undefined;

  const attKind = a.kind;
  const attId = a.kind === "attachmentLine" ? a.attachmentId : "";
  const attName = a.kind === "attachmentLine" ? a.name : "";
  const attSide = a.kind === "attachmentLine" ? a.side : undefined;
  const attMime = matchedDeliv?.mime ?? "text/plain";

  // 左侧（side="original"）跨轮后引用的是 attachmentId 之前的版本，不拉取 attachmentId 本身的正文。
  const needsOldDocText = Boolean(
    attKind === "attachmentLine" &&
    attSide !== "original" &&
    isDelivAtt &&
    deliv &&
    (!matchedDeliv ||
      (matchedDeliv.status !== "deleted" &&
        !isThreadOnShownVersion(th, matchedDeliv) &&
        !(
          isThreadOnPrevVersion(th, matchedDeliv, review.round) &&
          matchedDeliv.original !== undefined
        ))),
  );
  const [oldDocTextById, setOldDocTextById] = React.useState<
    Record<string, string | null>
  >({});
  const requestedDocTextRef = React.useRef<Set<string>>(new Set());
  const aliveRef = React.useRef(true);
  React.useEffect(() => {
    aliveRef.current = true;
    return () => {
      aliveRef.current = false;
    };
  }, []);

  React.useEffect(() => {
    if (
      !needsOldDocText ||
      !attPorts.attachmentText ||
      attKind !== "attachmentLine" ||
      !attId ||
      requestedDocTextRef.current.has(attId)
    ) {
      return;
    }
    requestedDocTextRef.current.add(attId);
    void attPorts
      .attachmentText({
        id: attId,
        sha256: attId,
        name: attName,
        size: 0,
        mime: attMime,
      })
      .then((txt) => {
        if (aliveRef.current) {
          setOldDocTextById((prev) => ({ ...prev, [attId]: txt }));
        }
      })
      .catch(() => {
        if (aliveRef.current) {
          setOldDocTextById((prev) => ({ ...prev, [attId]: null }));
        }
      });
  }, [attId, attKind, attMime, attName, attPorts, needsOldDocText]);

  const oldDocText =
    attKind === "attachmentLine" && attId in oldDocTextById
      ? oldDocTextById[attId]
      : undefined;

  const delivResolved =
    isDelivAtt && deliv
      ? resolveDeliverableThread(th, {
          item: matchedDeliv,
          shownRound: review.round,
          threadFileContent: oldDocText,
        })
      : null;

  const isRemoved = Boolean(delivResolved?.removed);
  const isOutdated = delivResolved
    ? !delivResolved.removed && delivResolved.outdated
    : Boolean(th.outdated);

  const line =
    a.kind === "codeLine" || a.kind === "attachmentLine"
      ? a.startLine === a.endLine
        ? t("review.comment.lineOne", { line: a.startLine })
        : t("review.comment.lineRange", {
            start: a.startLine,
            end: a.endLine,
          })
      : a.kind === "attachmentFile"
        ? t("review.comment.wholeFile")
        : "";

  return (
    <article
      data-testid="conversation-thread"
      data-thread-id={th.id}
      data-resolved={th.resolved ? "true" : undefined}
      className="scroll-mt-4 overflow-hidden rounded-lg bg-sheet"
    >
      <header className="flex min-h-9 items-center gap-2 bg-button-fill px-3 py-1.5 text-xs text-muted-foreground">
        <Icon className="size-3.5 shrink-0" aria-hidden="true" />
        <button
          type="button"
          data-testid="conversation-thread-open"
          title={name}
          onClick={() => onOpenThread?.(th.id)}
          className={cn(
            "min-w-0 cursor-pointer truncate rounded text-foreground hover:text-primary-text hover:underline focus-visible:focus-outline",
            mono && "font-mono",
            isTouch && "-my-1.5 min-h-11",
          )}
        >
          {name}
        </button>
        {line ? <span className="shrink-0">{line}</span> : null}
        {isRemoved ? (
          <span className="shrink-0 rounded-full bg-status-waiting-bg px-2 py-px text-status-waiting-text">
            {t("review.deliverable.removedBadge")}
          </span>
        ) : isOutdated ? (
          <span
            title={t("review.comment.staleHint")}
            className="shrink-0 rounded-full bg-status-waiting-bg px-2 py-px text-status-waiting-text"
          >
            {t("review.thread.outdated")}
          </span>
        ) : null}
        {th.resolved ? (
          <button
            type="button"
            data-testid="conversation-thread-toggle"
            aria-expanded={open}
            onClick={() => ui?.toggleExpanded(th.id, !open)}
            className={cn(
              "ml-auto inline-flex shrink-0 cursor-pointer items-center gap-1 rounded px-1 hover:text-foreground focus-visible:focus-outline",
              isTouch && "-my-1.5 min-h-11",
            )}
          >
            <CircleCheckBig
              className="size-3.5 text-status-running-text"
              aria-hidden="true"
            />
            {t("review.comment.resolved")}
            <ChevronRight
              className={cn(
                "size-3.5 transition-transform",
                open && "rotate-90",
              )}
              aria-hidden="true"
            />
          </button>
        ) : null}
      </header>
      {open && ui ? (
        <div className="bg-field-fill/70">
          <Excerpt
            th={th}
            files={files}
            deliv={deliv}
            reviewRound={review.round}
            oldDocText={oldDocText}
          />
          <div className="px-4 py-2.5">
            <ThreadCard
              thread={th}
              ui={ui}
              live={live}
              readOnly={readOnly}
              bare
              compactPadding
              hideAnchorHeader
              onReply={(input) => ports.reply(review.id, th.id, input)}
              onResolve={(v) => ports.resolveThread(review.id, th.id, v)}
            />
          </div>
        </div>
      ) : null}
    </article>
  );
}

type ExcerptLine = { n: number; text: string; mark: "add" | "del" | null };

function excerptLines(
  th: ReviewThread,
  files: FilesResult | null,
  deliv: DeliverablesResult | null,
  reviewRound: number,
  oldDocText?: string | null,
): ExcerptLine[] {
  if (th.outdated) {
    return th.outdated.lines.map((text, i) => ({
      n: th.outdated!.startLine + i,
      text,
      mark: null,
    }));
  }
  const a = th.anchor;
  if (a.kind !== "codeLine" && a.kind !== "attachmentLine") return [];

  if (a.kind === "attachmentLine") {
    const src = deliv?.items.find((x) => threadMatchesDeliverable(th, x));
    let rawText: string | undefined;
    let otherText: string | undefined;
    let isLeft = a.side === "original";
    if (src && src.status !== "deleted" && isThreadOnShownVersion(th, src)) {
      rawText = isLeft ? src.original : src.modified;
      otherText = isLeft ? src.modified : src.original;
    } else if (a.side === "original") {
      // 左侧锚点跨轮后引用的是 attachmentId 之前的版本，不从 attachmentId 或 prev 的正文裁切，直接回退落库 snippet。
      rawText = undefined;
    } else if (
      src &&
      isThreadOnPrevVersion(th, src, reviewRound) &&
      src.original !== undefined
    ) {
      rawText = src.original;
      otherText = undefined;
      isLeft = false;
    } else if (oldDocText != null) {
      rawText = oldDocText;
      otherText = undefined;
      isLeft = false;
    }
    if (rawText === undefined) {
      if (th.snippet) {
        return th.snippet.split(/\r?\n/).map((text, i) => ({
          n: a.startLine + i,
          text,
          mark: null,
        }));
      }
      return [];
    }
    const own = rawText.split("\n");
    const other = new Set((otherText ?? "").split("\n"));
    const from = Math.max(1, Math.min(a.startLine, a.endLine - 3));
    const marked = Boolean(otherText);
    return own.slice(from - 1, a.endLine).map((text, i) => ({
      n: from + i,
      text,
      mark:
        marked && text.trim() !== "" && !other.has(text)
          ? isLeft
            ? "del"
            : "add"
          : null,
    }));
  }

  const src = files?.ok
    ? files.files.find((f) => f.path === a.path)
    : undefined;
  if (!src) {
    if (th.snippet) {
      return th.snippet.split(/\r?\n/).map((text, i) => ({
        n: a.startLine + i,
        text,
        mark: null,
      }));
    }
    return [];
  }
  const left = a.side === "original";
  const rawText = left ? src.original : src.modified;
  // 文件正文未预加载（例如桌面端只返回变更清单，正文按需读取）时，回退到落库的原代码片段。
  if (rawText === undefined) {
    if (th.snippet) {
      return th.snippet.split(/\r?\n/).map((text, i) => ({
        n: a.startLine + i,
        text,
        mark: null,
      }));
    }
    return [];
  }
  const own = rawText.split("\n");
  const other = new Set(
    ((left ? src.modified : src.original) ?? "").split("\n"),
  );
  const from = Math.max(1, Math.min(a.startLine, a.endLine - 3));
  return own.slice(from - 1, a.endLine).map((text, i) => ({
    n: from + i,
    text,
    mark:
      text.trim() !== "" && !other.has(text) ? (left ? "del" : "add") : null,
  }));
}

function ImagePinExcerpt({
  th,
  deliv,
  reviewRound,
}: {
  th: ReviewThread;
  deliv: DeliverablesResult | null;
  reviewRound: number;
}) {
  const attPorts = React.useContext(AttachmentPortsContext);
  const a = th.anchor as Extract<typeof th.anchor, { kind: "imagePin" }>;
  const img = deliv?.items.find((x) => threadMatchesDeliverable(th, x));
  const directUrl =
    img && img.status !== "deleted" && isThreadOnShownVersion(th, img)
      ? img.url
      : img && isThreadOnPrevVersion(th, img, reviewRound)
        ? img.prevUrl
        : undefined;
  const [fetchedUrl, setFetchedUrl] = React.useState<string | undefined>(
    undefined,
  );

  React.useEffect(() => {
    setFetchedUrl(undefined);
    if (directUrl || !attPorts.attachmentUrl || !a.attachmentId) return;
    let alive = true;
    void attPorts
      .attachmentUrl({
        id: a.attachmentId,
        sha256: a.attachmentId,
        name: a.name,
        size: 0,
        mime: img?.mime ?? "image/png",
      })
      .then((u) => {
        if (alive && u) setFetchedUrl(u);
      })
      .catch(() => {
        // 历史版本取不到图片时省略缩略图
      });
    return () => {
      alive = false;
    };
  }, [a.attachmentId, a.name, attPorts, directUrl, img?.mime]);

  const url = directUrl ?? fetchedUrl;
  if (!url) return null;
  return (
    <div className="px-4 pt-3">
      <span className="relative inline-block overflow-hidden rounded-md">
        <img src={url} alt="" className="block h-44 w-auto max-w-full" />
        <span
          data-testid="conversation-image-pin"
          className="absolute flex size-5 -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-full bg-primary text-2xs font-semibold text-primary-foreground ring-2 ring-sheet"
          style={{ left: `${a.x}%`, top: `${a.y}%` }}
        >
          {a.pin}
        </span>
      </span>
    </div>
  );
}

/** 被评论的原文：代码 / 文档带上文的几行；图片带标点的缩略图。 */
function Excerpt({
  th,
  files,
  deliv,
  reviewRound,
  oldDocText,
}: {
  th: ReviewThread;
  files: FilesResult | null;
  deliv: DeliverablesResult | null;
  reviewRound: number;
  oldDocText?: string | null;
}) {
  const a = th.anchor;
  if (a.kind === "imagePin") {
    return <ImagePinExcerpt th={th} deliv={deliv} reviewRound={reviewRound} />;
  }
  const lines = excerptLines(th, files, deliv, reviewRound, oldDocText);
  if (lines.length === 0) return null;
  return (
    <div
      data-testid="conversation-excerpt"
      data-selectable-text="true"
      className="overflow-x-auto bg-sheet py-1 font-mono text-xs leading-5"
    >
      <div className="w-max min-w-full">
        {lines.map((l) => (
          <div
            key={l.n}
            className={cn(
              "flex",
              l.mark === "add" && "bg-status-running-bg",
              l.mark === "del" && "bg-destructive-soft",
            )}
          >
            <span
              aria-hidden="true"
              className="w-12 shrink-0 pr-3 text-right text-decorative-foreground select-none"
            >
              {l.n}
            </span>
            <span
              aria-hidden="true"
              className="w-4 shrink-0 text-muted-foreground select-none"
            >
              {l.mark === "add" ? "+" : l.mark === "del" ? "−" : ""}
            </span>
            <span className="pr-4 whitespace-pre text-foreground">
              {l.text || " "}
            </span>
          </div>
        ))}
      </div>
    </div>
  );
}
