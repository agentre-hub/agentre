// 纯函数模块：把审阅活动、普通评论与已发布对话串归并成从旧到新的时间线条目。
// 随某次「提交意见」发布的对话串挂在该提交下方；独立写的对话串按时间单独成组。
import type {
  Attachment,
  Commit,
  Person,
  ReviewDetail,
  ReviewThread,
  TimelineEvent,
} from "./types";

export type SubmittedEvent = Extract<TimelineEvent, { kind: "submitted" }>;
export type CommentedEvent = Extract<TimelineEvent, { kind: "commented" }>;
export type RequestedEvent = Extract<TimelineEvent, { kind: "requested" }>;
export type MinorEvent = Extract<
  TimelineEvent,
  { kind: "merged" | "upstream" | "closed" | "reopened" }
>;

export type TimelineItem =
  | {
      type: "delivery";
      key: string;
      at: number;
      actor: Person;
      round: number;
      note: string;
      attachments: Attachment[];
      files: string[];
      latest: boolean;
    }
  | {
      type: "commits";
      key: string;
      at: number;
      actor: Person;
      round: number;
      commits: Commit[];
    }
  | {
      type: "opinion";
      key: string;
      at: number;
      actor: Person;
      e: SubmittedEvent;
      threads: ReviewThread[];
    }
  | {
      type: "threads";
      key: string;
      at: number;
      actor: Person;
      threads: ReviewThread[];
    }
  | {
      type: "comment";
      key: string;
      at: number;
      actor: Person;
      e: CommentedEvent;
    }
  | {
      type: "requested";
      key: string;
      at: number;
      actor: Person;
      e: RequestedEvent;
    }
  | {
      type: "minor";
      key: string;
      at: number;
      actor: Person;
      e: MinorEvent;
    };

const NEAR_MS = 10 * 60_000;

export function samePerson(a: Person, b: Person): boolean {
  return (
    a.kind === b.kind &&
    (a.kind === "me" || (b.kind === "agent" && a.id === b.id))
  );
}

/** 已解决的对话串默认折叠，除非用户在本视图里手动点开。 */
export function isThreadCollapsed(
  thread: Pick<ReviewThread, "id" | "resolved">,
  expandedIds: ReadonlySet<string>,
): boolean {
  return thread.resolved && !expandedIds.has(thread.id);
}

/** 时间线事件 + 已发出的讨论 → 从旧到新的条目。草稿讨论不进入时间线。 */
export function buildTimeline(r: ReviewDetail): TimelineItem[] {
  const items: TimelineItem[] = [];
  const roundOf = (n: number) => r.rounds.find((x) => x.n === n);
  const noteOf = (n: number) =>
    (n === r.round ? r.description : (roundOf(n)?.note ?? "")).trim();

  const pushDelivery = (
    id: string,
    n: number,
    at: number,
    actor: Person,
    files: string[],
    commits: Commit[],
  ) => {
    const note = noteOf(n);
    const attachments = n === r.round ? (r.descriptionAttachments ?? []) : [];
    const latest = n === r.round;
    if (n === 1 || note || attachments.length > 0 || files.length > 0) {
      items.push({
        type: "delivery",
        key: `${id}-d`,
        at,
        actor,
        round: n,
        note,
        attachments,
        files,
        latest,
      });
    }
    if (commits.length > 0) {
      items.push({
        type: "commits",
        key: `${id}-c`,
        at: at + 1,
        actor,
        round: n,
        commits,
      });
    }
  };

  const hasFirstPush = r.timeline.some(
    (e) => e.kind === "pushed" && e.round === 1,
  );
  const opinions: Extract<TimelineItem, { type: "opinion" }>[] = [];
  const opinionsById = new Map<
    string,
    Extract<TimelineItem, { type: "opinion" }>
  >();

  for (const e of r.timeline) {
    if (e.kind === "created") {
      if (!hasFirstPush) {
        pushDelivery(
          e.id,
          1,
          e.at,
          e.actor,
          roundOf(1)?.updatedFiles ?? [],
          roundOf(1)?.commits ?? [],
        );
      }
    } else if (e.kind === "pushed") {
      pushDelivery(
        e.id,
        e.round,
        e.at,
        e.actor,
        e.updatedFiles ?? [],
        e.commits ?? [],
      );
    } else if (e.kind === "submitted") {
      const it: Extract<TimelineItem, { type: "opinion" }> = {
        type: "opinion",
        key: e.id,
        at: e.at,
        actor: e.actor,
        e,
        threads: [],
      };
      opinions.push(it);
      opinionsById.set(e.id, it);
      items.push(it);
    } else if (e.kind === "commented") {
      items.push({ type: "comment", key: e.id, at: e.at, actor: e.actor, e });
    } else if (e.kind === "requested") {
      items.push({ type: "requested", key: e.id, at: e.at, actor: e.actor, e });
    } else {
      items.push({ type: "minor", key: e.id, at: e.at, actor: e.actor, e });
    }
  }

  const loose: ReviewThread[] = [];
  for (const th of r.threads) {
    if (th.draft || th.messages.length === 0) continue;
    if (th.submissionId) {
      const explicit = opinionsById.get(th.submissionId);
      if (explicit) {
        explicit.threads.push(th);
        continue;
      }
    }
    const first = th.messages[0];
    let best: Extract<TimelineItem, { type: "opinion" }> | undefined;
    let bestDelta = Infinity;
    for (const o of opinions) {
      if (!samePerson(o.actor, first.author)) continue;
      const delta = Math.abs(o.at - first.at);
      if (delta <= NEAR_MS && delta < bestDelta) {
        best = o;
        bestDelta = delta;
      }
    }
    if (best) best.threads.push(th);
    else loose.push(th);
  }

  loose.sort((a, b) => a.messages[0].at - b.messages[0].at);
  for (const th of loose) {
    const first = th.messages[0];
    const last = items.at(-1);
    if (
      last?.type === "threads" &&
      samePerson(last.actor, first.author) &&
      first.at - last.at <= NEAR_MS
    ) {
      last.threads.push(th);
    } else {
      items.push({
        type: "threads",
        key: th.id,
        at: first.at,
        actor: first.author,
        threads: [th],
      });
    }
  }

  return items.sort((a, b) => a.at - b.at);
}
