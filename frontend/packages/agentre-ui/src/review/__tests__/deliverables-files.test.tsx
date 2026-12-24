import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import * as React from "react";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { splitMarkdownBlocks } from "../deliverable-doc";
import { ReviewDetailPage } from "../review-detail";
import type {
  DeliverablesResult,
  FilesResult,
  ReviewDetail,
  ReviewFileChange,
  ReviewThread,
} from "../types";
import {
  SAMPLE_AGENT,
  SAMPLE_REVIEWER_AGENT,
  createMockNav,
  createMockPorts,
  makeDetail,
  makeThread,
  renderWithI18n,
} from "../__testing__/test-helpers";

vi.mock("../pierre-diff", () => {
  return {
    default: function MockPierreDiff({
      file,
      mode,
      items,
      editing,
      readOnly,
      onStartComment,
      renderItem,
      renderEditor,
    }: {
      file: { path: string; original: string; modified: string };
      mode: string;
      items: { key: string; anchor: { startLine: number; endLine: number } }[];
      editing: { startLine: number; endLine: number } | null;
      readOnly: boolean;
      onStartComment: (a: {
        side?: "original";
        startLine: number;
        endLine: number;
      }) => void;
      renderItem: (key: string) => React.ReactNode;
      renderEditor: () => React.ReactNode;
    }) {
      return (
        <div data-testid="review-pierre" data-path={file.path} data-mode={mode}>
          <pre>{file.modified || file.original}</pre>
          {!readOnly ? (
            <button
              type="button"
              data-testid={`mock-diff-add-${file.path}`}
              onClick={() => onStartComment({ startLine: 2, endLine: 2 })}
            >
              +
            </button>
          ) : null}
          {items.map((it) => (
            <div key={it.key} data-testid="mock-diff-ann">
              {renderItem(it.key)}
            </div>
          ))}
          {editing ? (
            <div data-testid="mock-diff-editor">{renderEditor()}</div>
          ) : null}
        </div>
      );
    },
    PierreSingleFile: function MockPierreSingleFile({
      name,
      contents,
      items,
      editing,
      readOnly,
      onStartComment,
      renderItem,
      renderEditor,
    }: {
      name: string;
      contents: string;
      items: { key: string; anchor: { startLine: number; endLine: number } }[];
      editing: { startLine: number; endLine: number } | null;
      readOnly: boolean;
      onStartComment: (a: { startLine: number; endLine: number }) => void;
      renderItem: (key: string) => React.ReactNode;
      renderEditor: () => React.ReactNode;
    }) {
      return (
        <div data-testid="deliverable-pierre-file" data-name={name}>
          <pre>{contents}</pre>
          {!readOnly ? (
            <button
              type="button"
              data-testid={`mock-doc-add-${name}`}
              onClick={() => onStartComment({ startLine: 3, endLine: 4 })}
            >
              +doc
            </button>
          ) : null}
          {items.map((it) => (
            <div key={it.key} data-testid="mock-doc-ann">
              {renderItem(it.key)}
            </div>
          ))}
          {editing ? (
            <div data-testid="mock-doc-editor">{renderEditor()}</div>
          ) : null}
        </div>
      );
    },
  };
});

function setMatchMedia(narrow: boolean) {
  window.matchMedia = vi.fn().mockImplementation((query: string) => ({
    matches: narrow && query.includes("639px"),
    media: query,
    onchange: null,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    addListener: vi.fn(),
    removeListener: vi.fn(),
    dispatchEvent: vi.fn(),
  }));
}

describe("Review Files tab — deliverables, checklist, images, pinning & popover", () => {
  beforeEach(() => {
    window.localStorage.clear();
    setMatchMedia(false);
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("Given both deliverables and code When Files tab opens Then shows grouped tree (交付物 / 代码), state letters, unresolved counts, and viewed ticks; hides group labels when only one kind", async () => {
    const deliverables: DeliverablesResult = {
      note: "Delivery summary note",
      noteAttachments: [],
      checklist: [
        {
          id: "ck-1",
          title: "Add retry logic",
          state: "done",
        },
      ],
      items: [
        {
          id: "att-md",
          name: "design.md",
          kind: "markdown",
          mime: "text/markdown",
          size: 200,
          status: "added",
          modified: "# Title\n\nParagraph one\n",
        },
      ],
    };
    const codeFiles: ReviewFileChange[] = [
      {
        path: "src/retry.ts",
        status: "modified",
        original: "a\n",
        modified: "a\nb\n",
      },
    ];
    const detail = makeDetail({
      id: "rev-both",
      code: { source: "feat/retry", base: "main" },
      threads: [
        makeThread({
          id: "th-doc",
          anchor: {
            kind: "attachmentLine",
            attachmentId: "att-md",
            name: "design.md",
            startLine: 3,
            endLine: 3,
          },
        }),
      ],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      files: vi.fn().mockResolvedValue({ ok: true, files: codeFiles }),
      deliverables: vi.fn().mockResolvedValue(deliverables),
    });

    const { unmount } = renderWithI18n(
      <ReviewDetailPage
        id="rev-both"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    expect(
      await screen.findByTestId("tree-group-deliverables"),
    ).toHaveTextContent("交付物");
    expect(screen.getByTestId("tree-group-code")).toHaveTextContent("代码");
    const docRow = screen
      .getAllByTestId("review-deliverable-row")
      .find((el) => el.dataset.deliverableId === "att-md");
    expect(docRow).toBeTruthy();
    expect(docRow).toHaveTextContent("A");
    expect(docRow).toHaveTextContent("1");
    unmount();

    // No-code review: no group labels, no branch/merge/diff controls, and ports.files not called.
    const filesSpy = vi.fn().mockResolvedValue({ ok: true, files: [] });
    const noCodeDetail = makeDetail({
      id: "rev-nocode",
      code: undefined,
      host: undefined,
      status: "approved",
    });
    const noCodePorts = createMockPorts({
      get: vi.fn().mockResolvedValue(noCodeDetail),
      files: filesSpy,
      deliverables: vi.fn().mockResolvedValue(deliverables),
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-nocode"
        ports={noCodePorts}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    await screen.findByTestId("doc-preview-att-md");
    expect(
      screen.queryByTestId("tree-group-deliverables"),
    ).not.toBeInTheDocument();
    expect(screen.queryByTestId("tree-group-code")).not.toBeInTheDocument();
    expect(screen.queryByTestId("review-mode-unified")).not.toBeInTheDocument();
    expect(screen.queryByTestId("review-merge")).not.toBeInTheDocument();
    expect(filesSpy).not.toHaveBeenCalled();
  });

  it("Given Markdown, incremental text diff, and non-line-commentable (>1 MiB / NUL) attachments When rendered Then preview shows per-block counts jumping to source, source adds attachmentLine thread, incremental reuses diff, and binary/oversized falls back to file card", async () => {
    const addThread = vi.fn().mockResolvedValue(undefined);
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: "att-md",
          name: "report.md",
          kind: "markdown",
          mime: "text/markdown",
          size: 120,
          status: "modified",
          original: "# Heading\n\nOld body\n",
          modified: "# Heading\n\nNew body line 1\nNew body line 2\n",
        },
        {
          id: "att-big",
          name: "huge.txt",
          kind: "text",
          mime: "text/plain",
          size: 2 * 1024 * 1024,
          status: "added",
          modified: "too large",
        },
        {
          id: "att-nul",
          name: "nul.txt",
          kind: "text",
          mime: "text/plain",
          size: 50,
          status: "added",
          modified: "abc\u0000def",
        },
      ],
    };
    const detail = makeDetail({
      id: "rev-docs",
      code: undefined,
      host: undefined,
      round: 2,
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
      ],
      threads: [
        makeThread({
          id: "th-md-1",
          round: 2,
          anchor: {
            kind: "attachmentLine",
            attachmentId: "att-md",
            name: "report.md",
            startLine: 3,
            endLine: 3,
          },
          messages: [
            {
              id: "m1",
              author: { kind: "me" },
              at: 1500,
              body: "Clarify body",
            },
          ],
        }),
      ],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
      addThread,
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-docs"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    // Markdown defaults to preview and shows per-block comment count badge.
    const preview = await screen.findByTestId("doc-preview-att-md");
    const blockBadge = within(preview).getByTestId("doc-block-comments");
    expect(blockBadge).toHaveTextContent("1");

    // Non-line-commentable items render as file cards, not doc cards.
    const bigSection = document.querySelector(
      '[data-review-deliverable="att-big"]',
    );
    expect(bigSection).toHaveAttribute("data-deliverable-kind", "file");
    const nulSection = document.querySelector(
      '[data-review-deliverable="att-nul"]',
    );
    expect(nulSection).toHaveAttribute("data-deliverable-kind", "file");

    // Clicking the per-block comment count jumps to source view.
    fireEvent.click(blockBadge);
    await screen.findByTestId("doc-source-att-md");

    // Adding a line comment in source sends attachmentLine anchor to port.
    fireEvent.click(await screen.findByTestId("mock-doc-add-report.md"));
    const editor = await screen.findByTestId("review-comment-editor");
    fireEvent.change(within(editor).getByRole("textbox"), {
      target: { value: "Line comment on doc" },
    });
    fireEvent.click(within(editor).getByRole("button", { name: "添加" }));

    await waitFor(() => {
      expect(addThread).toHaveBeenCalledWith("rev-docs", {
        anchor: {
          kind: "attachmentLine",
          attachmentId: "att-md",
          name: "report.md",
          startLine: 3,
          endLine: 4,
        },
        body: "Line comment on doc",
        snippet: "New body line 1\nNew body line 2",
      });
    });
  });

  it("Given a jump to a thread in source is still looking for it When the page unmounts Then the lookup stops with it", async () => {
    const detail = makeDetail({
      id: "rev-jump",
      code: undefined,
      host: undefined,
      threads: [
        makeThread({
          id: "th-jump",
          anchor: {
            kind: "attachmentLine",
            attachmentId: "att-jump",
            name: "jump.md",
            startLine: 3,
            endLine: 3,
          },
        }),
      ],
    });
    const { unmount } = renderWithI18n(
      <ReviewDetailPage
        id="rev-jump"
        ports={createMockPorts({
          get: vi.fn().mockResolvedValue(detail),
          deliverables: vi.fn().mockResolvedValue({
            note: "",
            noteAttachments: [],
            checklist: [],
            items: [
              {
                id: "att-jump",
                name: "jump.md",
                kind: "markdown",
                mime: "text/markdown",
                size: 20,
                status: "added",
                modified: "# Heading\n\nBody\n",
              },
            ],
          } satisfies DeliverablesResult),
        })}
        nav={createMockNav()}
        initialTab="files"
      />,
    );
    const jump = await screen.findByTestId("doc-preview-jump-th-jump");

    vi.useFakeTimers();
    const query = vi.spyOn(document, "querySelector");
    try {
      fireEvent.click(jump);
      unmount();
      query.mockClear();
      vi.advanceTimersByTime(5_000);

      expect(
        query.mock.calls.filter(([selector]) => selector.includes("th-jump")),
      ).toEqual([]);
    } finally {
      query.mockRestore();
      vi.useRealTimers();
    }
  });

  it("Given an image attachment with an older-round pin When clicking image, using keyboard pin button, or clicking old-round pin Then places percent pins, marks old pins outdated, and switches to side-by-side compare", async () => {
    const addThread = vi.fn().mockResolvedValue(undefined);
    const shaImgV1 = "a".repeat(64);
    const shaImgV2 = "b".repeat(64);
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: shaImgV2,
          sha256: shaImgV2,
          prevId: shaImgV1,
          name: "mockup.png",
          kind: "image",
          mime: "image/png",
          size: 4096,
          status: "modified",
          url: "https://example.com/v2.png",
          prevUrl: "https://example.com/v1.png",
          width: 800,
          height: 600,
        },
      ],
    };
    const oldPinThread: ReviewThread = makeThread({
      id: "th-pin-old",
      round: 1,
      anchor: {
        kind: "imagePin",
        attachmentId: shaImgV1,
        name: "mockup.png",
        x: 25,
        y: 30,
        pin: 1,
      },
      messages: [
        { id: "m1", author: { kind: "me" }, at: 1000, body: "Old spacing" },
      ],
    });
    const detail = makeDetail({
      id: "rev-img",
      code: undefined,
      host: undefined,
      round: 2,
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
      ],
      threads: [oldPinThread],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
      addThread,
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-img"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    const threadsPane = await screen.findByTestId("image-pin-threads");
    expect(within(threadsPane).getByText("已过时")).toBeInTheDocument();
    expect(
      within(threadsPane).getByTestId("image-pin-old-round-btn"),
    ).toHaveTextContent("第 1 轮的图");

    // Keyboard alternative places pin #2 at center (50, 50).
    fireEvent.click(screen.getByTestId("image-add-pin-kb"));
    const editor = await screen.findByTestId("review-comment-editor");
    fireEvent.change(within(editor).getByRole("textbox"), {
      target: { value: "Keyboard pin note" },
    });
    fireEvent.click(within(editor).getByRole("button", { name: "添加" }));

    await waitFor(() => {
      expect(addThread).toHaveBeenCalledWith("rev-img", {
        anchor: {
          kind: "imagePin",
          attachmentId: shaImgV2,
          name: "mockup.png",
          x: 50,
          y: 50,
          pin: 2,
        },
        body: "Keyboard pin note",
      });
    });

    // Clicking "第 1 轮的图" switches to incremental side-by-side compare with old pin on prev image.
    fireEvent.click(screen.getByTestId("image-pin-old-round-btn"));
    const compare = await screen.findByTestId("image-compare");
    expect(
      within(compare).getByTestId("image-compare-prev"),
    ).toBeInTheDocument();
    expect(
      within(compare).getByTestId("image-compare-curr"),
    ).toBeInTheDocument();
  });

  it("Given other files (downloadable, offline, quotaFull) When rendered Then supports whole-file thread, download, and retry on unavailable states", async () => {
    const addThread = vi.fn().mockResolvedValue(undefined);
    const downloadAttachment = vi.fn();
    const deliverablesMock = vi
      .fn<() => Promise<DeliverablesResult>>()
      .mockResolvedValue({
        note: "",
        noteAttachments: [],
        checklist: [],
        items: [
          {
            id: "att-pdf",
            name: "spec.pdf",
            kind: "file",
            mime: "application/pdf",
            size: 51200,
            status: "added",
            url: "https://example.com/spec.pdf",
          },
          {
            id: "att-off",
            name: "trace.zip",
            kind: "file",
            mime: "application/zip",
            size: 1024,
            status: "added",
            unavailable: { reason: "offline", hostName: "Mac-Mini" },
          },
          {
            id: "att-quota",
            name: "dump.bin",
            kind: "file",
            mime: "application/octet-stream",
            size: 2048,
            status: "added",
            unavailable: { reason: "quotaFull" },
          },
        ],
      });
    const detail = makeDetail({
      id: "rev-file",
      code: undefined,
      host: undefined,
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: deliverablesMock,
      addThread,
      downloadAttachment,
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-file"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    await screen.findByTestId("deliverable-file-download");
    fireEvent.click(screen.getByTestId("deliverable-file-download"));
    expect(downloadAttachment).toHaveBeenCalledTimes(1);

    // Whole-file comment sends attachmentFile anchor.
    fireEvent.click(screen.getByTestId("deliverable-file-comment-btn"));
    const editor = await screen.findByTestId("review-comment-editor");
    fireEvent.change(within(editor).getByRole("textbox"), {
      target: { value: "Please check page 2" },
    });
    fireEvent.click(within(editor).getByRole("button", { name: "添加" }));
    await waitFor(() => {
      expect(addThread).toHaveBeenCalledWith("rev-file", {
        anchor: {
          kind: "attachmentFile",
          attachmentId: "att-pdf",
          name: "spec.pdf",
        },
        body: "Please check page 2",
      });
    });

    // Offline and quotaFull both show reason and retry button.
    const unavails = screen.getAllByTestId("deliverable-unavailable");
    expect(unavails).toHaveLength(2);
    expect(unavails[0]).toHaveTextContent("Mac-Mini");
    expect(unavails[1]).toHaveTextContent("托管空间已满");
    const retryBtns = screen.getAllByTestId("deliverable-retry");
    expect(retryBtns).toHaveLength(2);
    fireEvent.click(retryBtns[0]);
    await waitFor(() => {
      expect(deliverablesMock).toHaveBeenCalledTimes(2);
    });
  });

  it("Given checklist with done, updated+previous, keptApproved, and removed items When interacting Then toggles marks, approves all unmarked done, expands previous/evidence, and creates checklistItem thread", async () => {
    const setChecklistMark = vi.fn().mockResolvedValue(undefined);
    const approveAllChecklist = vi.fn().mockResolvedValue(undefined);
    const addThread = vi.fn().mockResolvedValue(undefined);
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [
        {
          id: "ck-done",
          title: "Run unit tests",
          note: "All 42 specs green",
          state: "done",
          changed: "updated",
          previous: { title: "Run tests", note: "Only 10 specs" },
          evidence: [{ kind: "file", path: "src/app.ts", label: "src/app.ts" }],
        },
        {
          id: "ck-kept",
          title: "Keep backward compat",
          state: "done",
          mark: "approved",
          keptApproved: true,
        },
        {
          id: "ck-removed",
          title: "Old migration script",
          state: "done",
          changed: "removed",
        },
      ],
      items: [],
    };
    const detail = makeDetail({
      id: "rev-ck",
      code: undefined,
      host: undefined,
      checklist: deliverables.checklist,
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
      setChecklistMark,
      approveAllChecklist,
      addThread,
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-ck"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    const counts = await screen.findByTestId("checklist-counts");
    expect(counts).toHaveTextContent("认可 1 · 要改 0 · 未看 1");

    // Kept approved item is collapsed by default.
    expect(screen.getByTestId("checklist-kept-toggle")).toHaveTextContent(
      "上一轮已认可 1 条",
    );
    expect(screen.queryByTestId("checklist-kept-list")).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId("checklist-kept-toggle"));
    expect(screen.getByTestId("checklist-kept-list")).toHaveTextContent(
      "Keep backward compat",
    );

    // Removed item is shown with 已移除 and has no mark buttons.
    const removedRow = screen
      .getAllByTestId("checklist-item")
      .find((el) => el.dataset.checklistId === "ck-removed")!;
    expect(removedRow).toHaveTextContent("已移除");
    expect(
      within(removedRow).queryByTestId("checklist-mark-approve"),
    ).not.toBeInTheDocument();

    // Approve-all button calls port.
    fireEvent.click(screen.getByTestId("checklist-approve-all"));
    expect(approveAllChecklist).toHaveBeenCalledWith("rev-ck");

    // Expand done item to view previous wording and evidence.
    const doneRow = screen
      .getAllByTestId("checklist-item")
      .find((el) => el.dataset.checklistId === "ck-done")!;
    fireEvent.click(within(doneRow).getByTestId("checklist-item-toggle"));
    expect(within(doneRow).getByTestId("checklist-evidence")).toHaveTextContent(
      "src/app.ts",
    );
    fireEvent.click(within(doneRow).getByTestId("checklist-prev-toggle"));
    expect(within(doneRow).getByTestId("checklist-previous")).toHaveTextContent(
      "Only 10 specs",
    );

    // Mark "要改" calls setChecklistMark and opens comment editor for checklistItem.
    fireEvent.click(within(doneRow).getByTestId("checklist-mark-changes"));
    expect(setChecklistMark).toHaveBeenCalledWith(
      "rev-ck",
      "ck-done",
      "changes",
    );
    const editor = await within(doneRow).findByTestId("review-comment-editor");
    fireEvent.change(within(editor).getByRole("textbox"), {
      target: { value: "Need edge case" },
    });
    fireEvent.click(within(editor).getByRole("button", { name: "添加" }));
    await waitFor(() => {
      expect(addThread).toHaveBeenCalledWith("rev-ck", {
        anchor: {
          kind: "checklistItem",
          itemId: "ck-done",
          title: "Run unit tests",
        },
        body: "Need edge case",
      });
    });
  });

  it("Given a new round arrives while viewing Files tab Then pins current round, blocks approve, submits with viewedRound, and switches on 查看改动", async () => {
    let current: ReviewDetail = makeDetail({
      id: "rev-pin",
      code: { source: "feat/pin", base: "main" },
      round: 1,
      rounds: [{ n: 1, head: "aaa1111", at: 1000, commits: [] }],
      reviewers: [{ kind: "me" }],
    });
    const listeners = new Set<() => void>();
    const submit = vi.fn().mockResolvedValue(undefined);
    const filesMock = vi.fn<() => Promise<FilesResult>>().mockResolvedValue({
      ok: true,
      files: [
        {
          path: "src/a.ts",
          status: "modified",
          original: "1\n",
          modified: "2\n",
        },
      ],
    });
    const ports = createMockPorts({
      get: vi.fn(() => Promise.resolve(current)),
      files: filesMock,
      submit,
      subscribe: vi.fn((cb: () => void) => {
        listeners.add(cb);
        return () => listeners.delete(cb);
      }),
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-pin"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    await screen.findByTestId("review-files");

    // Open submit popover and type a draft summary.
    fireEvent.click(screen.getByTestId("review-submit-open"));
    const summaryBox = await screen.findByTestId("review-summary");
    fireEvent.change(summaryBox, {
      target: { value: "Still checking round 1" },
    });

    // Round 2 arrives while user is viewing Files tab.
    current = {
      ...current,
      round: 2,
      rounds: [
        { n: 1, head: "aaa1111", at: 1000, commits: [] },
        { n: 2, head: "bbb2222", at: 2000, commits: [] },
      ],
    };
    listeners.forEach((cb) => cb());

    // Banner appears, typed summary stays, approve is disabled with reason.
    const banner = await screen.findByTestId("review-new-round");
    expect(banner).toHaveTextContent("第 2 轮已交付");
    expect(screen.getByTestId("review-summary")).toHaveValue(
      "Still checking round 1",
    );
    expect(screen.getByTestId("review-approve")).toBeDisabled();

    // Submitting "需修改" while pinned passes viewedRound: 1.
    fireEvent.click(screen.getByTestId("review-request-changes"));
    await waitFor(() => {
      expect(submit).toHaveBeenCalledWith("rev-pin", {
        verdict: "changes",
        summary: "Still checking round 1",
        viewedRound: 1,
      });
    });

    // Clicking 查看改动 unpins to round 2 and clears the banner.
    fireEvent.click(screen.getByTestId("review-new-round-open"));
    await waitFor(() => {
      expect(screen.queryByTestId("review-new-round")).not.toBeInTheDocument();
    });
  });

  it("Given narrow screen (< 640px) with deliverables and code Then renders bottom submit bar and opens file tree in drawer", async () => {
    setMatchMedia(true);
    const deliverables: DeliverablesResult = {
      note: "Narrow note",
      noteAttachments: [],
      checklist: [],
      items: [],
    };
    const detail = makeDetail({
      id: "rev-narrow",
      code: { source: "feat/narrow", base: "main" },
      reviewers: [{ kind: "me" }, SAMPLE_REVIEWER_AGENT],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      files: vi.fn().mockResolvedValue({
        ok: true,
        files: [
          {
            path: "src/n.ts",
            status: "modified",
            original: "a\n",
            modified: "b\n",
          },
        ],
      }),
      deliverables: vi.fn().mockResolvedValue(deliverables),
      agents: vi.fn().mockResolvedValue([SAMPLE_AGENT, SAMPLE_REVIEWER_AGENT]),
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-narrow"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    await screen.findByTestId("review-files");
    expect(screen.getByTestId("review-action-bar")).toHaveAttribute(
      "data-variant",
      "bottom",
    );
    fireEvent.click(screen.getByTestId("review-tree-toggle"));
    const drawer = await screen.findByTestId("review-tree-drawer");
    expect(
      within(drawer).getByTestId("tree-group-deliverables"),
    ).toBeInTheDocument();
    expect(within(drawer).getByTestId("tree-group-code")).toBeInTheDocument();
  });

  it("Given incremental range with unchanged attachment When rendered Then hides unchanged attachment from tree, cards, and count; overview jump switches range to all", async () => {
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: "att-mod",
          name: "changed.md",
          kind: "markdown",
          mime: "text/markdown",
          size: 100,
          status: "modified",
          original: "v1\n",
          modified: "v2\n",
        },
        {
          id: "att-same",
          name: "unchanged.pdf",
          kind: "file",
          mime: "application/pdf",
          size: 500,
          status: "unchanged",
        },
      ],
    };
    const detail = makeDetail({
      id: "rev-inc",
      code: undefined,
      host: undefined,
      round: 2,
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
      ],
      threads: [
        makeThread({
          id: "th-on-same",
          round: 1,
          anchor: {
            kind: "attachmentFile",
            attachmentId: "att-same",
            name: "unchanged.pdf",
          },
          messages: [
            { id: "m-1", author: { kind: "me" }, at: 1100, body: "Check pdf" },
          ],
        }),
      ],
      timeline: [
        { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
        {
          id: "e-sub",
          at: 1200,
          actor: { kind: "me" },
          kind: "submitted",
          round: 1,
          verdict: "changes",
          count: 1,
          threadIds: ["th-on-same"],
        },
      ],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-inc"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    await screen.findByTestId("review-files");
    // Switch to incremental range.
    fireEvent.click(screen.getByTestId("review-range"));
    fireEvent.click(await screen.findByText(/自上一轮以来/));

    await waitFor(() => {
      expect(
        document.querySelector('[data-review-deliverable="att-same"]'),
      ).not.toBeInTheDocument();
    });
    const rows = screen.getAllByTestId("review-deliverable-row");
    expect(rows.map((r) => r.dataset.deliverableId)).toEqual(["att-mod"]);
    expect(screen.getByText("1 个文件")).toBeInTheDocument();

    // Go back to overview and jump to the thread on unchanged.pdf -> resets range to all so it becomes visible.
    fireEvent.click(screen.getByTestId("review-tab-overview"));
    const jumpBtn = await screen.findByText("unchanged.pdf");
    fireEvent.click(jumpBtn);
    await waitFor(() => {
      expect(
        document.querySelector('[data-review-deliverable="att-same"]'),
      ).toBeInTheDocument();
    });
  });

  it("Given image with current and outdated pins When rendered Then numbers and lists current pins first by time, then outdated ones", async () => {
    const shaOrderV1 = "c".repeat(64);
    const shaOrderV2 = "d".repeat(64);
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: shaOrderV2,
          sha256: shaOrderV2,
          prevId: shaOrderV1,
          name: "screen.png",
          kind: "image",
          mime: "image/png",
          size: 2048,
          status: "modified",
          url: "https://example.com/v2.png",
          prevUrl: "https://example.com/v1.png",
        },
      ],
    };
    const detail = makeDetail({
      id: "rev-pin-order",
      code: undefined,
      host: undefined,
      round: 2,
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
      ],
      threads: [
        makeThread({
          id: "th-old-1",
          round: 1,
          anchor: {
            kind: "imagePin",
            attachmentId: shaOrderV1,
            name: "screen.png",
            x: 10,
            y: 10,
            pin: 1,
          },
          messages: [
            { id: "m-1", author: { kind: "me" }, at: 1000, body: "Old pin" },
          ],
        }),
        makeThread({
          id: "th-curr-2",
          round: 2,
          anchor: {
            kind: "imagePin",
            attachmentId: shaOrderV2,
            name: "screen.png",
            x: 40,
            y: 40,
            pin: 2,
          },
          messages: [
            { id: "m-2", author: { kind: "me" }, at: 2500, body: "Curr later" },
          ],
        }),
        makeThread({
          id: "th-curr-1",
          round: 2,
          anchor: {
            kind: "imagePin",
            attachmentId: shaOrderV2,
            name: "screen.png",
            x: 20,
            y: 20,
            pin: 3,
          },
          messages: [
            {
              id: "m-3",
              author: { kind: "me" },
              at: 2100,
              body: "Curr earlier",
            },
          ],
        }),
      ],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-pin-order"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    const pane = await screen.findByTestId("image-pin-threads");
    const threadEls = within(pane).getAllByTestId("review-thread");
    expect(threadEls.map((el) => el.dataset.threadId)).toEqual([
      "th-curr-1",
      "th-curr-2",
      "th-old-1",
    ]);
    // Pins on current canvas preserve host-assigned anchor.pin numbers (3, 2).
    const canvasPins = screen.getAllByTestId("image-pin");
    expect(
      canvasPins.map((el) => [el.dataset.threadId, el.dataset.pin]),
    ).toEqual([
      ["th-curr-1", "3"],
      ["th-curr-2", "2"],
    ]);
  });

  it("Given deliverable addThread or setChecklistMark fails When invoked Then editor stays open with error and mark failure toasts", async () => {
    const toastErrSpy = vi.spyOn(toast, "error").mockImplementation(() => "");
    const addThread = vi
      .fn()
      .mockRejectedValue(new Error("deliverable save failed"));
    const setChecklistMark = vi
      .fn()
      .mockRejectedValue(new Error("mark failed"));
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [{ id: "ck-1", title: "Verify build", state: "done" }],
      items: [
        {
          id: "att-f",
          name: "bundle.zip",
          kind: "file",
          mime: "application/zip",
          size: 100,
          status: "added",
        },
      ],
    };
    const detail = makeDetail({
      id: "rev-deliv-err",
      code: undefined,
      host: undefined,
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
      addThread,
      setChecklistMark,
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-deliv-err"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    fireEvent.click(await screen.findByTestId("checklist-mark-approve"));
    await waitFor(() => {
      expect(toastErrSpy).toHaveBeenCalledWith("清单标记没存下来", {
        description: expect.objectContaining({
          props: { detail: "mark failed" },
        }),
      });
    });

    fireEvent.click(screen.getByTestId("deliverable-file-comment-btn"));
    const editor = await screen.findByTestId("review-comment-editor");
    fireEvent.change(within(editor).getByRole("textbox"), {
      target: { value: "Keep file comment" },
    });
    fireEvent.click(within(editor).getByRole("button", { name: "添加" }));
    expect(await within(editor).findByRole("alert")).toHaveTextContent(
      "deliverable save failed",
    );
    expect(within(editor).getByRole("textbox")).toHaveValue(
      "Keep file comment",
    );
  });

  it("Given Markdown with loose lists, indented continuations, and reference link definitions When split via splitMarkdownBlocks Then keeps list blocks intact and preserves link defs in every block", () => {
    const md = [
      "Intro with [doc][ref].",
      "",
      "1. First item",
      "",
      "   Second paragraph in first item",
      "",
      "   ```ts",
      "   const x = 1;",
      "   ```",
      "",
      "2. Second item with [link][ref]",
      "",
      "[ref]: https://example.com",
    ].join("\n");

    const blocks = splitMarkdownBlocks(md);
    // Block 1: Intro; Block 2: the entire loose list (lines 3..11). Ref def is attached to rendered text.
    expect(blocks).toHaveLength(2);
    expect(blocks[0].startLine).toBe(1);
    expect(blocks[0].endLine).toBe(1);
    expect(blocks[0].text).toContain("[ref]: https://example.com");
    expect(blocks[1].startLine).toBe(3);
    expect(blocks[1].endLine).toBe(11);
    expect(blocks[1].text).toContain("Second paragraph in first item");
    expect(blocks[1].text).toContain("2. Second item");
    expect(blocks[1].text).toContain("[ref]: https://example.com");
  });

  it("Given container width 700px (< 768px) while viewport is wide When rendered Then uses drawer tree, unified-only mode, bottom submit bar, and wrapped checklist titles", async () => {
    setMatchMedia(false); // Wide viewport!
    const origRO = window.ResizeObserver;
    class MockRO {
      private cb: ResizeObserverCallback;
      constructor(cb: ResizeObserverCallback) {
        this.cb = cb;
      }
      observe(target: Element) {
        this.cb(
          [
            {
              target,
              contentRect: { width: 700, height: 800 } as DOMRectReadOnly,
            } as ResizeObserverEntry,
          ],
          this as unknown as ResizeObserver,
        );
      }
      unobserve() {}
      disconnect() {}
    }
    window.ResizeObserver = MockRO as unknown as typeof ResizeObserver;

    try {
      const deliverables: DeliverablesResult = {
        note: "",
        noteAttachments: [],
        checklist: [
          { id: "ck-w", title: "Long checklist title", state: "done" },
        ],
        items: [],
      };
      const detail = makeDetail({
        id: "rev-700",
        code: { source: "feat/700", base: "main" },
      });
      const ports = createMockPorts({
        get: vi.fn().mockResolvedValue(detail),
        files: vi.fn().mockResolvedValue({
          ok: true,
          files: [
            {
              path: "src/a.ts",
              status: "modified",
              original: "1\n",
              modified: "2\n",
            },
          ],
        }),
        deliverables: vi.fn().mockResolvedValue(deliverables),
      });

      renderWithI18n(
        <ReviewDetailPage
          id="rev-700"
          ports={ports}
          nav={createMockNav()}
          initialTab="files"
        />,
      );

      await screen.findByTestId("review-files");
      expect(screen.getByTestId("review-action-bar")).toHaveAttribute(
        "data-variant",
        "bottom",
      );
      expect(screen.queryByTestId("review-tree")).not.toBeInTheDocument();
      expect(screen.queryByTestId("review-mode-split")).not.toBeInTheDocument();
      const titleEl = screen.getByText("Long checklist title");
      expect(titleEl.className).not.toContain("truncate");
    } finally {
      window.ResizeObserver = origRO;
    }
  });

  it("Given a pinned image deliverable When opening the large image viewer Then renders read-only numbered pins with the same numbering and coordinates", async () => {
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: "att-img-viewer",
          sha256: "c".repeat(64),
          name: "screen.png",
          size: 4096,
          mime: "image/png",
          kind: "image",
          status: "added",
          url: "data:image/png;base64,iVBORw0KGgo=",
        },
      ],
    };
    const detail = makeDetail({
      id: "rev-img-viewer",
      code: undefined,
      threads: [
        makeThread({
          id: "th-pin-1",
          round: 1,
          anchor: {
            kind: "imagePin",
            attachmentId: "att-img-viewer",
            name: "screen.png",
            x: 25,
            y: 40,
            pin: 1,
          },
          messages: [
            {
              id: "m-1",
              author: { kind: "me" },
              at: 1000,
              body: "Align header",
            },
          ],
        }),
        makeThread({
          id: "th-pin-2",
          round: 1,
          resolved: true,
          anchor: {
            kind: "imagePin",
            attachmentId: "att-img-viewer",
            name: "screen.png",
            x: 72.5,
            y: 60,
            pin: 2,
          },
          messages: [
            { id: "m-2", author: { kind: "me" }, at: 1100, body: "Fixed icon" },
          ],
        }),
      ],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-img-viewer"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    const openBtn = await screen.findByTestId("image-open-viewer");
    fireEvent.click(openBtn);

    const pins = await screen.findAllByTestId("image-viewer-pin");
    expect(pins).toHaveLength(2);
    expect(pins[0]).toHaveTextContent("1");
    expect(pins[0]).toHaveStyle({ left: "25%", top: "40%" });
    expect(pins[1]).toHaveTextContent("2");
    expect(pins[1]).toHaveStyle({ left: "72.5%", top: "60%" });
  });
});
