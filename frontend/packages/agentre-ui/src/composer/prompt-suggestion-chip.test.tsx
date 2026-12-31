import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ChatComposer } from "./chat-composer";

describe("ChatComposer prompt suggestion (chip + conservative Tab)", () => {
  it("renders floating suggestion chip above composer when idle and empty", () => {
    render(
      <ChatComposer
        promptSuggestion="Run unit tests and check race detector"
        onDismissPromptSuggestion={vi.fn()}
        onSubmit={vi.fn()}
      />,
    );

    const chip = screen.getByTestId("prompt-suggestion-chip");
    expect(chip).toBeInTheDocument();
    expect(chip).toHaveTextContent("Run unit tests and check race detector");
    expect(chip).toHaveTextContent("Tab");
  });

  it("hides suggestion chip when running, sending, or editing", () => {
    const { rerender } = render(
      <ChatComposer
        promptSuggestion="Run tests"
        running
        onDismissPromptSuggestion={vi.fn()}
        onSubmit={vi.fn()}
      />,
    );
    expect(
      screen.queryByTestId("prompt-suggestion-chip"),
    ).not.toBeInTheDocument();

    rerender(
      <ChatComposer
        promptSuggestion="Run tests"
        sending
        onDismissPromptSuggestion={vi.fn()}
        onSubmit={vi.fn()}
      />,
    );
    expect(
      screen.queryByTestId("prompt-suggestion-chip"),
    ).not.toBeInTheDocument();

    rerender(
      <ChatComposer
        promptSuggestion="Run tests"
        editing
        onDismissPromptSuggestion={vi.fn()}
        onSubmit={vi.fn()}
      />,
    );
    expect(
      screen.queryByTestId("prompt-suggestion-chip"),
    ).not.toBeInTheDocument();
  });

  it("fills editor on chip click and calls dismiss without submitting", async () => {
    const onSubmit = vi.fn();
    const onDismiss = vi.fn();

    render(
      <ChatComposer
        promptSuggestion="Check the failing test"
        onDismissPromptSuggestion={onDismiss}
        onSubmit={onSubmit}
      />,
    );

    fireEvent.click(screen.getByTestId("prompt-suggestion-accept"));

    expect(onDismiss).toHaveBeenCalledTimes(1);
    expect(onSubmit).not.toHaveBeenCalled();
    await waitFor(() => {
      const editor = document.querySelector("[contenteditable='true']");
      expect(editor?.textContent).toContain("Check the failing test");
    });
  });

  it("accepts suggestion conservatively on Tab without submitting, and never submits on empty Enter", async () => {
    const onSubmit = vi.fn();
    const onDismiss = vi.fn();

    const { container } = render(
      <ChatComposer
        promptSuggestion="Add regression test"
        onDismissPromptSuggestion={onDismiss}
        onSubmit={onSubmit}
      />,
    );

    const form = container.querySelector("form")!;
    // Empty Enter must NOT send the suggestion in conservative mode.
    fireEvent.keyDown(form, { key: "Enter" });
    expect(onSubmit).not.toHaveBeenCalled();
    expect(onDismiss).not.toHaveBeenCalled();

    // Tab accepts into editor without submitting.
    fireEvent.keyDown(form, { key: "Tab" });
    expect(onDismiss).toHaveBeenCalledTimes(1);
    expect(onSubmit).not.toHaveBeenCalled();
    await waitFor(() => {
      const editor = document.querySelector("[contenteditable='true']");
      expect(editor?.textContent).toContain("Add regression test");
    });
  });

  it("dismisses suggestion on dismiss button click without filling editor", () => {
    const onDismiss = vi.fn();

    render(
      <ChatComposer
        promptSuggestion="Run lint"
        onDismissPromptSuggestion={onDismiss}
        onSubmit={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByTestId("prompt-suggestion-dismiss"));
    expect(onDismiss).toHaveBeenCalledTimes(1);
    const editor = document.querySelector("[contenteditable='true']");
    expect(editor?.textContent ?? "").toBe("");
  });

  it("uses touch fill label instead of Tab badge in touch inputMode", () => {
    render(
      <ChatComposer
        inputMode="touch"
        promptSuggestion="Deploy to dev"
        onDismissPromptSuggestion={vi.fn()}
        onSubmit={vi.fn()}
      />,
    );

    const chip = screen.getByTestId("prompt-suggestion-chip");
    expect(chip).not.toHaveTextContent("Tab");
  });
});
