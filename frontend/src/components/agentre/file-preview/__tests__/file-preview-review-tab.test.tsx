import { render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const { readFileMock, gitFileContentMock, getReviewMock, singleFileReviewSpy } =
  vi.hoisted(() => ({
    readFileMock: vi.fn(),
    gitFileContentMock: vi.fn(),
    getReviewMock: vi.fn(),
    singleFileReviewSpy: vi.fn(),
  }));

vi.mock("../../../../../wailsjs/go/app/App", async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>();
  return {
    ...actual,
    WorkspaceFsReadFile: readFileMock,
    WorkspaceFsGitFileContent: gitFileContentMock,
    GetReview: getReviewMock,
  };
});

vi.mock("@agentre-hub/agentre-ui", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@agentre-hub/agentre-ui")>();
  const React = await import("react");
  return {
    ...actual,
    SingleFileReview: (props: {
      reviewId: string;
      path: string;
      ports: { get: (id: string) => Promise<unknown> };
    }) => {
      singleFileReviewSpy(props);
      React.useEffect(() => {
        void props.ports.get(props.reviewId).catch(() => undefined);
      }, [props.ports, props.reviewId]);
      return (
        <div
          data-testid="single-file-review-mock"
          data-review-id={props.reviewId}
          data-path={props.path}
        />
      );
    },
  };
});

import { ThemeProvider } from "@agentre-hub/agentre-ui";

import {
  selectActivePreviewTab,
  useFilePreviewTabsStore,
} from "@/stores/file-preview-tabs-store";

import { FilePreviewPanel } from "../file-preview-panel";

function renderPanel(sessionId: number) {
  return render(
    <ThemeProvider>
      <FilePreviewPanel sessionId={sessionId} cwd="/repo" />
    </ThemeProvider>,
  );
}

describe("FilePreviewPanel · 审阅单文件 diff 标签与重启恢复", () => {
  beforeEach(() => {
    localStorage.clear();
    useFilePreviewTabsStore.setState({ previewTabsBySession: {} });
    readFileMock.mockReset();
    gitFileContentMock.mockReset();
    getReviewMock.mockReset();
    singleFileReviewSpy.mockReset();
  });

  it("opens a review diff tab in the editor area via SingleFileReview without touching workspace fs", async () => {
    getReviewMock.mockResolvedValue({
      review: { id: 1, syncId: "rev-sync-1" },
    });

    const store = useFilePreviewTabsStore.getState();
    store.openReviewPreview(7, "rev-sync-1", "src/app.ts");

    renderPanel(7);

    const view = await screen.findByTestId("single-file-review-mock");
    expect(view).toHaveAttribute("data-review-id", "rev-sync-1");
    expect(view).toHaveAttribute("data-path", "src/app.ts");
    expect(readFileMock).not.toHaveBeenCalled();
    expect(gitFileContentMock).not.toHaveBeenCalled();
  });

  it("persists and restores a review diff tab across restarts", async () => {
    getReviewMock.mockResolvedValue({
      review: { id: 2, syncId: "rev-sync-2" },
    });

    useFilePreviewTabsStore
      .getState()
      .openReviewPreview(9, "rev-sync-2", "pkg/a.go");

    // 模拟重启：保留 localStorage 快照，清空内存态后再水合
    const storageKey = useFilePreviewTabsStore.persist.getOptions().name!;
    const snapshot = localStorage.getItem(storageKey);
    expect(snapshot).toBeTruthy();
    useFilePreviewTabsStore.setState({ previewTabsBySession: {} });
    localStorage.setItem(storageKey, snapshot!);
    await useFilePreviewTabsStore.persist.rehydrate();

    const restored = selectActivePreviewTab(
      useFilePreviewTabsStore.getState(),
      9,
    );
    expect(restored).not.toBeNull();
    expect(restored?.sourceMode).toBe("review");
    expect(restored?.reviewId).toBe("rev-sync-2");
    expect(restored?.path).toBe("pkg/a.go");
  });

  it("closes a restored review diff tab quietly when the review no longer exists", async () => {
    // 21318 = code.ReviewNotFound
    getReviewMock.mockRejectedValue(
      new Error("agentre-code:21318 审阅或目标条目不存在"),
    );

    useFilePreviewTabsStore
      .getState()
      .openReviewPreview(11, "rev-deleted", "src/gone.ts");

    renderPanel(11);

    await waitFor(() => {
      expect(
        selectActivePreviewTab(useFilePreviewTabsStore.getState(), 11),
      ).toBeNull();
    });
  });
});
