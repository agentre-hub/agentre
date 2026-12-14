import { fireEvent, screen, waitFor } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, describe, expect, it, vi } from "vitest";

import { NewReviewDialog } from "../new-review-dialog";
import {
  SAMPLE_PROJECT,
  SAMPLE_PROJECT_2,
  createMockPorts,
  renderWithI18n,
} from "../__testing__/test-helpers";

describe("NewReviewDialog", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });
  it("Given dialog opens When user fills title and submits Then calls ports.create and invokes onCreated", async () => {
    const ports = createMockPorts();
    const onOpenChange = vi.fn();
    const onCreated = vi.fn();

    renderWithI18n(
      <NewReviewDialog
        open={true}
        onOpenChange={onOpenChange}
        ports={ports}
        onCreated={onCreated}
      />,
    );

    const titleInput = await screen.findByTestId("new-review-title");
    const createBtn = screen.getByTestId("new-review-create");
    expect(createBtn).toBeDisabled();

    fireEvent.change(titleInput, {
      target: { value: "Review branch changes" },
    });
    expect(createBtn).not.toBeDisabled();

    fireEvent.click(createBtn);
    await waitFor(() => {
      expect(ports.create).toHaveBeenCalledWith(
        expect.objectContaining({
          projectId: "proj-sync-1",
          code: { source: "feat/review-ui", base: "main" },
          title: "Review branch changes",
        }),
      );
    });
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(onCreated).toHaveBeenCalledWith("rev-sync-new");
  });

  it("Given ports.create fails When submitted Then shows error in place without losing typed text and allows retry", async () => {
    const createMock = vi
      .fn()
      .mockRejectedValueOnce(new Error("source branch has no commits"))
      .mockResolvedValueOnce("rev-ok");
    const ports = createMockPorts({ create: createMock });
    const onOpenChange = vi.fn();
    const onCreated = vi.fn();

    renderWithI18n(
      <NewReviewDialog
        open={true}
        onOpenChange={onOpenChange}
        ports={ports}
        onCreated={onCreated}
      />,
    );

    const titleInput = await screen.findByTestId("new-review-title");
    const descInput = screen.getByTestId("new-review-description");
    fireEvent.change(titleInput, { target: { value: "Keep my title" } });
    fireEvent.change(descInput, { target: { value: "Keep my description" } });

    fireEvent.click(screen.getByTestId("new-review-create"));

    await screen.findByText("source branch has no commits");
    expect(onOpenChange).not.toHaveBeenCalledWith(false);
    expect(titleInput).toHaveValue("Keep my title");
    expect(descInput).toHaveValue("Keep my description");

    fireEvent.click(screen.getByTestId("new-review-create"));
    await waitFor(() => {
      expect(onCreated).toHaveBeenCalledWith("rev-ok");
    });
  });

  it("Given user double-clicks create While first request is in flight Then ports.create is called only once", async () => {
    let resolveCreate!: (id: string) => void;
    const createMock = vi.fn(
      () =>
        new Promise<string>((resolve) => {
          resolveCreate = resolve;
        }),
    );
    const ports = createMockPorts({ create: createMock });

    renderWithI18n(
      <NewReviewDialog
        open={true}
        onOpenChange={vi.fn()}
        ports={ports}
        onCreated={vi.fn()}
      />,
    );

    const titleInput = await screen.findByTestId("new-review-title");
    fireEvent.change(titleInput, { target: { value: "Single fire" } });

    const createBtn = screen.getByTestId("new-review-create");
    fireEvent.click(createBtn);
    fireEvent.click(createBtn);

    expect(createMock).toHaveBeenCalledTimes(1);
    resolveCreate("rev-1");
  });

  it("Given English locale When rendered Then dialog labels appear in English", async () => {
    const ports = createMockPorts();
    renderWithI18n(
      <NewReviewDialog
        open={true}
        onOpenChange={vi.fn()}
        ports={ports}
        onCreated={vi.fn()}
      />,
      { lng: "en" },
    );

    await screen.findByText("New review");
    expect(screen.getByRole("button", { name: "Create" })).toBeInTheDocument();
  });

  it("Given dialog opens with multiple projects When loading branches Then queries only selected project, shows loading, handles failure + retry, and drops stale responses", async () => {
    let resolveFirst!: (res: unknown) => void;
    let resolveSecond!: (res: unknown) => void;
    const branchesMock = vi
      .fn()
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveFirst = resolve;
          }),
      )
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveSecond = resolve;
          }),
      )
      .mockResolvedValueOnce({
        ok: true,
        branches: ["main", "feat/server-retry"],
        defaultBase: "main",
        host: { kind: "server", online: true },
        hosted: true,
      });

    const ports = createMockPorts({
      projects: vi.fn().mockResolvedValue([SAMPLE_PROJECT, SAMPLE_PROJECT_2]),
      branches: branchesMock,
    } as never);

    renderWithI18n(
      <NewReviewDialog
        open={true}
        onOpenChange={vi.fn()}
        ports={ports}
        onCreated={vi.fn()}
      />,
    );

    await waitFor(() => {
      expect(branchesMock).toHaveBeenCalledTimes(1);
    });
    expect(branchesMock).toHaveBeenCalledWith("proj-sync-1");
    expect(
      screen.getByTestId("new-review-branches-loading"),
    ).toBeInTheDocument();

    // 切换到第二个项目，再让第一个项目的旧响应回来：旧响应必须被丢弃。
    const projectBtn = screen.getByTestId("task-pill-project");
    fireEvent.pointerDown(projectBtn);
    fireEvent.click(projectBtn);
    fireEvent.click(await screen.findByTestId("task-project-2"));

    await waitFor(() => {
      expect(branchesMock).toHaveBeenCalledWith("proj-sync-2");
    });

    resolveSecond({
      ok: false,
      reason: "otherDesktop",
      host: { kind: "local", deviceName: "WorkMac", online: true },
      detail: "LAN blocked",
    });

    const err = await screen.findByTestId("new-review-branches-error");
    expect(err).toHaveTextContent("另一台桌面端");
    expect(err).toHaveTextContent("LAN blocked");

    // 第一个项目的陈旧响应迟到：不得覆盖当前第二个项目的错误态。
    resolveFirst({
      ok: true,
      branches: ["main", "feat/stale-branch"],
      defaultBase: "main",
      host: { kind: "local", deviceName: "MacBook", online: true },
      hosted: false,
    });
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.getByTestId("new-review-branches-error")).toBeInTheDocument();

    // 点击重试后恢复。
    fireEvent.click(screen.getByTestId("new-review-branches-retry"));
    await waitFor(() => {
      expect(
        screen.queryByTestId("new-review-branches-error"),
      ).not.toBeInTheDocument();
    });
    expect(branchesMock).toHaveBeenCalledTimes(3);
  });

  it("Given ports.create resolves with queued or failed delivery Then shows matching delivery toast", async () => {
    const infoSpy = vi.spyOn(toast, "info").mockImplementation(() => "");
    const errorSpy = vi.spyOn(toast, "error").mockImplementation(() => "");
    const createMock = vi
      .fn()
      .mockResolvedValueOnce({
        id: "rev-queued",
        delivery: { state: "queued" },
      })
      .mockResolvedValueOnce({
        id: "rev-failed",
        delivery: { state: "failed", error: "agent offline" },
      });
    const ports = createMockPorts({ create: createMock as never });
    const onCreated = vi.fn();

    const { rerender } = renderWithI18n(
      <NewReviewDialog
        open={true}
        onOpenChange={vi.fn()}
        ports={ports}
        onCreated={onCreated}
      />,
    );

    const titleInput = await screen.findByTestId("new-review-title");
    await waitFor(() => {
      fireEvent.change(titleInput, { target: { value: "Queued review" } });
      expect(screen.getByTestId("new-review-create")).not.toBeDisabled();
    });
    fireEvent.click(screen.getByTestId("new-review-create"));

    await waitFor(() => {
      expect(onCreated).toHaveBeenCalledWith("rev-queued");
    });
    expect(infoSpy).toHaveBeenCalledWith("会话忙，已排队");

    rerender(
      <NewReviewDialog
        open={false}
        onOpenChange={vi.fn()}
        ports={ports}
        onCreated={onCreated}
      />,
    );
    rerender(
      <NewReviewDialog
        open={true}
        onOpenChange={vi.fn()}
        ports={ports}
        onCreated={onCreated}
      />,
    );

    const titleInput2 = await screen.findByTestId("new-review-title");
    await waitFor(() => {
      fireEvent.change(titleInput2, { target: { value: "Failed delivery" } });
      expect(screen.getByTestId("new-review-create")).not.toBeDisabled();
    });
    fireEvent.click(screen.getByTestId("new-review-create"));

    await waitFor(() => {
      expect(onCreated).toHaveBeenCalledWith("rev-failed");
    });
    expect(errorSpy).toHaveBeenCalledWith("意见已保存，但没有发到会话", {
      description: "agent offline",
    });
  });
});
