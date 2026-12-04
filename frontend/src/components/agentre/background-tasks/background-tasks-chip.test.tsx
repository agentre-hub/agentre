import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { PanelShownContext } from "../chat-panel/panel-shown";
import { BackgroundTasksChip } from "./background-tasks-chip";
import { BackgroundTasksPopoverContent } from "./background-tasks-popover";
import type { BackgroundTask, SessionProcess } from "./types";

// 任何用 vi.useFakeTimers() 的用例若断言抛错,真实计时器不会被恢复,会泄漏到
// 后续测试。统一在 afterEach 兜底恢复。
afterEach(() => {
  vi.useRealTimers();
});

const running: BackgroundTask = {
  toolUseId: "tu1",
  kind: "local_bash",
  description: "sleep 20",
  status: "running",
};

const completed: BackgroundTask = {
  toolUseId: "tu2",
  kind: "local_bash",
  description: "Explore repo",
  status: "completed",
};

const failed: BackgroundTask = {
  toolUseId: "tu3",
  kind: "local_bash",
  description: "build step",
  status: "failed",
};

const runningAgent: BackgroundTask = {
  toolUseId: "ag1",
  taskId: "a1",
  kind: "local_agent",
  description: "Trace the stream",
  status: "running",
  startedAt: 1700000000000,
  subagentType: "Explore",
  model: "claude-sonnet-4-5",
  toolUses: 12,
};

const chipButton = () =>
  screen.getByRole("button", { name: /background tasks/i });

const openChip = () => userEvent.click(chipButton());

// 悬停打开要等一小段延迟；「没开 / 已收起」要等过这段再看才算数。
// 靠真实时间等，一个用例就得真睡 300ms。
const pastHoverDelays = () =>
  act(() => new Promise((resolve) => setTimeout(resolve, 300)));

// 悬停开卡 / 收卡本来就是组件里的两个计时器（150ms 打开、120ms 收起）。把表盘拨快，
// 断言看到的仍是「延迟走完之后」的那一刻，还能顺带断言「延迟没到之前什么都没发生」。
// 假表盘下不能用 user-event 与 waitFor（它们自己的 async act 会等真实 setTimeout，
// 永远等不到），所以这类用例一律用 fireEvent 直接派发指针事件。
const advanceHoverTimers = () => act(() => vi.advanceTimersByTime(300));

describe("BackgroundTasksChip", () => {
  it("Given nothing is running but some tasks ended, When rendered, Then nothing is shown", () => {
    const { container } = render(
      <BackgroundTasksChip
        tasks={[completed, { ...failed, status: "canceled" }]}
      />,
    );
    expect(container).toBeEmptyDOMElement();
  });

  it("renders null when there are no tasks at all", () => {
    const { container } = render(<BackgroundTasksChip tasks={[]} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("Given a running task, When rendered, Then it is an icon-only button whose name carries the running count and a status dot", () => {
    render(<BackgroundTasksChip tasks={[running, completed]} />);
    const btn = screen.getByRole("button", {
      name: "Background tasks: 1 running",
    });
    expect(btn).toHaveTextContent("");
    expect(within(btn).getByTestId("background-tasks-dot")).toBeInTheDocument();
  });

  it("Given a running task, When rendered, Then the button is transparent until hovered and its dot breathes slowly unless motion is reduced", () => {
    render(<BackgroundTasksChip tasks={[running]} />);
    const btn = screen.getByRole("button", {
      name: "Background tasks: 1 running",
    });
    expect(btn).toHaveAttribute("data-variant", "ghost");
    expect(within(btn).getByTestId("background-tasks-dot")).toHaveClass(
      "animate-pulse",
      "motion-reduce:animate-none",
    );
  });

  it("Given several running tasks, When rendered, Then the accessible name counts only the running ones", () => {
    const running2: BackgroundTask = { ...running, toolUseId: "tu4" };
    render(<BackgroundTasksChip tasks={[running, running2, completed]} />);
    expect(
      screen.getByRole("button", { name: "Background tasks: 2 running" }),
    ).toBeInTheDocument();
  });

  it("Given a located task, When its row is clicked, Then the host is told which task and the popover closes", async () => {
    const onLocate = vi.fn();
    const task = { ...running, messageId: 42 };
    render(<BackgroundTasksChip tasks={[task]} onLocateTask={onLocate} />);
    await openChip();
    await userEvent.click(screen.getByRole("button", { name: /sleep 20/ }));
    expect(onLocate).toHaveBeenCalledTimes(1);
    expect(onLocate).toHaveBeenCalledWith(task);
    // 对话滚过去之后弹层不该还盖在上面。
    expect(screen.queryByText("sleep 20")).toBeNull();
  });
});

describe("BackgroundTasksChip — hovering shows the same panel as a click", () => {
  it("Given sub-agents and commands running, When the button is hovered, Then the click panel opens after a short delay — both sections and the ended row — and there is no separate peek card", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    render(
      <BackgroundTasksChip
        tasks={[runningAgent, running, completed, failed]}
      />,
    );
    fireEvent.pointerOver(chipButton());
    // 「一小段延迟」之后才开：还没到点之前什么都不该出现。
    expect(screen.queryByRole("region", { name: "Subagents" })).toBeNull();
    advanceHoverTimers();

    const agents = screen.getByRole("region", { name: "Subagents" });
    expect(within(agents).getByText("Trace the stream")).toBeInTheDocument();
    expect(
      within(screen.getByRole("region", { name: "Commands" })).getByText(
        "sleep 20",
      ),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /ended/i })).toHaveTextContent(
      "2",
    );
    expect(screen.queryByTestId("background-tasks-peek")).toBeNull();
  });

  it("Given focus is elsewhere, When the button is hovered open, Then the panel does not take focus", async () => {
    render(
      <>
        <button type="button">elsewhere</button>
        <BackgroundTasksChip tasks={[running]} />
      </>,
    );
    const elsewhere = screen.getByRole("button", { name: "elsewhere" });
    elsewhere.focus();

    await userEvent.hover(chipButton());
    await screen.findByRole("region", { name: "Commands" });

    expect(elsewhere).toHaveFocus();
  });

  it("Given the panel was hovered open, When the pointer leaves the button without entering the panel, Then the panel closes and focus is not moved", async () => {
    render(
      <>
        <button type="button">elsewhere</button>
        <BackgroundTasksChip tasks={[running]} />
      </>,
    );
    const elsewhere = screen.getByRole("button", { name: "elsewhere" });
    elsewhere.focus();
    await userEvent.hover(chipButton());
    await screen.findByRole("region", { name: "Commands" });

    await userEvent.unhover(chipButton());

    await waitFor(() =>
      expect(screen.queryByRole("region", { name: "Commands" })).toBeNull(),
    );
    expect(elsewhere).toHaveFocus();
  });

  it("Given the panel was hovered open, When the pointer moves from the button into the panel, Then it stays open; When it then leaves the panel, Then it closes", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    render(<BackgroundTasksChip tasks={[running]} />);
    fireEvent.pointerOver(chipButton());
    advanceHoverTimers();
    const region = screen.getByRole("region", { name: "Commands" });
    const panel = region.closest('[role="dialog"]') as HTMLElement;

    fireEvent.pointerOut(chipButton());
    fireEvent.pointerOver(panel);
    // 收起延迟过去了，指针实际上已经进了弹层：它不能关。
    advanceHoverTimers();
    expect(
      screen.getByRole("region", { name: "Commands" }),
    ).toBeInTheDocument();

    fireEvent.pointerOut(panel);
    advanceHoverTimers();
    expect(screen.queryByRole("region", { name: "Commands" })).toBeNull();
  });

  it("Given the pointer passes over the button only briefly, When it leaves before the delay, Then the panel never opens", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    render(<BackgroundTasksChip tasks={[running]} />);
    fireEvent.pointerOver(chipButton());
    fireEvent.pointerOut(chipButton());
    advanceHoverTimers();
    expect(screen.queryByRole("region", { name: "Commands" })).toBeNull();
  });

  it("Given the panel was hovered open, When the button is clicked, Then the panel is pinned and leaving no longer closes it", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    render(<BackgroundTasksChip tasks={[running]} />);
    fireEvent.pointerOver(chipButton());
    advanceHoverTimers();
    expect(
      screen.getByRole("region", { name: "Commands" }),
    ).toBeInTheDocument();

    fireEvent.click(chipButton());
    expect(
      screen.getByRole("region", { name: "Commands" }),
    ).toBeInTheDocument();
    fireEvent.pointerOut(chipButton());
    advanceHoverTimers();

    expect(
      screen.getByRole("region", { name: "Commands" }),
    ).toBeInTheDocument();
  });

  it("Given the panel was clicked open, When the pointer leaves, Then it stays; When the button is clicked again, Then it closes", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    render(<BackgroundTasksChip tasks={[running]} />);
    fireEvent.click(chipButton());
    expect(
      screen.getByRole("region", { name: "Commands" }),
    ).toBeInTheDocument();

    fireEvent.pointerOut(chipButton());
    advanceHoverTimers();
    expect(
      screen.getByRole("region", { name: "Commands" }),
    ).toBeInTheDocument();

    fireEvent.click(chipButton());
    expect(screen.queryByRole("region", { name: "Commands" })).toBeNull();
  });

  it("Given the panel was clicked open, When Escape is pressed, Then it closes", async () => {
    render(<BackgroundTasksChip tasks={[running]} />);
    await openChip();
    expect(
      screen.getByRole("region", { name: "Commands" }),
    ).toBeInTheDocument();

    await userEvent.keyboard("{Escape}");

    await waitFor(() =>
      expect(screen.queryByRole("region", { name: "Commands" })).toBeNull(),
    );
  });

  it("Given a keyboard user on the button, When Enter is pressed, Then the panel opens like a click and stays open", async () => {
    render(<BackgroundTasksChip tasks={[running]} />);
    await userEvent.tab();
    expect(chipButton()).toHaveFocus();

    await userEvent.keyboard("{Enter}");

    expect(
      await screen.findByRole("region", { name: "Commands" }),
    ).toBeInTheDocument();
    await pastHoverDelays();
    expect(
      screen.getByRole("region", { name: "Commands" }),
    ).toBeInTheDocument();
  });
});

describe("BackgroundTasksChip — host hides the panel", () => {
  const chip = (shown: boolean) => (
    <PanelShownContext.Provider value={shown}>
      <BackgroundTasksChip tasks={[running]} />
    </PanelShownContext.Provider>
  );

  // 面板被宿主用 CSS 藏起来（切 Tab / 离开对话页）时按钮仍挂载，Radix 收不到关闭
  // 信号；宿主经 PanelShownContext 告诉它，弹层要收起，回来时也不自己弹开。
  it("Given the panel was hovered open, When the host hides the panel holding the button, Then the panel closes", async () => {
    const { rerender } = render(chip(true));
    await userEvent.hover(chipButton());
    await screen.findByRole("region", { name: "Commands" });

    rerender(chip(false));

    expect(screen.queryByRole("region", { name: "Commands" })).toBeNull();
  });

  it("Given the popover is open, When the host hides the panel and later shows it again, Then the popover is gone and does not come back by itself", async () => {
    const { rerender } = render(chip(true));
    await openChip();
    expect(
      screen.getByRole("region", { name: "Commands" }),
    ).toBeInTheDocument();

    rerender(chip(false));
    expect(screen.queryByRole("region", { name: "Commands" })).toBeNull();

    rerender(chip(true));
    expect(screen.queryByRole("region", { name: "Commands" })).toBeNull();
  });

  // 指针刚移上按钮、悬停延迟还没走完就按快捷键切走：指针没动，收不到离开，
  // 延迟到点照样会打开——这时面板已藏起，弹层没有锚点，会漂在别的页面上。
  it("Given the pointer just entered the button, When the host hides the panel before the hover delay runs out, Then the panel neither opens nor surfaces when the panel returns", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const { rerender } = render(chip(true));
    fireEvent.pointerOver(chipButton());

    rerender(chip(false));
    advanceHoverTimers();
    expect(screen.queryByRole("region", { name: "Commands" })).toBeNull();

    rerender(chip(true));
    advanceHoverTimers();
    expect(screen.queryByRole("region", { name: "Commands" })).toBeNull();
  });
});

describe("BackgroundTasksChip — hover after the popover", () => {
  // 指针移上按钮后悬停打开要等一小段；在那之前就点开了弹层，迟到的「打开」
  // 不能记下来，否则弹层一关，它又从按钮底下冒出来盖在对话上。
  it("Given the popover was clicked open before the hover delay ran out, When a task is located and the popover closes, Then the panel does not reopen by itself", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const task = { ...running, messageId: 42 };
    render(<BackgroundTasksChip tasks={[task]} onLocateTask={vi.fn()} />);
    // 指针先移上按钮（悬停开卡计时器起跑），紧接着点击把弹层钉住 —— 那拍计时器
    // 若没被作废，弹层一关它又会从按钮底下把面板掀出来。
    fireEvent.pointerOver(chipButton());
    fireEvent.click(chipButton());
    expect(
      screen.getByRole("region", { name: "Commands" }),
    ).toBeInTheDocument();
    advanceHoverTimers();

    fireEvent.click(screen.getByRole("button", { name: /sleep 20/ }));
    expect(screen.queryByRole("region", { name: "Commands" })).toBeNull();
    advanceHoverTimers();

    expect(screen.queryByRole("region", { name: "Commands" })).toBeNull();
  });
});

describe("BackgroundTasksChip — hiding when nothing runs", () => {
  // 按钮只在有任务在跑时存在；最后一个任务在弹层开着时结束，按钮连同弹层一起消失。
  // 下一次有任务开跑时按钮回来，但弹层不能自己弹开——那次「开着」早已无人看见。
  it("Given the popover is open, When the last running task ends and a new one starts later, Then the button returns closed", async () => {
    const { rerender } = render(<BackgroundTasksChip tasks={[running]} />);
    await openChip();
    expect(
      screen.getByRole("region", { name: "Commands" }),
    ).toBeInTheDocument();

    const ended = { ...running, status: "completed" as const };
    rerender(<BackgroundTasksChip tasks={[ended]} />);
    expect(
      screen.queryByRole("button", { name: /background tasks/i }),
    ).toBeNull();

    rerender(
      <BackgroundTasksChip
        tasks={[
          ended,
          { ...running, toolUseId: "tu5", description: "sleep 30" },
        ]}
      />,
    );
    expect(
      screen.getByRole("button", { name: /background tasks/i }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Commands" })).toBeNull();
  });
});

describe("BackgroundTasksPopoverContent — running tasks are grouped by kind", () => {
  it("Given running subagents and commands, When shown, Then each kind has its own section with its running count", () => {
    render(
      <BackgroundTasksPopoverContent
        tasks={[
          runningAgent,
          { ...runningAgent, toolUseId: "ag2", description: "Reproduce it" },
          running,
        ]}
      />,
    );
    const agents = screen.getByRole("region", { name: "Subagents" });
    expect(within(agents).getByText("2 running")).toBeInTheDocument();
    expect(within(agents).getByText("Trace the stream")).toBeInTheDocument();
    expect(within(agents).getByText("Reproduce it")).toBeInTheDocument();
    expect(within(agents).queryByText("sleep 20")).toBeNull();

    const commands = screen.getByRole("region", { name: "Commands" });
    expect(within(commands).getByText("1 running")).toBeInTheDocument();
    expect(within(commands).getByText("sleep 20")).toBeInTheDocument();
  });

  it("Given only a running command, When shown, Then there is no subagent section", () => {
    render(<BackgroundTasksPopoverContent tasks={[running]} />);
    expect(screen.queryByRole("region", { name: "Subagents" })).toBeNull();
    expect(
      screen.getByRole("region", { name: "Commands" }),
    ).toBeInTheDocument();
  });
});

describe("BackgroundTasksPopoverContent — ended tasks sit behind one row", () => {
  it("Given running and ended tasks, When shown, Then ended tasks are counted on one row instead of listed", () => {
    render(
      <BackgroundTasksPopoverContent tasks={[running, completed, failed]} />,
    );
    expect(screen.getByText("sleep 20")).toBeInTheDocument();
    expect(screen.queryByText("Explore repo")).toBeNull();
    expect(screen.queryByText("build step")).toBeNull();
    expect(screen.getByRole("button", { name: /ended/i })).toHaveTextContent(
      "2",
    );
  });

  it("Given only running tasks, When shown, Then there is no ended row", () => {
    render(<BackgroundTasksPopoverContent tasks={[running]} />);
    expect(screen.queryByRole("button", { name: /ended/i })).toBeNull();
  });

  it("Given the ended row is opened, When shown, Then ended tasks are listed newest first and running ones are gone", async () => {
    render(
      <BackgroundTasksPopoverContent tasks={[running, completed, failed]} />,
    );
    await userEvent.click(screen.getByRole("button", { name: /ended/i }));
    expect(screen.queryByText("sleep 20")).toBeNull();
    const rows = screen.getAllByRole("listitem");
    // tasks 按发起顺序给进来;已结束页把最近的放最上面。
    expect(rows[0]).toHaveTextContent("build step");
    expect(rows[1]).toHaveTextContent("Explore repo");
  });

  it("Given the ended page, When Back is clicked, Then the running tasks are shown again", async () => {
    render(<BackgroundTasksPopoverContent tasks={[running, completed]} />);
    await userEvent.click(screen.getByRole("button", { name: /ended/i }));
    await userEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(screen.getByText("sleep 20")).toBeInTheDocument();
    expect(screen.queryByText("Explore repo")).toBeNull();
  });

  it("Given nothing is running, When shown, Then the ended tasks are listed straight away with no way back", () => {
    render(<BackgroundTasksPopoverContent tasks={[completed, failed]} />);
    expect(screen.getByText("Explore repo")).toBeInTheDocument();
    expect(screen.getByText("build step")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Back" })).toBeNull();
  });

  it("Given the ended page, When Clear is clicked, Then the host is asked to clear and the page falls back to the running tasks once they are gone", async () => {
    const onClear = vi.fn();
    const { rerender } = render(
      <BackgroundTasksPopoverContent
        tasks={[running, completed]}
        onClearCompleted={onClear}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: /ended/i }));
    await userEvent.click(screen.getByRole("button", { name: "Clear" }));
    expect(onClear).toHaveBeenCalledTimes(1);

    // 宿主清掉之后只剩运行中的:不能停在一张空的「已结束」页上。
    rerender(
      <BackgroundTasksPopoverContent
        tasks={[running]}
        onClearCompleted={onClear}
      />,
    );
    expect(screen.getByText("sleep 20")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Back" })).toBeNull();
  });

  it("Given the host cannot clear, When the ended page is shown, Then there is no Clear button", () => {
    render(<BackgroundTasksPopoverContent tasks={[completed]} />);
    expect(screen.queryByRole("button", { name: "Clear" })).toBeNull();
  });
});

describe("BackgroundTasksPopoverContent — what a row says", () => {
  it("Given a running subagent, When shown, Then the row gives its type, steps and short model name but not its task id", () => {
    render(<BackgroundTasksPopoverContent tasks={[runningAgent]} />);
    const row = screen.getByRole("listitem");
    expect(within(row).getByText("Explore")).toBeInTheDocument();
    expect(within(row).getByText("12 steps")).toBeInTheDocument();
    expect(within(row).getByText("sonnet-4-5")).toBeInTheDocument();
    expect(within(row).queryByTestId("task-id")).toBeNull();
  });

  it("Given a subagent that reported no type, model or step, When shown, Then the row falls back to the generic subagent label and shows nothing made up", () => {
    render(
      <BackgroundTasksPopoverContent
        tasks={[
          {
            toolUseId: "ag0",
            kind: "local_agent",
            description: "Explore repo",
            status: "running",
          },
        ]}
      />,
    );
    const row = screen.getByRole("listitem");
    expect(within(row).getByText("subagent")).toBeInTheDocument();
    expect(within(row).queryByText(/steps/)).toBeNull();
  });

  it("Given a background command, When shown, Then the row is labelled bash and keeps its task id", () => {
    render(
      <BackgroundTasksPopoverContent
        tasks={[{ ...running, taskId: "b3875slp0" }]}
      />,
    );
    const row = screen.getByRole("listitem");
    expect(within(row).getByText("bash")).toBeInTheDocument();
    expect(within(row).getByTestId("task-id")).toHaveTextContent("b3875slp0");
  });

  it("Given tasks in each state, When shown, Then every row states its status", async () => {
    render(
      <BackgroundTasksPopoverContent
        tasks={[
          running,
          completed,
          failed,
          { ...failed, toolUseId: "tu9", status: "canceled" },
        ]}
      />,
    );
    expect(
      within(screen.getByRole("listitem")).getByText("Running"),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /ended/i }));
    const [stopped, failedRow, done] = screen.getAllByRole("listitem");
    expect(within(stopped).getByText("Stopped")).toBeInTheDocument();
    expect(within(failedRow).getByText("Failed")).toBeInTheDocument();
    expect(within(done).getByText("Done")).toBeInTheDocument();
  });
});

describe("BackgroundTasksPopoverContent — locating a task in the conversation", () => {
  it("Given a task whose launching message is known, When its row is clicked, Then the host is asked to locate that task", async () => {
    const onLocate = vi.fn();
    const task = { ...running, messageId: 42 };
    render(
      <BackgroundTasksPopoverContent tasks={[task]} onLocateTask={onLocate} />,
    );
    await userEvent.click(screen.getByRole("button", { name: /sleep 20/ }));
    expect(onLocate).toHaveBeenCalledWith(task);
  });

  it("Given a task still inside the live turn (no message yet), When shown, Then its row is not a button", () => {
    render(
      <BackgroundTasksPopoverContent
        tasks={[running]}
        onLocateTask={vi.fn()}
      />,
    );
    expect(screen.getByText("sleep 20")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /sleep 20/ })).toBeNull();
  });

  it("Given the host cannot locate, When shown, Then the row is not a button even with a known message", () => {
    render(
      <BackgroundTasksPopoverContent tasks={[{ ...running, messageId: 42 }]} />,
    );
    expect(screen.queryByRole("button", { name: /sleep 20/ })).toBeNull();
  });
});

describe("BackgroundTasksPopoverContent — elapsed + summary", () => {
  it("shows elapsed for a running task with startedAt", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(1700000030000)); // 30s after startedAt

    const tasks: BackgroundTask[] = [
      {
        toolUseId: "tu-r",
        kind: "local_bash",
        description: "sleep 20",
        status: "running",
        startedAt: 1700000000000,
      },
    ];
    render(<BackgroundTasksPopoverContent tasks={tasks} />);
    // running 30s → "30s"
    expect(screen.getByTestId("elapsed")).toHaveTextContent("30s");
  });

  it("shows frozen durationMs for a completed bash task", () => {
    const tasks: BackgroundTask[] = [
      {
        toolUseId: "tu-c",
        kind: "local_bash",
        description: "Explore",
        status: "completed",
        durationMs: 4200,
      },
    ];
    render(<BackgroundTasksPopoverContent tasks={tasks} />);
    expect(screen.getByTestId("elapsed")).toHaveTextContent("4s");
  });

  it("shows summary text for a completed bash task", () => {
    const summary = 'Background command "sleep 20" completed (exit code 0)';
    const tasks: BackgroundTask[] = [
      {
        toolUseId: "tu-b",
        kind: "local_bash",
        description: "sleep 20",
        status: "completed",
        summary,
      },
    ];
    render(<BackgroundTasksPopoverContent tasks={tasks} />);
    expect(screen.getByText(summary)).toBeInTheDocument();
  });

  it("shows only the title for a subagent task, not its report body", () => {
    // subagent summary 是子代理的完整回报正文,会把弹层撑得很高 —— 只展示标题。
    const summary =
      "Verification complete. Working tree untouched (hashes unchanged).";
    const tasks: BackgroundTask[] = [
      {
        toolUseId: "tu-sa",
        kind: "local_agent",
        description: "Verify validator against spec criteria",
        status: "completed",
        summary,
      },
    ];
    render(<BackgroundTasksPopoverContent tasks={tasks} />);
    expect(
      screen.getByText("Verify validator against spec criteria"),
    ).toBeInTheDocument();
    expect(screen.queryByText(summary)).toBeNull();
  });

  it("does not show elapsed for a running task without startedAt", () => {
    const tasks: BackgroundTask[] = [
      {
        toolUseId: "tu-no-start",
        kind: "local_bash",
        description: "sleep 20",
        status: "running",
      },
    ];
    render(<BackgroundTasksPopoverContent tasks={tasks} />);
    expect(screen.queryByTestId("elapsed")).toBeNull();
  });

  it("does not show elapsed for a stopped task even when a duration was recorded", () => {
    render(
      <BackgroundTasksPopoverContent
        tasks={[
          {
            toolUseId: "tu-x",
            kind: "local_bash",
            description: "watch",
            status: "canceled",
            durationMs: 9000,
          },
        ]}
      />,
    );
    expect(screen.queryByTestId("elapsed")).toBeNull();
  });

  it("does not show summary when summary is absent", () => {
    const tasks: BackgroundTask[] = [
      {
        toolUseId: "tu-no-summary",
        kind: "local_bash",
        description: "run",
        status: "completed",
      },
    ];
    render(<BackgroundTasksPopoverContent tasks={tasks} />);
    // No extra text beyond what's expected
    expect(screen.queryByText(/exit code/)).toBeNull();
  });

  it("formats minute-range frozen durationMs as m ss", () => {
    const tasks: BackgroundTask[] = [
      {
        toolUseId: "tu-min",
        kind: "local_bash",
        description: "task",
        status: "completed",
        durationMs: 185_000, // 3m 05s
      },
    ];
    render(<BackgroundTasksPopoverContent tasks={tasks} />);
    expect(screen.getByTestId("elapsed")).toHaveTextContent("3m 05s");
  });

  it("formats hour-range frozen durationMs as h mm", () => {
    const tasks: BackgroundTask[] = [
      {
        toolUseId: "tu-hr",
        kind: "local_bash",
        description: "task",
        status: "completed",
        durationMs: 3_720_000, // 1h 02m
      },
    ];
    render(<BackgroundTasksPopoverContent tasks={tasks} />);
    expect(screen.getByTestId("elapsed")).toHaveTextContent("1h 02m");
  });
});

describe("BackgroundTasksPopoverContent — stop button", () => {
  it("renders a Stop button for a running task with taskId and calls onStopTask", async () => {
    const onStop = vi.fn();
    const task: BackgroundTask = {
      toolUseId: "tu-r",
      taskId: "b0",
      kind: "local_bash",
      description: "sleep 20",
      status: "running",
    };
    render(
      <BackgroundTasksPopoverContent tasks={[task]} onStopTask={onStop} />,
    );
    await userEvent.click(screen.getByRole("button", { name: /停止|stop/i }));
    expect(onStop).toHaveBeenCalledTimes(1);
    expect(onStop).toHaveBeenCalledWith(task);
  });

  it("Given a located running task, When Stop is clicked, Then the task is stopped without also jumping to it", async () => {
    const onStop = vi.fn();
    const onLocate = vi.fn();
    render(
      <BackgroundTasksPopoverContent
        tasks={[{ ...running, taskId: "b0", messageId: 42 }]}
        onStopTask={onStop}
        onLocateTask={onLocate}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: "Stop" }));
    expect(onStop).toHaveBeenCalledTimes(1);
    expect(onLocate).not.toHaveBeenCalled();
  });

  it("does not render Stop when the running task has no taskId", () => {
    const onStop = vi.fn();
    render(
      <BackgroundTasksPopoverContent
        tasks={[
          {
            toolUseId: "tu-r",
            kind: "local_bash",
            description: "sleep 20",
            status: "running",
          },
        ]}
        onStopTask={onStop}
      />,
    );
    expect(screen.queryByRole("button", { name: /停止|stop/i })).toBeNull();
  });

  it("does not render Stop when onStopTask is absent", () => {
    render(
      <BackgroundTasksPopoverContent
        tasks={[
          {
            toolUseId: "tu-r",
            taskId: "b0",
            kind: "local_bash",
            description: "sleep 20",
            status: "running",
          },
        ]}
      />,
    );
    expect(screen.queryByRole("button", { name: /停止|stop/i })).toBeNull();
  });
});

describe("BackgroundTasksChip processes", () => {
  const proc: SessionProcess = {
    pid: 1,
    command: "vite",
    ports: [5391],
    startedAt: 1700000000000,
  };

  it("Given no running task but a live process, When rendered, Then the button shows and its name carries both counts", () => {
    render(<BackgroundTasksChip tasks={[completed]} processes={[proc]} />);
    expect(
      screen.getByRole("button", {
        name: "Background tasks: 0 running, 1 processes",
      }),
    ).toBeInTheDocument();
  });

  it("Given a running task and processes, When rendered, Then the name reports both counts", () => {
    render(<BackgroundTasksChip tasks={[running]} processes={[proc, proc]} />);
    expect(
      screen.getByRole("button", {
        name: "Background tasks: 1 running, 2 processes",
      }),
    ).toBeInTheDocument();
  });

  it("Given neither tasks nor processes, When rendered, Then nothing is shown", () => {
    const { container } = render(
      <BackgroundTasksChip tasks={[completed]} processes={[]} />,
    );
    expect(container).toBeEmptyDOMElement();
  });

  it("Given a process-only chip, When opened, Then the popover shows the processes section and onOpenChange fires true then false", async () => {
    const onOpenChange = vi.fn();
    render(
      <BackgroundTasksChip
        tasks={[]}
        processes={[proc]}
        onOpenChange={onOpenChange}
      />,
    );
    await openChip();
    await screen.findByRole("region", { name: "Processes & ports" });
    expect(onOpenChange).toHaveBeenLastCalledWith(true);
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(onOpenChange).toHaveBeenLastCalledWith(false));
  });

  it("Given a process-only chip, When its stop button is clicked and confirmed, Then onKillProcess receives the process", async () => {
    const onKill = vi.fn();
    render(
      <BackgroundTasksChip
        tasks={[]}
        processes={[proc]}
        onKillProcess={onKill}
      />,
    );
    await openChip();
    const button = await screen.findByRole("button", { name: "Stop process" });
    await userEvent.click(button);
    expect(onKill).not.toHaveBeenCalled();
    await userEvent.click(button);
    expect(onKill).toHaveBeenCalledWith(proc);
  });
});

// 异步 agrctl 卡的停止键由芯片原样转交给 onStopSession(行上没有 CLI taskId)。
describe("BackgroundTasksChip — async agrctl stop", () => {
  it("Given a running async task, When the popover is opened with onStopSession, Then the row stops the child session", async () => {
    const onStopSession = vi.fn();
    const asyncTask: BackgroundTask = {
      toolUseId: "tu-async",
      kind: "agrctl_async",
      description: "map the repo",
      status: "running",
      subagentType: "Explore",
      childSessionId: 5343,
    };
    render(
      <PanelShownContext.Provider value={true}>
        <BackgroundTasksChip
          tasks={[asyncTask]}
          onStopSession={onStopSession}
        />
      </PanelShownContext.Provider>,
    );
    await openChip();
    await userEvent.click(screen.getByRole("button", { name: "Stop" }));
    expect(onStopSession).toHaveBeenCalledWith(asyncTask);
  });
});
