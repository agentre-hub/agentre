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
    expect(errorSpy).toHaveBeenCalledWith("已保存，但消息没有发到会话", {
      description: expect.objectContaining({
        props: { detail: "agent offline" },
      }),
    });
  });

  it("Given a project whose host is unavailable When user chooses no-code and enters note Then can still create review without code", async () => {
    const createMock = vi.fn().mockResolvedValue("rev-nocode");
    const ports = createMockPorts({
      branches: vi.fn().mockResolvedValue({
        ok: false,
        reason: "offline",
        host: { kind: "agentred", deviceName: "dev-box", online: false },
      }),
      create: createMock,
    });
    const onCreated = vi.fn();

    renderWithI18n(
      <NewReviewDialog
        open={true}
        onOpenChange={vi.fn()}
        ports={ports}
        onCreated={onCreated}
      />,
    );

    // 宿主不可用时显示原因
    await screen.findByTestId("new-review-branches-error");
    // 没填标题与内容时按钮不可点，且底部给出提示
    expect(screen.getByTestId("new-review-create")).toBeDisabled();
    expect(screen.getByTestId("new-review-missing-hint")).toBeInTheDocument();

    // 填写标题与交付说明后，不带代码即可发起
    fireEvent.change(screen.getByTestId("new-review-title"), {
      target: { value: "调研报告" },
    });
    fireEvent.change(screen.getByTestId("new-review-description"), {
      target: { value: "这是无代码交付说明" },
    });

    const createBtn = screen.getByTestId("new-review-create");
    expect(createBtn).not.toBeDisabled();
    fireEvent.click(createBtn);

    await waitFor(() => {
      expect(createMock).toHaveBeenCalledWith(
        expect.objectContaining({
          projectId: "proj-sync-1",
          code: undefined,
          title: "调研报告",
          description: "这是无代码交付说明",
        }),
      );
    });
    expect(onCreated).toHaveBeenCalledWith("rev-nocode");
  });

  it("Given only a deliverable was uploaded When the backdrop is clicked Then the dialog stays open", async () => {
    const onOpenChange = vi.fn();
    const ports = createMockPorts({
      uploadAttachment: vi.fn().mockResolvedValue({
        id: "att-up-1",
        sha256: "abc123",
        name: "report.md",
        mime: "text/markdown",
        size: 42,
      }),
    });
    renderWithI18n(
      <NewReviewDialog
        open={true}
        onOpenChange={onOpenChange}
        ports={ports}
        defaultNoCode={true}
        onCreated={vi.fn()}
      />,
    );
    await screen.findByTestId("new-review-title");
    fireEvent.change(screen.getByTestId("new-review-deliverable-input"), {
      target: {
        files: [new File(["hello"], "report.md", { type: "text/markdown" })],
      },
    });
    await screen.findByText("report.md");
    fireEvent.pointerDown(
      document.querySelector('[data-slot="dialog-shell-overlay"]')!,
      { button: 0 },
    );
    expect(onOpenChange).not.toHaveBeenCalled();
  });

  it("Given defaultNoCode and deliverable file upload When user uploads attachment and submits Then passes deliverables without code", async () => {
    const uploadMock = vi.fn().mockResolvedValue({
      id: "att-up-1",
      sha256: "abc123",
      name: "report.md",
      mime: "text/markdown",
      size: 42,
    });
    const createMock = vi.fn().mockResolvedValue("rev-att");
    const ports = createMockPorts({
      uploadAttachment: uploadMock,
      create: createMock,
    });

    renderWithI18n(
      <NewReviewDialog
        open={true}
        onOpenChange={vi.fn()}
        ports={ports}
        defaultNoCode={true}
        defaultTaskId="task-sync-1"
        originSessionId="sess-origin"
        onCreated={vi.fn()}
      />,
    );

    // defaultNoCode 时不显示基线选择器
    await screen.findByTestId("new-review-title");
    expect(screen.queryByTestId("new-review-base")).toBeNull();
    // defaultTaskId 自动带入任务标题
    await waitFor(() => {
      expect(screen.getByTestId("new-review-title")).toHaveValue(
        "Implement review UI",
      );
    });

    // 上传附件
    const file = new File(["hello"], "report.md", { type: "text/markdown" });
    const input = screen.getByTestId("new-review-deliverable-input");
    fireEvent.change(input, { target: { files: [file] } });

    await waitFor(() => {
      expect(uploadMock).toHaveBeenCalledTimes(1);
    });
    await screen.findByText("report.md");

    fireEvent.click(screen.getByTestId("new-review-create"));
    await waitFor(() => {
      expect(createMock).toHaveBeenCalledWith(
        expect.objectContaining({
          code: undefined,
          originSessionId: "sess-origin",
          taskId: "task-sync-1",
          deliverables: [expect.objectContaining({ name: "report.md" })],
        }),
      );
    });
  });
});
