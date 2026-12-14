import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import * as React from "react";
import { describe, expect, it, vi } from "vitest";

import { ChatComposer, type ChatComposerHandle } from "./chat-composer";

describe("ChatComposer.insertText", () => {
  it("Given an empty composer, When insertText is called with source, Then it fills the text and shows the removable source hint", async () => {
    const user = userEvent.setup();
    const ref = React.createRef<ChatComposerHandle>();
    const onSubmit = vi.fn();

    render(<ChatComposer ref={ref} onSubmit={onSubmit} />);

    act(() => {
      ref.current!.insertText("Investigate LIN-42", { source: "Linear" });
    });

    const hint = await screen.findByTestId("composer-insert-source");
    expect(hint.textContent).toContain("Linear");
    expect(screen.getByText("Investigate LIN-42")).toBeDefined();

    // Dismiss button removes hint without clearing the text
    await user.click(
      screen.getByRole("button", { name: "Dismiss source hint" }),
    );
    expect(screen.queryByTestId("composer-insert-source")).toBeNull();
    expect(screen.getByText("Investigate LIN-42")).toBeDefined();
  });

  it("Given existing draft text, When insertText is called, Then it appends on a single newline rather than a blank line", async () => {
    const ref = React.createRef<ChatComposerHandle>();
    const onSubmit = vi.fn();

    render(<ChatComposer ref={ref} onSubmit={onSubmit} />);

    act(() => {
      ref.current!.restoreDraft("First line", []);
    });
    act(() => {
      ref.current!.insertText("Second line", { source: "Linear" });
    });

    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Send" }));

    expect(onSubmit).toHaveBeenCalledWith({ text: "First line\nSecond line" });
    // Hint disappears after send
    expect(screen.queryByTestId("composer-insert-source")).toBeNull();
  });

  it("Given an inserted source hint, When clearDraft is called, Then the hint disappears", async () => {
    const ref = React.createRef<ChatComposerHandle>();

    render(<ChatComposer ref={ref} onSubmit={vi.fn()} />);

    act(() => {
      ref.current!.insertText("From page", { source: "Linear" });
    });
    expect(await screen.findByTestId("composer-insert-source")).toBeDefined();

    act(() => {
      ref.current!.clearDraft();
    });
    expect(screen.queryByTestId("composer-insert-source")).toBeNull();
  });

  it("Given an inserted source hint, When the user empties the editor text, Then the hint disappears", async () => {
    const ref = React.createRef<ChatComposerHandle>();

    render(<ChatComposer ref={ref} onSubmit={vi.fn()} />);

    act(() => {
      ref.current!.insertText("From page", { source: "Linear" });
    });
    expect(await screen.findByTestId("composer-insert-source")).toBeDefined();

    act(() => {
      ref.current!.restoreDraft("", []);
    });
    expect(screen.queryByTestId("composer-insert-source")).toBeNull();
  });

  it("Given existing draft text, When appendDraft is called, Then it still joins with a blank line for existing callers", async () => {
    const ref = React.createRef<ChatComposerHandle>();
    const onSubmit = vi.fn();

    render(<ChatComposer ref={ref} onSubmit={onSubmit} />);

    act(() => {
      ref.current!.restoreDraft("First", []);
    });
    act(() => {
      ref.current!.appendDraft("Second");
    });

    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Send" }));

    expect(onSubmit).toHaveBeenCalledWith({ text: "First\n\nSecond" });
  });
});
