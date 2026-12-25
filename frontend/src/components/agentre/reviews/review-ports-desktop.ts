// 桌面端审阅模块宿主适配器：把 Wails 绑定与本机会话 store 投影为共享包的 ReviewPorts。
//
// 纯映射函数均单独导出以便单测覆盖；`createDesktopReviewPorts` 负责组装 Wails 调用与事件订阅。
import {
  classifyDeliverableKind,
  parseUpstreamReason,
  type ActionResult,
  type Attachment,
  type ChecklistEvidence,
  type ChecklistItem,
  type ChecklistMark,
  type CreateReviewResult,
  type DeliverableAttachment,
  type DeliverablesResult,
  type DeliveryResult,
  type DiffRange,
  type FilesResult,
  type HostUnavailableReason,
  type LiveSessionState,
  type LiveSessionsMap,
  type MergeMethod,
  type MergeRefusal,
  type MergeResult,
  type NewReviewInput,
  type Person,
  type ProjectBranchesResult,
  type ReviewAgent,
  type ReviewDetail,
  type ReviewFileChange,
  type ReviewHost,
  type ReviewOrigin,
  type ReviewPorts,
  type ReviewProject,
  type ReviewStatus,
  type ReviewSummary,
  type ReviewTaskLink,
  type ReviewTaskOption,
  type ReviewThread,
  type Round,
  type ThreadAnchor,
  type ThreadMessage,
  type TimelineEvent,
  type UpstreamResult,
  type WithdrawResult,
} from "@agentre-hub/agentre-ui";

import {
  CloseReview,
  CreateReview,
  GetReview,
  IssueList,
  LoadOrg,
  ListReviews,
  MergeReview,
  ProjectListTree,
  ReadyReview,
  RemoteDeviceList,
  ReopenReview,
  RetryReviewUpstream,
  ReviewAddReviewer,
  ReviewApproveAllMarks,
  ReviewAttachmentAbortUpload,
  ReviewAttachmentAppendChunk,
  ReviewAttachmentBeginUpload,
  ReviewAttachmentDownload,
  ReviewAttachmentFinishUpload,
  ReviewAttachmentText,
  ReviewAttachmentURL,
  ReviewBranches,
  ReviewComment,
  ReviewDeleteThread,
  ReviewEditThread,
  ReviewFileAt,
  ReviewFiles,
  ReviewLookupConversations,
  ReviewOpenThread,
  ReviewPendingCommits,
  ReviewRemoveReviewer,
  ReviewReply,
  ReviewResolveThread,
  ReviewResumeWork,
  ReviewSetMark,
  ReviewStopWork,
  ReviewWithdrawComment,
  SubmitReview,
} from "../../../../wailsjs/go/app/App";
import type { app as appModels } from "../../../../wailsjs/go/models";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";

import { AGENTRE_UI_NAMESPACE } from "@agentre-hub/agentre-ui/i18n";

import i18n from "@/i18n";
import { errorText, parseCodedError } from "@/lib/app-error";
import { splitErrorDetail } from "@/lib/error-detail";
import { loadLocalDraft, saveLocalDraft } from "@/lib/local-drafts";
import { useChatStreamsStore } from "@/stores/chat-streams-store";
import type { LiveStream } from "@/stores/chat-streams/types";
import { useQueuedMessagesStore } from "@/stores/queued-messages-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionStatusStore } from "@/stores/session-status-store";
import type { AgentStatus } from "@/stores/types";

// ── 轻量结构型输入（与 Wails 生成 DTO 对齐，便于单测直接构造对象字面量） ───────

export type ReviewAttachmentLike = Omit<
  appModels.ReviewAttachmentDTO,
  "convertValues"
>;
export type ReviewReviewerLike = Omit<
  appModels.ReviewReviewerDTO,
  "convertValues"
>;
export type ReviewSummaryLike = Omit<
  appModels.ReviewSummaryDTO,
  "convertValues" | "reviewers"
> & {
  reviewers?: ReviewReviewerLike[];
};
export type ReviewRoundLike = Omit<
  appModels.ReviewRoundDTO,
  "convertValues" | "attachments" | "manifestDiff" | "checklist" | "commits"
> & {
  attachments?: ReviewAttachmentLike[];
  manifestDiff?: Array<{
    attachment: ReviewAttachmentLike;
    prev?: ReviewAttachmentLike;
    change: string;
  }>;
  checklist?: Array<{
    id: string;
    title: string;
    note?: string;
    state: string;
    reason?: string;
    evidence?: Array<{ kind: string; ref: string; label?: string }>;
  }>;
  commits?: Array<{ sha: string; subject: string }>;
};
export type ReviewDetailLike = {
  review: ReviewSummaryLike;
  rounds?: ReviewRoundLike[];
  checklist?: Array<{
    item: {
      id: string;
      title: string;
      note?: string;
      state: string;
      reason?: string;
      evidence?: Array<{ kind: string; ref: string; label?: string }>;
    };
    change?: string;
    previous?: {
      id: string;
      title: string;
      note?: string;
      state: string;
      reason?: string;
    };
    publishedMark?: string;
    draftMark?: string;
    keptApproved?: boolean;
  }>;
  reviewers?: ReviewReviewerLike[];
  activities?: Array<
    Omit<
      appModels.ReviewActivityDTO,
      "convertValues" | "attachments" | "commits"
    > & {
      attachments?: ReviewAttachmentLike[];
      commits?: Array<{ sha: string; subject: string }>;
    }
  >;
  plainComments?: Array<
    Omit<appModels.ReviewCommentDTO, "convertValues" | "attachments"> & {
      attachments?: ReviewAttachmentLike[];
    }
  >;
  threads?: Array<
    Omit<appModels.ReviewThreadDTO, "convertValues" | "comments"> & {
      comments?: Array<
        Omit<appModels.ReviewCommentDTO, "convertValues" | "attachments"> & {
          attachments?: ReviewAttachmentLike[];
        }
      >;
    }
  >;
  needsMe: boolean;
};

export type ConversationLookupEntry = {
  sessionId: number;
  exists: boolean;
  agentStatus: string;
  updatedAt: number;
  pendingAsk?: string;
  latestStep?: string;
  /** 当前活动（这一轮 / 这次等待）的起点（unix ms）；0 / 缺省表示后端拿不到。 */
  activitySince?: number;
};

type ReviewConversationLookupRow = Omit<
  appModels.ReviewConversationLookupDTO,
  "convertValues"
> & {
  pendingAsk?: string;
  latestStep?: string;
  activitySince?: number;
};

export type ReviewMappingContext = {
  projectsById: Map<number, ReviewProject>;
  agentsBySyncId: Map<string, ReviewAgent>;
  agentsById: Map<number, ReviewAgent>;
  devicesByFp: Map<string, { name: string; online: boolean }>;
  issuesById: Map<number, ReviewTaskLink>;
  conversations: Record<string, ConversationLookupEntry>;
  newCommitsCount?: number;
  mergePushTarget?: string;
};

const REVIEW_NOTE_KEY = "__note__";
const MAX_LINE_COMMENTABLE_BYTES = 1024 * 1024;

function isTextAttachmentReadable(a: Attachment): boolean {
  return a.size <= MAX_LINE_COMMENTABLE_BYTES;
}

export const REVIEW_SYNC_KINDS = new Set([
  "review",
  "review_activity",
  "review_thread",
  "review_comment",
  "review_mark",
  "issue",
]);

/** 后端审阅关联会话实时态的专用事件（review_svc.LiveChangedEvent）；不走 config:changed。 */
export const REVIEW_LIVE_EVENT = "review:live";

/** 判断 config:changed / sync:applied 载荷是否涉及审阅或关联任务，避免无关事件触发重拉 diff。 */
export function isReviewEventRelevant(payload: unknown): boolean {
  if (!Array.isArray(payload) || payload.length === 0) return false;
  return payload.some((k) => typeof k === "string" && REVIEW_SYNC_KINDS.has(k));
}

const DEFAULT_UPLOAD_CHUNK_BYTES = 512 * 1024;

function uint8ToBase64(bytes: Uint8Array): string {
  let binary = "";
  const step = 0x8000;
  for (let i = 0; i < bytes.length; i += step) {
    binary += String.fromCharCode(...bytes.subarray(i, i + step));
  }
  return btoa(binary);
}

export type ChunkedUploadBindings = {
  begin: (name: string, mime: string) => Promise<string>;
  append: (uploadId: string, chunkBase64: string) => Promise<void>;
  finish: (uploadId: string) => Promise<ReviewAttachmentLike>;
  abort: (uploadId: string) => Promise<void>;
};

/** 分块把浏览器 File 送到本机 attachment_svc，避免 25 MiB 整块 base64 过桥。 */
export async function uploadAttachmentChunked(
  file: File,
  onProgress: ((progress: number) => void) | undefined,
  bindings: ChunkedUploadBindings = {
    begin: ReviewAttachmentBeginUpload,
    append: ReviewAttachmentAppendChunk,
    finish: ReviewAttachmentFinishUpload,
    abort: ReviewAttachmentAbortUpload,
  },
  chunkBytes = DEFAULT_UPLOAD_CHUNK_BYTES,
): Promise<Attachment> {
  const uploadId = await bindings.begin(
    file.name,
    file.type || "application/octet-stream",
  );
  try {
    const buf = new Uint8Array(await file.arrayBuffer());
    const total = buf.byteLength;
    onProgress?.(0);
    if (total === 0) {
      await bindings.append(uploadId, "");
      onProgress?.(100);
    } else {
      let offset = 0;
      while (offset < total) {
        const end = Math.min(offset + chunkBytes, total);
        await bindings.append(
          uploadId,
          uint8ToBase64(buf.subarray(offset, end)),
        );
        offset = end;
        onProgress?.(Math.min(99, Math.round((offset / total) * 100)));
      }
    }
    const dto = await bindings.finish(uploadId);
    onProgress?.(100);
    return mapAttachment(dto);
  } catch (err) {
    await bindings.abort(uploadId).catch(() => undefined);
    throw err;
  }
}

function mapAttachment(a: ReviewAttachmentLike): Attachment {
  return {
    id: a.id || a.sha256.slice(0, 12),
    sha256: a.sha256,
    name: a.name,
    size: a.size,
    mime: a.mime,
    url: a.url || undefined,
    width: a.width || undefined,
    height: a.height || undefined,
  };
}

function mapPerson(
  actorKind: string,
  agentId: number,
  agentSyncId: string,
  ctx: ReviewMappingContext,
  fallbackName?: string,
): Person {
  if (actorKind !== "agent" && !agentSyncId && !agentId) {
    return { kind: "me" };
  }
  const bySync = agentSyncId ? ctx.agentsBySyncId.get(agentSyncId) : undefined;
  if (bySync) return bySync;
  const byId = agentId ? ctx.agentsById.get(agentId) : undefined;
  if (byId) return byId;
  if (actorKind === "agent" || agentSyncId || agentId) {
    return {
      kind: "agent",
      id: agentSyncId || String(agentId),
      name: fallbackName || agentSyncId || `#${agentId}`,
      color: "",
    };
  }
  return { kind: "me" };
}

export function mapHost(
  hostKind: string,
  hostDeviceFingerprint: string,
  hostIsLocal: boolean,
  devicesByFp: Map<string, { name: string; online: boolean }>,
): ReviewHost | undefined {
  if (!hostKind) return undefined;
  if (hostKind === "server") {
    return { kind: "server", online: true };
  }
  if (hostIsLocal) {
    return { kind: "local", online: true };
  }
  const dev = hostDeviceFingerprint
    ? devicesByFp.get(hostDeviceFingerprint)
    : undefined;
  return {
    kind: "agentred",
    deviceName: dev?.name,
    online: dev?.online ?? false,
  };
}

function mapOrigin(
  dto: ReviewSummaryLike,
  ctx: ReviewMappingContext,
): ReviewOrigin {
  const agent = mapPerson(
    dto.originAgentSyncId || dto.originAgentId ? "agent" : dto.originKind,
    dto.originAgentId,
    dto.originAgentSyncId,
    ctx,
  );
  // C5 契约：origin_conversation 非空时一律按 session 展示，不论 origin_kind 是什么。
  if (dto.originConversation) {
    const looked = ctx.conversations[dto.originConversation];
    const gone = looked ? !looked.exists : false;
    return {
      kind: "session",
      sessionId:
        looked && looked.sessionId > 0
          ? String(looked.sessionId)
          : dto.originConversation,
      conversation: dto.originConversation,
      title: dto.originTitle || dto.title,
      agent,
      gone,
    };
  }
  if (dto.originKind === "agent") {
    return { kind: "agent", agent };
  }
  return { kind: "me" };
}

function mapStatus(s: string): ReviewStatus {
  switch (s) {
    case "pending":
    case "changes":
    case "approved":
    case "merged":
    case "closed":
      return s;
    default:
      return "pending";
  }
}

export function mapSummary(
  dto: ReviewSummaryLike,
  ctx: ReviewMappingContext,
): ReviewSummary {
  const project = ctx.projectsById.get(dto.projectId) ?? {
    id: String(dto.projectId),
    name: dto.projectId > 0 ? `#${dto.projectId}` : "",
    color: "",
    icon: "folder",
  };
  const reviewers: Person[] = [];
  const reviewerConversations: Record<string, string> = {};
  const reviewerVerdicts: Record<
    string,
    { verdict: "changes" | "approve"; round: number }
  > = {};
  for (const r of dto.reviewers ?? []) {
    if (r.kind === "user") {
      reviewers.push({ kind: "me" });
    } else {
      const p = mapPerson("agent", r.agentId, r.agentSyncId, ctx, r.agentName);
      reviewers.push(p);
      if (p.kind === "agent") {
        if (r.conversation) reviewerConversations[p.id] = r.conversation;
        if (r.verdict === "changes" || r.verdict === "approve") {
          reviewerVerdicts[p.id] = {
            verdict: r.verdict,
            round: r.verdictRound,
          };
        }
      }
    }
  }
  if (reviewers.length === 0) {
    reviewers.push({ kind: "me" });
  }

  const host = dto.hasCode
    ? mapHost(
        dto.hostKind,
        dto.hostDeviceFingerprint,
        dto.hostIsLocal,
        ctx.devicesByFp,
      )
    : undefined;

  const task = dto.issueId > 0 ? ctx.issuesById.get(dto.issueId) : undefined;
  const deliverable =
    dto.attachmentCount > 0 || dto.checklistCount > 0
      ? {
          hasNote: true,
          fileCount: dto.attachmentCount,
          imageCount: 0,
          totalAttachments: dto.attachmentCount,
          checklistCount: dto.checklistCount || undefined,
        }
      : undefined;

  return {
    id: dto.syncId || String(dto.id),
    number: dto.id,
    title: dto.title,
    project,
    code:
      dto.hasCode && dto.sourceBranch
        ? { source: dto.sourceBranch, base: dto.baseBranch }
        : undefined,
    deliverable,
    status: mapStatus(dto.status),
    round: dto.round,
    unresolved: dto.unresolvedCount,
    unreviewedChecklist: dto.unseenCount || undefined,
    reviewers,
    reviewerConversations:
      Object.keys(reviewerConversations).length > 0
        ? reviewerConversations
        : undefined,
    reviewerVerdicts:
      Object.keys(reviewerVerdicts).length > 0 ? reviewerVerdicts : undefined,
    origin: mapOrigin(dto, ctx),
    host,
    updatedAt: dto.updatetime || dto.createtime,
    needsMe: dto.needsMe,
    task,
  };
}

function mapEvidence(
  ev: { kind: string; ref: string; label?: string },
  attByName: Map<string, Attachment>,
): ChecklistEvidence {
  if (ev.kind === "attachment") {
    const found = attByName.get(ev.ref);
    return {
      kind: "attachment",
      attachmentId: found?.id ?? ev.ref,
      label: ev.label || ev.ref,
    };
  }
  if (ev.kind === "commit") {
    return { kind: "commit", sha: ev.ref, label: ev.label };
  }
  return { kind: "file", path: ev.ref, label: ev.label };
}

function mapChecklistMark(m?: string): ChecklistMark | undefined {
  if (m === "approved" || m === "changes") return m;
  return undefined;
}

export function mapDetail(
  dto: ReviewDetailLike,
  ctx: ReviewMappingContext,
): ReviewDetail {
  const summary = mapSummary(dto.review, ctx);
  const rawRounds = dto.rounds ?? [];
  const latestRound = rawRounds[rawRounds.length - 1];

  const attBySha = new Map<string, Attachment>();
  const attByName = new Map<string, Attachment>();
  for (const rd of rawRounds) {
    for (const a of rd.attachments ?? []) {
      const mapped = mapAttachment(a);
      if (a.sha256) attBySha.set(a.sha256, mapped);
      attByName.set(a.name, mapped);
    }
  }

  const rounds: Round[] = rawRounds.map((rd) => ({
    n: rd.round,
    head: rd.headSha || undefined,
    base: rd.baseSha || undefined,
    at: rd.at,
    commits: (rd.commits ?? []).map((c) => ({
      sha: c.sha,
      subject: c.subject,
    })),
    updatedFiles: (rd.manifestDiff ?? [])
      .filter((d) => d.change === "added" || d.change === "modified")
      .map((d) => d.attachment.name),
    note: rd.note || undefined,
  }));

  const checklist: ChecklistItem[] = (dto.checklist ?? []).map((cv) => ({
    id: cv.item.id,
    title: cv.item.title,
    note: cv.item.note || undefined,
    state:
      cv.item.state === "partial" || cv.item.state === "skipped"
        ? cv.item.state
        : "done",
    reason: cv.item.reason || undefined,
    evidence:
      cv.item.evidence && cv.item.evidence.length > 0
        ? cv.item.evidence.map((e) => mapEvidence(e, attByName))
        : undefined,
    changed:
      cv.change === "added" ||
      cv.change === "updated" ||
      cv.change === "removed"
        ? cv.change
        : undefined,
    previous: cv.previous
      ? {
          title: cv.previous.title,
          note: cv.previous.note || undefined,
          state:
            cv.previous.state === "partial" || cv.previous.state === "skipped"
              ? cv.previous.state
              : "done",
          reason: cv.previous.reason || undefined,
        }
      : undefined,
    mark: mapChecklistMark(cv.publishedMark),
    draftMark: mapChecklistMark(cv.draftMark),
    keptApproved: cv.keptApproved || undefined,
  }));

  const checklistTitleById = new Map(checklist.map((c) => [c.id, c.title]));
  const pinCountByKey = new Map<string, number>();

  const threads: ReviewThread[] = (dto.threads ?? []).map((t) => {
    // 共享规则（pkg/syncwire/review）只认 "base" / "source"：base ↔ 左侧 original，source ↔ 右侧。
    const side: "original" | undefined =
      t.side === "base" ? "original" : undefined;
    const att = t.attachmentSha256
      ? attBySha.get(t.attachmentSha256)
      : undefined;
    const attId = att?.id ?? t.attachmentSha256 ?? "";
    // 附件跨轮以文件名识别，两个不同名文件可能共享相同内容哈希；优先用落库的 t.path。
    const attName = t.path || att?.name || attId;

    let anchor: ThreadAnchor;
    switch (t.anchor) {
      case "note_line":
        anchor = {
          kind: "attachmentLine",
          attachmentId: REVIEW_NOTE_KEY,
          name: REVIEW_NOTE_KEY,
          side,
          startLine: t.startLine || 1,
          endLine: t.endLine || t.startLine || 1,
        };
        break;
      case "file_line":
        anchor = {
          kind: "attachmentLine",
          attachmentId: attId,
          name: attName,
          side,
          startLine: t.startLine || 1,
          endLine: t.endLine || t.startLine || 1,
        };
        break;
      case "image": {
        const key = attName || t.attachmentSha256 || attId;
        const pin = (pinCountByKey.get(key) ?? 0) + 1;
        pinCountByKey.set(key, pin);
        anchor = {
          kind: "imagePin",
          attachmentId: attId,
          name: attName,
          x: t.x,
          y: t.y,
          pin,
        };
        break;
      }
      case "file":
        anchor = {
          kind: "attachmentFile",
          attachmentId: attId,
          name: attName,
        };
        break;
      case "checklist":
        anchor = {
          kind: "checklistItem",
          itemId: t.itemId,
          title: checklistTitleById.get(t.itemId) ?? t.itemId,
        };
        break;
      default:
        anchor = {
          kind: "codeLine",
          path: t.path,
          side,
          startLine: t.startLine || 1,
          endLine: t.endLine || t.startLine || 1,
        };
        break;
    }

    const messages: ThreadMessage[] = (t.comments ?? []).map((c) => ({
      id: c.syncId || String(c.id),
      author: mapPerson(c.actorKind, c.actorAgentId, c.actorAgentSyncId, ctx),
      at: c.createtime,
      body: c.body,
      attachments:
        c.attachments && c.attachments.length > 0
          ? c.attachments.map(mapAttachment)
          : undefined,
      deliveredConversation: c.deliveredConversation || undefined,
      deliveredQueueId: c.deliveredQueueId || undefined,
    }));

    const chatReplySession = t.chatReplyConversation
      ? ctx.conversations[t.chatReplyConversation]
      : undefined;

    return {
      id: t.syncId || String(t.id),
      round: t.round,
      anchor,
      snippet: t.snippet || undefined,
      messages,
      resolved: t.resolved,
      draft: t.draft || undefined,
      chatReplyRef: t.chatReplyConversation
        ? {
            sessionId:
              chatReplySession && chatReplySession.sessionId > 0
                ? String(chatReplySession.sessionId)
                : t.chatReplyConversation,
            messageId: t.chatReplyMessage || undefined,
            agent: mapPerson(
              "agent",
              t.chatReplyAgentId,
              t.chatReplyAgentSyncId,
              ctx,
            ),
            at: t.chatReplyAt,
          }
        : undefined,
    };
  });

  const timeline: TimelineEvent[] = [];
  let lastUpstreamAt = dto.review.updatetime || dto.review.createtime;

  for (const a of dto.activities ?? []) {
    const actor = mapPerson(
      a.actorKind,
      a.actorAgentId,
      a.actorAgentSyncId,
      ctx,
    );
    const id = a.syncId || String(a.id);
    switch (a.kind) {
      case "created":
        timeline.push({ id, at: a.at, actor, kind: "created" });
        break;
      case "pushed":
        timeline.push({
          id,
          at: a.at,
          actor,
          kind: "pushed",
          round: a.round,
          commits:
            a.commits && a.commits.length > 0
              ? a.commits.map((c) => ({ sha: c.sha, subject: c.subject }))
              : undefined,
        });
        break;
      case "submitted":
        timeline.push({
          id,
          at: a.at,
          actor,
          kind: "submitted",
          round: a.round,
          verdict: a.verdict === "approve" ? "approve" : "changes",
          count: a.commentCount,
          summary: a.summary || undefined,
          attachments:
            a.attachments && a.attachments.length > 0
              ? a.attachments.map(mapAttachment)
              : undefined,
          threadIds:
            a.threadSyncIds && a.threadSyncIds.length > 0
              ? a.threadSyncIds
              : undefined,
          fixAgent:
            a.fixAgentSyncId || a.fixAgentId
              ? mapPerson("agent", a.fixAgentId, a.fixAgentSyncId, ctx)
              : undefined,
        });
        break;
      case "requested": {
        const to = mapPerson("agent", a.toAgentId, a.toAgentSyncId, ctx);
        if (to.kind === "agent") {
          timeline.push({ id, at: a.at, actor, kind: "requested", to });
        }
        break;
      }
      case "merged":
        timeline.push({
          id,
          at: a.at,
          actor,
          kind: "merged",
          method: a.mergeMethod === "merge" ? "merge" : "squash",
          sha: a.mergedSha,
        });
        break;
      case "upstream": {
        lastUpstreamAt = a.at;
        const parsed = parseUpstreamReason(a.reason);
        timeline.push({
          id,
          at: a.at,
          actor,
          kind: "upstream",
          ok: a.ok,
          code: parsed.code,
          reason: parsed.reason,
        });
        break;
      }
      case "closed":
        timeline.push({ id, at: a.at, actor, kind: "closed" });
        break;
      case "reopened":
        timeline.push({ id, at: a.at, actor, kind: "reopened" });
        break;
    }
  }

  for (const c of dto.plainComments ?? []) {
    timeline.push({
      id: c.syncId || String(c.id),
      at: c.createtime,
      actor: mapPerson(c.actorKind, c.actorAgentId, c.actorAgentSyncId, ctx),
      kind: "commented",
      body: c.body,
      attachments:
        c.attachments && c.attachments.length > 0
          ? c.attachments.map(mapAttachment)
          : undefined,
      deliveredConversation: c.deliveredConversation || undefined,
      deliveredQueueId: c.deliveredQueueId || undefined,
    });
  }
  timeline.sort((a, b) => a.at - b.at);

  const upstream =
    dto.review.upstreamState || dto.review.upstreamError
      ? {
          url: "",
          lastSync: {
            ok: dto.review.upstreamState === "ok",
            at: lastUpstreamAt,
            ...parseUpstreamReason(dto.review.upstreamError),
          },
        }
      : undefined;

  return {
    ...summary,
    // 交付说明没有自己的附件：本轮附件是交付物里各自的一项，不再挂到说明下面重复一遍。
    description: latestRound?.note ?? "",
    checklist: checklist.length > 0 ? checklist : undefined,
    rounds,
    threads,
    timeline,
    newCommitsCount: ctx.newCommitsCount || undefined,
    mergePushTarget: ctx.mergePushTarget,
    upstream,
  };
}

function mapFileStatus(s: string): ReviewFileChange["status"] {
  switch (s) {
    case "A":
      return "added";
    case "D":
      return "deleted";
    case "R":
      return "renamed";
    default:
      return "modified";
  }
}

function mapDelivery(
  d?: Omit<appModels.ReviewDeliveryDTO, "convertValues"> | null,
): DeliveryResult | undefined {
  if (!d || !d.state) return undefined;
  if (d.state === "sent" || d.state === "queued" || d.state === "failed") {
    return { state: d.state, error: d.err || undefined };
  }
  return undefined;
}

/** 没有单独回显投递结果的动作：消息没送到就抛出，让调用处把原因显示出来。 */
function throwIfUndelivered(delivery: DeliveryResult | undefined): void {
  if (delivery?.state === "failed") {
    throw new Error(delivery.error || "delivery failed");
  }
}

function mapMergeRefusal(code?: string): MergeRefusal | null {
  switch (code) {
    case "conflict":
      return "conflict";
    case "base_checked_out":
      return "baseCheckedOut";
    case "source_moved":
      return "sourceMoved";
    case "host_unavailable":
      return "hostUnavailable";
    case "host_outdated":
      return "hostOutdated";
    case "push_rejected":
      return "pushRejected";
    case "auth_failed":
      return "authFailed";
    case "network":
      return "network";
    case "not_approved":
      return "notApproved";
    default:
      return null;
  }
}

export function mapMergeResult(
  dto: Omit<
    appModels.ReviewMergeResultDTO,
    "convertValues" | "review" | "delivery" | "deliveries"
  > & {
    delivery?: Omit<appModels.ReviewDeliveryDTO, "convertValues"> | null;
    deliveries?: ReadonlyArray<
      Omit<appModels.ReviewDeliveryDTO, "convertValues">
    > | null;
  },
): MergeResult {
  if (!dto.ok) {
    const reason = mapMergeRefusal(dto.errorCode);
    if (!reason) {
      throw new Error(dto.detail || dto.errorCode || "merge failed");
    }
    return {
      ok: false,
      reason,
      detail: dto.detail || undefined,
      files: dto.files && dto.files.length > 0 ? dto.files : undefined,
    };
  }
  let upstream: UpstreamResult | undefined;
  if (dto.upstreamState || dto.upstreamError) {
    upstream = {
      ok: dto.upstreamState === "ok",
      ...parseUpstreamReason(dto.upstreamError),
    };
  }
  return {
    ok: true,
    upstream,
    delivery: mapDelivery(dto.delivery),
  };
}

export function mapFilesResult(
  dto: Omit<
    appModels.ReviewFilesResultDTO,
    "convertValues" | "files" | "commits"
  > & {
    files?: Array<Omit<appModels.ReviewFileChangeDTO, "convertValues">>;
  },
  host: ReviewHost,
): FilesResult {
  if (!dto.ok) {
    return {
      ok: false,
      reason: (dto.unavailableReason as HostUnavailableReason) || "missing",
      host,
      detail: dto.unavailableDetail || undefined,
    };
  }
  return {
    ok: true,
    baseCommit: dto.leftCommit || dto.baseSha || undefined,
    headCommit: dto.rightCommit || dto.head || undefined,
    baseUpdated: dto.baseUpdated || undefined,
    truncated: dto.truncated || undefined,
    files: (dto.files ?? []).map((f) => ({
      path: f.path,
      oldPath: f.oldPath || undefined,
      status: mapFileStatus(f.status),
      added: f.added,
      deleted: f.deleted,
      binary: f.binary || undefined,
      oldSize: f.oldSize,
      newSize: f.newSize,
    })),
  };
}

// ── 实时会话状态投影（从既有 store 读取，不订阅 token delta） ────────────────────

function findActiveStreamForSession(
  streams: Map<number, Map<number, LiveStream>>,
  sessionId: number,
): LiveStream | undefined {
  const byMsg = streams.get(sessionId);
  if (!byMsg) return undefined;
  let latest: LiveStream | undefined;
  for (const s of byMsg.values()) {
    if (s.background) continue;
    if (!latest || s.streamStartedAt >= latest.streamStartedAt) {
      latest = s;
    }
  }
  return latest;
}

function extractPendingAsk(stream: LiveStream | undefined): string | undefined {
  if (!stream) return undefined;
  for (let i = stream.liveBlocks.length - 1; i >= 0; i--) {
    const b = stream.liveBlocks[i];
    if (b.toolApproval && b.toolApproval.status === "pending") {
      return b.toolApproval.toolName || b.toolApproval.toolKey;
    }
    if (
      b.askUserQuestion &&
      !b.askUserQuestion.answered &&
      !b.askUserQuestion.skipped &&
      !b.askUserQuestion.expired
    ) {
      const first = b.askUserQuestion.questions?.[0];
      return first?.question || first?.header;
    }
    if (b.toolPermission && !b.toolPermission.resolved) {
      return b.toolPermission.toolName;
    }
    if (b.execApproval && b.execApproval.status === "pending") {
      return (
        b.execApproval.description ||
        b.execApproval.commandPreview ||
        b.execApproval.commandText
      );
    }
  }
  return undefined;
}

function extractLatestToolStep(
  stream: LiveStream | undefined,
): string | undefined {
  if (!stream) return undefined;
  for (let i = stream.liveBlocks.length - 1; i >= 0; i--) {
    const b = stream.liveBlocks[i];
    if (b.type === "tool_use" && b.toolName) {
      return b.toolName;
    }
  }
  return undefined;
}

/** 从桌面端现有会话 store 同步读取一组 conversation 的实时态，不订阅逐 token 流。 */
export function readLiveSessions(
  conversations: string[],
  convLookup: Record<string, ConversationLookupEntry>,
): LiveSessionsMap {
  const statuses = useSessionStatusStore.getState().statuses;
  const streams = useChatStreamsStore.getState().streams;
  const queuedBySession = useQueuedMessagesStore.getState().queuedBySession;
  const metas = useSessionMetaStore.getState().metas;

  const out: LiveSessionsMap = {};
  for (const conv of conversations) {
    const looked = convLookup[conv];
    if (!looked || !looked.exists || looked.sessionId <= 0) {
      out[conv] = { state: "unknown", since: 0, queuedIds: [] };
      continue;
    }
    const sid = looked.sessionId;
    const st = statuses.get(sid);
    const stream = findActiveStreamForSession(streams, sid);
    const queuedItems = queuedBySession.get(sid)?.items ?? [];
    const queuedIds = queuedItems.map((q) => q.id);
    const meta = metas.get(sid);

    const agentStatus = st?.agentStatus ?? looked.agentStatus;
    const streamAsk = extractPendingAsk(stream);
    // 有活跃 LiveStream 时以流内块为准；未打开对话面板时回退到后端持久化快照。
    const ask = stream
      ? streamAsk
      : st?.needsAttention || agentStatus === "waiting"
        ? looked.pendingAsk || undefined
        : undefined;
    let state: LiveSessionState["state"];
    let step: string | undefined;

    if (st?.needsAttention || agentStatus === "waiting" || ask) {
      state = "waiting";
    } else if (agentStatus === "running" || stream) {
      state = "running";
      step = stream
        ? extractLatestToolStep(stream)
        : looked.latestStep || undefined;
    } else if (queuedIds.length > 0) {
      state = "queued";
    } else if (agentStatus) {
      state = "idle";
    } else {
      state = "unknown";
    }

    // 「开始了多久」按当前活动算：running 取这一轮开跑、waiting 取这次提问 / 审批出现的
    // 那一刻（后端从转录给出的 activitySince）。打开着对话面板开始新一轮时，convCache 里
    // 的 activitySince 可能还停在上一轮，取与当前流起点的较新值，免得新轮显示上一轮的年龄。
    const activitySince = looked.activitySince ?? 0;
    const activeSince =
      state === "running" || state === "waiting"
        ? Math.max(activitySince, stream?.streamStartedAt ?? 0)
        : 0;
    const since =
      activeSince > 0
        ? activeSince
        : stream?.streamStartedAt ||
          meta?.lastMessageAt ||
          looked.updatedAt ||
          0;

    out[conv] = {
      state,
      since,
      step,
      ask,
      sessionId: String(sid),
      queuedIds,
    };
  }
  return out;
}

// ── 看板卡片胶囊批量映射 ──────────────────────────────────────────────────────

export function mapIssueChipsToReviewSummaries(
  chips: Array<Omit<appModels.ReviewIssueChipDTO, "convertValues">>,
): ReviewSummary[] {
  const n = chips.length;
  return chips.map((c, idx) => ({
    id: c.reviewSyncId || String(c.reviewId),
    number: c.reviewId,
    title: c.title || c.shortId || `#${c.reviewId}`,
    project: { id: "0", name: "", color: "", icon: "folder" },
    status: mapStatus(c.status),
    round: c.round,
    unresolved: c.unresolvedCount,
    reviewers: [{ kind: "me" }],
    origin: { kind: "me" },
    // ListByIssues 按更新时间倒序返回；用递减序号保持同序供 pickCardReview 选最新。
    updatedAt: n - idx,
    needsMe: false,
  }));
}

// ── 桌面端 ReviewPorts 工厂 ───────────────────────────────────────────────────

/**
 * Wails 拒绝时给的是裸字符串，带码的还是 `agentre-code:<码> <文案>`；共享包按
 * `err.message` 上屏。这里在端口出口统一换成只带本地化文案的 Error，免得用户读到内部前缀。
 */
export class ReviewPortError extends Error {
  /** 后端业务码（internal/pkg/code）；不带码的失败为 undefined。 */
  readonly code?: number;
  constructor(message: string, code: number | undefined, cause: unknown) {
    super(message, { cause });
    this.name = "ReviewPortError";
    this.code = code;
  }
}

/** 端口拒绝时带的后端业务码（不带码为 undefined）。 */
export function reviewPortErrorCode(err: unknown): number | undefined {
  return err instanceof ReviewPortError ? err.code : undefined;
}

function toReadableError(err: unknown): unknown {
  const raw = errorText(err);
  const coded = parseCodedError(raw.trim());
  if (coded) return new ReviewPortError(coded.message, coded.code, err);
  if (err instanceof Error) return err;
  return new ReviewPortError(raw, undefined, err);
}

/**
 * 带业务码的失败本身就是一句本地化事实，接在「什么没成」后面说；不带码的是机器原话，
 * 交回共享包：正文只说「什么没成」，原文进详情。
 */
export function describeReviewFailure(
  err: unknown,
  what: string,
): { message: string; detail?: string } | undefined {
  if (reviewPortErrorCode(err) === undefined) return undefined;
  const { msg, detail } = splitErrorDetail(err);
  const uiT = i18n.getFixedT(null, AGENTRE_UI_NAMESPACE);
  return {
    message: uiT("review.labelValue", { label: what, value: msg }),
    detail,
  };
}

function withReadableErrors(ports: ReviewPorts): ReviewPorts {
  const wrapped: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(ports)) {
    wrapped[key] =
      typeof value === "function"
        ? (...args: unknown[]) => {
            const out: unknown = (value as (...a: unknown[]) => unknown)(
              ...args,
            );
            return out instanceof Promise
              ? out.catch((err: unknown) => {
                  throw toReadableError(err);
                })
              : out;
          }
        : value;
  }
  return wrapped as unknown as ReviewPorts;
}

function flattenProjects(
  nodes: appModels.ProjectTreeNode[] | null | undefined,
  depth = 0,
  parentId?: string,
  out: ReviewProject[] = [],
): ReviewProject[] {
  for (const n of nodes ?? []) {
    const proj = n.project;
    if (proj) {
      const id = String(proj.id);
      out.push({
        id,
        name: proj.name,
        color: proj.color || "",
        icon: proj.icon || "folder",
        depth,
        parentId,
      });
      if (n.children && n.children.length > 0) {
        flattenProjects(n.children, depth + 1, id, out);
      }
    } else if (n.children && n.children.length > 0) {
      flattenProjects(n.children, depth, parentId, out);
    }
  }
  return out;
}

function toAttachmentInputDTOs(
  atts?: Attachment[],
): appModels.ReviewAttachmentInputDTO[] {
  if (!atts || atts.length === 0) return [];
  return atts.map((a) => ({
    sha256: a.sha256 || a.id,
    name: a.name,
    mime: a.mime,
    width: a.width ?? 0,
    height: a.height ?? 0,
  }));
}

export type ReviewDeliveryLike = Omit<
  appModels.ReviewDeliveryDTO,
  "convertValues"
>;

/**
 * 把后端审阅写操作返回的 queued 投递同步进 useQueuedMessagesStore：
 * readLiveSessions 从该 store 读取 queuedIds，桌面端才能显示「排队中」与「撤回」，
 * 并在随后的 steer_consumed 事件到来时自动清掉。
 */
export function recordQueuedDeliveries(
  primary?: ReviewDeliveryLike | null,
  all?: ReadonlyArray<ReviewDeliveryLike | null | undefined> | null,
): void {
  const list: Array<ReviewDeliveryLike | null | undefined> = [];
  if (all && all.length > 0) list.push(...all);
  if (primary) list.push(primary);
  if (list.length === 0) return;

  const store = useQueuedMessagesStore.getState();
  const seen = new Set<string>();
  for (const d of list) {
    if (!d || d.state !== "queued") continue;
    if (!d.sessionId || d.sessionId <= 0 || !d.queueId) continue;
    const key = `${d.sessionId}:${d.queueId}`;
    if (seen.has(key)) continue;
    seen.add(key);
    store.append(d.sessionId, {
      id: d.queueId,
      text: d.text ?? "",
      cancellable: true,
    });
  }
}

function removeQueuedMessageById(queueId: string, sessionId?: number): void {
  if (!queueId) return;
  const store = useQueuedMessagesStore.getState();
  if (sessionId && sessionId > 0) {
    store.consume(sessionId, [queueId]);
    return;
  }
  for (const [sid, qState] of store.queuedBySession.entries()) {
    if (qState.items.some((it) => it.id === queueId)) {
      store.consume(sid, [queueId]);
    }
  }
}

function serializeLiveProjection(
  conversations: string[],
  convLookup: Record<string, ConversationLookupEntry>,
): string {
  const projected = readLiveSessions(conversations, convLookup);
  return conversations
    .map((c) => {
      const s = projected[c];
      if (!s) return `${c}:`;
      return `${c}:${s.state}|${s.step ?? ""}|${s.ask ?? ""}|${s.sessionId ?? ""}|${s.queuedIds.join(",")}`;
    })
    .join("\n");
}

export function createDesktopReviewPorts(): ReviewPorts {
  // withdrawCache 仅用于 withdraw 撤回时把原文与附件放回输入框，不作为读路径缓存。
  const withdrawCache = new Map<string, ReviewDetailLike>();
  const shaByAttId = new Map<string, string>();
  // convCache 仅缓存已确认存在的会话映射；不存在的会话绝不冻住，下次重新查。
  const convCache: Record<string, ConversationLookupEntry> = {};

  type LoadedDetail = {
    dto: ReviewDetailLike;
    detail: ReviewDetail;
  };
  // 同一条审阅并发的 get / deliverables / files 共用一次在途 GetReview 与上下文加载；
  // list() 同样共享在途请求；settle 后立即移除，保证下一轮一定拿到新数据。
  const inFlightDetail = new Map<string, Promise<LoadedDetail>>();
  let inFlightList: Promise<ReviewSummary[]> | null = null;

  // 变更事件只接一次再分发：先作废在途的旧请求（它可能读到变更前的数据），
  // 各订阅者随后的读取才会共用同一个新请求。
  const changeListeners = new Set<() => void>();
  let stopChangeEvents: (() => void) | undefined;
  const onChangeEvent = (payload: unknown) => {
    if (!isReviewEventRelevant(payload)) return;
    inFlightDetail.clear();
    inFlightList = null;
    for (const cb of [...changeListeners]) cb();
  };

  // 关联会话实时态变更（review:live）独立分发：仅递增 liveEpoch 并唤醒 subscribeLive，
  // 让未在 ChatPanel 打开的审阅会话也能实时重查状态，而不触发详情/diff 重拉。
  let liveEpoch = 0;
  let reconcilingStatus = false;
  const convLookupEpoch: Record<string, number> = {};
  const liveChangeListeners = new Set<() => void>();
  let stopLiveChangeEvents: (() => void) | undefined;
  const onLiveChangeEvent = () => {
    liveEpoch++;
    for (const cb of [...liveChangeListeners]) cb();
  };

  function recordConvRows(
    rows: Array<ReviewConversationLookupRow> | null | undefined,
  ) {
    for (const row of rows ?? []) {
      if (row?.conversation && row.exists && row.sessionId > 0) {
        convCache[row.conversation] = {
          sessionId: row.sessionId,
          exists: true,
          agentStatus: row.agentStatus,
          updatedAt: row.updatedAt,
          pendingAsk: row.pendingAsk || undefined,
          latestStep: row.latestStep || undefined,
          activitySince: row.activitySince || undefined,
        };
      }
    }
  }

  async function loadContext(
    conversations: string[],
  ): Promise<ReviewMappingContext> {
    const [projNodes, orgResp, devices, issueResp, convRows] =
      await Promise.all([
        ProjectListTree().catch(() => []),
        LoadOrg().catch(() => null),
        RemoteDeviceList().catch(() => []),
        IssueList({
          scope: "all",
          projectID: 0,
          keyword: "",
          labelIDs: [],
          labelMatchAll: false,
          noLabel: false,
          updatedFrom: 0,
          updatedTo: 0,
          createdFrom: 0,
          createdTo: 0,
          doneWithinDays: 0,
          sort: "",
        } as appModels.IssueListRequest).catch(() => null),
        conversations.length > 0
          ? ReviewLookupConversations(conversations).catch(() => [])
          : Promise.resolve([]),
      ]);

    const currentConvs: Record<string, ConversationLookupEntry> = {
      ...convCache,
    };
    for (const row of (convRows ?? []) as ReviewConversationLookupRow[]) {
      if (row?.conversation) {
        currentConvs[row.conversation] = {
          sessionId: row.sessionId,
          exists: row.exists,
          agentStatus: row.agentStatus,
          updatedAt: row.updatedAt,
          pendingAsk: row.pendingAsk || undefined,
          latestStep: row.latestStep || undefined,
        };
      }
    }
    recordConvRows(convRows as ReviewConversationLookupRow[]);

    const flatProjs = flattenProjects(projNodes);
    const projectsById = new Map<number, ReviewProject>();
    for (const p of flatProjs) {
      projectsById.set(Number(p.id), p);
    }

    const agentsBySyncId = new Map<string, ReviewAgent>();
    const agentsById = new Map<number, ReviewAgent>();
    for (const a of orgResp?.agents ?? []) {
      const ra: ReviewAgent = {
        kind: "agent",
        id: a.syncId || String(a.id),
        name: a.name,
        color: a.avatarColor || "",
        avatarIcon: a.avatarIcon || undefined,
        avatarDataUrl: a.avatarDataUrl || undefined,
      };
      if (a.syncId) agentsBySyncId.set(a.syncId, ra);
      agentsById.set(a.id, ra);
    }

    const devicesByFp = new Map<string, { name: string; online: boolean }>();
    for (const d of devices ?? []) {
      if (d.daemonFingerprint) {
        devicesByFp.set(d.daemonFingerprint, {
          name: d.name || d.daemonFingerprint,
          online: Boolean(d.online),
        });
      }
    }

    const issuesById = new Map<number, ReviewTaskLink>();
    for (const iss of issueResp?.issues ?? []) {
      issuesById.set(iss.id, {
        id: String(iss.id),
        number: iss.id,
        title: iss.title,
        stage: iss.stage,
      });
    }

    return {
      projectsById,
      agentsBySyncId,
      agentsById,
      devicesByFp,
      issuesById,
      conversations: currentConvs,
    };
  }

  function rememberAttachments(detail: ReviewDetailLike) {
    for (const rd of detail.rounds ?? []) {
      for (const a of rd.attachments ?? []) {
        if (a.sha256) {
          shaByAttId.set(a.id || a.sha256.slice(0, 12), a.sha256);
          shaByAttId.set(a.sha256, a.sha256);
        }
      }
    }
  }

  function resolveSha(attIdOrSha: string): string {
    return shaByAttId.get(attIdOrSha) ?? attIdOrSha;
  }

  function loadDetailShared(id: string): Promise<LoadedDetail> {
    const existing = inFlightDetail.get(id);
    if (existing) return existing;

    const promise = (async (): Promise<LoadedDetail> => {
      const dto = await GetReview(id);
      withdrawCache.set(id, dto);
      rememberAttachments(dto);

      const convs = new Set<string>();
      if (dto.review.originConversation) {
        convs.add(dto.review.originConversation);
      }
      for (const r of dto.reviewers ?? []) {
        if (r.conversation) convs.add(r.conversation);
      }
      for (const t of dto.threads ?? []) {
        if (t.chatReplyConversation) convs.add(t.chatReplyConversation);
      }
      const [ctx, pending] = await Promise.all([
        loadContext([...convs]),
        dto.review.hasCode
          ? ReviewPendingCommits(id).catch(() => null)
          : Promise.resolve(null),
      ]);
      ctx.newCommitsCount = pending?.count ?? 0;
      ctx.mergePushTarget = pending?.pushTargetKnown
        ? pending.pushTarget
        : undefined;
      const detail = mapDetail(dto, ctx);
      return { dto, detail };
    })().finally(() => {
      if (inFlightDetail.get(id) === promise) {
        inFlightDetail.delete(id);
      }
    });

    inFlightDetail.set(id, promise);
    return promise;
  }

  const ports: ReviewPorts = {
    list(): Promise<ReviewSummary[]> {
      if (inFlightList) return inFlightList;
      const promise = (async (): Promise<ReviewSummary[]> => {
        const res = await ListReviews({
          projectId: 0,
          projectIds: [],
          status: "all",
          statuses: [],
          originKind: "",
          keyword: "",
          needsMe: false,
        } as appModels.ReviewListRequest);
        const items = res?.items ?? [];
        const convs = new Set<string>();
        for (const it of items) {
          if (it.originConversation) convs.add(it.originConversation);
          for (const r of it.reviewers ?? []) {
            if (r.conversation) convs.add(r.conversation);
          }
        }
        const ctx = await loadContext([...convs]);
        return items.map((it) => mapSummary(it, ctx));
      })().finally(() => {
        if (inFlightList === promise) {
          inFlightList = null;
        }
      });
      inFlightList = promise;
      return promise;
    },

    async get(id: string): Promise<ReviewDetail> {
      const { detail } = await loadDetailShared(id);
      return detail;
    },

    async files(id: string, range: DiffRange): Promise<FilesResult> {
      const rangeStr =
        range.kind === "incremental"
          ? "since_previous"
          : range.kind === "round"
            ? "round"
            : "all";
      const [dto, loaded] = await Promise.all([
        ReviewFiles({
          reviewRef: id,
          range: rangeStr,
          round: range.kind === "round" ? range.n : 0,
        } as appModels.ReviewFilesRequest),
        loadDetailShared(id).catch(() => null),
      ]);
      const host = loaded?.detail.host ?? { kind: "local", online: false };
      return mapFilesResult(dto, host);
    },

    async fileAt(id: string, commit: string, path: string) {
      const dto = await ReviewFileAt({
        reviewRef: id,
        commit,
        path,
      } as appModels.ReviewFileAtRequest);
      return {
        content: dto.content,
        exists: dto.exists,
        tooLarge: dto.tooLarge || undefined,
      };
    },

    async deliverables(
      id: string,
      range: DiffRange,
    ): Promise<DeliverablesResult> {
      const { dto, detail } = await loadDetailShared(id);

      const rounds = dto.rounds ?? [];
      const targetRound =
        range.kind === "round"
          ? (rounds.find((r) => r.round === range.n) ??
            rounds[rounds.length - 1])
          : rounds[rounds.length - 1];
      const prevRound =
        targetRound && targetRound.round > 1
          ? rounds.find((r) => r.round === targetRound.round - 1)
          : undefined;

      const diffEntries = targetRound?.manifestDiff ?? [];
      const rawList: Array<{
        att: Attachment;
        prev: Attachment | undefined;
        status: DeliverableAttachment["status"];
      }> =
        diffEntries.length > 0
          ? diffEntries.map((d) => ({
              att: mapAttachment(d.attachment),
              prev: d.prev ? mapAttachment(d.prev) : undefined,
              status:
                d.change === "added"
                  ? "added"
                  : d.change === "modified"
                    ? "modified"
                    : d.change === "removed"
                      ? "deleted"
                      : "unchanged",
            }))
          : (targetRound?.attachments ?? []).map((a) => ({
              att: mapAttachment(a),
              prev: undefined,
              status: "added",
            }));

      const visibleEntries =
        range.kind === "incremental"
          ? rawList.filter((e) => e.status !== "unchanged")
          : rawList;

      // 并行加载所有附件的 URL 与文本内容，避免多附件时串行等待。
      const items = await Promise.all(
        visibleEntries.map(async (entry): Promise<DeliverableAttachment> => {
          const kind = classifyDeliverableKind(entry.att);
          const item: DeliverableAttachment = {
            id: entry.att.id,
            sha256: entry.att.sha256,
            prevId: entry.prev?.id,
            name: entry.att.name,
            kind,
            mime: entry.att.mime,
            size: entry.att.size,
            status: entry.status,
            width: entry.att.width,
            height: entry.att.height,
          };
          if (kind === "image") {
            const [url, prevUrl] = await Promise.all([
              entry.att.sha256 && entry.status !== "deleted"
                ? ReviewAttachmentURL(entry.att.sha256, entry.att.name).catch(
                    () => undefined,
                  )
                : Promise.resolve(undefined),
              entry.prev?.sha256
                ? ReviewAttachmentURL(entry.prev.sha256, entry.prev.name).catch(
                    () => undefined,
                  )
                : Promise.resolve(undefined),
            ]);
            item.url = url;
            item.prevUrl = prevUrl;
          } else if (
            (kind === "markdown" || kind === "text") &&
            isTextAttachmentReadable(entry.att)
          ) {
            const [modified, original] = await Promise.all([
              entry.att.sha256 && entry.status !== "deleted"
                ? ReviewAttachmentText(entry.att.sha256).catch(() => undefined)
                : Promise.resolve(undefined),
              entry.prev?.sha256
                ? ReviewAttachmentText(entry.prev.sha256).catch(() => undefined)
                : Promise.resolve(undefined),
            ]);
            item.modified = modified;
            item.original = original;
          }
          return item;
        }),
      );

      const noteChanged =
        range.kind === "incremental" && prevRound
          ? (targetRound?.note ?? "") !== (prevRound.note ?? "")
          : undefined;

      return {
        note: targetRound?.note ?? "",
        noteAttachments: [],
        noteChanged,
        checklist: detail.checklist ?? [],
        items,
      };
    },

    async addThread(id, t): Promise<void> {
      const a = t.anchor;
      const req: Partial<appModels.ReviewOpenThreadRequest> = {
        reviewRef: id,
        round: t.round ?? 0,
        body: t.body,
        ...(t.snippet !== undefined ? { snippet: t.snippet } : {}),
        attachments: toAttachmentInputDTOs(t.attachments),
      };
      switch (a.kind) {
        case "codeLine":
          req.anchor = "code";
          req.path = a.path;
          req.side = a.side === "original" ? "base" : "source";
          req.startLine = a.startLine;
          req.endLine = a.endLine;
          break;
        case "attachmentLine":
          if (a.attachmentId === REVIEW_NOTE_KEY) {
            req.anchor = "note_line";
          } else {
            req.anchor = "file_line";
            req.attachmentSha256 = resolveSha(a.attachmentId);
            req.path = a.name;
          }
          req.side = a.side === "original" ? "base" : "source";
          req.startLine = a.startLine;
          req.endLine = a.endLine;
          break;
        case "imagePin":
          req.anchor = "image";
          req.attachmentSha256 = resolveSha(a.attachmentId);
          req.path = a.name;
          req.x = a.x;
          req.y = a.y;
          break;
        case "attachmentFile":
          req.anchor = "file";
          req.attachmentSha256 = resolveSha(a.attachmentId);
          req.path = a.name;
          break;
        case "checklistItem":
          req.anchor = "checklist";
          req.itemId = a.itemId;
          break;
      }
      await ReviewOpenThread(req as appModels.ReviewOpenThreadRequest);
    },

    async updateDraft(id, threadId, body, attachments): Promise<void> {
      await ReviewEditThread({
        reviewRef: id,
        threadRef: threadId,
        body,
        hasAttachments: attachments !== undefined,
        attachments: toAttachmentInputDTOs(attachments),
      } as appModels.ReviewEditThreadRequest);
    },

    // 与界面插件、记忆页共用同一份本机草稿存储（键以 review: 开头，不会撞上），一起受上限约束。
    loadInputDraft(key) {
      return loadLocalDraft(key);
    },
    saveInputDraft(key, values) {
      saveLocalDraft(key, values);
    },

    async deleteDraft(id, threadId): Promise<void> {
      await ReviewDeleteThread(id, threadId);
    },

    async reply(id, threadId, input): Promise<ActionResult> {
      const res = await ReviewReply({
        reviewRef: id,
        threadRef: threadId,
        body: input.body,
        attachments: toAttachmentInputDTOs(input.attachments),
        toAgents: input.toAgentIds ?? [],
      } as appModels.ReviewReplyRequest);
      recordQueuedDeliveries(res?.delivery, res?.deliveries);
      return { delivery: mapDelivery(res?.delivery) };
    },

    commentPublishesDrafts: true,

    describeFailure: describeReviewFailure,

    async comment(id, input): Promise<ActionResult> {
      const res = await ReviewComment({
        reviewRef: id,
        body: input.body,
        attachments: toAttachmentInputDTOs(input.attachments),
        toAgents: input.toAgentIds ?? [],
        publishDrafts: input.publishDrafts ?? false,
      } as appModels.ReviewCommentRequest);
      recordQueuedDeliveries(res?.delivery, res?.deliveries);
      return { delivery: mapDelivery(res?.delivery) };
    },

    async setReviewer(id, agentId, on): Promise<ActionResult> {
      const req = {
        reviewRef: id,
        agentId: Number.isInteger(Number(agentId)) ? Number(agentId) : 0,
        agentSyncId: agentId,
        kind: "agent",
      } as appModels.ReviewReviewerRequest;
      // 移开最后一个待审者让审阅通过时，后端同样会投递「审阅已通过」给来源会话。
      const res = on
        ? await ReviewAddReviewer(req)
        : await ReviewRemoveReviewer(req);
      recordQueuedDeliveries(res?.delivery, res?.deliveries);
      return { delivery: mapDelivery(res?.delivery) };
    },

    async withdraw(id: string, messageId: string): Promise<WithdrawResult> {
      // 撤回前从缓存找原文、附件与排队句柄，便于退回输入框并清理本地队列状态。
      const cached = withdrawCache.get(id);
      let foundBody = "";
      let foundAttachments: Attachment[] | undefined;
      let foundQueueId = "";
      let foundConv = "";
      if (cached) {
        const all = [
          ...(cached.plainComments ?? []),
          ...(cached.threads ?? []).flatMap((t) => t.comments ?? []),
        ];
        const hit = all.find(
          (c) => c.syncId === messageId || String(c.id) === messageId,
        );
        if (hit) {
          foundBody = hit.body;
          foundQueueId = hit.deliveredQueueId ?? "";
          foundConv = hit.deliveredConversation ?? "";
          if (hit.attachments && hit.attachments.length > 0) {
            foundAttachments = hit.attachments.map(mapAttachment);
          }
        }
      }
      await ReviewWithdrawComment(id, messageId);
      if (foundQueueId) {
        const sid = foundConv ? convCache[foundConv]?.sessionId : undefined;
        removeQueuedMessageById(foundQueueId, sid);
      }
      return foundAttachments
        ? { body: foundBody, attachments: foundAttachments }
        : foundBody;
    },

    async stopWork(id, agentId): Promise<void> {
      await ReviewStopWork({
        reviewRef: id,
        role: "",
        agentId: 0,
        agentSyncId: agentId,
        conversation: "",
      } as appModels.ReviewWorkRequest);
    },

    async resumeWork(id, agentId): Promise<void> {
      const res = await ReviewResumeWork({
        reviewRef: id,
        role: "",
        agentId: 0,
        agentSyncId: agentId,
        conversation: "",
      } as appModels.ReviewWorkRequest);
      recordQueuedDeliveries(res);
      throwIfUndelivered(mapDelivery(res));
    },

    async resolveThread(id, threadId, resolved): Promise<void> {
      await ReviewResolveThread(id, threadId, resolved);
    },

    async setChecklistMark(id, itemId, mark): Promise<void> {
      await ReviewSetMark(id, itemId, mark ?? "");
    },

    async approveAllChecklist(id): Promise<void> {
      await ReviewApproveAllMarks(id);
    },

    async submit(id, input): Promise<ActionResult> {
      const res = await SubmitReview({
        reviewRef: id,
        verdict: input.verdict,
        summary: input.summary,
        attachments: toAttachmentInputDTOs(input.attachments),
        viewedRound: input.viewedRound,
        fixAgentId: 0,
        fixAgentSyncId: input.fixAgentId ?? "",
        toAgents: input.toAgentIds ?? [],
      } as appModels.ReviewSubmitRequest);
      recordQueuedDeliveries(res?.delivery, res?.deliveries);
      return { delivery: mapDelivery(res?.delivery) };
    },

    async ready(id: string): Promise<ActionResult> {
      const res = await ReadyReview(id);
      recordQueuedDeliveries(res?.delivery, res?.deliveries);
      return { delivery: mapDelivery(res?.delivery) };
    },

    async merge(id: string, method: MergeMethod): Promise<MergeResult> {
      const res = await MergeReview({
        reviewRef: id,
        method,
      } as appModels.ReviewMergeRequest);
      recordQueuedDeliveries(res?.delivery, res?.deliveries);
      return mapMergeResult(res);
    },

    async retryUpstream(id: string): Promise<UpstreamResult> {
      const res = await RetryReviewUpstream(id);
      const rev = res?.review;
      const ok = rev?.upstreamState === "ok";
      const parsed = parseUpstreamReason(rev?.upstreamError);
      return {
        ok,
        code: parsed.code,
        reason: parsed.reason,
      };
    },

    async setClosed(id, closed): Promise<void> {
      if (closed) {
        await CloseReview(id);
      } else {
        await ReopenReview(id);
      }
    },

    async create(input: NewReviewInput): Promise<CreateReviewResult> {
      const allAtts = [
        ...(input.descriptionAttachments ?? []),
        ...(input.deliverables ?? []),
      ];
      const reviewer =
        input.reviewer.kind === "agent"
          ? { kind: "agent", agentSyncId: input.reviewer.id }
          : { kind: "user", agentSyncId: "" };
      const res = await CreateReview({
        projectId: Number(input.projectId) || 0,
        title: input.title,
        note: input.description,
        attachments: toAttachmentInputDTOs(allAtts),
        sourceBranch: input.code?.source ?? "",
        baseBranch: input.code?.base ?? "",
        originKind: input.originSessionId ? "session" : "user",
        originSessionId: input.originSessionId
          ? Number(input.originSessionId) || 0
          : 0,
        originAgentId: 0,
        reviewers: [reviewer],
        issueId: input.taskId ? Number(input.taskId) || 0 : 0,
      } as appModels.ReviewCreateRequest);
      const createdId =
        res?.review?.syncId || (res?.review?.id ? String(res.review.id) : "");
      recordQueuedDeliveries(res?.delivery, res?.deliveries);
      return { id: createdId, delivery: mapDelivery(res?.delivery) };
    },

    async projects(): Promise<ReviewProject[]> {
      const nodes = await ProjectListTree().catch(() => []);
      return flattenProjects(nodes);
    },

    async branches(projectId: string): Promise<ProjectBranchesResult> {
      const dto = await ReviewBranches(Number(projectId) || 0);
      if (!dto.ok) {
        return {
          ok: false,
          reason: (dto.unavailableReason as HostUnavailableReason) || "missing",
          detail: dto.unavailableDetail || undefined,
        };
      }
      const devices = await RemoteDeviceList().catch(() => []);
      const devicesByFp = new Map<string, { name: string; online: boolean }>();
      for (const d of devices ?? []) {
        if (d.daemonFingerprint) {
          devicesByFp.set(d.daemonFingerprint, {
            name: d.name || d.daemonFingerprint,
            online: Boolean(d.online),
          });
        }
      }
      const host = mapHost(
        dto.hostKind,
        dto.hostDeviceFingerprint,
        dto.hostIsLocal,
        devicesByFp,
      ) ?? { kind: "local", online: true };
      return {
        ok: true,
        branches: dto.branches ?? [],
        defaultBase: dto.defaultBase ?? "",
        host,
        hosted: dto.hosted,
      };
    },

    async agents(): Promise<ReviewAgent[]> {
      const resp = await LoadOrg().catch(() => null);
      return (resp?.agents ?? []).map((a) => ({
        kind: "agent" as const,
        id: a.syncId || String(a.id),
        name: a.name,
        color: a.avatarColor || "",
        avatarIcon: a.avatarIcon || undefined,
        avatarDataUrl: a.avatarDataUrl || undefined,
      }));
    },

    async tasks(): Promise<ReviewTaskOption[]> {
      const resp = await IssueList({
        scope: "all",
        projectID: 0,
        keyword: "",
        labelIDs: [],
        labelMatchAll: false,
        noLabel: false,
        updatedFrom: 0,
        updatedTo: 0,
        createdFrom: 0,
        createdTo: 0,
        doneWithinDays: 0,
        sort: "",
      } as appModels.IssueListRequest).catch(() => null);
      return (resp?.issues ?? []).map((iss) => ({
        id: String(iss.id),
        number: iss.id,
        title: iss.title,
        stage: iss.stage,
        projectId: String(iss.projectID),
      }));
    },

    async uploadAttachment(file, onProgress): Promise<Attachment> {
      const att = await uploadAttachmentChunked(file, onProgress);
      if (att.sha256) {
        shaByAttId.set(att.id, att.sha256);
        shaByAttId.set(att.sha256, att.sha256);
      }
      return att;
    },

    async attachmentUrl(a: Attachment): Promise<string> {
      if (a.url) return a.url;
      const sha = resolveSha(a.sha256 || a.id);
      return ReviewAttachmentURL(sha, a.name);
    },

    async downloadAttachment(a: Attachment): Promise<void> {
      const sha = resolveSha(a.sha256 || a.id);
      await ReviewAttachmentDownload(sha, a.name);
    },

    async attachmentText(a: Attachment): Promise<string> {
      const sha = resolveSha(a.sha256 || a.id);
      return ReviewAttachmentText(sha);
    },

    async liveSessions(conversations: string[]): Promise<LiveSessionsMap> {
      // 不把不存在的会话冻在 convCache 里：未命中已知存在映射的都重新查找。
      // 状态 store 里还没有的会话，或收到 review:live 刷新信号后尚未重查的会话，也一并重查。
      const targetEpoch = liveEpoch;
      const statuses = useSessionStatusStore.getState().statuses;
      const streams = useChatStreamsStore.getState().streams;
      const staleBySignal = new Set<string>();
      const missing = conversations.filter((c) => {
        if (!c) return false;
        if ((convLookupEpoch[c] ?? 0) < targetEpoch) {
          staleBySignal.add(c);
          return true;
        }
        const cached = convCache[c];
        if (!cached) return true;
        const st = statuses.get(cached.sessionId);
        if (!st) return true;
        // 无活跃 LiveStream 时，仅当 store 状态相对缓存已变才重查；其余刷新由 review:live 驱动。
        if (
          !findActiveStreamForSession(streams, cached.sessionId) &&
          (st.agentStatus !== cached.agentStatus ||
            st.needsAttention !== (cached.agentStatus === "waiting"))
        ) {
          return true;
        }
        return false;
      });
      if (missing.length > 0) {
        const rows = (await ReviewLookupConversations(missing).catch(
          () => [],
        )) as ReviewConversationLookupRow[];
        recordConvRows(rows);
        const currentStreams = useChatStreamsStore.getState().streams;
        const latestStatuses = useSessionStatusStore.getState().statuses;
        reconcilingStatus = true;
        try {
          for (const row of rows ?? []) {
            if (!row?.conversation) continue;
            convLookupEpoch[row.conversation] = targetEpoch;
            // 仅在收到 review:live 信号重查、且该会话未挂活跃 LiveStream 时，
            // 用最新落库状态修正 session-status-store 中可能过期的快照（避免旧 running 遮蔽 waiting）。
            if (
              staleBySignal.has(row.conversation) &&
              row.exists &&
              row.sessionId > 0 &&
              row.agentStatus &&
              !findActiveStreamForSession(currentStreams, row.sessionId)
            ) {
              const prev = latestStatuses.get(row.sessionId);
              const nextWaiting = row.agentStatus === "waiting";
              if (
                prev &&
                (prev.agentStatus !== row.agentStatus ||
                  prev.needsAttention !== nextWaiting)
              ) {
                useSessionStatusStore.getState().upsert(row.sessionId, {
                  agentStatus: row.agentStatus as AgentStatus,
                  needsAttention: nextWaiting,
                  permissionMode: prev.permissionMode,
                  bgRunning: prev.bgRunning,
                });
              }
            }
          }
        } finally {
          reconcilingStatus = false;
        }
      }
      return readLiveSessions(conversations, convCache);
    },

    subscribeLive(conversations: string[], cb: () => void): () => void {
      if (conversations.length === 0) return () => {};
      const list = [...conversations];
      let prevKey = serializeLiveProjection(list, convCache);

      const check = () => {
        const nextKey = serializeLiveProjection(list, convCache);
        if (nextKey !== prevKey) {
          prevKey = nextKey;
          if (!reconcilingStatus) cb();
        }
      };
      const onLiveSignal = () => {
        cb();
      };

      const unsubStatus = useSessionStatusStore.subscribe(check);
      const unsubQueued = useQueuedMessagesStore.subscribe(check);
      const unsubStreams = useChatStreamsStore.subscribe(check);
      liveChangeListeners.add(onLiveSignal);
      if (liveChangeListeners.size === 1) {
        stopLiveChangeEvents = EventsOn(REVIEW_LIVE_EVENT, onLiveChangeEvent);
      }
      return () => {
        unsubStatus();
        unsubQueued();
        unsubStreams();
        if (
          liveChangeListeners.delete(onLiveSignal) &&
          liveChangeListeners.size === 0
        ) {
          stopLiveChangeEvents?.();
          stopLiveChangeEvents = undefined;
        }
      };
    },

    subscribe(cb: () => void): () => void {
      changeListeners.add(cb);
      if (changeListeners.size === 1) {
        const offs = [
          EventsOn("config:changed", onChangeEvent),
          EventsOn("sync:applied", onChangeEvent),
        ];
        stopChangeEvents = () => offs.forEach((off) => off());
      }
      return () => {
        if (changeListeners.delete(cb) && changeListeners.size === 0) {
          stopChangeEvents?.();
          stopChangeEvents = undefined;
        }
      };
    },
  };

  return withReadableErrors(ports);
}

let sharedDesktopReviewPorts: ReviewPorts | null = null;

/** 应用内共享同一份桌面端审阅 ports 实例，避免多个挂载点重复订阅与重复拉取。单测仍可调 createDesktopReviewPorts() 隔离。 */
export function getDesktopReviewPorts(): ReviewPorts {
  if (!sharedDesktopReviewPorts) {
    sharedDesktopReviewPorts = createDesktopReviewPorts();
  }
  return sharedDesktopReviewPorts;
}

/** 仅供单测隔离清理共享单例，生产代码不调用。 */
export function __resetDesktopReviewPortsForTest(): void {
  sharedDesktopReviewPorts = null;
}
