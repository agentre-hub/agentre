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

  // 收集各轮次已出现过的提交哈希，便于后续轮次只展示本轮新增的提交。
  const commitsByRound = new Map<number, Commit[]>();
  for (const rd of r.rounds) {
    if (rd.commits.length > 0) commitsByRound.set(rd.n, rd.commits);
  }
  for (const e of r.timeline) {
    if (e.kind === "pushed" && e.commits && e.commits.length > 0) {
      commitsByRound.set(e.round, e.commits);
    }
  }
  const newCommitsInRound = (n: number, commits: Commit[]): Commit[] => {
    const prevShas = new Set<string>();
    for (const [rn, list] of commitsByRound) {
      if (rn < n) {
        for (const c of list) prevShas.add(c.sha);
      }
    }
    const seen = new Set<string>();
    const added: Commit[] = [];
    for (const c of commits) {
      if (prevShas.has(c.sha) || seen.has(c.sha)) continue;
      seen.add(c.sha);
      added.push(c);
    }
    return added;
  };

  const pushDelivery = (
    id: string,
    n: number,
    at: number,
    actor: Person,
    files: string[],
    commits: Commit[],
  ) => {
    const note = noteOf(n);
    // 已列在「本轮更新附件」（files）中的文件不再重复塞进交付说明附件，避免同一附件渲染两次。
    const fileSet = new Set(files);
    const attachments =
      n === r.round
        ? (r.descriptionAttachments ?? []).filter((a) => !fileSet.has(a.name))
        : [];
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
    const addedCommits = newCommitsInRound(n, commits);
    if (addedCommits.length > 0) {
      items.push({
        type: "commits",
        key: `${id}-c`,
        at: at + 1,
        actor,
        round: n,
        commits: addedCommits,
      });
    }
  };

  const hasFirstPush = r.timeline.some(
    (e) => e.kind === "pushed" && e.round === 1,
  );
  const threadToOpinion = new Map<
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
      // 本轮更新的附件以轮次的清单差异为准（与第 1 轮同口径）；pushed 事件上的列表可能是整份清单。
      pushDelivery(
        e.id,
        e.round,
        e.at,
        e.actor,
        roundOf(e.round)?.updatedFiles ?? e.updatedFiles ?? [],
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
      if (e.threadIds) {
        for (const tid of e.threadIds) {
          threadToOpinion.set(tid, it);
        }
      }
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
    const owner = threadToOpinion.get(th.id);
    if (owner) {
      owner.threads.push(th);
    } else {
      loose.push(th);
    }
  }

  loose.sort((a, b) => a.messages[0].at - b.messages[0].at);
  for (const th of loose) {
    const first = th.messages[0];
    items.push({
      type: "threads",
      key: th.id,
      at: first.at,
      actor: first.author,
      threads: [th],
    });
  }

  return items.sort((a, b) => a.at - b.at);
}
