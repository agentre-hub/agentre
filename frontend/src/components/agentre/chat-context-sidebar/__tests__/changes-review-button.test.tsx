import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const {
  sourceOfSessionMock,
  reviewsOfConversationMock,
  toastErrorMock,
  newReviewDialogSpy,
} = vi.hoisted(() => ({
  sourceOfSessionMock: vi.fn(),
  reviewsOfConversationMock: vi.fn(),
  toastErrorMock: vi.fn(),
  newReviewDialogSpy: vi.fn(),
}));

vi.mock("sonner", () => ({
  toast: {
    error: toastErrorMock,
  },
}));

vi.mock("../../../../../wailsjs/go/app/App", async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>();
  return {
    ...actual,
    ReviewSourceOfSession: sourceOfSessionMock,
    ReviewsOfConversation: reviewsOfConversationMock,
  };
});

vi.mock("@agentre-hub/agentre-ui", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@agentre-hub/agentre-ui")>();
  return {
    ...actual,
    NewReviewDialog: (props: Record<string, unknown>) => {
      newReviewDialogSpy(props);
      return props.open ? (
        <div data-testid="new-review-dialog-mock">
          {String(props.defaultProjectId ?? "")}|
          {String(props.defaultSource ?? "")}|
          {String(props.defaultTaskId ?? "")}|
          {String(props.originSessionId ?? "")}
        </div>
      ) : null;
    },
  };
});

import { StartReviewButton } from "../views/changes-panel";

describe("ChangesPanel StartReviewButton", () => {
  beforeEach(() => {
    sourceOfSessionMock.mockReset();
    reviewsOfConversationMock.mockReset();
    toastErrorMock.mockReset();
    newReviewDialogSpy.mockReset();
  });

  it("places disabled reason tooltip on a non-disabled wrapper when session has no project", () => {
    render(
      <StartReviewButton
        sessionId={10}
        projectId={0}
        gitAvailable={true}
        branch="feat/x"
        onOpenReview={vi.fn()}
      />,
    );
    const btn = screen.getByTestId("changes-start-review");
    expect(btn).toBeDisabled();
    // 禁用按钮本身带 pointer-events-none，提示必须挂在可悬停的外层包裹节点上。
    expect(btn.parentElement?.getAttribute("title")).toBeTruthy();
  });

  it("places disabled reason tooltip on a non-disabled wrapper when directory is not a git repo", () => {
    render(
      <StartReviewButton
        sessionId={10}
        projectId={3}
        gitAvailable={false}
        branch=""
        onOpenReview={vi.fn()}
      />,
    );
    const btn = screen.getByTestId("changes-start-review");
    expect(btn).toBeDisabled();
    expect(btn.parentElement?.getAttribute("title")).toBeTruthy();
  });

  it("opens NewReviewDialog prefilled from SourceOfSession when no open review exists for the branch", async () => {
    sourceOfSessionMock.mockResolvedValueOnce({
      sessionId: 10,
      conversation: "conv-10",
      projectId: 3,
      agentId: 2,
      agentSyncId: "ag-2",
      deviceFingerprint: "",
      cwd: "/repo",
      originTitle: "实现功能",
      issueId: 9,
      issueSyncId: "iss-9",
    });
    reviewsOfConversationMock.mockResolvedValueOnce([]);

    render(
      <StartReviewButton
        sessionId={10}
        projectId={3}
        gitAvailable={true}
        branch="feat/new"
        onOpenReview={vi.fn()}
      />,
    );
    const btn = screen.getByTestId("changes-start-review");
    expect(btn).not.toBeDisabled();

    fireEvent.click(btn);
    await waitFor(() =>
      expect(screen.getByTestId("new-review-dialog-mock")).toBeInTheDocument(),
    );
    expect(screen.getByTestId("new-review-dialog-mock").textContent).toBe(
      "3|feat/new|9|10",
    );
  });

  it("calls onOpenReview for existing open review on the same branch without needing a Router", async () => {
    const onOpenReview = vi.fn();
    sourceOfSessionMock.mockResolvedValueOnce({
      sessionId: 10,
      conversation: "conv-10",
      projectId: 3,
      agentId: 2,
      agentSyncId: "ag-2",
      deviceFingerprint: "",
      cwd: "/repo",
      originTitle: "实现功能",
      issueId: 0,
      issueSyncId: "",
    });
    reviewsOfConversationMock.mockResolvedValueOnce([
      {
        id: 88,
        syncId: "rev-open-88",
        sourceBranch: "feat/new",
        status: "pending",
      },
    ]);

    render(
      <StartReviewButton
        sessionId={10}
        projectId={3}
        gitAvailable={true}
        branch="feat/new"
        onOpenReview={onOpenReview}
      />,
    );
    fireEvent.click(screen.getByTestId("changes-start-review"));
    await waitFor(() =>
      expect(onOpenReview).toHaveBeenCalledWith("rev-open-88"),
    );
    expect(
      screen.queryByTestId("new-review-dialog-mock"),
    ).not.toBeInTheDocument();
  });

  it("opens NewReviewDialog when the only open review of the session is on another branch", async () => {
    const onOpenReview = vi.fn();
    sourceOfSessionMock.mockResolvedValueOnce({
      sessionId: 10,
      conversation: "conv-10",
      projectId: 3,
      agentId: 2,
      agentSyncId: "ag-2",
      deviceFingerprint: "",
      cwd: "/repo",
      originTitle: "实现功能",
      issueId: 0,
      issueSyncId: "",
    });
    reviewsOfConversationMock.mockResolvedValueOnce([
      {
        id: 77,
        syncId: "rev-other-77",
        sourceBranch: "feat/old",
        status: "pending",
      },
    ]);

    render(
      <StartReviewButton
        sessionId={10}
        projectId={3}
        gitAvailable={true}
        branch="feat/new"
        onOpenReview={onOpenReview}
      />,
    );
    fireEvent.click(screen.getByTestId("changes-start-review"));
    // 规格「会话里手动发起」：打开新建对话框并预填项目、源分支、来源会话。
    await waitFor(() =>
      expect(screen.getByTestId("new-review-dialog-mock")).toBeInTheDocument(),
    );
    expect(onOpenReview).not.toHaveBeenCalled();
  });

  it("shows toast.error when ReviewSourceOfSession rejects", async () => {
    sourceOfSessionMock.mockRejectedValueOnce(new Error("session gone"));

    render(
      <StartReviewButton
        sessionId={10}
        projectId={3}
        gitAvailable={true}
        branch="feat/new"
        onOpenReview={vi.fn()}
      />,
    );
    fireEvent.click(screen.getByTestId("changes-start-review"));
    await waitFor(() => expect(toastErrorMock).toHaveBeenCalledTimes(1));
  });
});
