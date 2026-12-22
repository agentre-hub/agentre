import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import * as React from "react";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ReviewDetailPage } from "../review-detail";
import * as outdatedModule from "../outdated";
import { ReviewFiles } from "../review-files";
import { useThreadUi } from "../thread";
import type { FileAtResult, ReviewFileChange, ReviewThread } from "../types";
import {
  createMockNav,
  createMockPorts,
  makeDetail,
  makeThread,
  renderWithI18n,
} from "../__testing__/test-helpers";

const mockPierreRenderCounts = new Map<string, number>();

// Mock only the heavy lazy pierre renderer in layout/interaction tests so tests run fast and deterministically
// while still exercising React.lazy + Suspense and all ReviewFiles contracts.
vi.mock("../pierre-diff", () => {
  return {
    default: function MockPierreDiff({
      file,
      mode,
      theme,
      items,
      editing,
      readOnly,
      onStartComment,
      renderItem,
      renderEditor,
    }: {
      file: { path: string; original: string; modified: string };
      mode: string;
      theme: string;
      items: {
        key: string;
        anchor: { side?: "original"; startLine: number; endLine: number };
        tone: string;
      }[];
      editing: { side?: "original"; startLine: number; endLine: number } | null;
      readOnly: boolean;
      onStartComment: (a: {
        side?: "original";
        startLine: number;
        endLine: number;
      }) => void;
      renderItem: (key: string) => React.ReactNode;
      renderEditor: () => React.ReactNode;
    }) {
      mockPierreRenderCounts.set(
        file.path,
        (mockPierreRenderCounts.get(file.path) ?? 0) + 1,
      );
      return (
        <div
          data-testid="review-pierre"
          data-path={file.path}
          data-mode={mode}
          data-theme={theme}
          data-readonly={String(readOnly)}
          data-selectable-text="true"
        >
          <pre data-testid="pierre-code">{file.modified || file.original}</pre>
          {!readOnly ? (
            <>
              <button
                type="button"
                data-testid={`mock-add-line-${file.path}`}
                onClick={() => onStartComment({ startLine: 2, endLine: 2 })}
              >
                +
              </button>
              <button
                type="button"
                data-testid={`mock-add-left-${file.path}`}
                onClick={() =>
                  onStartComment({ side: "original", startLine: 2, endLine: 2 })
                }
              >
                +left
              </button>
              <button
                type="button"
                data-testid={`mock-add-range-${file.path}`}
                onClick={() => onStartComment({ startLine: 2, endLine: 4 })}
              >
                +range
              </button>
            </>
          ) : null}
          {items.map((it) => (
            <div
              key={it.key}
              data-testid="mock-annotation"
              data-key={it.key}
              data-side={it.anchor.side ?? "modified"}
              data-tone={it.tone}
              data-line={it.anchor.endLine}
            >
              {renderItem(it.key)}
            </div>
          ))}
          {editing ? (
            <div data-testid="mock-editor-slot" data-line={editing.endLine}>
              {renderEditor()}
            </div>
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

function ReviewFilesHarness(
  props: Omit<React.ComponentProps<typeof ReviewFiles>, "threadUi">,
) {
  const threadUi = useThreadUi();
  return <ReviewFiles {...props} threadUi={threadUi} />;
}

describe("ReviewFiles", () => {
  beforeEach(() => {
    window.localStorage.clear();
    mockPierreRenderCounts.clear();
    setMatchMedia(false);
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("Given stacked files When rendered Then shows sticky headers, status letters, stats, unresolved counts, and viewed collapses & persists per version", async () => {
    const files: ReviewFileChange[] = [
      {
        path: "src/alpha.ts",
        status: "modified",
        original: "a\nb\n",
        modified: "a\nb2\nc\n",
        added: 2,
        deleted: 1,
      },
      {
        path: "src/beta.ts",
        status: "added",
        original: "",
        modified: "export const x = 1;\n",
        added: 1,
        deleted: 0,
      },
    ];
    const detail = makeDetail({
      threads: [
        makeThread({
          id: "t-a",
          path: "src/alpha.ts",
          startLine: 2,
          endLine: 2,
        }),
      ],
    });
    const ports = createMockPorts();

    const { rerender } = renderWithI18n(
      <ReviewFilesHarness
        review={detail}
        range={{ kind: "all" }}
        files={files}
        ports={ports}
      />,
    );

    await screen.findAllByTestId("review-pierre");
    const headers = screen.getAllByTestId("review-file-header");
    expect(headers).toHaveLength(2);
    expect(headers[0].className).toContain("sticky");
    expect(headers[0]).toHaveTextContent("M");
    expect(headers[0]).toHaveTextContent("alpha.ts");
    expect(headers[0]).toHaveTextContent("+2");
    expect(headers[0]).toHaveTextContent("−1");

    // Toggle 已看 on alpha.ts → collapses diff body.
    const alphaSection = screen.getByTestId("review-file-section-src/alpha.ts");
    const viewedCheckbox = within(alphaSection).getByTestId("viewed-toggle");
    fireEvent.click(viewedCheckbox);

    await waitFor(() => {
      expect(
        within(alphaSection).queryByTestId("review-pierre"),
      ).not.toBeInTheDocument();
    });

    // If alpha.ts changes content in a later round, viewed state is dropped and file expands again.
    const updatedFiles: ReviewFileChange[] = [
      { ...files[0], modified: "a\nb3\nc\nd\n", added: 3 },
      files[1],
    ];
    rerender(
      <ReviewFilesHarness
        review={makeDetail({ ...detail, round: 2 })}
        range={{ kind: "all" }}
        files={updatedFiles}
        ports={ports}
      />,
    );

    await waitFor(() => {
      expect(
        within(alphaSection).getByTestId("review-pierre"),
      ).toBeInTheDocument();
    });
  });

  it("Given baseUpdated flag When rendered Then shows 期间基线已更新 banner", async () => {
    const files: ReviewFileChange[] = [
      {
        path: "src/a.ts",
        status: "modified",
        original: "1\n",
        modified: "2\n",
      },
    ];
    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail({ round: 2 })}
        range={{ kind: "incremental" }}
        files={files}
        baseUpdated
        ports={createMockPorts()}
      />,
    );

    expect(screen.getByTestId("review-base-updated")).toHaveTextContent(
      "期间基线已更新",
    );
  });

  it("Given wide screen When switching unified/split and hiding file tree Then remembers choice in localStorage", async () => {
    const files: ReviewFileChange[] = [
      {
        path: "src/a.ts",
        status: "modified",
        original: "1\n",
        modified: "2\n",
      },
    ];
    const ports = createMockPorts();

    const { unmount } = renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail()}
        range={{ kind: "all" }}
        files={files}
        ports={ports}
      />,
    );

    await screen.findByTestId("review-pierre");
    expect(screen.getByTestId("review-files")).toHaveAttribute(
      "data-mode",
      "unified",
    );
    expect(screen.getByTestId("review-tree")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("review-mode-split"));
    expect(screen.getByTestId("review-files")).toHaveAttribute(
      "data-mode",
      "split",
    );

    fireEvent.click(screen.getByTestId("review-tree-toggle"));
    expect(screen.queryByTestId("review-tree")).not.toBeInTheDocument();
    unmount();

    // Remount remembers split mode and hidden tree.
    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail()}
        range={{ kind: "all" }}
        files={files}
        ports={ports}
      />,
    );
    await screen.findByTestId("review-pierre");
    expect(screen.getByTestId("review-files")).toHaveAttribute(
      "data-mode",
      "split",
    );
    expect(screen.queryByTestId("review-tree")).not.toBeInTheDocument();
  });

  it("Given narrow screen (< 640px) When rendered Then forces unified mode and opens file tree as a drawer", async () => {
    window.localStorage.setItem("agentre.review.diffMode", "split");
    setMatchMedia(true);

    const files: ReviewFileChange[] = [
      {
        path: "src/a.ts",
        status: "modified",
        original: "1\n",
        modified: "2\n",
      },
    ];

    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail()}
        range={{ kind: "all" }}
        files={files}
        ports={createMockPorts()}
      />,
    );

    await screen.findByTestId("review-pierre");
    expect(screen.getByTestId("review-files")).toHaveAttribute(
      "data-mode",
      "unified",
    );
    expect(screen.queryByTestId("review-mode-split")).not.toBeInTheDocument();
    expect(screen.queryByTestId("review-tree-drawer")).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId("review-tree-toggle"));
    expect(screen.getByTestId("review-tree-drawer")).toBeInTheDocument();
  });

  it("Given lazy fileAt port When loading multiple files Then limits concurrency, drops stale responses on range switch, and supports per-file retry", async () => {
    let active = 0;
    let peak = 0;
    const resolvers: Record<string, (v: FileAtResult) => void> = {};
    let failOnce = true;

    const fileAt = vi.fn((_id: string, commit: string, path: string) => {
      if (path === "src/f0.ts" && commit === "head-1" && failOnce) {
        failOnce = false;
        return Promise.reject(new Error("read timeout"));
      }
      active++;
      peak = Math.max(peak, active);
      return new Promise<FileAtResult>((resolve) => {
        resolvers[`${commit}:${path}`] = (v) => {
          active--;
          resolve(v);
        };
      });
    });

    const files: ReviewFileChange[] = Array.from({ length: 6 }, (_, i) => ({
      path: `src/f${i}.ts`,
      status: "added",
      added: 5,
      deleted: 0,
    }));

    const ports = createMockPorts({ fileAt });

    const { rerender } = renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail({ round: 2 })}
        range={{ kind: "all" }}
        files={files}
        baseCommit="base-1"
        headCommit="head-1"
        ports={ports}
      />,
    );

    // f0 fails with error and shows per-file retry button.
    const errBox = await screen.findByTestId("review-file-error-src/f0.ts");
    expect(errBox).toHaveTextContent("read timeout");

    // Concurrency should never exceed 4 (maxConcurrency default).
    expect(peak).toBeLessThanOrEqual(4);

    // Retry f0 → queues behind the 4 in-flight requests, then starts once a slot frees.
    fireEvent.click(within(errBox).getByTestId("review-file-retry"));
    await act(async () => {
      resolvers["head-1:src/f1.ts"]?.({ content: "f1\n", exists: true });
    });
    await waitFor(() => {
      expect(resolvers["head-1:src/f0.ts"]).toBeDefined();
    });

    // Switch range before stale response settles.
    rerender(
      <ReviewFilesHarness
        review={makeDetail({ round: 2 })}
        range={{ kind: "incremental" }}
        files={[{ path: "src/f0.ts", status: "added", added: 2, deleted: 0 }]}
        baseCommit="head-prev"
        headCommit="head-2"
        ports={ports}
      />,
    );

    // Resolve stale head-1 response after switch → must be ignored!
    await act(async () => {
      resolvers["head-1:src/f0.ts"]?.({
        content: "STALE_CONTENT\n",
        exists: true,
      });
    });

    await waitFor(() => {
      expect(resolvers["head-2:src/f0.ts"]).toBeDefined();
    });
    await act(async () => {
      resolvers["head-2:src/f0.ts"]?.({
        content: "FRESH_CONTENT\n",
        exists: true,
      });
    });

    await waitFor(() => {
      expect(screen.getByTestId("pierre-code")).toHaveTextContent(
        "FRESH_CONTENT",
      );
    });
    expect(screen.queryByText("STALE_CONTENT")).not.toBeInTheDocument();
  });

  it("Given binary, >3000-line, and tooLarge files When rendered Then shows binary size change, collapses large file until opened, and shows tooLarge notice", async () => {
    const files: ReviewFileChange[] = [
      {
        path: "assets/logo.png",
        status: "modified",
        binary: true,
        oldSize: 1024,
        newSize: 2048,
      },
      {
        path: "src/huge.ts",
        status: "modified",
        added: 2500,
        deleted: 600,
        original: "a\n",
        modified: "b\n",
      },
      {
        path: "src/giant.json",
        status: "modified",
        tooLarge: true,
      },
    ];

    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail()}
        range={{ kind: "all" }}
        files={files}
        ports={createMockPorts()}
      />,
    );

    const bin = screen.getByTestId("review-file-binary-assets/logo.png");
    expect(bin).toHaveTextContent("二进制文件已变更");
    expect(bin).toHaveTextContent("1.0 KB");
    expect(bin).toHaveTextContent("2.0 KB");

    const hugeSection = screen.getByTestId("review-file-section-src/huge.ts");
    expect(
      within(hugeSection).getByTestId("review-large-file-notice"),
    ).toBeInTheDocument();
    expect(
      within(hugeSection).queryByTestId("review-pierre"),
    ).not.toBeInTheDocument();

    fireEvent.click(
      within(hugeSection).getByTestId("review-large-file-expand"),
    );
    await waitFor(() => {
      expect(
        within(hugeSection).getByTestId("review-pierre"),
      ).toBeInTheDocument();
    });

    expect(
      screen.getByTestId("review-file-toolarge-src/giant.json"),
    ).toHaveTextContent("文件过大");
  });

  it("Given writable vs read-only review When adding comment Then opens editor and calls ports.addThread; read-only hides +", async () => {
    const files: ReviewFileChange[] = [
      {
        path: "src/a.ts",
        status: "modified",
        original: "1\n2\n3\n4\n",
        modified: "1\n2b\n3\n4\n",
      },
    ];
    const ports = createMockPorts();

    const { rerender } = renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail({ status: "pending" })}
        range={{ kind: "all" }}
        files={files}
        ports={ports}
      />,
    );

    const addRangeBtn = await screen.findByTestId("mock-add-range-src/a.ts");
    fireEvent.click(addRangeBtn);

    const editor = await screen.findByTestId("review-comment-editor");
    fireEvent.change(within(editor).getByRole("textbox"), {
      target: { value: "Please extract helper" },
    });
    fireEvent.click(within(editor).getByRole("button", { name: "添加" }));

    await waitFor(() => {
      expect(ports.addThread).toHaveBeenCalledWith(
        "rev-sync-1",
        expect.objectContaining({
          anchor: {
            kind: "codeLine",
            path: "src/a.ts",
            side: undefined,
            startLine: 2,
            endLine: 4,
          },
          body: "Please extract helper",
        }),
      );
    });

    // Keyboard comment button in file header also opens editor.
    fireEvent.click(screen.getByTestId("review-file-comment-src/a.ts"));
    expect(
      await screen.findByTestId("review-comment-editor"),
    ).toBeInTheDocument();

    // Read-only (merged) hides + and keyboard comment button.
    rerender(
      <ReviewFilesHarness
        review={makeDetail({ status: "merged" })}
        range={{ kind: "all" }}
        files={files}
        ports={ports}
      />,
    );
    expect(
      screen.queryByTestId("mock-add-line-src/a.ts"),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId("review-file-comment-src/a.ts"),
    ).not.toBeInTheDocument();
    expect(screen.getByTestId("review-pierre")).toHaveAttribute(
      "data-readonly",
      "true",
    );
  });

  it("Given outdated unresolvable thread on deleted file When rendered Then shows thread with stored snippet under file header", async () => {
    const th = makeThread({
      id: "th-deleted",
      round: 1,
      path: "src/removed.ts",
      startLine: 2,
      endLine: 2,
      outdated: { startLine: 2, lines: ["const oldVal = 1;"] },
    });
    const files: ReviewFileChange[] = [
      {
        path: "src/removed.ts",
        status: "deleted",
        original: "line1\nconst oldVal = 1;\n",
        modified: "",
      },
    ];

    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail({ round: 2, threads: [th] })}
        range={{ kind: "all" }}
        files={files}
        ports={createMockPorts()}
      />,
    );

    const headerThreads = await screen.findByTestId(
      "review-header-threads-src/removed.ts",
    );
    expect(
      within(headerThreads).getByTestId("thread-outdated-snippet"),
    ).toHaveTextContent("const oldVal = 1;");
  });

  it("Given file tree with keyboard navigation When pressing ArrowDown Then moves focus between tree buttons", async () => {
    const files: ReviewFileChange[] = [
      { path: "a.ts", status: "modified", original: "1\n", modified: "2\n" },
      { path: "b.ts", status: "added", original: "", modified: "2\n" },
    ];

    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail()}
        range={{ kind: "all" }}
        files={files}
        ports={createMockPorts()}
      />,
    );

    const tree = screen.getByRole("tree");
    const buttons = within(tree).getAllByRole("button");
    buttons[0].focus();
    fireEvent.keyDown(tree, { key: "ArrowDown" });
    expect(document.activeElement).toBe(buttons[1]);
  });

  it("Given many files When rendered Then renders near files and keeps far files as stable-height placeholders", async () => {
    const files: ReviewFileChange[] = Array.from({ length: 15 }, (_, i) => ({
      path: `src/file-${String(i).padStart(2, "0")}.ts`,
      status: "modified",
      original: "a\nb\n",
      modified: "a\nc\n",
      added: 10,
      deleted: 5,
    }));

    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail()}
        range={{ kind: "all" }}
        files={files}
        ports={createMockPorts()}
      />,
    );

    await screen.findAllByTestId("review-pierre");
    // Far files beyond initial window should be placeholders with explicit pixel height.
    const placeholders = screen.getAllByTestId("review-file-placeholder");
    expect(placeholders.length).toBeGreaterThan(0);
    expect(
      Number.parseInt(placeholders[0].style.height, 10),
    ).toBeGreaterThanOrEqual(120);
  });

  it("Given ReviewDetailPage without custom renderFiles When jumping from submit panel draft list Then switches to files tab, uncollapses target file, and renders thread", async () => {
    const draftThread = makeThread({
      id: "th-draft-jump",
      path: "src/target.ts",
      startLine: 2,
      endLine: 2,
      draft: true,
      messages: [
        {
          id: "m-d",
          author: { kind: "me" },
          at: Date.now(),
          body: "Jump target draft",
        },
      ],
    });
    const detail = makeDetail({ threads: [draftThread] });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      files: vi.fn().mockResolvedValue({
        ok: true,
        files: [
          {
            path: "src/target.ts",
            status: "modified",
            added: 3500,
            deleted: 10,
            original: "a\nb\n",
            modified: "a\nc\n",
          },
        ],
      }),
    });

    renderWithI18n(
      <ReviewDetailPage
        id={detail.id}
        ports={ports}
        nav={createMockNav()}
        initialTab="overview"
      />,
    );

    await screen.findByTestId("review-overview");
    // Expand the collapsed draft summary in the inline composer and click the draft item.
    fireEvent.click(screen.getByTestId("submit-summary-toggle"));
    const draftBtn = await screen.findByTestId("submit-draft");
    fireEvent.click(draftBtn);

    // Should switch to files tab, auto-expand the >3000-line file, and render the thread.
    const threadEl = await screen.findByTestId("review-thread");
    expect(threadEl).toHaveAttribute("data-thread-id", "th-draft-jump");
  });

  // 规格「未提交评论清单（…点击滚到那一行，表单不关闭）」：宿主不可用时对话串列在原因下方，点草稿也要滚到它
  it("Given host unavailable When jumping from the draft list Then scrolls to the thread listed under the notice", async () => {
    const draftThread = makeThread({
      id: "th-draft-offline",
      path: "src/target.ts",
      startLine: 2,
      endLine: 2,
      draft: true,
      messages: [
        {
          id: "m-o",
          author: { kind: "me" },
          at: Date.now(),
          body: "Offline draft",
        },
      ],
    });
    const detail = makeDetail({ threads: [draftThread] });
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(detail),
      files: vi.fn().mockResolvedValue({
        ok: false,
        reason: "offline",
        host: { kind: "agentred", deviceName: "dev-box", online: false },
      }),
    });
    const scrolled = vi.fn();
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (this: Element) {
      scrolled(this.getAttribute("data-thread-id"));
    };
    try {
      renderWithI18n(
        <ReviewDetailPage
          id={detail.id}
          ports={ports}
          nav={createMockNav()}
          initialTab="overview"
        />,
      );

      await screen.findByTestId("review-overview");
      fireEvent.click(screen.getByTestId("submit-summary-toggle"));
      fireEvent.click(await screen.findByTestId("submit-draft"));

      await screen.findByTestId("review-host-unavailable");
      await waitFor(() => {
        expect(scrolled).toHaveBeenCalledWith("th-draft-offline");
      });
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  });

  it("Given lazily loaded file marked viewed When remounted unloaded with same commits Then stays viewed & collapsed with no fetch; When new round keeps content Then viewed again once loaded; When changed Then not viewed", async () => {
    const fileAt = vi.fn(
      (_id: string, commit: string, _path: string): Promise<FileAtResult> => {
        if (commit === "head-3") {
          return Promise.resolve({ content: "changed\n", exists: true });
        }
        if (commit === "base-1") {
          return Promise.resolve({ content: "orig\n", exists: true });
        }
        return Promise.resolve({ content: "same\n", exists: true });
      },
    );
    const ports = createMockPorts({ fileAt });
    const lazyFile: ReviewFileChange = {
      path: "src/lazy.ts",
      status: "modified",
      added: 1,
      deleted: 1,
    };

    const { unmount } = renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail({ round: 1, threads: [] })}
        range={{ kind: "all" }}
        files={[lazyFile]}
        baseCommit="base-1"
        headCommit="head-1"
        ports={ports}
      />,
    );

    await screen.findByTestId("review-pierre");
    expect(fileAt).toHaveBeenCalled();

    // Mark viewed after content loaded.
    fireEvent.click(screen.getByTestId("viewed-toggle"));
    await waitFor(() => {
      expect(screen.queryByTestId("review-pierre")).not.toBeInTheDocument();
    });

    // Unmount and remount with unloaded content and same commits: must stay viewed & collapsed, NO fetch!
    unmount();
    fileAt.mockClear();

    const { rerender } = renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail({ round: 1, threads: [] })}
        range={{ kind: "all" }}
        files={[lazyFile]}
        baseCommit="base-1"
        headCommit="head-1"
        ports={ports}
      />,
    );

    expect(screen.queryByTestId("review-pierre")).not.toBeInTheDocument();
    expect(fileAt).not.toHaveBeenCalled();

    // Round 2 with new headCommit but identical file content: loads content, then re-marks viewed & collapses!
    rerender(
      <ReviewFilesHarness
        review={makeDetail({ round: 2, threads: [] })}
        range={{ kind: "all" }}
        files={[lazyFile]}
        baseCommit="base-1"
        headCommit="head-2"
        ports={ports}
      />,
    );

    await waitFor(() => {
      expect(fileAt).toHaveBeenCalledWith(
        "rev-sync-1",
        "head-2",
        "src/lazy.ts",
      );
    });
    await waitFor(() => {
      expect(screen.queryByTestId("review-pierre")).not.toBeInTheDocument();
    });

    // Round 3 where file content actually changed: not viewed and stays expanded!
    rerender(
      <ReviewFilesHarness
        review={makeDetail({ round: 3, threads: [] })}
        range={{ kind: "all" }}
        files={[lazyFile]}
        baseCommit="base-1"
        headCommit="head-3"
        ports={ports}
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId("pierre-code")).toHaveTextContent("changed");
    });
  });

  it("Given threads on files absent from shown list When in all view Then shows grouped outdated block with snippet, reply, resolve and jump; When incremental or round view Then hides it", async () => {
    const orphan = makeThread({
      id: "th-orphan",
      round: 1,
      path: "src/reverted.ts",
      startLine: 4,
      endLine: 4,
      snippet: "export const gone = true;\n",
    } as Partial<ReviewThread>);
    const files: ReviewFileChange[] = [
      {
        path: "src/kept.ts",
        status: "modified",
        original: "a\n",
        modified: "b\n",
      },
    ];
    const ports = createMockPorts();
    const scrollSpy = vi.fn();
    Element.prototype.scrollIntoView = scrollSpy;

    const { rerender } = renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail({ round: 2, threads: [orphan] })}
        range={{ kind: "all" }}
        files={files}
        ports={ports}
        focusThread={{ id: "th-orphan", seq: 1 }}
      />,
    );

    const orphanBlock = await screen.findByTestId("review-orphan-threads");
    expect(orphanBlock).toHaveTextContent("src/reverted.ts");
    const orphanThreadEl = within(orphanBlock).getByTestId("review-thread");
    expect(orphanThreadEl).toHaveAttribute("data-thread-id", "th-orphan");
    expect(orphanThreadEl).toHaveAttribute("data-outdated", "true");
    expect(
      within(orphanThreadEl).getByTestId("thread-outdated-snippet"),
    ).toHaveTextContent("export const gone = true;");

    // Jumping to orphan thread scrolls there.
    await waitFor(() => {
      expect(scrollSpy).toHaveBeenCalled();
    });

    // Reply and resolve work as usual on orphan thread.
    fireEvent.click(within(orphanThreadEl).getByTestId("thread-reply-open"));
    fireEvent.change(within(orphanThreadEl).getByTestId("thread-reply-input"), {
      target: { value: "Noted" },
    });
    fireEvent.click(
      within(orphanThreadEl).getByRole("button", { name: "回复" }),
    );
    await waitFor(() => {
      expect(ports.reply).toHaveBeenCalledWith("rev-sync-1", "th-orphan", {
        body: "Noted",
      });
    });
    fireEvent.click(
      within(orphanThreadEl).getByRole("button", { name: "标记已解决" }),
    );
    await waitFor(() => {
      expect(ports.resolveThread).toHaveBeenCalledWith(
        "rev-sync-1",
        "th-orphan",
        true,
      );
    });

    // Incremental view must NOT show orphan threads block.
    rerender(
      <ReviewFilesHarness
        review={makeDetail({ round: 2, threads: [orphan] })}
        range={{ kind: "incremental" }}
        files={files}
        ports={ports}
      />,
    );
    expect(
      screen.queryByTestId("review-orphan-threads"),
    ).not.toBeInTheDocument();

    // Single-round view must NOT show orphan threads block.
    rerender(
      <ReviewFilesHarness
        review={makeDetail({ round: 2, threads: [orphan] })}
        range={{ kind: "round", n: 1 }}
        files={files}
        ports={ports}
      />,
    );
    expect(
      screen.queryByTestId("review-orphan-threads"),
    ).not.toBeInTheDocument();
  });

  it("Given incremental view When rendering base-side threads and commenting on left column Then places base threads in header without outdated and stores left comments as previous-round source threads", async () => {
    const baseThread = makeThread({
      id: "th-base",
      round: 1,
      path: "src/a.ts",
      side: "original",
      startLine: 2,
      endLine: 2,
    });
    const prevRoundSourceThread = makeThread({
      id: "th-prev-source",
      round: 1,
      path: "src/a.ts",
      startLine: 2,
      endLine: 2,
    });
    const files: ReviewFileChange[] = [
      {
        path: "src/a.ts",
        status: "modified",
        // Left column in incremental view is round 1 head; right column is round 2 head.
        original: "l1\nkeep\nl3\n",
        modified: "added\nl1\nkeep\nl3\n",
      },
    ];
    const ports = createMockPorts();

    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail({
          round: 2,
          threads: [baseThread, prevRoundSourceThread],
        })}
        range={{ kind: "incremental" }}
        files={files}
        ports={ports}
      />,
    );

    await screen.findByTestId("review-pierre");

    // Base-side thread is in header area and NOT marked outdated.
    const headerThreads = screen.getByTestId("review-header-threads-src/a.ts");
    const baseThreadEl = within(headerThreads).getByTestId("review-thread");
    expect(baseThreadEl).toHaveAttribute("data-thread-id", "th-base");
    expect(baseThreadEl).not.toHaveAttribute("data-outdated", "true");

    // Previous-round source thread is mapped normally to shifted right line 3, not outdated.
    const annotations = screen.getAllByTestId("mock-annotation");
    expect(annotations).toHaveLength(1);
    expect(annotations[0]).toHaveAttribute("data-key", "th-prev-source");
    expect(annotations[0]).toHaveAttribute("data-side", "modified");
    expect(annotations[0]).toHaveAttribute("data-line", "3");
    expect(annotations[0]).toHaveAttribute("data-tone", "open");

    // Commenting on a left line stores it as a source-side thread of previous round (round: 1, no side: "original").
    fireEvent.click(screen.getByTestId("mock-add-left-src/a.ts"));
    const editor = await screen.findByTestId("review-comment-editor");
    fireEvent.change(within(editor).getByRole("textbox"), {
      target: { value: "Comment on prev round" },
    });
    fireEvent.click(within(editor).getByRole("button", { name: "添加" }));

    await waitFor(() => {
      expect(ports.addThread).toHaveBeenCalledWith(
        "rev-sync-1",
        expect.objectContaining({
          anchor: {
            kind: "codeLine",
            path: "src/a.ts",
            startLine: 2,
            endLine: 2,
          },
          body: "Comment on prev round",
          round: 1,
        }),
      );
    });
  });

  it("Given multiple files with threads When typing 5 characters in one editor and scrolling active file Then re-renders no other file section and computes no new line mapping", async () => {
    const fileAt = vi.fn(
      (_id: string, commit: string, path: string): Promise<FileAtResult> => {
        if (commit === "r1-head" && path === "src/b.ts") {
          return Promise.resolve({
            content: "a\nb\nc\n",
            exists: true,
          });
        }
        return Promise.resolve({ content: "", exists: false });
      },
    );
    const files: ReviewFileChange[] = [
      {
        path: "src/a.ts",
        status: "modified",
        original: "1\n2\n",
        modified: "1\n2b\n",
      },
      {
        path: "src/b.ts",
        status: "modified",
        original: "a\nb\nc\n",
        modified: "header\na\nb\nc\n",
      },
    ];
    const detail = makeDetail({
      round: 2,
      rounds: [
        { n: 1, head: "r1-head", base: "r1-base", at: 1_000, commits: [] },
        { n: 2, head: "r2-head", base: "r1-base", at: 2_000, commits: [] },
      ],
      threads: [
        makeThread({
          id: "th-b-r1",
          round: 1,
          path: "src/b.ts",
          startLine: 2,
          endLine: 2,
        }),
      ],
    });
    const mappingSpy = vi.spyOn(outdatedModule, "computeLineMapping");

    renderWithI18n(
      <ReviewFilesHarness
        review={detail}
        range={{ kind: "all" }}
        files={files}
        ports={createMockPorts({ fileAt })}
      />,
    );

    // Wait for both files and historical mapping to settle.
    await waitFor(() => {
      const ann = screen.getByTestId("mock-annotation");
      expect(ann).toHaveAttribute("data-line", "3");
    });

    // Open comment editor on src/a.ts.
    fireEvent.click(screen.getByTestId("mock-add-line-src/a.ts"));
    const editor = await screen.findByTestId("review-comment-editor");
    const box = within(editor).getByRole("textbox");

    // Reset counters AFTER editor is open.
    mockPierreRenderCounts.clear();
    mappingSpy.mockClear();

    // Type 5 characters in src/a.ts editor.
    for (const val of ["h", "he", "hel", "hell", "hello"]) {
      fireEvent.change(box, { target: { value: val } });
    }

    expect(mockPierreRenderCounts.get("src/b.ts") ?? 0).toBe(0);
    expect(mappingSpy).toHaveBeenCalledTimes(0);

    // Simulate scrolling so active file changes from src/a.ts to src/b.ts.
    const stack = screen.getByTestId("review-stack");
    const secA = screen.getByTestId("review-file-section-src/a.ts");
    const secB = screen.getByTestId("review-file-section-src/b.ts");
    vi.spyOn(stack, "getBoundingClientRect").mockReturnValue({
      top: 0,
      bottom: 600,
      left: 0,
      right: 800,
      width: 800,
      height: 600,
      x: 0,
      y: 0,
      toJSON: () => {},
    });
    vi.spyOn(secA, "getBoundingClientRect").mockReturnValue({
      top: -300,
      bottom: -10,
      left: 0,
      right: 800,
      width: 800,
      height: 290,
      x: 0,
      y: -300,
      toJSON: () => {},
    });
    vi.spyOn(secB, "getBoundingClientRect").mockReturnValue({
      top: 0,
      bottom: 300,
      left: 0,
      right: 800,
      width: 800,
      height: 300,
      x: 0,
      y: 0,
      toJSON: () => {},
    });
    fireEvent.scroll(stack);

    // Active file changed in tree, but neither file section re-rendered and no new mapping was computed.
    const rowB = screen
      .getAllByTestId("review-file-row")
      .find((el) => el.dataset.path === "src/b.ts");
    expect(rowB).toHaveAttribute("aria-selected", "true");
    expect(mockPierreRenderCounts.get("src/a.ts") ?? 0).toBe(0);
    expect(mockPierreRenderCounts.get("src/b.ts") ?? 0).toBe(0);
    expect(mappingSpy).toHaveBeenCalledTimes(0);
  });

  it("Given earlier-round thread with snippet string and no historical fileAt When rendered Then displays snippet instead of empty block", async () => {
    const th = makeThread({
      id: "th-snippet",
      round: 1,
      path: "src/a.ts",
      startLine: 5,
      endLine: 5,
      snippet: "const legacy = 1;\n",
    } as Partial<ReviewThread>);
    const files: ReviewFileChange[] = [
      {
        path: "src/a.ts",
        status: "modified",
        original: "a\n",
        modified: "b\n",
      },
    ];

    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail({ round: 2, threads: [th] })}
        range={{ kind: "all" }}
        files={files}
        ports={createMockPorts()}
      />,
    );

    const headerThreads = await screen.findByTestId(
      "review-header-threads-src/a.ts",
    );
    expect(
      within(headerThreads).getByTestId("thread-outdated-snippet"),
    ).toHaveTextContent("const legacy = 1;");
  });

  it("Given a draft thread anchored on the old path of a renamed file When user edits the draft Then opens editor on the renamed file and updates draft", async () => {
    const updateDraft = vi.fn().mockResolvedValue(undefined);
    const files: ReviewFileChange[] = [
      {
        path: "src/new-name.ts",
        oldPath: "src/old-name.ts",
        status: "renamed",
        original: "line1\nline2\nline3\n",
        modified: "line1\nline2\nline3\n",
      },
    ];
    const draft = makeThread({
      id: "th-rename-draft",
      round: 1,
      path: "src/old-name.ts",
      startLine: 2,
      endLine: 2,
      draft: true,
      messages: [
        { id: "m-1", author: { kind: "me" }, at: 1000, body: "Initial draft" },
      ],
    });

    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail({ round: 1, threads: [draft] })}
        range={{ kind: "all" }}
        files={files}
        ports={createMockPorts({ updateDraft })}
      />,
    );

    const editBtn = await screen.findByRole("button", { name: "编辑" });
    fireEvent.click(editBtn);

    const editor = await screen.findByTestId("review-comment-editor");
    const box = within(editor).getByRole("textbox");
    expect(box).toHaveValue("Initial draft");
    fireEvent.change(box, { target: { value: "Updated draft text" } });
    fireEvent.click(within(editor).getByRole("button", { name: "保存" }));

    await waitFor(() => {
      expect(updateDraft).toHaveBeenCalledWith(
        "rev-sync-1",
        "th-rename-draft",
        "Updated draft text",
      );
    });
  });

  it("Given incremental range with a renamed file When commenting on the left side Then sends oldPath in anchor with previous round", async () => {
    const addThread = vi.fn().mockResolvedValue(undefined);
    const files: ReviewFileChange[] = [
      {
        path: "src/new-name.ts",
        oldPath: "src/old-name.ts",
        status: "renamed",
        original: "a\nb\nc\n",
        modified: "a\nb-edited\nc\n",
      },
    ];

    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail({ round: 2 })}
        range={{ kind: "incremental" }}
        files={files}
        ports={createMockPorts({ addThread })}
      />,
    );

    fireEvent.click(await screen.findByTestId("mock-add-left-src/new-name.ts"));
    const editor = await screen.findByTestId("review-comment-editor");
    fireEvent.change(within(editor).getByRole("textbox"), {
      target: { value: "Left side comment on renamed file" },
    });
    fireEvent.click(within(editor).getByRole("button", { name: "添加" }));

    await waitFor(() => {
      expect(addThread).toHaveBeenCalledWith(
        "rev-sync-1",
        expect.objectContaining({
          anchor: {
            kind: "codeLine",
            path: "src/old-name.ts",
            startLine: 2,
            endLine: 2,
          },
          body: "Left side comment on renamed file",
          round: 1,
        }),
      );
    });
  });

  it("Given an earlier-round draft whose lines shifted in the current round When editing Then inline editor uses the mapped line numbers", async () => {
    const fileAt = vi.fn(
      (_id: string, commit: string, path: string): Promise<FileAtResult> => {
        if (commit === "r1-head" && path === "src/shift.ts") {
          return Promise.resolve({
            content: "alpha\nbeta\ngamma\n",
            exists: true,
          });
        }
        return Promise.resolve({ content: "", exists: false });
      },
    );
    const files: ReviewFileChange[] = [
      {
        path: "src/shift.ts",
        status: "modified",
        original: "alpha\nbeta\ngamma\n",
        modified: "inserted1\ninserted2\nalpha\nbeta\ngamma\n",
      },
    ];
    const draft = makeThread({
      id: "th-shift-draft",
      round: 1,
      path: "src/shift.ts",
      startLine: 2,
      endLine: 2,
      draft: true,
      messages: [
        { id: "m-1", author: { kind: "me" }, at: 1000, body: "Draft on beta" },
      ],
    });
    const detail = makeDetail({
      round: 2,
      rounds: [
        { n: 1, head: "r1-head", base: "r1-base", at: 1000, commits: [] },
        { n: 2, head: "r2-head", base: "r1-base", at: 2000, commits: [] },
      ],
      threads: [draft],
    });

    renderWithI18n(
      <ReviewFilesHarness
        review={detail}
        range={{ kind: "all" }}
        files={files}
        ports={createMockPorts({ fileAt })}
      />,
    );

    // Wait for round-1 line 2 ("beta") to map to round-2 line 4.
    await waitFor(() => {
      const ann = screen.getByTestId("mock-annotation");
      expect(ann).toHaveAttribute("data-line", "4");
    });

    fireEvent.click(screen.getByRole("button", { name: "编辑" }));
    const editorWrap = await screen.findByTestId("mock-editor-slot");
    expect(editorWrap).toHaveAttribute("data-line", "4");
    expect(within(editorWrap).getByText("第 4 行")).toBeInTheDocument();
  });

  it("Given code comment add/update fails When submitted Then keeps editor open with text and attachments, disables submit while pending, shows error inside editor, and toasts deleteDraft errors", async () => {
    const toastErrSpy = vi.spyOn(toast, "error").mockImplementation(() => "");
    let rejectAdd!: (e: Error) => void;
    const addThread = vi.fn(
      () =>
        new Promise<void>((_res, rej) => {
          rejectAdd = rej;
        }),
    );
    const deleteDraft = vi
      .fn()
      .mockRejectedValue(new Error("delete draft failed"));
    const uploadAttachment = vi.fn().mockResolvedValue({
      id: "att-code-1",
      name: "trace.png",
      size: 128,
      mime: "image/png",
      url: "https://example.com/trace.png",
    });

    const files: ReviewFileChange[] = [
      {
        path: "src/code.ts",
        status: "modified",
        original: "a\nb\n",
        modified: "a\nb2\n",
      },
    ];
    const draft = makeThread({
      id: "th-code-del",
      round: 1,
      path: "src/code.ts",
      startLine: 1,
      endLine: 1,
      draft: true,
      messages: [
        {
          id: "m-1",
          author: { kind: "me" },
          at: 1000,
          body: "Draft to delete",
        },
      ],
    });

    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail({ round: 1, threads: [draft] })}
        range={{ kind: "all" }}
        files={files}
        ports={createMockPorts({ addThread, deleteDraft, uploadAttachment })}
      />,
    );

    // 1. deleteDraft failure shows toast (no unhandled rejection)
    fireEvent.click(await screen.findByRole("button", { name: "删除" }));
    await waitFor(() => {
      expect(toastErrSpy).toHaveBeenCalledWith("评论没删掉", {
        description: expect.objectContaining({
          props: { detail: "delete draft failed" },
        }),
      });
    });

    // 2. Add code comment with attachment -> pending disables submit -> failure keeps text & attachment and shows error
    fireEvent.click(screen.getByTestId("mock-add-line-src/code.ts"));
    const editor = await screen.findByTestId("review-comment-editor");
    fireEvent.change(within(editor).getByRole("textbox"), {
      target: { value: "Keep this code comment" },
    });
    const fileInput = within(editor).getByTestId("attachment-file-input");
    const pngFile = new File(["img"], "trace.png", { type: "image/png" });
    fireEvent.change(fileInput, { target: { files: [pngFile] } });
    await within(editor).findByTestId("attachment-thumb");

    const submitBtn = within(editor).getByRole("button", { name: "添加" });
    fireEvent.click(submitBtn);
    expect(submitBtn).toBeDisabled();

    rejectAdd(new Error("save failed"));
    expect(await within(editor).findByRole("alert")).toHaveTextContent(
      "save failed",
    );
    expect(within(editor).getByRole("textbox")).toHaveValue(
      "Keep this code comment",
    );
    expect(within(editor).getByTestId("attachment-thumb")).toBeInTheDocument();

    // Retry succeeds and sends attachments on addThread
    addThread.mockResolvedValueOnce(undefined);
    fireEvent.click(within(editor).getByRole("button", { name: "添加" }));
    await waitFor(() => {
      expect(addThread).toHaveBeenLastCalledWith(
        "rev-sync-1",
        expect.objectContaining({
          anchor: {
            kind: "codeLine",
            path: "src/code.ts",
            startLine: 2,
            endLine: 2,
          },
          body: "Keep this code comment",
          attachments: [
            expect.objectContaining({ name: "trace.png", mime: "image/png" }),
          ],
        }),
      );
    });
    await waitFor(() => {
      expect(
        screen.queryByTestId("review-comment-editor"),
      ).not.toBeInTheDocument();
    });
  });

  it("Given editing a code-line draft with attachments When saved Then passes attachments to updateDraft", async () => {
    const updateDraft = vi.fn().mockResolvedValue(undefined);
    const att = {
      id: "att-existing",
      name: "log.txt",
      size: 64,
      mime: "text/plain",
    };
    const draft = makeThread({
      id: "th-att-draft",
      round: 1,
      path: "src/code.ts",
      startLine: 1,
      endLine: 1,
      draft: true,
      messages: [
        {
          id: "m-1",
          author: { kind: "me" },
          at: 1000,
          body: "Old body",
          attachments: [att],
        },
      ],
    });
    const files: ReviewFileChange[] = [
      {
        path: "src/code.ts",
        status: "modified",
        original: "a\n",
        modified: "b\n",
      },
    ];

    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail({ round: 1, threads: [draft] })}
        range={{ kind: "all" }}
        files={files}
        ports={createMockPorts({ updateDraft })}
      />,
    );

    fireEvent.click(await screen.findByRole("button", { name: "编辑" }));
    const editor = await screen.findByTestId("review-comment-editor");
    expect(within(editor).getByTestId("attachment-chip")).toHaveTextContent(
      "log.txt",
    );
    fireEvent.change(within(editor).getByRole("textbox"), {
      target: { value: "New body" },
    });
    fireEvent.click(within(editor).getByRole("button", { name: "保存" }));

    await waitFor(() => {
      expect(updateDraft).toHaveBeenCalledWith(
        "rev-sync-1",
        "th-att-draft",
        "New body",
        [att],
      );
    });
  });

  it("Given user clicks last tree row that cannot scroll to top When programmatic scroll fires Then keeps clicked row selected until manual scroll", async () => {
    const files: ReviewFileChange[] = [
      {
        path: "src/first.ts",
        status: "modified",
        original: "a\n",
        modified: "b\n",
      },
      {
        path: "src/last.ts",
        status: "modified",
        original: "c\n",
        modified: "d\n",
      },
    ];
    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail()}
        range={{ kind: "all" }}
        files={files}
        ports={createMockPorts()}
      />,
    );

    const stack = await screen.findByTestId("review-stack");
    const secFirst = document.querySelector<HTMLElement>(
      '[data-review-file="src/first.ts"]',
    )!;
    const secLast = document.querySelector<HTMLElement>(
      '[data-review-file="src/last.ts"]',
    )!;
    vi.spyOn(stack, "getBoundingClientRect").mockReturnValue({
      top: 0,
      bottom: 800,
      left: 0,
      right: 800,
      width: 800,
      height: 800,
      x: 0,
      y: 0,
      toJSON: () => {},
    });
    vi.spyOn(secFirst, "getBoundingClientRect").mockReturnValue({
      top: 0,
      bottom: 200,
      left: 0,
      right: 800,
      width: 800,
      height: 200,
      x: 0,
      y: 0,
      toJSON: () => {},
    });
    vi.spyOn(secLast, "getBoundingClientRect").mockReturnValue({
      top: 220,
      bottom: 400,
      left: 0,
      right: 800,
      width: 800,
      height: 180,
      x: 0,
      y: 220,
      toJSON: () => {},
    });

    const lastRow = screen
      .getAllByTestId("review-file-row")
      .find((el) => el.dataset.path === "src/last.ts")!;
    fireEvent.click(within(lastRow).getByRole("button"));
    expect(lastRow).toHaveAttribute("aria-selected", "true");

    // Programmatic scroll fires while src/first.ts is still at top:0 -> must keep src/last.ts selected!
    fireEvent.scroll(stack);
    expect(lastRow).toHaveAttribute("aria-selected", "true");

    // User scrolls manually (wheel + scroll) -> scroll spy resumes and selects src/first.ts.
    fireEvent.wheel(stack);
    fireEvent.scroll(stack);
    const firstRow = screen
      .getAllByTestId("review-file-row")
      .find((el) => el.dataset.path === "src/first.ts")!;
    expect(firstRow).toHaveAttribute("aria-selected", "true");
  });

  it("Given many lazy-rendered files When rendered Then off-screen files stay as lightweight placeholders while keeping their text findable in the DOM without line numbers", async () => {
    const files: ReviewFileChange[] = Array.from({ length: 12 }, (_, i) => ({
      path: `src/mod-${String(i).padStart(2, "0")}.ts`,
      status: "modified",
      added: 2,
      deleted: 1,
    }));

    const fileAt = vi.fn(async (_id: string, commit: string, path: string) => ({
      content:
        commit === "base-1"
          ? `const oldVal = "removed-in-${path}";\n`
          : `const newVal = "perf-find-target-${path}";\n`,
      exists: true,
    }));

    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail()}
        range={{ kind: "all" }}
        files={files}
        baseCommit="base-1"
        headCommit="head-1"
        ports={createMockPorts({ fileAt })}
      />,
    );

    await screen.findAllByTestId("review-pierre");
    // Far file (index 11) must stay a lightweight placeholder, NOT a heavy Pierre mount.
    const farSection = screen.getByTestId("review-file-section-src/mod-11.ts");
    expect(
      within(farSection).queryByTestId("review-pierre"),
    ).not.toBeInTheDocument();
    const placeholder = within(farSection).getByTestId(
      "review-file-placeholder",
    );

    // Off-screen file text must be prefetched and present in the DOM for browser Cmd+F.
    await waitFor(() => {
      expect(placeholder).toHaveTextContent("perf-find-target-src/mod-11.ts");
      expect(placeholder).toHaveTextContent("removed-in-src/mod-11.ts");
    });
  });

  it("Given a background prefetch that fails When the file is far from the viewport Then it keeps its placeholder instead of an error card", async () => {
    const files: ReviewFileChange[] = Array.from({ length: 12 }, (_, i) => ({
      path: `src/err-${String(i).padStart(2, "0")}.ts`,
      status: "modified",
      added: 2,
      deleted: 1,
    }));
    const fileAt = vi.fn(async (_id: string, _commit: string, path: string) => {
      if (path === "src/err-11.ts") throw new Error("host offline");
      return { content: `const v = "${path}";\n`, exists: true };
    });

    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail()}
        range={{ kind: "all" }}
        files={files}
        baseCommit="base-1"
        headCommit="head-1"
        ports={createMockPorts({ fileAt })}
      />,
    );

    await screen.findAllByTestId("review-pierre");
    await waitFor(() =>
      expect(fileAt).toHaveBeenCalledWith(
        expect.anything(),
        expect.anything(),
        "src/err-11.ts",
      ),
    );
    // 让失败的预取落定。
    await act(async () => {
      await Promise.resolve();
    });
    const farSection = screen.getByTestId("review-file-section-src/err-11.ts");
    expect(
      within(farSection).getByTestId("review-file-placeholder"),
    ).toBeInTheDocument();
    expect(
      within(farSection).queryByTestId("review-file-error-src/err-11.ts"),
    ).not.toBeInTheDocument();
  });

  it("Given files tab When rendered Then sticky file header uses an opaque surface token instead of translucent bg-field-fill", async () => {
    const files: ReviewFileChange[] = [
      {
        path: "src/header.ts",
        status: "modified",
        original: "a\n",
        modified: "b\n",
      },
    ];

    renderWithI18n(
      <ReviewFilesHarness
        review={makeDetail()}
        range={{ kind: "all" }}
        files={files}
        ports={createMockPorts()}
      />,
    );

    const header = await screen.findByTestId("review-file-header");
    expect(header.className).toContain("bg-sheet-header");
    expect(header.className).not.toContain("bg-field-fill");
  });
});
