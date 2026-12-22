import { fireEvent, screen, waitFor } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, describe, expect, it, vi } from "vitest";

import { CommentEditor, ThreadCard, useThreadUi } from "../thread";
import type { ReplyThreadInput, ReviewThread } from "../types";
import { makeThread, renderWithI18n } from "../__testing__/test-helpers";

function ThreadHarness({
  thread,
  readOnly,
  onReply,
  onResolve,
  onEditDraft,
  onDeleteDraft,
}: {
  thread: ReviewThread;
  readOnly?: boolean;
  onReply: (input: ReplyThreadInput) => Promise<void> | void;
  onResolve: (resolved: boolean) => Promise<void> | void;
  onEditDraft?: () => void;
  onDeleteDraft?: () => Promise<void> | void;
}) {
  const ui = useThreadUi();
  return (
    <ThreadCard
      thread={thread}
      ui={ui}
      readOnly={readOnly}
      onReply={onReply}
      onResolve={onResolve}
      onEditDraft={onEditDraft}
      onDeleteDraft={onDeleteDraft}
    />
  );
}

describe("ThreadCard & CommentEditor", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });
  it("Given an open thread When user replies Then calls onReply and clears input on success", async () => {
    const onReply = vi.fn().mockResolvedValue(undefined);
    renderWithI18n(
      <ThreadHarness
        thread={makeThread()}
        onReply={onReply}
        onResolve={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByTestId("thread-reply-open"));
    const input = screen.getByTestId("thread-reply-input");
    fireEvent.change(input, { target: { value: "Fixed in next commit" } });
    fireEvent.click(screen.getByTestId("thread-reply-send"));

    await waitFor(() => {
      expect(onReply).toHaveBeenCalledWith({ body: "Fixed in next commit" });
    });
    expect(screen.queryByTestId("thread-reply-input")).not.toBeInTheDocument();
  });

  it("Given onReply rejects When user sends reply Then shows error in place without losing typed text", async () => {
    const onReply = vi.fn().mockRejectedValue(new Error("relay unreachable"));
    renderWithI18n(
      <ThreadHarness
        thread={makeThread()}
        onReply={onReply}
        onResolve={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByTestId("thread-reply-open"));
    const input = screen.getByTestId("thread-reply-input");
    fireEvent.change(input, { target: { value: "Keep my reply" } });
    fireEvent.click(screen.getByTestId("thread-reply-send"));

    await screen.findByText("relay unreachable");
    expect(screen.getByTestId("thread-reply-input")).toHaveValue(
      "Keep my reply",
    );
  });

  it("Given a resolved thread When clicked Then expands and allows reopening in both locales", async () => {
    const onResolve = vi.fn().mockResolvedValue(undefined);
    const th = makeThread({ resolved: true });
    const { unmount } = renderWithI18n(
      <ThreadHarness thread={th} onReply={vi.fn()} onResolve={onResolve} />,
      { lng: "zh-CN" },
    );

    expect(screen.getByText("已解决")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("review-thread"));
    fireEvent.click(screen.getByTestId("thread-reopen"));
    await waitFor(() => {
      expect(onResolve).toHaveBeenCalledWith(false);
    });
    unmount();

    renderWithI18n(
      <ThreadHarness thread={th} onReply={vi.fn()} onResolve={onResolve} />,
      { lng: "en" },
    );
    expect(screen.getByText("Resolved")).toBeInTheDocument();
  });

  it("Given an outdated thread When rendered Then displays outdated tag and original code snippet", () => {
    const th = makeThread({
      outdated: { startLine: 10, lines: ["const a = 1;", "const b = 2;"] },
    });
    renderWithI18n(
      <ThreadHarness thread={th} onReply={vi.fn()} onResolve={vi.fn()} />,
    );

    expect(screen.getByText("已过时")).toBeInTheDocument();
    expect(screen.getByTestId("thread-outdated-snippet")).toHaveTextContent(
      "const a = 1;",
    );
  });

  it("Given readOnly is true When rendered Then hides reply and resolve controls", () => {
    renderWithI18n(
      <ThreadHarness
        thread={makeThread()}
        readOnly={true}
        onReply={vi.fn()}
        onResolve={vi.fn()}
      />,
    );

    expect(screen.queryByTestId("thread-reply-open")).not.toBeInTheDocument();
    expect(screen.queryByTestId("thread-resolve")).not.toBeInTheDocument();
  });

  it("Given CommentEditor When text is entered and submitted Then calls onSubmit", () => {
    const onChange = vi.fn();
    const onSubmit = vi.fn();
    renderWithI18n(
      <CommentEditor
        anchor={{ startLine: 5, endLine: 7, side: "original" }}
        text="Check null case"
        onChange={onChange}
        onCancel={vi.fn()}
        onSubmit={onSubmit}
      />,
      { lng: "en" },
    );

    expect(screen.getByText("Left · Lines 5–7")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(onSubmit).toHaveBeenCalledTimes(1);
  });

  it("Given an attachment whose upload failed or hit the quota When editing a comment Then the comment cannot be sent until it is retried or removed", () => {
    for (const reason of ["failed", "quotaFull"] as const) {
      const onSubmit = vi.fn();
      const { unmount } = renderWithI18n(
        <CommentEditor
          anchor={{ startLine: 5, endLine: 7, side: "original" }}
          text="See screenshot"
          attachments={[
            {
              id: "tmp-1",
              name: "shot.png",
              size: 10,
              mime: "image/png",
              unavailable: { reason },
            },
          ]}
          onAttachmentsChange={vi.fn()}
          onChange={vi.fn()}
          onCancel={vi.fn()}
          onSubmit={onSubmit}
        />,
        { lng: "en" },
      );
      expect(screen.getByTestId("comment-editor-submit")).toBeDisabled();
      unmount();
    }
  });

  it("Given onReply resolves with queued or failed delivery Then shows delivery toast", async () => {
    const infoSpy = vi.spyOn(toast, "info").mockImplementation(() => "");
    const errorSpy = vi.spyOn(toast, "error").mockImplementation(() => "");
    const onReply = vi
      .fn()
      .mockResolvedValueOnce({ delivery: { state: "queued" } })
      .mockResolvedValueOnce({
        delivery: { state: "failed", error: "channel closed" },
      });

    renderWithI18n(
      <ThreadHarness
        thread={makeThread()}
        onReply={onReply as never}
        onResolve={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByTestId("thread-reply-open"));
    fireEvent.change(screen.getByTestId("thread-reply-input"), {
      target: { value: "Queued reply" },
    });
    fireEvent.click(screen.getByTestId("thread-reply-send"));
    await waitFor(() => {
      expect(infoSpy).toHaveBeenCalledWith("会话忙，已排队");
    });

    fireEvent.click(screen.getByTestId("thread-reply-open"));
    fireEvent.change(screen.getByTestId("thread-reply-input"), {
      target: { value: "Failed reply" },
    });
    fireEvent.click(screen.getByTestId("thread-reply-send"));
    await waitFor(() => {
      expect(errorSpy).toHaveBeenCalledWith("已保存，但消息没有发到会话", {
        description: expect.objectContaining({
          props: { detail: "channel closed" },
        }),
      });
    });
  });

  it("Given onResolve rejects When user clicks resolve Then disables while pending, shows error, and stays usable", async () => {
    let rejectResolve!: (err: Error) => void;
    const onResolve = vi.fn(
      () =>
        new Promise<void>((_res, rej) => {
          rejectResolve = rej;
        }),
    );

    renderWithI18n(
      <ThreadHarness
        thread={makeThread()}
        onReply={vi.fn()}
        onResolve={onResolve}
      />,
    );

    const resolveBtn = screen.getByTestId("thread-resolve");
    fireEvent.click(resolveBtn);
    fireEvent.click(resolveBtn);
    expect(onResolve).toHaveBeenCalledTimes(1);
    expect(resolveBtn).toBeDisabled();

    rejectResolve(new Error("resolve failed"));
    expect(await screen.findByText("resolve failed")).toBeInTheDocument();
    expect(resolveBtn).not.toBeDisabled();
  });
});
