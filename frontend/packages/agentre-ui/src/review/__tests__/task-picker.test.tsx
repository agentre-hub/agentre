import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ReviewTaskPill } from "../task-picker";
import type { ReviewTaskOption } from "../types";
import { renderWithI18n } from "../__testing__/test-helpers";

const GROUPED_TASKS: ReviewTaskOption[] = [
  {
    id: "t-done",
    number: 4,
    title: "Done task",
    stage: "done",
    projectId: "proj-1",
  },
  {
    id: "t-review",
    number: 3,
    title: "Review task",
    stage: "review",
    projectId: "proj-1",
  },
  {
    id: "t-todo",
    number: 1,
    title: "Todo task",
    stage: "todo",
    projectId: "proj-1",
  },
  {
    id: "t-doing",
    number: 2,
    title: "Doing task",
    stage: "doing",
    projectId: "proj-1",
  },
];

describe("ReviewTaskPill", () => {
  it("Given tasks across board stages When opened Then groups options in board stage order with board labels", async () => {
    renderWithI18n(
      <ReviewTaskPill
        tasks={GROUPED_TASKS}
        projectId="proj-1"
        value={null}
        onChange={vi.fn()}
      />,
      { lng: "zh-CN" },
    );

    fireEvent.click(screen.getByTestId("new-review-task"));

    const groups = await screen.findAllByRole("group");
    expect(groups).toHaveLength(4);
    expect(groups.map((g) => g.getAttribute("data-stage"))).toEqual([
      "todo",
      "doing",
      "review",
      "done",
    ]);
    expect(groups[0]).toHaveTextContent("待办");
    expect(groups[1]).toHaveTextContent("进行中");
    expect(groups[2]).toHaveTextContent("待审");
    expect(groups[3]).toHaveTextContent("已完成");

    const options = screen.getAllByRole("option");
    expect(options.map((o) => o.getAttribute("data-testid"))).toEqual([
      "new-review-task-option-t-todo",
      "new-review-task-option-t-doing",
      "new-review-task-option-t-review",
      "new-review-task-option-t-done",
    ]);
  });

  it("Given popover is open When user presses ArrowDown, ArrowUp, Enter and Escape Then navigates and selects or closes", async () => {
    const onChange = vi.fn();
    renderWithI18n(
      <ReviewTaskPill
        tasks={GROUPED_TASKS}
        projectId="proj-1"
        value={null}
        onChange={onChange}
      />,
    );

    fireEvent.click(screen.getByTestId("new-review-task"));
    const search = await screen.findByRole("searchbox");

    // 初始高亮第 0 项 (t-todo)，下移两次到 t-review，上移一次回到 t-doing，回车选中。
    fireEvent.keyDown(search, { key: "ArrowDown" });
    fireEvent.keyDown(search, { key: "ArrowDown" });
    fireEvent.keyDown(search, { key: "ArrowUp" });
    expect(
      screen.getByTestId("new-review-task-option-t-doing"),
    ).toHaveAttribute("data-active", "true");

    fireEvent.keyDown(search, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith("t-doing");
    expect(screen.queryByRole("listbox")).not.toBeInTheDocument();

    // 再打开后按 Escape 关闭且不触发 onChange。
    fireEvent.click(screen.getByTestId("new-review-task"));
    const searchAgain = await screen.findByRole("searchbox");
    fireEvent.keyDown(searchAgain, { key: "Escape" });
    expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
    expect(onChange).toHaveBeenCalledTimes(1);
  });
});
