import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type * as React from "react";
import { describe, expect, it, vi } from "vitest";

import {
  createMockNav,
  createMockPorts,
  makeDetail,
  makeThread,
  renderWithI18n,
  SAMPLE_AGENT,
} from "../__testing__/test-helpers";
import { ReviewDetailPage } from "../review-detail";
import { ReviewSidePanel } from "../review-side-panel";
import type { DeliverablesResult, DiffRange, ReviewThread } from "../types";

vi.mock("../pierre-diff", () => ({
  default: function MockPierreDiff({
    file,
    items,
    editing,
    readOnly,
    onStartComment,
    renderItem,
    renderEditor,
  }: {
    file: { path: string; original: string; modified: string };
    items: { key: string }[];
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
      <div data-testid="review-pierre" data-path={file.path}>
        <pre>{file.modified || file.original}</pre>
        {!readOnly ? (
          <>
            <button
              type="button"
              data-testid={`mock-diff-add-right-${file.path}`}
              onClick={() => onStartComment({ startLine: 2, endLine: 2 })}
            >
              +right
            </button>
            <button
              type="button"
              data-testid={`mock-diff-add-left-${file.path}`}
              onClick={() =>
                onStartComment({ side: "original", startLine: 2, endLine: 2 })
              }
            >
              +left
            </button>
            <button
              type="button"
              data-testid={`mock-diff-add-multi-${file.path}`}
              onClick={() => onStartComment({ startLine: 2, endLine: 4 })}
            >
              +multi
            </button>
          </>
        ) : null}
        {items.map((it) => (
          <div key={it.key}>{renderItem(it.key)}</div>
        ))}
        {editing ? renderEditor() : null}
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
    onStartComment: (a: {
      side?: "original";
      startLine: number;
      endLine: number;
    }) => void;
    renderItem: (key: string) => React.ReactNode;
    renderEditor: () => React.ReactNode;
  }) {
    return (
      <div data-testid="review-pierre-single" data-path={name}>
        <pre>{contents}</pre>
        {!readOnly ? (
          <button
            type="button"
            data-testid={`mock-doc-add-${name}`}
            onClick={() => onStartComment({ startLine: 2, endLine: 3 })}
          >
            +doc
          </button>
        ) : null}
        {items.map((it) => (
          <div
            key={it.key}
            data-testid="mock-doc-ann"
            data-start-line={it.anchor.startLine}
          >
            {renderItem(it.key)}
          </div>
        ))}
        {editing ? renderEditor() : null}
      </div>
    );
  },
}));

const SHA_1 = "1".repeat(64);
const SHA_2 = "2".repeat(64);
const SHA_3 = "3".repeat(64);
const SHA_DOC_1 = "a".repeat(64);
const SHA_DOC_2 = "b".repeat(64);
const SHA_DOC_3 = "c".repeat(64);
const SHA_PDF_1 = "d".repeat(64);
const SHA_PDF_2 = "e".repeat(64);
const SHA_DEL_1 = "f".repeat(64);
const SHA_SAME = "9".repeat(64);

describe("Deliverable versions across rounds (outdated / removed / unchanged)", () => {
  it("1. Image new version (including 2+ versions back): old pins never draw on new image, show outdated + round, clicking switches to side-by-side on that exact old version", async () => {
    const attachmentUrl = vi.fn(async (a: { id: string; sha256?: string }) => {
      const key = a.sha256 || a.id;
      if (key === SHA_1) return "https://example.com/shot-v1.png";
      if (key === SHA_2) return "https://example.com/shot-v2.png";
      return "https://example.com/shot-v3.png";
    });
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: SHA_3,
          sha256: SHA_3,
          prevId: SHA_2,
          name: "shot.png",
          kind: "image",
          mime: "image/png",
          size: 4096,
          status: "modified",
          url: "https://example.com/shot-v3.png",
          prevUrl: "https://example.com/shot-v2.png",
          width: 800,
          height: 600,
        },
      ],
    };
    const tRound1: ReviewThread = makeThread({
      id: "th-r1",
      round: 1,
      anchor: {
        kind: "imagePin",
        attachmentId: SHA_1,
        name: "shot.png",
        x: 20,
        y: 30,
        pin: 1,
      },
      messages: [
        { id: "m-r1", author: { kind: "me" }, at: 1000, body: "Round 1 issue" },
      ],
    });
    const tRound2: ReviewThread = makeThread({
      id: "th-r2",
      round: 2,
      anchor: {
        kind: "imagePin",
        attachmentId: SHA_2,
        name: "shot.png",
        x: 60,
        y: 50,
        pin: 1,
      },
      messages: [
        { id: "m-r2", author: { kind: "me" }, at: 2000, body: "Round 2 issue" },
      ],
    });
    const tRound3: ReviewThread = makeThread({
      id: "th-r3",
      round: 3,
      anchor: {
        kind: "imagePin",
        attachmentId: SHA_3,
        name: "shot.png",
        x: 75,
        y: 75,
        pin: 1,
      },
      messages: [
        { id: "m-r3", author: { kind: "me" }, at: 3000, body: "Round 3 note" },
      ],
    });
    const detail = makeDetail({
      id: "rev-img-v3",
      code: undefined,
      host: undefined,
      round: 3,
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
        { n: 3, at: 3000, commits: [] },
      ],
      threads: [tRound1, tRound2, tRound3],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
      attachmentUrl,
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-img-v3"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    // Only current version pin (th-r3) is drawn on the new image canvas; old pins are NOT drawn on it.
    const canvas = await screen.findByTestId("image-pin-canvas");
    const canvasPins = within(canvas).getAllByTestId("image-pin");
    expect(canvasPins.map((p) => p.dataset.threadId)).toEqual(["th-r3"]);

    // All three threads appear beside the image; old ones marked 已过时 with their round buttons.
    const pane = screen.getByTestId("image-pin-threads");
    const r1Card = pane.querySelector<HTMLElement>(
      '[data-testid="review-thread"][data-thread-id="th-r1"]',
    )!;
    const r2Card = pane.querySelector<HTMLElement>(
      '[data-testid="review-thread"][data-thread-id="th-r2"]',
    )!;
    const r3Card = pane.querySelector<HTMLElement>(
      '[data-testid="review-thread"][data-thread-id="th-r3"]',
    )!;
    expect(r1Card).toBeTruthy();
    expect(r2Card).toBeTruthy();
    expect(r3Card).toBeTruthy();
    expect(within(r1Card).getByText("已过时")).toBeInTheDocument();
    expect(
      within(r1Card).getByTestId("image-pin-old-round-btn"),
    ).toHaveTextContent("第 1 轮的图");
    expect(within(r2Card).getByText("已过时")).toBeInTheDocument();
    expect(
      within(r2Card).getByTestId("image-pin-old-round-btn"),
    ).toHaveTextContent("第 2 轮的图");
    expect(within(r3Card).queryByText("已过时")).not.toBeInTheDocument();

    // Clicking round-1 (2 versions back) switches to side-by-side showing v1 on left with ONLY th-r1 read-only pin.
    fireEvent.click(within(r1Card).getByTestId("image-pin-old-round-btn"));
    const compare = await screen.findByTestId("image-compare");
    const prevCanvas = within(compare).getByTestId("image-compare-prev");
    await waitFor(() => {
      expect(prevCanvas.querySelector("img")).toHaveAttribute(
        "src",
        "https://example.com/shot-v1.png",
      );
    });
    const prevPins = within(prevCanvas).getAllByTestId("image-pin");
    expect(prevPins.map((p) => p.dataset.threadId)).toEqual(["th-r1"]);
    expect(prevPins[0].dataset.readonly).toBe("true");
    const currCanvas = within(compare).getByTestId("image-compare-curr");
    expect(
      within(currCanvas)
        .getAllByTestId("image-pin")
        .map((p) => p.dataset.threadId),
    ).toEqual(["th-r3"]);
  });

  it("2. Image unchanged between rounds (even with prevUrl populated): pin stays on image, not outdated, still usable", async () => {
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: SHA_1,
          sha256: SHA_1,
          prevId: SHA_1,
          name: "logo.png",
          kind: "image",
          mime: "image/png",
          size: 1024,
          status: "unchanged",
          url: "https://example.com/logo.png",
          prevUrl: "https://example.com/logo.png",
        },
      ],
    };
    const pin = makeThread({
      id: "th-unchanged-pin",
      round: 1,
      anchor: {
        kind: "imagePin",
        attachmentId: SHA_1,
        name: "logo.png",
        x: 40,
        y: 50,
        pin: 1,
      },
      messages: [
        { id: "m-u1", author: { kind: "me" }, at: 1000, body: "Looks good" },
      ],
    });
    const detail = makeDetail({
      id: "rev-img-same",
      code: undefined,
      host: undefined,
      round: 2,
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
      ],
      threads: [pin],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-img-same"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    const canvas = await screen.findByTestId("image-pin-canvas");
    const pins = within(canvas).getAllByTestId("image-pin");
    expect(pins.map((p) => p.dataset.threadId)).toEqual(["th-unchanged-pin"]);
    expect(pins[0].dataset.readonly).toBeUndefined();

    const pane = screen.getByTestId("image-pin-threads");
    expect(within(pane).queryByText("已过时")).not.toBeInTheDocument();
    expect(
      within(pane).queryByTestId("image-pin-old-round-btn"),
    ).not.toBeInTheDocument();
  });

  it("3. Markdown/text file new version: remaps unchanged lines from original version, marks changed/gone lines outdated with snippet, falls back to stored snippet when old text unavailable", async () => {
    const v1Text = "# Title\nkeep me\nold line\ntail\n";
    const v2Text = "# Title\nmid\nkeep me\nchanged v2\ntail\n";
    const v3Text = "# Title\nmid\nmid2\nkeep me\nchanged v3\ntail\n";

    // Case A: attachmentText returns v1 text -> th-keep remaps to line 4 (not outdated), th-changed is outdated with snippet.
    const attachmentText = vi.fn(async (a: { id: string; sha256?: string }) => {
      const key = a.sha256 || a.id;
      if (key === SHA_DOC_1) return v1Text;
      throw new Error("unavailable");
    });

    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: SHA_DOC_3,
          sha256: SHA_DOC_3,
          prevId: SHA_DOC_2,
          name: "report.txt",
          kind: "text",
          mime: "text/plain",
          size: 128,
          status: "modified",
          original: v2Text,
          modified: v3Text,
        },
      ],
    };

    const thKeep = makeThread({
      id: "th-doc-keep",
      round: 1,
      anchor: {
        kind: "attachmentLine",
        attachmentId: SHA_DOC_1,
        name: "report.txt",
        startLine: 2,
        endLine: 2,
      },
      snippet: "keep me",
      messages: [
        { id: "m-dk", author: { kind: "me" }, at: 1000, body: "Keep note" },
      ],
    });
    const thChanged = makeThread({
      id: "th-doc-changed",
      round: 1,
      anchor: {
        kind: "attachmentLine",
        attachmentId: SHA_DOC_1,
        name: "report.txt",
        startLine: 3,
        endLine: 3,
      },
      snippet: "old line",
      messages: [
        { id: "m-dc", author: { kind: "me" }, at: 1100, body: "Changed note" },
      ],
    });
    const thUnreadable = makeThread({
      id: "th-doc-fallback",
      round: 1,
      anchor: {
        kind: "attachmentLine",
        attachmentId: "0".repeat(64),
        name: "report.txt",
        startLine: 1,
        endLine: 1,
      },
      snippet: "stored fallback snippet",
      messages: [
        { id: "m-df", author: { kind: "me" }, at: 1200, body: "Fallback note" },
      ],
    });

    const detail = makeDetail({
      id: "rev-doc-v3",
      code: undefined,
      host: undefined,
      round: 3,
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
        { n: 3, at: 3000, commits: [] },
      ],
      threads: [thKeep, thChanged, thUnreadable],
    });

    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
      attachmentText,
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-doc-v3"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    await waitFor(() => {
      expect(attachmentText).toHaveBeenCalled();
    });

    const keepCard = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(
        '[data-testid="review-thread"][data-thread-id="th-doc-keep"]',
      );
      expect(el).toBeTruthy();
      expect(within(el!).queryByText("已过时")).not.toBeInTheDocument();
      return el!;
    });
    expect(keepCard).toBeTruthy();

    const changedCard = document.querySelector<HTMLElement>(
      '[data-testid="review-thread"][data-thread-id="th-doc-changed"]',
    )!;
    expect(changedCard).toBeTruthy();
    expect(within(changedCard).getByText("已过时")).toBeInTheDocument();
    expect(
      within(changedCard).getByTestId("thread-outdated-snippet"),
    ).toHaveTextContent("old line");

    const fallbackCard = document.querySelector<HTMLElement>(
      '[data-testid="review-thread"][data-thread-id="th-doc-fallback"]',
    )!;
    expect(fallbackCard).toBeTruthy();
    expect(within(fallbackCard).getByText("已过时")).toBeInTheDocument();
    expect(
      within(fallbackCard).getByTestId("thread-outdated-snippet"),
    ).toHaveTextContent("stored fallback snippet");
  });

  it("4. Whole-file comment: always shown on file across new versions, never marked outdated", async () => {
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: SHA_PDF_2,
          sha256: SHA_PDF_2,
          prevId: SHA_PDF_1,
          name: "spec.pdf",
          kind: "file",
          mime: "application/pdf",
          size: 8192,
          status: "modified",
          url: "https://example.com/spec-v2.pdf",
          prevUrl: "https://example.com/spec-v1.pdf",
        },
      ],
    };
    const fileThread = makeThread({
      id: "th-pdf-v1",
      round: 1,
      anchor: {
        kind: "attachmentFile",
        attachmentId: SHA_PDF_1,
        name: "spec.pdf",
      },
      messages: [
        {
          id: "m-p1",
          author: { kind: "me" },
          at: 1000,
          body: "Check appendix",
        },
      ],
    });
    const detail = makeDetail({
      id: "rev-pdf",
      code: undefined,
      host: undefined,
      round: 2,
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
      ],
      threads: [fileThread],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-pdf"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    const card = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(
        '[data-testid="review-thread"][data-thread-id="th-pdf-v1"]',
      );
      expect(el).toBeTruthy();
      return el!;
    });
    expect(within(card).getByText("Check appendix")).toBeInTheDocument();
    expect(within(card).queryByText("已过时")).not.toBeInTheDocument();
    expect(within(card).queryByText("已移除")).not.toBeInTheDocument();
  });

  it("5. File removed in this round or an earlier round: threads shown and marked 已移除, reachable from overview, and shown in side panel", async () => {
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: SHA_DEL_1,
          sha256: SHA_DEL_1,
          name: "removed-now.pdf",
          kind: "file",
          mime: "application/pdf",
          size: 512,
          status: "deleted",
        },
      ],
    };
    const thRemovedNow = makeThread({
      id: "th-rem-now",
      round: 2,
      anchor: {
        kind: "attachmentFile",
        attachmentId: SHA_DEL_1,
        name: "removed-now.pdf",
      },
      messages: [
        { id: "m-rn", author: { kind: "me" }, at: 2000, body: "Removed now" },
      ],
    });
    const thRemovedEarlier = makeThread({
      id: "th-rem-earlier",
      round: 1,
      anchor: {
        kind: "imagePin",
        attachmentId: SHA_1,
        name: "removed-r2.png",
        x: 30,
        y: 40,
        pin: 1,
      },
      messages: [
        {
          id: "m-re",
          author: { kind: "me" },
          at: 1000,
          body: "Removed earlier",
        },
      ],
    });
    const detail = makeDetail({
      id: "rev-removed",
      code: undefined,
      host: undefined,
      round: 3,
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
        { n: 3, at: 3000, commits: [] },
      ],
      threads: [thRemovedNow, thRemovedEarlier],
      timeline: [
        { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
        {
          id: "e-s1",
          at: 1200,
          actor: { kind: "me" },
          kind: "submitted",
          round: 1,
          verdict: "changes",
          count: 1,
          threadIds: ["th-rem-earlier"],
        },
        {
          id: "e-s2",
          at: 2200,
          actor: { kind: "me" },
          kind: "submitted",
          round: 2,
          verdict: "changes",
          count: 1,
          threadIds: ["th-rem-now"],
        },
      ],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-removed"
        ports={ports}
        nav={createMockNav()}
        initialTab="overview"
      />,
    );

    // Overview shows both threads with 已移除 badge.
    const overviewEarlier = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(
        '[data-testid="conversation-thread"][data-thread-id="th-rem-earlier"]',
      );
      expect(el).toBeTruthy();
      return el!;
    });
    expect(
      await within(overviewEarlier).findByText("已移除"),
    ).toBeInTheDocument();

    // Clicking from overview jumps to Files tab where earlier-removed thread is in OrphanThreadsSection marked 已移除.
    fireEvent.click(
      within(overviewEarlier).getByTestId("conversation-thread-open"),
    );

    const orphanSection = await screen.findByTestId("review-orphan-threads");
    const orphanThread = orphanSection.querySelector<HTMLElement>(
      '[data-testid="review-thread"][data-thread-id="th-rem-earlier"]',
    )!;
    expect(orphanThread).toBeTruthy();
    expect(within(orphanSection).getAllByText("已移除").length).toBeGreaterThan(
      0,
    );
    expect(
      within(orphanThread).getByText("Removed earlier"),
    ).toBeInTheDocument();

    // Removed-this-round thread is on its deleted deliverable card marked 已移除.
    const nowCard = document.querySelector<HTMLElement>(
      '[data-testid="review-thread"][data-thread-id="th-rem-now"]',
    )!;
    expect(nowCard).toBeTruthy();
    expect(within(nowCard).getByText("已移除")).toBeInTheDocument();
  });

  it("6. Unresolved counts (tab badge, tree row, card header, attachment section) include old-version and removed threads and agree", async () => {
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: SHA_2,
          sha256: SHA_2,
          prevId: SHA_1,
          name: "shot.png",
          kind: "image",
          mime: "image/png",
          size: 2048,
          status: "modified",
          url: "https://example.com/v2.png",
          prevUrl: "https://example.com/v1.png",
        },
        {
          id: SHA_PDF_2,
          sha256: SHA_PDF_2,
          prevId: SHA_PDF_1,
          name: "spec.pdf",
          kind: "file",
          mime: "application/pdf",
          size: 4096,
          status: "modified",
        },
      ],
    };
    const threads: ReviewThread[] = [
      makeThread({
        id: "th-c1",
        round: 1,
        anchor: {
          kind: "imagePin",
          attachmentId: SHA_1,
          name: "shot.png",
          x: 10,
          y: 10,
          pin: 1,
        },
        messages: [{ id: "m1", author: { kind: "me" }, at: 1000, body: "p1" }],
      }),
      makeThread({
        id: "th-c2",
        round: 2,
        anchor: {
          kind: "imagePin",
          attachmentId: SHA_2,
          name: "shot.png",
          x: 20,
          y: 20,
          pin: 2,
        },
        messages: [{ id: "m2", author: { kind: "me" }, at: 2000, body: "p2" }],
      }),
      makeThread({
        id: "th-c3",
        round: 1,
        anchor: {
          kind: "attachmentFile",
          attachmentId: SHA_PDF_1,
          name: "spec.pdf",
        },
        messages: [{ id: "m3", author: { kind: "me" }, at: 1100, body: "f1" }],
      }),
    ];
    const detail = makeDetail({
      id: "rev-counts",
      code: undefined,
      host: undefined,
      round: 2,
      unresolved: 3,
      origin: {
        kind: "session",
        sessionId: "sess-1",
        conversation: "conv-1",
        title: "Work",
        agent: SAMPLE_AGENT,
      },
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
      ],
      threads,
    });
    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([detail]),
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
    });

    const { unmount } = renderWithI18n(
      <ReviewDetailPage
        id="rev-counts"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    // Tab badge = 3
    const filesTab = await screen.findByTestId("review-tab-files");
    expect(within(filesTab).getByText("3")).toBeInTheDocument();

    // Tree rows: shot.png = 2, spec.pdf = 1
    const rows = await screen.findAllByTestId("review-deliverable-row");
    const shotRow = rows.find((r) => r.getAttribute("title") === "shot.png")!;
    const pdfRow = rows.find((r) => r.getAttribute("title") === "spec.pdf")!;
    expect(within(shotRow).getByText("2")).toBeInTheDocument();
    expect(within(pdfRow).getByText("1")).toBeInTheDocument();

    // Card headers: shot.png = 2, spec.pdf = 1
    const shotSec = document.querySelector<HTMLElement>(
      'section[data-name="shot.png"]',
    )!;
    const pdfSec = document.querySelector<HTMLElement>(
      'section[data-name="spec.pdf"]',
    )!;
    expect(
      within(shotSec).getByTestId("deliverable-card-header"),
    ).toHaveTextContent("2");
    expect(
      within(pdfSec).getByTestId("deliverable-card-header"),
    ).toHaveTextContent("1");

    unmount();

    // Side panel AttachmentSection agrees: shot.png = 2, spec.pdf = 1
    renderWithI18n(
      <ReviewSidePanel
        conversation="conv-1"
        theme="light"
        ports={ports}
        nav={createMockNav()}
        onOpenCodeFile={vi.fn()}
      />,
    );

    const imgTile = await screen.findByTestId("attachment-image-thumb");
    expect(within(imgTile).getByText("2")).toBeInTheDocument();
    const docChip = await screen.findByTestId("attachment-doc-chip");
    expect(within(docChip).getByText("1")).toBeInTheDocument();
  });

  it("7. Overview excerpts show the exact version the comment was written on (including round 1 vs round 2 in round 3, and unchanged image)", async () => {
    const attachmentUrl = vi.fn(async (a: { id: string; sha256?: string }) => {
      const key = a.sha256 || a.id;
      if (key === SHA_1) return "https://example.com/v1.png";
      if (key === SHA_2) return "https://example.com/v2.png";
      return "https://example.com/v3.png";
    });
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: SHA_3,
          sha256: SHA_3,
          prevId: SHA_2,
          name: "shot.png",
          kind: "image",
          mime: "image/png",
          size: 4096,
          status: "modified",
          url: "https://example.com/v3.png",
          prevUrl: "https://example.com/v2.png",
        },
        {
          id: SHA_SAME,
          sha256: SHA_SAME,
          prevId: SHA_SAME,
          name: "still.png",
          kind: "image",
          mime: "image/png",
          size: 1024,
          status: "unchanged",
          url: "https://example.com/still.png",
          prevUrl: "https://example.com/still.png",
        },
      ],
    };
    const thR1 = makeThread({
      id: "th-ov-r1",
      round: 1,
      anchor: {
        kind: "imagePin",
        attachmentId: SHA_1,
        name: "shot.png",
        x: 10,
        y: 20,
        pin: 1,
      },
      messages: [
        { id: "m-o1", author: { kind: "me" }, at: 1000, body: "From r1" },
      ],
    });
    const thR2 = makeThread({
      id: "th-ov-r2",
      round: 2,
      anchor: {
        kind: "imagePin",
        attachmentId: SHA_2,
        name: "shot.png",
        x: 30,
        y: 40,
        pin: 1,
      },
      messages: [
        { id: "m-o2", author: { kind: "me" }, at: 2000, body: "From r2" },
      ],
    });
    const thStill = makeThread({
      id: "th-ov-still",
      round: 1,
      anchor: {
        kind: "imagePin",
        attachmentId: SHA_SAME,
        name: "still.png",
        x: 50,
        y: 50,
        pin: 1,
      },
      messages: [
        { id: "m-os", author: { kind: "me" }, at: 1100, body: "On still" },
      ],
    });
    const detail = makeDetail({
      id: "rev-ov-versions",
      code: undefined,
      host: undefined,
      round: 3,
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
        { n: 3, at: 3000, commits: [] },
      ],
      threads: [thR1, thR2, thStill],
      timeline: [
        { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
        {
          id: "e-s1",
          at: 1200,
          actor: { kind: "me" },
          kind: "submitted",
          round: 1,
          verdict: "changes",
          count: 2,
          threadIds: ["th-ov-r1", "th-ov-still"],
        },
        {
          id: "e-s2",
          at: 2200,
          actor: { kind: "me" },
          kind: "submitted",
          round: 2,
          verdict: "changes",
          count: 1,
          threadIds: ["th-ov-r2"],
        },
      ],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
      attachmentUrl,
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-ov-versions"
        ports={ports}
        nav={createMockNav()}
        initialTab="overview"
      />,
    );

    // Round-1 thread on shot.png resolves v1.png and is marked 已过时.
    const r1Article = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(
        '[data-testid="conversation-thread"][data-thread-id="th-ov-r1"]',
      );
      expect(el).toBeTruthy();
      return el!;
    });
    await waitFor(() => {
      expect(r1Article.querySelector("img")).toHaveAttribute(
        "src",
        "https://example.com/v1.png",
      );
    });
    expect(within(r1Article).getByText("已过时")).toBeInTheDocument();

    // Round-2 thread on shot.png uses prevUrl v2.png and is marked 已过时.
    const r2Article = document.querySelector<HTMLElement>(
      '[data-testid="conversation-thread"][data-thread-id="th-ov-r2"]',
    )!;
    expect(r2Article.querySelector("img")).toHaveAttribute(
      "src",
      "https://example.com/v2.png",
    );
    expect(within(r2Article).getByText("已过时")).toBeInTheDocument();

    // Unchanged image still.png shows still.png and is NOT marked 已过时.
    const stillArticle = document.querySelector<HTMLElement>(
      '[data-testid="conversation-thread"][data-thread-id="th-ov-still"]',
    )!;
    expect(stillArticle.querySelector("img")).toHaveAttribute(
      "src",
      "https://example.com/still.png",
    );
    expect(within(stillArticle).queryByText("已过时")).not.toBeInTheDocument();
  });

  it("8. Two files with the same content hash and different names never share each other's threads", async () => {
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: SHA_SAME,
          sha256: SHA_SAME,
          name: "alpha.png",
          kind: "image",
          mime: "image/png",
          size: 1024,
          status: "added",
          url: "https://example.com/same.png",
        },
        {
          id: SHA_SAME,
          sha256: SHA_SAME,
          name: "beta.png",
          kind: "image",
          mime: "image/png",
          size: 1024,
          status: "added",
          url: "https://example.com/same.png",
        },
      ],
    };
    const alphaThread = makeThread({
      id: "th-alpha-only",
      round: 1,
      anchor: {
        kind: "imagePin",
        attachmentId: SHA_SAME,
        name: "alpha.png",
        x: 33,
        y: 44,
        pin: 1,
      },
      messages: [
        { id: "m-a", author: { kind: "me" }, at: 1000, body: "Only on alpha" },
      ],
    });
    const detail = makeDetail({
      id: "rev-same-sha",
      code: undefined,
      host: undefined,
      round: 1,
      rounds: [{ n: 1, at: 1000, commits: [] }],
      threads: [alphaThread],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-same-sha"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    await screen.findByTestId("review-files");
    const alphaSec = document.querySelector<HTMLElement>(
      'section[data-name="alpha.png"]',
    )!;
    const betaSec = document.querySelector<HTMLElement>(
      'section[data-name="beta.png"]',
    )!;
    expect(alphaSec).toBeTruthy();
    expect(betaSec).toBeTruthy();

    expect(within(alphaSec).getAllByTestId("image-pin")).toHaveLength(1);
    expect(within(alphaSec).getByText("Only on alpha")).toBeInTheDocument();
    expect(within(betaSec).queryAllByTestId("image-pin")).toHaveLength(0);
    expect(
      within(betaSec).queryByText("Only on alpha"),
    ).not.toBeInTheDocument();

    const rows = screen.getAllByTestId("review-deliverable-row");
    const alphaRow = rows.find((r) => r.getAttribute("title") === "alpha.png")!;
    const betaRow = rows.find((r) => r.getAttribute("title") === "beta.png")!;
    expect(within(alphaRow).getByText("1")).toBeInTheDocument();
    expect(within(betaRow).queryByText("1")).not.toBeInTheDocument();
  });

  it("9. Viewing a historical round shows that round's version and never draws comments from a later version on it", async () => {
    const delivByRange = vi.fn(
      async (_id: string, range: DiffRange): Promise<DeliverablesResult> => {
        if (range.kind === "round" && range.n === 1) {
          return {
            note: "",
            noteAttachments: [],
            checklist: [],
            items: [
              {
                id: SHA_1,
                sha256: SHA_1,
                name: "shot.png",
                kind: "image",
                mime: "image/png",
                size: 1024,
                status: "added",
                url: "https://example.com/v1.png",
              },
            ],
          };
        }
        return {
          note: "",
          noteAttachments: [],
          checklist: [],
          items: [
            {
              id: SHA_2,
              sha256: SHA_2,
              prevId: SHA_1,
              name: "shot.png",
              kind: "image",
              mime: "image/png",
              size: 2048,
              status: "modified",
              url: "https://example.com/v2.png",
              prevUrl: "https://example.com/v1.png",
            },
          ],
        };
      },
    );
    const thR1 = makeThread({
      id: "th-hist-r1",
      round: 1,
      anchor: {
        kind: "imagePin",
        attachmentId: SHA_1,
        name: "shot.png",
        x: 20,
        y: 20,
        pin: 1,
      },
      messages: [{ id: "m-h1", author: { kind: "me" }, at: 1000, body: "R1" }],
    });
    const thR2 = makeThread({
      id: "th-hist-r2",
      round: 2,
      anchor: {
        kind: "imagePin",
        attachmentId: SHA_2,
        name: "shot.png",
        x: 80,
        y: 80,
        pin: 1,
      },
      messages: [{ id: "m-h2", author: { kind: "me" }, at: 2000, body: "R2" }],
    });
    const detail = makeDetail({
      id: "rev-hist",
      code: undefined,
      host: undefined,
      round: 2,
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
      ],
      threads: [thR1, thR2],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: delivByRange,
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-hist"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    await screen.findByTestId("review-files");
    // Switch to historical round 1.
    fireEvent.click(screen.getByTestId("review-range"));
    fireEvent.click(await screen.findByRole("option", { name: /第 1 轮/ }));

    const canvas = await waitFor(() => {
      const c = screen.getByTestId("image-pin-canvas");
      expect(c.querySelector("img")).toHaveAttribute(
        "src",
        "https://example.com/v1.png",
      );
      return c;
    });
    const pins = within(canvas).getAllByTestId("image-pin");
    expect(pins.map((p) => p.dataset.threadId)).toEqual(["th-hist-r1"]);
    expect(screen.queryByText("R2")).not.toBeInTheDocument();
    expect(
      within(screen.getByTestId("image-pin-threads")).queryByText("已过时"),
    ).not.toBeInTheDocument();
  });

  it("10. Viewed state is versioned: new hash for same name un-views & expands card while unchanged file stays viewed", async () => {
    let currentRound = 1;
    const detailV1 = makeDetail({
      id: "rev-viewed-ver",
      code: undefined,
      host: undefined,
      round: 1,
      rounds: [{ n: 1, at: 1000, commits: [] }],
      threads: [],
    });
    const detailV2 = makeDetail({
      id: "rev-viewed-ver",
      code: undefined,
      host: undefined,
      round: 2,
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
      ],
      threads: [],
    });
    const delivV1: DeliverablesResult = {
      note: "第一轮说明",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: SHA_1,
          sha256: SHA_1,
          name: "shot.png",
          kind: "image",
          mime: "image/png",
          size: 1024,
          status: "added",
          url: "https://example.com/v1.png",
        },
        {
          id: SHA_PDF_1,
          sha256: SHA_PDF_1,
          name: "same.pdf",
          kind: "file",
          mime: "application/pdf",
          size: 2048,
          status: "added",
        },
      ],
    };
    const delivV2: DeliverablesResult = {
      note: "第二轮说明",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: SHA_2,
          sha256: SHA_2,
          prevId: SHA_1,
          name: "shot.png",
          kind: "image",
          mime: "image/png",
          size: 2048,
          status: "modified",
          url: "https://example.com/v2.png",
          prevUrl: "https://example.com/v1.png",
        },
        {
          id: SHA_PDF_1,
          sha256: SHA_PDF_1,
          prevId: SHA_PDF_1,
          name: "same.pdf",
          kind: "file",
          mime: "application/pdf",
          size: 2048,
          status: "unchanged",
        },
      ],
    };
    const ports = createMockPorts({
      get: vi.fn(async () => (currentRound === 1 ? detailV1 : detailV2)),
      deliverables: vi.fn(async () => (currentRound === 1 ? delivV1 : delivV2)),
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-viewed-ver"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    await screen.findByTestId("image-pin-canvas");
    const shotSec = document.querySelector<HTMLElement>(
      'section[data-name="shot.png"]',
    )!;
    const pdfSec = document.querySelector<HTMLElement>(
      'section[data-name="same.pdf"]',
    )!;

    const noteCheckbox = () =>
      within(
        document.querySelector<HTMLElement>(
          '[data-review-deliverable="__note__"]',
        )!,
      ).getByRole("checkbox");
    fireEvent.click(noteCheckbox());
    expect(noteCheckbox()).toHaveAttribute("aria-checked", "true");

    // Mark both files viewed -> both collapse.
    fireEvent.click(within(shotSec).getByRole("checkbox"));
    fireEvent.click(within(pdfSec).getByRole("checkbox"));
    expect(within(shotSec).getByRole("checkbox")).toHaveAttribute(
      "aria-checked",
      "true",
    );
    expect(within(pdfSec).getByRole("checkbox")).toHaveAttribute(
      "aria-checked",
      "true",
    );
    expect(screen.queryByTestId("image-pin-canvas")).not.toBeInTheDocument();

    // Deliver round 2 (new hash for shot.png, same hash for same.pdf).
    currentRound = 2;
    act(() => {
      ports.emit();
    });

    // Click "查看改动" to switch to round 2; in Files tab a new round pins current view until switched.
    const viewNewBtn = await screen.findByTestId("review-new-round-open");
    fireEvent.click(viewNewBtn);

    // shot.png has a new version -> must be unviewed and expanded; same.pdf stays viewed.
    await waitFor(() => {
      const updatedShot = document.querySelector<HTMLElement>(
        'section[data-name="shot.png"]',
      )!;
      expect(within(updatedShot).getByRole("checkbox")).toHaveAttribute(
        "aria-checked",
        "false",
      );
      expect(
        within(updatedShot).getByTestId("image-compare"),
      ).toBeInTheDocument();
    });
    // 每一轮的交付说明都是新的，上一轮看过不算看过这一轮的。
    expect(noteCheckbox()).toHaveAttribute("aria-checked", "false");
    // Switch back to all range to verify same.pdf is still viewed.
    fireEvent.click(screen.getByTestId("review-range"));
    fireEvent.click(await screen.findByRole("option", { name: "第 2 轮" }));
    await waitFor(() => {
      const updatedPdf = document.querySelector<HTMLElement>(
        'section[data-name="same.pdf"]',
      )!;
      expect(within(updatedPdf).getByRole("checkbox")).toHaveAttribute(
        "aria-checked",
        "true",
      );
    });
  });

  it("11. While deliverables are loading or failed, attachment threads are NOT classified as 已移除; side panel renders removed threads once loaded even when items is empty", async () => {
    let resolveDeliv!: (v: DeliverablesResult) => void;
    const deliverablesMock = vi.fn(
      () =>
        new Promise<DeliverablesResult>((resolve) => {
          resolveDeliv = resolve;
        }),
    );
    const thRemoved = makeThread({
      id: "th-last-removed",
      round: 1,
      anchor: {
        kind: "attachmentFile",
        attachmentId: SHA_DEL_1,
        name: "gone.pdf",
      },
      messages: [
        { id: "m-g1", author: { kind: "me" }, at: 1000, body: "Gone note" },
      ],
    });
    const detail = makeDetail({
      id: "rev-loading-deliv",
      code: undefined,
      host: undefined,
      round: 2,
      origin: {
        kind: "session",
        sessionId: "sess-deliv",
        conversation: "conv-deliv",
        title: "Work",
        agent: SAMPLE_AGENT,
      },
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
      ],
      threads: [thRemoved],
    });
    const ports = createMockPorts({
      list: vi.fn().mockResolvedValue([detail]),
      get: vi.fn().mockResolvedValue(detail),
      deliverables: deliverablesMock,
    });

    const { unmount } = renderWithI18n(
      <ReviewDetailPage
        id="rev-loading-deliv"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    await screen.findByTestId("review-detail-page");
    // While deliverables promise is pending, must NOT show orphan removed section.
    expect(
      screen.queryByTestId("review-orphan-threads"),
    ).not.toBeInTheDocument();

    // Once resolved with empty items, removed attachment appears in orphan section.
    act(() => {
      resolveDeliv({
        note: "",
        noteAttachments: [],
        checklist: [],
        items: [],
      });
    });
    const orphan = await screen.findByTestId("review-orphan-threads");
    expect(within(orphan).getByText("gone.pdf")).toBeInTheDocument();
    expect(within(orphan).getAllByText("已移除").length).toBeGreaterThan(0);

    unmount();

    // Side panel: while pending, no AttachmentSection; once resolved with items=[], renders removed attachment.
    let resolveSideDeliv!: (v: DeliverablesResult) => void;
    const sideDelivMock = vi.fn(
      () =>
        new Promise<DeliverablesResult>((resolve) => {
          resolveSideDeliv = resolve;
        }),
    );
    const sidePorts = createMockPorts({
      list: vi.fn().mockResolvedValue([detail]),
      get: vi.fn().mockResolvedValue(detail),
      deliverables: sideDelivMock,
    });
    renderWithI18n(
      <ReviewSidePanel
        conversation="conv-deliv"
        theme="light"
        ports={sidePorts}
        nav={createMockNav()}
        onOpenCodeFile={vi.fn()}
      />,
    );
    await waitFor(() => {
      expect(sideDelivMock).toHaveBeenCalled();
    });
    expect(
      screen.queryByTestId("review-attachments-section"),
    ).not.toBeInTheDocument();

    act(() => {
      resolveSideDeliv({
        note: "",
        noteAttachments: [],
        checklist: [],
        items: [],
      });
    });
    const attSec = await screen.findByTestId("review-attachments-section");
    expect(within(attSec).getByText("gone.pdf")).toBeInTheDocument();
    expect(within(attSec).getByText("已移除")).toBeInTheDocument();
  });

  it("12. Pin numbers match between Overview and Files tab (use anchor.pin without renumbering; current listed first, old second)", async () => {
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: SHA_2,
          sha256: SHA_2,
          prevId: SHA_1,
          name: "shot.png",
          kind: "image",
          mime: "image/png",
          size: 4096,
          status: "modified",
          url: "https://example.com/v2.png",
          prevUrl: "https://example.com/v1.png",
        },
      ],
    };
    const oldPin = makeThread({
      id: "th-pin-1",
      round: 1,
      anchor: {
        kind: "imagePin",
        attachmentId: SHA_1,
        name: "shot.png",
        x: 20,
        y: 20,
        pin: 1,
      },
      messages: [
        { id: "m-1", author: { kind: "me" }, at: 1000, body: "Old 1" },
      ],
    });
    const newPin = makeThread({
      id: "th-pin-2",
      round: 2,
      anchor: {
        kind: "imagePin",
        attachmentId: SHA_2,
        name: "shot.png",
        x: 60,
        y: 60,
        pin: 2,
      },
      messages: [
        { id: "m-2", author: { kind: "me" }, at: 2000, body: "New 2" },
      ],
    });
    const detail = makeDetail({
      id: "rev-pin-sync",
      code: undefined,
      host: undefined,
      round: 2,
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
      ],
      threads: [oldPin, newPin],
      timeline: [
        { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
        {
          id: "e-s1",
          at: 1200,
          actor: { kind: "me" },
          kind: "submitted",
          round: 1,
          verdict: "changes",
          count: 1,
          threadIds: ["th-pin-1"],
        },
        {
          id: "e-s2",
          at: 2200,
          actor: { kind: "me" },
          kind: "submitted",
          round: 2,
          verdict: "changes",
          count: 1,
          threadIds: ["th-pin-2"],
        },
      ],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-pin-sync"
        ports={ports}
        nav={createMockNav()}
        initialTab="overview"
      />,
    );

    // Overview shows pin 1 on th-pin-1 and pin 2 on th-pin-2. The pins need the image URL from
    // the deliverables request, which can answer after the threads are on screen.
    const ov1 = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(
        '[data-testid="conversation-thread"][data-thread-id="th-pin-1"]',
      );
      expect(el).toBeTruthy();
      return el!;
    });
    const ov2 = document.querySelector<HTMLElement>(
      '[data-testid="conversation-thread"][data-thread-id="th-pin-2"]',
    )!;
    expect(
      await within(ov1).findByTestId("conversation-image-pin"),
    ).toHaveTextContent("1");
    expect(
      await within(ov2).findByTestId("conversation-image-pin"),
    ).toHaveTextContent("2");

    // Switch to Files tab: current pin (th-pin-2) is listed first and keeps pin number "2"; old pin keeps "1".
    fireEvent.click(screen.getByTestId("review-tab-files"));
    const canvas = await screen.findByTestId("image-pin-canvas");
    const canvasPins = within(canvas).getAllByTestId("image-pin");
    expect(canvasPins.map((p) => [p.dataset.threadId, p.dataset.pin])).toEqual([
      ["th-pin-2", "2"],
    ]);
    const pane = screen.getByTestId("image-pin-threads");
    const threadEls = within(pane).getAllByTestId("review-thread");
    expect(threadEls.map((el) => el.dataset.threadId)).toEqual([
      "th-pin-2",
      "th-pin-1",
    ]);
    expect(within(threadEls[0]).getByLabelText("标点 #2")).toHaveTextContent(
      "2",
    );
    expect(within(threadEls[1]).getByLabelText("标点 #1")).toHaveTextContent(
      "1",
    );
  });

  it("13. Left-side (side=original) attachmentLine thread on an older version is marked outdated with stored snippet (not mapped against attachmentId text) in Files and Overview", async () => {
    const v2Text = "v2 line 1\nv2 line 2 (WRONG SIDE)\nv2 line 3\n";
    const v3Text = "v3 line 1\nv2 line 2 (WRONG SIDE)\nv3 line 3\n";
    const attachmentText = vi.fn().mockResolvedValue(v2Text);
    const deliverables: DeliverablesResult = {
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: SHA_DOC_3,
          sha256: SHA_DOC_3,
          prevId: SHA_DOC_2,
          name: "notes.txt",
          kind: "text",
          mime: "text/plain",
          size: 64,
          status: "modified",
          original: v2Text,
          modified: v3Text,
        },
      ],
    };
    // Written in round 2 on LEFT side (side: "original") -> refers to v1 line 2, NOT v2 line 2!
    const leftThread = makeThread({
      id: "th-left-orig",
      round: 2,
      anchor: {
        kind: "attachmentLine",
        attachmentId: SHA_DOC_2,
        name: "notes.txt",
        side: "original",
        startLine: 2,
        endLine: 2,
      },
      snippet: "v1 original line 2",
      messages: [
        {
          id: "m-l1",
          author: { kind: "me" },
          at: 2000,
          body: "Left side note",
        },
      ],
    });
    const detail = makeDetail({
      id: "rev-left-side",
      code: undefined,
      host: undefined,
      round: 3,
      rounds: [
        { n: 1, at: 1000, commits: [] },
        { n: 2, at: 2000, commits: [] },
        { n: 3, at: 3000, commits: [] },
      ],
      threads: [leftThread],
      timeline: [
        { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
        {
          id: "e-s2",
          at: 2100,
          actor: { kind: "me" },
          kind: "submitted",
          round: 2,
          verdict: "changes",
          count: 1,
          threadIds: ["th-left-orig"],
        },
      ],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      deliverables: vi.fn().mockResolvedValue(deliverables),
      attachmentText,
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-left-side"
        ports={ports}
        nav={createMockNav()}
        initialTab="overview"
      />,
    );

    // Overview excerpt must show stored snippet "v1 original line 2", NOT v2 text!
    const ovCard = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(
        '[data-testid="conversation-thread"][data-thread-id="th-left-orig"]',
      );
      expect(el).toBeTruthy();
      return el!;
    });
    expect(await within(ovCard).findByText("已过时")).toBeInTheDocument();
    expect(
      within(ovCard).getByTestId("conversation-excerpt"),
    ).toHaveTextContent("v1 original line 2");
    expect(
      within(ovCard).getByTestId("conversation-excerpt"),
    ).not.toHaveTextContent("WRONG SIDE");

    // Files tab must also mark outdated with stored snippet, not remapped as valid.
    fireEvent.click(screen.getByTestId("review-tab-files"));
    const fileThread = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(
        '[data-testid="review-thread"][data-thread-id="th-left-orig"]',
      );
      expect(el).toBeTruthy();
      return el!;
    });
    expect(within(fileThread).getByText("已过时")).toBeInTheDocument();
    expect(
      within(fileThread).getByTestId("thread-outdated-snippet"),
    ).toHaveTextContent("v1 original line 2");
  });

  it("14. Overview does not refetch or flicker oldDocText when review refreshes with new object references", async () => {
    const attachmentText = vi.fn(
      async () => "line 1\nv1 target line\nline 3\n",
    );
    const makeFreshDetail = () =>
      makeDetail({
        id: "rev-no-flicker",
        code: undefined,
        host: undefined,
        round: 3,
        rounds: [
          { n: 1, at: 1000, commits: [] },
          { n: 2, at: 2000, commits: [] },
          { n: 3, at: 3000, commits: [] },
        ],
        threads: [
          makeThread({
            id: "th-ov-doc",
            round: 1,
            anchor: {
              kind: "attachmentLine",
              attachmentId: SHA_DOC_1,
              name: "doc.txt",
              startLine: 2,
              endLine: 2,
            },
            messages: [
              { id: "m-1", author: { kind: "me" }, at: 1000, body: "Check" },
            ],
          }),
        ],
        timeline: [
          { id: "e-1", at: 1000, actor: SAMPLE_AGENT, kind: "created" },
          {
            id: "e-s1",
            at: 1100,
            actor: { kind: "me" },
            kind: "submitted",
            round: 1,
            verdict: "changes",
            count: 1,
            threadIds: ["th-ov-doc"],
          },
        ],
      });
    const makeFreshDeliv = (): DeliverablesResult => ({
      note: "",
      noteAttachments: [],
      checklist: [],
      items: [
        {
          id: SHA_DOC_3,
          sha256: SHA_DOC_3,
          prevId: SHA_DOC_2,
          name: "doc.txt",
          kind: "text",
          mime: "text/plain",
          size: 32,
          status: "modified",
          original: "v2\n",
          modified: "v3\n",
        },
      ],
    });
    const ports = createMockPorts({
      get: vi.fn(async () => makeFreshDetail()),
      deliverables: vi.fn(async () => makeFreshDeliv()),
      attachmentText,
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-no-flicker"
        ports={ports}
        nav={createMockNav()}
        initialTab="overview"
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId("conversation-excerpt")).toHaveTextContent(
        "v1 target line",
      );
    });
    expect(attachmentText).toHaveBeenCalledTimes(1);

    // Emit refresh with brand-new anchor/detail objects -> must NOT refetch attachmentText.
    const getCallsBefore = (ports.get as ReturnType<typeof vi.fn>).mock.calls
      .length;
    act(() => {
      ports.emit();
    });
    await waitFor(() => {
      expect(
        (ports.get as ReturnType<typeof vi.fn>).mock.calls.length,
      ).toBeGreaterThan(getCallsBefore);
    });
    expect(attachmentText).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId("conversation-excerpt")).toHaveTextContent(
      "v1 target line",
    );
  });

  it("15. Adding line comments populates snippet for right side, left side, multi-line range, and document lines", async () => {
    const addThread = vi.fn().mockResolvedValue(undefined);
    const codeOriginal = "orig 1\norig 2\norig 3\norig 4\n";
    const codeModified = "mod 1\nmod 2\nmod 3\nmod 4\n";
    const docText = "doc 1\ndoc 2\ndoc 3\ndoc 4\n";
    const detail = makeDetail({
      id: "rev-snippet",
      round: 1,
      rounds: [{ n: 1, head: "head1", base: "base1", at: 1000, commits: [] }],
      threads: [],
    });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      files: vi.fn().mockResolvedValue({
        ok: true,
        baseCommit: "base1",
        headCommit: "head1",
        files: [
          {
            path: "a.ts",
            status: "modified",
            original: codeOriginal,
            modified: codeModified,
          },
        ],
      }),
      deliverables: vi.fn().mockResolvedValue({
        note: "",
        noteAttachments: [],
        checklist: [],
        items: [
          {
            id: SHA_DOC_1,
            sha256: SHA_DOC_1,
            name: "spec.txt",
            kind: "text",
            mime: "text/plain",
            size: 64,
            status: "added",
            modified: docText,
          },
        ],
      }),
      addThread,
    });

    renderWithI18n(
      <ReviewDetailPage
        id="rev-snippet"
        ports={ports}
        nav={createMockNav()}
        initialTab="files"
      />,
    );

    // 1) Right-side single line on a.ts (line 2)
    fireEvent.click(await screen.findByTestId("mock-diff-add-right-a.ts"));
    let editor = await screen.findByTestId("review-comment-editor");
    fireEvent.change(within(editor).getByRole("textbox"), {
      target: { value: "right note" },
    });
    fireEvent.click(within(editor).getByRole("button", { name: "添加" }));
    await waitFor(() => {
      expect(addThread).toHaveBeenLastCalledWith(
        "rev-snippet",
        expect.objectContaining({
          anchor: { kind: "codeLine", path: "a.ts", startLine: 2, endLine: 2 },
          snippet: "mod 2",
          body: "right note",
        }),
      );
    });

    // 2) Left-side single line on a.ts (line 2)
    fireEvent.click(screen.getByTestId("mock-diff-add-left-a.ts"));
    editor = await screen.findByTestId("review-comment-editor");
    fireEvent.change(within(editor).getByRole("textbox"), {
      target: { value: "left note" },
    });
    fireEvent.click(within(editor).getByRole("button", { name: "添加" }));
    await waitFor(() => {
      expect(addThread).toHaveBeenLastCalledWith(
        "rev-snippet",
        expect.objectContaining({
          anchor: {
            kind: "codeLine",
            path: "a.ts",
            side: "original",
            startLine: 2,
            endLine: 2,
          },
          snippet: "orig 2",
          body: "left note",
        }),
      );
    });

    // 3) Multi-line range on a.ts (lines 2..4)
    fireEvent.click(screen.getByTestId("mock-diff-add-multi-a.ts"));
    editor = await screen.findByTestId("review-comment-editor");
    fireEvent.change(within(editor).getByRole("textbox"), {
      target: { value: "multi note" },
    });
    fireEvent.click(within(editor).getByRole("button", { name: "添加" }));
    await waitFor(() => {
      expect(addThread).toHaveBeenLastCalledWith(
        "rev-snippet",
        expect.objectContaining({
          anchor: { kind: "codeLine", path: "a.ts", startLine: 2, endLine: 4 },
          snippet: "mod 2\nmod 3\nmod 4",
          body: "multi note",
        }),
      );
    });

    // 4) Document line range on spec.txt (lines 2..3)
    fireEvent.click(screen.getByTestId("mock-doc-add-spec.txt"));
    editor = await screen.findByTestId("review-comment-editor");
    fireEvent.change(within(editor).getByRole("textbox"), {
      target: { value: "doc note" },
    });
    fireEvent.click(within(editor).getByRole("button", { name: "添加" }));
    await waitFor(() => {
      expect(addThread).toHaveBeenLastCalledWith(
        "rev-snippet",
        expect.objectContaining({
          anchor: {
            kind: "attachmentLine",
            attachmentId: SHA_DOC_1,
            name: "spec.txt",
            startLine: 2,
            endLine: 3,
          },
          snippet: "doc 2\ndoc 3",
          body: "doc note",
        }),
      );
    });
  });
});
