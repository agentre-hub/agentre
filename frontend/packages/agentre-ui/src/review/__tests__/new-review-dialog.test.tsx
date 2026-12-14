import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { NewReviewDialog } from "../new-review-dialog";
import { createMockPorts, renderWithI18n } from "../__testing__/test-helpers";

describe("NewReviewDialog", () => {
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
          source: "feat/review-ui",
          base: "main",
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
});
