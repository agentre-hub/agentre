import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import * as React from "react";
import { describe, expect, it, vi } from "vitest";

import { DeliverableTreeRows } from "../deliverables-view";
import { FileTree } from "../review-file-tree";
import { SingleFileReview } from "../single-file-review";
import {
  createMockPorts,
  makeDetail,
  makeThread,
  renderWithI18n,
} from "../__testing__/test-helpers";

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
    onStartComment: (a: { startLine: number; endLine: number }) => void;
    renderItem: (key: string) => React.ReactNode;
    renderEditor: () => React.ReactNode;
  }) {
    return (
      <div data-testid="single-file-pierre" data-path={file.path}>
        <pre>{file.modified || file.original}</pre>
        {!readOnly ? (
          <button
            type="button"
            data-testid="single-file-add-comment"
            onClick={() => onStartComment({ startLine: 2, endLine: 2 })}
          >
            add line comment
          </button>
        ) : null}
        {items.map((it) => (
          <div key={it.key}>{renderItem(it.key)}</div>
        ))}
        {editing ? renderEditor() : null}
      </div>
    );
  },
}));

describe("SingleFileReview", () => {
  it("Given a reviewId and path When mounted Then loads file content via ports and supports adding line comments", async () => {
    const addThread = vi.fn().mockResolvedValue(undefined);
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(
        makeDetail({
          id: "rev-1",
          threads: [
            makeThread({
              id: "th-1",
              round: 1,
              anchor: {
                kind: "codeLine",
                path: "src/app.ts",
                startLine: 1,
                endLine: 1,
              },
              messages: [
                {
                  id: "m-1",
                  author: { kind: "me" },
                  at: 1000,
                  body: "Existing line comment",
                },
              ],
            }),
          ],
        }),
      ),
      files: vi.fn().mockResolvedValue({
        ok: true,
        baseCommit: "base-sha",
        headCommit: "head-sha",
        files: [
          {
            path: "src/app.ts",
            status: "modified",
            added: 2,
            deleted: 1,
          },
        ],
      }),
      fileAt: vi.fn().mockImplementation(async (_id, commit) => ({
        content:
          commit === "base-sha"
            ? "const a = 1;\n"
            : "const a = 2;\nconst b = 3;\n",
        exists: true,
      })),
      addThread,
    });

    renderWithI18n(
      <SingleFileReview
        reviewId="rev-1"
        path="src/app.ts"
        ports={ports}
        theme="light"
      />,
    );

    await screen.findByText("Existing line comment");
    expect(screen.getByTestId("single-file-pierre")).toHaveTextContent(
      "const b = 3;",
    );

    fireEvent.click(screen.getByTestId("single-file-add-comment"));
    const input = await screen.findByPlaceholderText("写评论");
    fireEvent.change(input, { target: { value: "New editor area comment" } });
    fireEvent.click(screen.getByRole("button", { name: "添加" }));

    await waitFor(() => {
      expect(addThread).toHaveBeenCalledWith(
        "rev-1",
        expect.objectContaining({
          anchor: {
            kind: "codeLine",
            path: "src/app.ts",
            side: undefined,
            startLine: 2,
            endLine: 2,
          },
          body: "New editor area comment",
        }),
      );
    });
  });

  it("Given host is unavailable When mounted Then shows host unavailable notice with retry", async () => {
    const filesMock = vi
      .fn()
      .mockResolvedValueOnce({
        ok: false,
        reason: "offline",
        host: { kind: "agentred", deviceName: "box-1", online: false },
      })
      .mockResolvedValueOnce({
        ok: true,
        files: [
          {
            path: "src/app.ts",
            status: "modified",
            original: "a",
            modified: "b",
          },
        ],
      });
    const ports = createMockPorts({ files: filesMock });

    renderWithI18n(
      <SingleFileReview
        reviewId="rev-1"
        path="src/app.ts"
        ports={ports}
        theme="light"
      />,
    );

    await screen.findByTestId("review-host-unavailable");
    fireEvent.click(screen.getByTestId("review-host-retry"));
    await screen.findByTestId("single-file-pierre");
    expect(filesMock).toHaveBeenCalledTimes(2);
  });

  it("Given ports.get or ports.files rejects When mounted or refreshed Then shows selectable error with retry and keeps loaded content on refresh error", async () => {
    const getMock = vi
      .fn()
      .mockRejectedValueOnce(new Error("get review failed"))
      .mockResolvedValueOnce(makeDetail({ id: "rev-err" }))
      .mockRejectedValueOnce(new Error("refresh review failed"));
    const filesMock = vi.fn().mockResolvedValue({
      ok: true,
      files: [
        {
          path: "src/app.ts",
          status: "modified",
          original: "a\n",
          modified: "b\n",
        },
      ],
    });
    const ports = createMockPorts({ get: getMock, files: filesMock });

    renderWithI18n(
      <SingleFileReview
        reviewId="rev-err"
        path="src/app.ts"
        ports={ports}
        theme="light"
      />,
    );

    const err = await screen.findByTestId("single-file-review-error");
    expect(err).toHaveTextContent("get review failed");
    fireEvent.click(screen.getByTestId("single-file-review-retry"));

    await screen.findByTestId("single-file-pierre");

    // 后续刷新失败时，屏幕上已加载的文件内容保持不变
    act(() => ports.emit());
    await waitFor(() => {
      expect(getMock).toHaveBeenCalledTimes(3);
    });
    expect(screen.getByTestId("single-file-pierre")).toBeInTheDocument();
  });

  it("Given user marks file as viewed When SingleFileReview remounts Then viewed state persists via useViewedFiles", async () => {
    const ports = createMockPorts({
      get: vi.fn().mockResolvedValue(makeDetail({ id: "rev-viewed-persist" })),
      files: vi.fn().mockResolvedValue({
        ok: true,
        headCommit: "head-persist",
        files: [
          {
            path: "src/persist.ts",
            status: "modified",
            original: "a\n",
            modified: "b\n",
          },
        ],
      }),
    });

    const { unmount } = renderWithI18n(
      <SingleFileReview
        reviewId="rev-viewed-persist"
        path="src/persist.ts"
        ports={ports}
        theme="light"
      />,
    );

    await screen.findByTestId("single-file-pierre");
    const toggle = screen.getByTestId("viewed-toggle");
    const checkbox = toggle.querySelector('[role="checkbox"]')!;
    expect(checkbox).toHaveAttribute("aria-checked", "false");
    fireEvent.click(checkbox);
    expect(checkbox).toHaveAttribute("aria-checked", "true");
    unmount();

    // 重新挂载后仍为已看（已看文件默认折叠，文件头上的已看勾选保持为 true）
    renderWithI18n(
      <SingleFileReview
        reviewId="rev-viewed-persist"
        path="src/persist.ts"
        ports={ports}
        theme="light"
      />,
    );
    const toggle2 = await screen.findByTestId("viewed-toggle");
    const checkbox2 = toggle2.querySelector('[role="checkbox"]')!;
    expect(checkbox2).toHaveAttribute("aria-checked", "true");
  });
});

describe("File tree viewed tick slot polish", () => {
  it("Given unviewed files in FileTree and DeliverableTreeRows When rendered Then does not reserve an empty size-3.5 slot", () => {
    const { container } = renderWithI18n(
      <div>
        <FileTree
          files={[
            { path: "src/token_refresh_test.go", status: "modified" },
            { path: "src/viewed_file.go", status: "modified" },
          ]}
          activePath=""
          viewed={new Set(["src/viewed_file.go"])}
          unresolvedByPath={new Map()}
          onSelect={vi.fn()}
          renderFileIcon={() => null}
        />
        <DeliverableTreeRows
          hasNote={true}
          hasChecklist={true}
          items={[
            {
              id: "att-1",
              name: "very_long_report_name.md",
              kind: "markdown",
              mime: "text/markdown",
              size: 100,
              status: "added",
            },
          ]}
          commentCount={() => 0}
          activeKey=""
          viewed={new Set()}
          onSelect={vi.fn()}
        />
      </div>,
    );

    const unviewedCodeRow = container.querySelector(
      '[data-path="src/token_refresh_test.go"]',
    )!;
    expect(unviewedCodeRow.querySelector("span.size-3\\.5")).toBeNull();
    expect(unviewedCodeRow.querySelector('[aria-label="已看"]')).toBeNull();

    const viewedCodeRow = container.querySelector(
      '[data-path="src/viewed_file.go"]',
    )!;
    expect(viewedCodeRow.querySelector('[aria-label="已看"]')).not.toBeNull();

    const unviewedAttRow = container.querySelector(
      '[data-deliverable-id="att-1"]',
    )!;
    expect(unviewedAttRow.querySelector("span.size-3\\.5")).toBeNull();
  });
});
