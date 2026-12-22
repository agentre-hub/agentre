// 触屏尺寸守卫用的场景：把审阅模块里能点的东西尽量都摆出来。
import * as React from "react";

import { ChatReviewMessage } from "../chat-review-messages";
import { ReviewDetailPage } from "../review-detail";
import { ReviewListPage } from "../review-list";
import { ReviewSidePanel } from "../review-side-panel";
import { SingleFileReview } from "../single-file-review";
import type {
  Attachment,
  ChecklistItem,
  DeliverableAttachment,
  DeliverablesResult,
  ReviewDetail,
  ReviewPorts,
  ReviewThread,
  ThreadMessage,
} from "../types";
import {
  SAMPLE_AGENT,
  SAMPLE_REVIEWER_AGENT,
  createMockNav,
  createMockPorts,
  makeDetail,
  makeSummary,
  makeThread,
} from "./test-helpers";

const AT = Date.now() - 3_600_000;
/** 64×40 的纯色图。 */
const PNG =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAEAAAAAoCAIAAADBrGu+AAAAPUlEQVR42u3PQQkAAAgEsItvFitYzgw+hcEKLNXzWgQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQELhZMmkMebOTs1QAAAABJRU5ErkJggg==";

const file = (id: string, name: string, extra: Partial<Attachment> = {}) => ({
  id,
  name,
  size: 20_480,
  mime: "application/zip",
  ...extra,
});
const picture = (id: string, name: string) =>
  file(id, name, { mime: "image/png", url: PNG });

const COMPOSER_ATTACHMENTS: Attachment[] = [
  picture("up-1", "shot.png"),
  picture("up-2", "after.png"),
  file("up-3", "logs.zip"),
  file("up-4", "trace.json"),
  file("up-5", "video.mov", { unavailable: { reason: "quotaFull" } }),
];

const say = (
  id: string,
  body: string,
  extra: Partial<ThreadMessage> = {},
): ThreadMessage => ({
  id,
  author: SAMPLE_AGENT,
  at: AT,
  body,
  ...extra,
});

const CHECKLIST: ChecklistItem[] = [
  {
    id: "c-1",
    title: "Session list keeps its scroll position",
    note: "Covered by the new test",
    state: "done",
    changed: "updated",
    previous: { title: "Session list scroll", note: "Not covered" },
    evidence: [
      { kind: "file", path: "src/review/index.ts" },
      { kind: "attachment", attachmentId: "d-img", label: "after.png" },
      { kind: "commit", sha: "abc1234" },
    ],
  },
  {
    id: "c-2",
    title: "Offline hosts",
    state: "partial",
    reason: "No second machine to try it on",
    draftMark: "changes",
  },
  { id: "c-3", title: "Docs", state: "done" },
  {
    id: "c-4",
    title: "Migration",
    state: "done",
    mark: "approved",
    keptApproved: true,
  },
];

const ITEMS: DeliverableAttachment[] = [
  {
    id: "d-md",
    name: "README.md",
    kind: "markdown",
    mime: "text/markdown",
    size: 900,
    status: "modified",
    original: "# Title\n\nOld line.\n",
    modified: "# Title\n\nFirst line.\n\nSecond line.\n",
  },
  {
    id: "d-img",
    prevId: "d-img-old",
    name: "after.png",
    kind: "image",
    mime: "image/png",
    size: 30_000,
    status: "modified",
    url: PNG,
    prevUrl: PNG,
    width: 640,
    height: 400,
  },
  {
    id: "d-zip",
    name: "bundle.zip",
    kind: "file",
    mime: "application/zip",
    size: 90_000,
    status: "added",
  },
  {
    id: "d-off",
    name: "remote.pdf",
    kind: "file",
    mime: "application/pdf",
    size: 90_000,
    status: "added",
    unavailable: { reason: "offline", hostName: "Studio" },
  },
];

const THREADS: ReviewThread[] = [
  makeThread({
    id: "t-open",
    startLine: 1,
    endLine: 1,
    messages: [
      say("m-1", "Handle the empty list", {
        attachments: [picture("a-1", "bug.png"), file("a-2", "logs.zip")],
      }),
      say("m-2", "On it", { queued: true }),
    ],
    chatReplyRef: { sessionId: "sess-1", agent: SAMPLE_AGENT, at: AT },
  }),
  makeThread({
    id: "t-draft",
    draft: true,
    startLine: 1,
    endLine: 1,
    messages: [say("m-3", "Rename this", { author: { kind: "me" } })],
  }),
  makeThread({
    id: "t-resolved",
    resolved: true,
    startLine: 1,
    endLine: 1,
    messages: [say("m-4", "Typo"), say("m-5", "Fixed")],
  }),
  makeThread({
    id: "t-outdated",
    startLine: 1,
    endLine: 1,
    outdated: { startLine: 1, lines: ["export const gone = true;"] },
    messages: [say("m-6", "Is this still used?")],
  }),
  makeThread({
    id: "t-doc-1",
    anchor: {
      kind: "attachmentLine",
      attachmentId: "d-md",
      name: "README.md",
      startLine: 3,
      endLine: 3,
    },
    messages: [say("m-7", "Say why")],
  }),
  makeThread({
    id: "t-doc-2",
    anchor: {
      kind: "attachmentLine",
      attachmentId: "d-md",
      name: "README.md",
      startLine: 5,
      endLine: 5,
    },
    messages: [say("m-8", "Too long")],
  }),
  makeThread({
    id: "t-pin",
    anchor: {
      kind: "imagePin",
      attachmentId: "d-img",
      name: "after.png",
      x: 30,
      y: 60,
      pin: 1,
    },
    messages: [say("m-9", "Off by one pixel")],
  }),
  makeThread({
    id: "t-pin-old",
    anchor: {
      kind: "imagePin",
      attachmentId: "d-img-old",
      name: "after.png",
      x: 70,
      y: 40,
      pin: 2,
    },
    messages: [say("m-10", "Was too dark")],
  }),
  makeThread({
    id: "t-file",
    anchor: {
      kind: "attachmentFile",
      attachmentId: "d-zip",
      name: "bundle.zip",
    },
    messages: [say("m-11", "Drop the source maps")],
  }),
  makeThread({
    id: "t-check",
    anchor: { kind: "checklistItem", itemId: "c-1", title: CHECKLIST[0].title },
    messages: [say("m-12", "Which test?")],
  }),
];

const DETAIL: ReviewDetail = makeDetail({
  title: "Keep the session list where the user left it",
  round: 2,
  unresolved: 5,
  reviewers: [{ kind: "me" }, SAMPLE_REVIEWER_AGENT],
  checklist: CHECKLIST,
  descriptionAttachments: [picture("n-1", "before.png"), file("n-2", "a.zip")],
  threads: THREADS,
  rounds: [
    { n: 1, head: "aaa1111", at: AT, commits: [] },
    {
      n: 2,
      head: "abc1234",
      at: AT,
      commits: [{ sha: "abc1234", subject: "feat: keep scroll" }],
      updatedFiles: ["README.md", "after.png", "bundle.zip"],
    },
  ],
  work: [
    {
      agent: SAMPLE_REVIEWER_AGENT,
      role: "review",
      state: "running",
      since: AT,
      step: "Reading the diff",
      sessionId: "sess-2",
    },
    {
      agent: SAMPLE_AGENT,
      role: "fix",
      state: "waiting",
      since: AT,
      ask: "Keep the old file?",
      sessionId: "sess-1",
    },
  ],
  timeline: [
    { id: "e-1", at: AT, actor: SAMPLE_AGENT, kind: "created" },
    {
      id: "e-2",
      at: AT + 1,
      actor: { kind: "me" },
      kind: "submitted",
      round: 1,
      verdict: "changes",
      count: 2,
      summary: "Two things to fix",
      threadIds: ["t-open", "t-resolved", "t-doc-1", "t-pin"],
    },
    {
      id: "e-3",
      at: AT + 2,
      actor: SAMPLE_AGENT,
      kind: "pushed",
      round: 2,
      commits: [{ sha: "abc1234", subject: "feat: keep scroll" }],
      updatedFiles: ["README.md", "after.png", "bundle.zip"],
    },
    {
      id: "e-4",
      at: AT + 3,
      actor: { kind: "me" },
      kind: "commented",
      body: "Will look tonight",
      queued: true,
    },
  ],
});

const DELIVERABLES: DeliverablesResult = {
  note: "What changed and why.",
  noteAttachments: [picture("n-1", "before.png"), file("n-2", "a.zip")],
  checklist: CHECKLIST,
  items: ITEMS,
};

const APPROVED: ReviewDetail = {
  ...DETAIL,
  status: "approved",
  work: [{ agent: SAMPLE_AGENT, role: "fix", state: "stopped", since: AT }],
};

function portsFor(
  detail: ReviewDetail,
  {
    drafts = {},
    ...overrides
  }: Partial<ReviewPorts> & { drafts?: Record<string, unknown> } = {},
): ReviewPorts {
  return createMockPorts({
    get: () => Promise.resolve(detail),
    deliverables: () => Promise.resolve(DELIVERABLES),
    downloadAttachment: () => {},
    setChecklistMark: () => Promise.resolve(),
    loadInputDraft: (key) =>
      drafts[key.split(":").pop() ?? ""] as Record<string, unknown> | undefined,
    saveInputDraft: () => {},
    ...overrides,
  });
}

const FULL_COMPOSER = {
  submit: { form: { text: "Almost there", attachments: COMPOSER_ATTACHMENTS } },
  replies: { "t-open": { text: "Thanks", attachments: COMPOSER_ATTACHMENTS } },
};

const shell = (children: React.ReactNode) => (
  <div className="flex h-dvh min-h-0 w-full flex-col bg-sheet">{children}</div>
);

const detailPage = (
  detail: ReviewDetail,
  tab: "overview" | "files",
  ports: ReviewPorts = portsFor(detail),
) =>
  shell(
    <ReviewDetailPage
      id={detail.id}
      ports={ports}
      nav={createMockNav()}
      initialTab={tab}
      fileActions={{ openWith: () => {} }}
    />,
  );

export interface TouchScene {
  name: string;
  render: () => React.ReactElement;
  /** 等它出现才算画好。 */
  ready: string;
  /** 依次点开的 data-testid；多个同名的点第一个。 */
  open?: string[];
}

const LIST = [
  makeSummary({ id: "r-1", work: DETAIL.work, reviewers: DETAIL.reviewers }),
  makeSummary({ id: "r-2", needsMe: false, status: "changes" }),
];

export const TOUCH_SCENES: TouchScene[] = [
  {
    name: "list",
    ready: "review-row",
    render: () =>
      shell(
        <ReviewListPage
          ports={createMockPorts({ list: () => Promise.resolve(LIST) })}
          nav={createMockNav()}
        />,
      ),
  },
  {
    name: "list-empty",
    ready: "review-empty",
    render: () =>
      shell(
        <ReviewListPage
          ports={createMockPorts({ list: () => Promise.resolve([]) })}
          nav={createMockNav()}
        />,
      ),
  },
  {
    name: "list-error",
    ready: "review-list-retry",
    render: () =>
      shell(
        <ReviewListPage
          ports={createMockPorts({
            list: () => Promise.reject(new Error("offline")),
          })}
          nav={createMockNav()}
        />,
      ),
  },
  {
    name: "new-review",
    ready: "review-row",
    open: ["review-new"],
    render: () =>
      shell(
        <ReviewListPage
          ports={createMockPorts({ list: () => Promise.resolve(LIST) })}
          nav={createMockNav()}
        />,
      ),
  },
  {
    name: "new-review-task",
    ready: "review-row",
    open: ["review-new", "new-review-task"],
    render: () =>
      shell(
        <ReviewListPage
          ports={createMockPorts({ list: () => Promise.resolve(LIST) })}
          nav={createMockNav()}
        />,
      ),
  },
  {
    name: "overview",
    ready: "conversation-files",
    open: ["conversation-thread-toggle", "submit-summary-toggle"],
    render: () => detailPage(DETAIL, "overview"),
  },
  {
    name: "overview-composing",
    ready: "conversation-files",
    render: () =>
      detailPage(
        DETAIL,
        "overview",
        portsFor(DETAIL, { drafts: FULL_COMPOSER }),
      ),
  },
  {
    name: "overview-merge",
    ready: "review-merge",
    open: ["review-merge"],
    render: () => detailPage(APPROVED, "overview"),
  },
  {
    name: "detail-error",
    ready: "detail-error-ready",
    render: () =>
      shell(
        <div data-testid="detail-error-ready" className="contents">
          <ReviewDetailPage
            id="missing"
            ports={createMockPorts({
              get: () => Promise.reject(new Error("offline")),
            })}
            nav={createMockNav()}
          />
        </div>,
      ),
  },
  {
    name: "files",
    ready: "review-file-header",
    open: [
      "checklist-item-toggle",
      "checklist-prev-toggle",
      "checklist-kept-toggle",
    ],
    render: () => detailPage(DETAIL, "files"),
  },
  {
    name: "files-tree",
    ready: "review-file-header",
    open: ["review-tree-toggle"],
    render: () => detailPage(DETAIL, "files"),
  },
  {
    name: "files-image-viewer",
    ready: "review-file-header",
    open: ["image-open-viewer"],
    render: () => detailPage(DETAIL, "files"),
  },
  {
    name: "files-offline",
    ready: "review-host-retry",
    render: () =>
      detailPage(
        DETAIL,
        "files",
        portsFor(DETAIL, {
          files: () =>
            Promise.resolve({
              ok: false,
              reason: "offline",
              host: { kind: "agentred", deviceName: "Studio", online: false },
              detail: "dial tcp: connection refused",
            }),
        }),
      ),
  },
  {
    name: "submit",
    ready: "review-file-header",
    open: ["review-submit-open", "submit-summary-toggle"],
    render: () =>
      detailPage(DETAIL, "files", portsFor(DETAIL, { drafts: FULL_COMPOSER })),
  },
  {
    name: "side-panel",
    ready: "side-review-code-file",
    open: ["checklist-item-toggle", "attachment-image-thumb"],
    render: () =>
      shell(
        <ReviewSidePanel
          conversation="sess-sync-1"
          ports={portsFor(DETAIL, {
            list: () =>
              Promise.resolve([DETAIL, makeSummary({ id: "r-2", number: 7 })]),
          })}
          nav={createMockNav()}
          theme="light"
          onOpenCodeFile={() => {}}
        />,
      ),
  },
  {
    name: "side-panel-submit",
    ready: "side-review-code-file",
    open: ["review-submit-open", "submit-summary-toggle"],
    render: () =>
      shell(
        <ReviewSidePanel
          conversation="sess-sync-1"
          ports={portsFor(DETAIL, { list: () => Promise.resolve([DETAIL]) })}
          nav={createMockNav()}
          theme="light"
          onOpenCodeFile={() => {}}
        />,
      ),
  },
  {
    name: "single-file",
    ready: "review-file-header",
    render: () =>
      shell(
        <SingleFileReview
          reviewId={DETAIL.id}
          path="src/review/index.ts"
          ports={portsFor(DETAIL)}
          theme="light"
        />,
      ),
  },
  {
    name: "chat-message",
    ready: "chat-review-message",
    render: () =>
      shell(
        <div className="p-4">
          <ChatReviewMessage
            text={
              "审阅 9REV0001（Feature）有新评论：\n我：\n```\n整体方向没问题\n```\n\n查看详情：agrctl get review 9REV0001"
            }
          />
        </div>,
      ),
  },
];
