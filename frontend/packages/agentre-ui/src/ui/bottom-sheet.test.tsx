import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import * as React from "react";
import { describe, expect, it } from "vitest";

import { BottomSheet } from "./bottom-sheet";

function Host({ onPick }: { onPick?: () => void }) {
  const [open, setOpen] = React.useState(false);
  return (
    <>
      <textarea aria-label="Message" />
      <BottomSheet
        open={open}
        onOpenChange={setOpen}
        title="Pick one"
        trigger={<button type="button">Open</button>}
      >
        <input aria-label="Search" />
        <button
          type="button"
          onClick={() => {
            onPick?.();
            setOpen(false);
          }}
        >
          Choice
        </button>
      </BottomSheet>
    </>
  );
}

describe("BottomSheet", () => {
  it("Given a closed sheet, When the trigger is tapped, Then a titled dialog opens and no text field takes the focus", async () => {
    const user = userEvent.setup();
    render(<Host />);
    await user.click(screen.getByRole("button", { name: "Open" }));
    expect(
      await screen.findByRole("dialog", { name: "Pick one" }),
    ).toBeInTheDocument();
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(screen.getByLabelText("Search")).not.toHaveFocus();
  });

  it("Given an open sheet, When Escape is pressed, Then it closes and the focus returns to the trigger", async () => {
    const user = userEvent.setup();
    render(<Host />);
    await user.click(screen.getByRole("button", { name: "Open" }));
    await screen.findByRole("dialog");
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Open" })).toHaveFocus(),
    );
  });

  // 打开着的对话框会把焦点抢回来：宿主在选中的那一刻要求的焦点，收起后要兑现。
  it("Given a choice whose handler focuses the editor, When it closes, Then the editor has the focus", async () => {
    const user = userEvent.setup();
    render(<Host onPick={() => screen.getByLabelText("Message").focus()} />);
    await user.click(screen.getByRole("button", { name: "Open" }));
    await user.click(await screen.findByRole("button", { name: "Choice" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() => expect(screen.getByLabelText("Message")).toHaveFocus());
  });
});
