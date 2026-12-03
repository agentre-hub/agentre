import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { PickerTrigger } from "../../engine/model-target-picker/picker-trigger";
import { TaskFormShell } from "../task-form";
import { TASK_PILL_CLASS } from "../task-form-pills";
import { initialTaskFormValue } from "../use-task-form";
import type {
  DevicePort,
  EngineProfilePort,
  ModelTargetPort,
} from "../exec-ports";
import type { LabelUsageView, TaskFormValue } from "../query-types";

const LABELS: LabelUsageView[] = [
  { id: 1, name: "bug", tone: "red", usageCount: 3 },
  { id: 2, name: "docs", tone: "gray", usageCount: 1 },
];

const PROJECTS = [
  { id: 1, name: "alpha", depth: 0, unfinished: 2 },
  { id: 2, name: "beta", depth: 1, unfinished: 1 },
];

const AGENTS = [
  { id: 5, name: "Ada", color: "agent-1" },
  { id: 6, name: "Bob", color: "agent-2" },
];

function renderForm(
  over: Partial<React.ComponentProps<typeof TaskFormShell>> = {},
) {
  const onSave = vi.fn().mockResolvedValue(undefined);
  const onClose = vi.fn();
  const onDelete = vi.fn();
  const enginePort = vi.fn<EngineProfilePort>(() => (
    <button type="button" data-testid="engine-pill">
      Standard
    </button>
  ));
  const devicePort = vi.fn<DevicePort>(() => (
    <button type="button" data-testid="device-pill">
      local
    </button>
  ));
  const modelTargetPort = vi.fn<ModelTargetPort>(() => (
    <button type="button" data-testid="model-pill">
      opus
    </button>
  ));

  render(
    <TaskFormShell
      initial={initialTaskFormValue({
        stage: "review",
        scope: { kind: "project", projectId: 2 },
      })}
      projects={PROJECTS}
      labels={LABELS}
      agentOptions={AGENTS}
      enginePort={enginePort}
      devicePort={devicePort}
      modelTargetPort={modelTargetPort}
      onSave={onSave}
      onClose={onClose}
      onDelete={onDelete}
      {...over}
    />,
  );

  return {
    onSave,
    onClose,
    onDelete,
    enginePort,
    devicePort,
    modelTargetPort,
  };
}

describe("默认值跟随上下文", () => {
  it("Given the + of a column and a project scope, When the form opens, Then stage comes from the column and the project from the scope", () => {
    expect(
      initialTaskFormValue({
        stage: "doing",
        scope: { kind: "project", projectId: 4 },
      }),
    ).toMatchObject({ stage: "doing", projectId: 4 });
  });

  it("Given a scope that is not a single project, When the form opens, Then the task starts unassigned in the todo column", () => {
    expect(initialTaskFormValue({ scope: { kind: "all" } })).toMatchObject({
      stage: "todo",
      projectId: null,
    });
    expect(
      initialTaskFormValue({ scope: { kind: "unassigned" } }).projectId,
    ).toBeNull();
  });

  it("Given an existing task, When the form opens, Then its own values win over the context", () => {
    const issue: Partial<TaskFormValue> = {
      id: 12,
      title: "t",
      stage: "done",
      projectId: 1,
    };

    expect(
      initialTaskFormValue({ issue, stage: "todo", scope: { kind: "all" } }),
    ).toMatchObject({ id: 12, stage: "done", projectId: 1 });
  });
});

describe("表单外壳", () => {
  it("Given a new task, When the header renders, Then it is a breadcrumb of project › 新建任务", () => {
    renderForm();

    expect(screen.getByTestId("task-form-breadcrumb")).toHaveTextContent(
      "beta",
    );
    expect(screen.getByTestId("task-form-breadcrumb")).toHaveTextContent(
      "New task",
    );
  });

  it("Given an existing task, When the header renders, Then the second crumb is its number and the updated time shows", () => {
    renderForm({
      initial: initialTaskFormValue({
        issue: { id: 12, title: "t", projectId: 1, updatedAt: Date.now() },
      }),
    });

    expect(screen.getByTestId("task-form-breadcrumb")).toHaveTextContent("#12");
    expect(screen.getByTestId("task-form-updated")).toBeInTheDocument();
  });

  it("Given the body, When it renders, Then title and description carry no input frame and are told apart by size", () => {
    renderForm();

    const title = screen.getByTestId("task-title");
    const description = screen.getByTestId("task-description");

    expect(title).toHaveAttribute("data-variant", "inline");
    expect(description).toHaveAttribute("data-variant", "inline");
    for (const field of [title, description]) {
      const tokens = field.className.split(/\s+/);
      expect(tokens).not.toContain("border-0");
      expect(tokens).not.toContain("shadow-none");
      expect(tokens).not.toContain("focus-visible:ring-0");
    }
    expect(title.className).toContain("text-base");
    expect(description.className).toContain("text-sm");
  });

  it("Given the form, When it renders, Then header and footer carry no separator line", () => {
    renderForm();

    expect(document.body.innerHTML).not.toMatch(/(?<![:\w-])border-[tb]\b/);
  });

  it("Given the property pills, When they render, Then whitespace, not a drawn line, separates them from the execution pills", () => {
    renderForm();

    const row = screen.getByTestId("task-form-pills");
    const gap = within(row).getByTestId("task-pill-gap");
    expect(gap.className).not.toMatch(/(?<![:\w-])bg-/);
    expect(gap.className).not.toMatch(/(?<![:\w-])border/);
    expect(gap.className).toMatch(/(?<![:\w-])w-[1-9]/);
  });

  it("Given no title, When submit is pressed, Then it does not save", async () => {
    const user = userEvent.setup();
    const { onSave } = renderForm();

    await user.click(screen.getByTestId("task-form-submit"));

    expect(onSave).not.toHaveBeenCalled();
  });
});

describe("阶段与项目两颗属性 pill", () => {
  it.each([
    ["review" as const, "text-status-waiting"],
    ["done" as const, "text-status-running"],
  ])(
    "Given a task in %s, When the stage pill renders, Then its mark keeps the status fill color",
    (stage, fill) => {
      // 阶段记号是图形不是字：留在饱和的填充色上，`-text` 角色只给要读的字
      // （docs/design.md §3.5）。pill 里的阶段名本来就是中性色。
      renderForm({
        initial: initialTaskFormValue({
          issue: { id: 12, title: "t", stage, projectId: 1 },
        }),
      });

      const mark = screen.getByTestId("task-pill-stage").querySelector("svg");

      expect(mark).toHaveClass(fill);
      expect(mark).not.toHaveClass(`${fill}-text`);
    },
  );

  it("Given an existing task, When its stage pill is used, Then the stage is still editable", async () => {
    const user = userEvent.setup();
    const { onSave } = renderForm({
      initial: initialTaskFormValue({
        issue: { id: 12, title: "t", stage: "todo", projectId: 1 },
      }),
    });

    await user.click(screen.getByTestId("task-pill-stage"));
    await user.click(screen.getByTestId("task-stage-doing"));
    await user.click(screen.getByTestId("task-form-submit"));

    expect(onSave).toHaveBeenCalledWith(
      expect.objectContaining({ id: 12, stage: "doing" }),
    );
  });

  it("Given a project on the task, When the pill's × is used, Then it goes back to 未归属", async () => {
    const user = userEvent.setup();
    const { onSave } = renderForm({
      initial: initialTaskFormValue({
        issue: { id: 12, title: "t", projectId: 1 },
      }),
    });

    await user.click(screen.getByTestId("task-pill-project-clear"));
    await user.click(screen.getByTestId("task-form-submit"));

    expect(onSave).toHaveBeenCalledWith(
      expect.objectContaining({ projectId: null }),
    );
  });
});

describe("执行归属：Agent · 引擎配置 · 设备 · 模型", () => {
  it("Given an existing task, When the form opens, Then its engine profile and device come along", () => {
    expect(
      initialTaskFormValue({
        issue: { title: "t", engineProfileId: 3, deviceFingerprint: "fp-box" },
      }),
    ).toMatchObject({ engineProfileId: 3, deviceFingerprint: "fp-box" });
    expect(initialTaskFormValue({})).toMatchObject({
      engineProfileId: null,
      deviceFingerprint: "",
    });
  });

  it("Given no agent yet, When the row renders, Then engine, device and model are disabled and the host is never asked to resolve them", () => {
    const { enginePort, devicePort, modelTargetPort } = renderForm();

    expect(screen.getByTestId("engine-pill")).toBeDisabled();
    expect(screen.getByTestId("device-pill")).toBeDisabled();
    expect(screen.getByTestId("model-pill")).toBeDisabled();
    expect(enginePort).not.toHaveBeenCalled();
    expect(devicePort).not.toHaveBeenCalled();
    expect(modelTargetPort).not.toHaveBeenCalled();
  });

  it("Given an agent is chosen, When the row renders, Then every port gets the shared pill shape and the resolving context including the task's engine profile", async () => {
    const user = userEvent.setup();
    const { enginePort, devicePort, modelTargetPort } = renderForm({
      initial: initialTaskFormValue({
        issue: { title: "t", projectId: 2, engineProfileId: 3 },
      }),
    });

    await user.click(screen.getByTestId("task-pill-agent"));
    await user.click(screen.getByTestId("task-agent-5"));

    await waitFor(() => expect(enginePort).toHaveBeenCalled());
    expect(enginePort).toHaveBeenLastCalledWith(
      expect.objectContaining({ agentId: 5, projectId: 2 }),
    );
    expect(enginePort.mock.calls.at(-1)?.[0].className).toContain(
      "rounded-full",
    );
    // 换了 Agent，上一位的引擎配置与设备不再成立：交给端口的是清空后的值。
    expect(devicePort).toHaveBeenLastCalledWith(
      expect.objectContaining({ agentId: 5, engineProfileId: null }),
    );
    expect(modelTargetPort).toHaveBeenLastCalledWith(
      expect.objectContaining({ agentId: 5, engineProfileId: null }),
    );
  });

  it("Given a save in flight, When the ports are asked again, Then engine, device and model are locked too, not just the agent", async () => {
    const user = userEvent.setup();
    let release = () => {};
    const { enginePort, devicePort, modelTargetPort } = renderForm({
      initial: initialTaskFormValue({ issue: { title: "t" } }),
      onSave: vi.fn(
        () =>
          new Promise<void>((resolve) => {
            release = resolve;
          }),
      ),
    });

    await user.click(screen.getByTestId("task-pill-agent"));
    await user.click(screen.getByTestId("task-agent-5"));
    await waitFor(() => expect(enginePort).toHaveBeenCalled());
    await user.click(screen.getByTestId("task-form-submit"));

    await waitFor(() =>
      expect(enginePort).toHaveBeenLastCalledWith(
        expect.objectContaining({ disabled: true }),
      ),
    );
    expect(devicePort).toHaveBeenLastCalledWith(
      expect.objectContaining({ disabled: true }),
    );
    expect(modelTargetPort).toHaveBeenLastCalledWith(
      expect.objectContaining({ disabled: true }),
    );

    release();
    await waitFor(() =>
      expect(screen.getByTestId("task-form-submit")).not.toBeDisabled(),
    );
  });

  it("Given the shared pill shape reaches ModelTargetPicker's own trigger, When the two class strings merge, Then the picker's full-width filled box loses to the pill", () => {
    render(
      <PickerTrigger
        open={false}
        disabled={false}
        invalid={false}
        compact
        selectedLabel="opus"
        triggerText="opus"
        testId="merged-trigger"
        className={TASK_PILL_CLASS}
      />,
    );

    // 三颗触发器统一成同一形状：模型那一颗自带 `w-full` / `justify-between` /
    // `bg-input-bg`，留着它们就是「三颗三个样子」那个被否掉的做法。
    const trigger = screen.getByTestId("merged-trigger");
    expect(trigger.className).not.toContain("w-full");
    expect(trigger.className).not.toContain("justify-between");
    expect(trigger.className).not.toContain("bg-input-bg");
    expect(trigger.className).toContain("rounded-full");
  });
});

describe("提交", () => {
  it("Given a failing save, When it comes back, Then the error block sits directly above the submit button", async () => {
    const user = userEvent.setup();
    renderForm({
      initial: initialTaskFormValue({ issue: { title: "t" } }),
      onSave: vi.fn().mockRejectedValue(new Error("没存上")),
    });

    await user.click(screen.getByTestId("task-form-submit"));

    const error = await screen.findByTestId("task-form-error");
    const footer = screen.getByTestId("task-form-footer");
    const submit = screen.getByTestId("task-form-submit");

    expect(error).toHaveTextContent("没存上");
    expect(footer.firstElementChild).toBe(error);
    expect(footer.contains(submit)).toBe(true);
    expect(screen.getByTestId("task-form-body").contains(error)).toBe(false);
  });

  it("Given a save in flight, When it has not come back, Then the button spins and the fields are readable but not editable", async () => {
    const user = userEvent.setup();
    let release = () => {};
    renderForm({
      initial: initialTaskFormValue({ issue: { title: "t" } }),
      onSave: vi.fn(
        () =>
          new Promise<void>((resolve) => {
            release = resolve;
          }),
      ),
    });

    await user.click(screen.getByTestId("task-form-submit"));

    expect(screen.getByTestId("task-form-submit")).toBeDisabled();
    expect(
      within(screen.getByTestId("task-form-submit")).getByRole("status"),
    ).toBeInTheDocument();
    expect(screen.getByTestId("task-title")).toHaveAttribute("readonly");

    release();
    await waitFor(() =>
      expect(screen.getByTestId("task-form-submit")).not.toBeDisabled(),
    );
  });
});

// 标签是任务表单上真正会被改的那一段，此前一条覆盖都没有：把选项按钮的 onChange
// 改成空函数、或者把 chosen 过滤在错的那一边，整套用例都照样绿。
describe("表单上的标签", () => {
  it("Given a label picked and one dropped, When the task is saved, Then only the remaining label travels", async () => {
    const user = userEvent.setup();
    const { onSave } = renderForm();

    await user.type(screen.getByTestId("task-title"), "接超时告警");

    await user.click(screen.getByTestId("task-label-add"));
    await user.click(screen.getByTestId("task-label-option-1"));
    await user.click(screen.getByTestId("task-label-option-2"));
    expect(screen.getByTestId("task-label-1")).toHaveTextContent("bug");
    expect(screen.getByTestId("task-label-2")).toHaveTextContent("docs");

    // 摘掉第一颗：留下来的那一颗才是保存时该带走的。
    await user.click(screen.getByTestId("task-label-remove-1"));
    expect(screen.queryByTestId("task-label-1")).toBeNull();

    await user.click(screen.getByTestId("task-form-submit"));

    await waitFor(() => expect(onSave).toHaveBeenCalled());
    expect(onSave.mock.calls.at(-1)?.[0]).toMatchObject({ labelIds: [2] });
  });

  it("Given a label already on the task, When the picker opens, Then that option reads as pressed", async () => {
    const user = userEvent.setup();
    renderForm({
      initial: initialTaskFormValue({
        issue: { labelIds: [2] },
        scope: { kind: "all" },
      }),
    });

    await user.click(screen.getByTestId("task-label-add"));

    expect(screen.getByTestId("task-label-option-2")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(screen.getByTestId("task-label-option-1")).toHaveAttribute(
      "aria-pressed",
      "false",
    );
  });

  it("Given a label on the task, When its remove key takes keyboard focus, Then it is revealed and draws the shared outline", () => {
    // 这颗 × 平时是透明的。键盘走到它身上时只把它显出来还不够——一枚 12px 的
    // 字形出现在标签里，看不出焦点就在它身上；去掉 outline 更是把唯一的环也抹了。
    renderForm({
      initial: initialTaskFormValue({
        issue: { labelIds: [2] },
        scope: { kind: "all" },
      }),
    });

    const remove = screen.getByTestId("task-label-remove-2");

    expect(remove).toHaveClass(
      "focus-visible:opacity-100",
      "focus-visible:focus-outline",
    );
    expect(remove).not.toHaveClass("focus-visible:outline-none");
  });
});

describe("整页档 page", () => {
  it("Given page mode, When it renders, Then the header carries close, breadcrumb, more and save, and no footer row remains", () => {
    renderForm({
      page: true,
      initial: { ...initialTaskFormValue({ scope: { kind: "all" } }), id: 7 },
    });

    const header = screen.getByRole("banner");
    expect(within(header).getByTestId("task-form-close")).toBeInTheDocument();
    expect(
      within(header).getByTestId("task-form-breadcrumb"),
    ).toBeInTheDocument();
    expect(within(header).getByTestId("task-form-more")).toBeInTheDocument();
    expect(within(header).getByTestId("task-form-submit")).toBeInTheDocument();
    expect(screen.queryByTestId("task-form-footer")).not.toBeInTheDocument();
    expect(screen.queryByTestId("task-form-cancel")).not.toBeInTheDocument();
  });

  it("Given page mode, When the title is filled and save is pressed in the header, Then onSave runs with the same value", async () => {
    const user = userEvent.setup();
    const { onSave } = renderForm({ page: true });

    await user.type(screen.getByTestId("task-title"), "ship it");
    await user.click(screen.getByTestId("task-form-submit"));

    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith(
        expect.objectContaining({ title: "ship it" }),
      ),
    );
  });

  it("Given page mode, When it renders, Then title and description are at least 16px, the pill row wraps and every pill has a 44px hit area", () => {
    renderForm({ page: true });

    expect(screen.getByTestId("task-title").className).toMatch(
      /text-(base|lg|xl)/,
    );
    expect(screen.getByTestId("task-description").className).toMatch(
      /text-(base|lg)/,
    );
    const pills = screen.getByTestId("task-form-pills");
    expect(pills.className).toContain("flex-wrap");
    // 视觉 32px（与对话首页筛选 chip 同一套），透明 ::before 上下各 6px 撑回 44px；
    // 两行之间 12px，上下两行的命中区不叠。
    expect(pills.className).toContain(
      "[&_button:not([data-testid^=task-label-remove])]:h-8",
    );
    expect(pills.className).toContain(
      "[&_button:not([data-testid^=task-label-remove])]:before:-inset-y-1.5",
    );
    expect(pills.className).toContain("gap-y-3");
    expect(pills.className).not.toContain(
      "[&_button:not([data-testid^=task-label-remove])]:min-h-11",
    );
  });

  it("Given page mode and a label on the task, When it renders, Then the label is 24px and its remove key is always shown with a 44px hit area", () => {
    renderForm({
      page: true,
      initial: initialTaskFormValue({
        issue: { labelIds: [2] },
        scope: { kind: "all" },
      }),
    });
    expect(screen.getByTestId("task-label-2")).toHaveClass("h-6");
    const remove = screen.getByTestId("task-label-remove-2");
    expect(remove).not.toHaveClass("opacity-0");
    expect(remove).toHaveClass("size-5", "relative", "before:-inset-3");
    expect(screen.getByTestId("task-label-add")).toHaveClass("size-8");
  });

  it("Given no page prop and a label, When it renders, Then its remove key still only shows on hover", () => {
    renderForm({
      initial: initialTaskFormValue({
        issue: { labelIds: [2] },
        scope: { kind: "all" },
      }),
    });
    expect(screen.getByTestId("task-label-remove-2")).toHaveClass("opacity-0");
  });

  it("Given page mode, When it renders, Then the form fills the host height so the pill row docks at the bottom", () => {
    renderForm({ page: true });
    expect(screen.getByTestId("task-form").className).toContain("h-full");
  });

  it("Given no page prop, When it renders, Then the footer row stays", () => {
    renderForm();
    expect(screen.getByTestId("task-form-footer")).toBeInTheDocument();
    expect(screen.getByTestId("task-form-cancel")).toBeInTheDocument();
  });
});

describe("F5 提交超时：可能已经建好了", () => {
  const titled = initialTaskFormValue({ issue: { title: "t" } });
  const timeout = () => {
    const err = new Error("request timed out after 15000ms");
    err.name = "ApiTimeoutError";
    return err;
  };

  it("给了 onTimeoutRefresh：超时只显示一行中文 + 「刷新看看」，英文原文一个字都不出现", async () => {
    const user = userEvent.setup();
    const onTimeoutRefresh = vi.fn();
    renderForm({
      initial: titled,
      onSave: vi.fn().mockRejectedValue(timeout()),
      onTimeoutRefresh,
    });

    await user.click(screen.getByTestId("task-form-submit"));

    const error = await screen.findByTestId("task-form-error");
    expect(error).toHaveTextContent(
      "The network timed out. It may already have been created.",
    );
    expect(error.textContent).not.toMatch(/timed out after|15000/);
    await user.click(
      within(error).getByRole("button", { name: "Refresh to check" }),
    );
    expect(onTimeoutRefresh).toHaveBeenCalledTimes(1);
    // 找不到才允许再提交：提交键没有被锁住。
    expect(screen.getByTestId("task-form-submit")).toBeEnabled();
  });

  it("只凭消息也认得出超时（名字不带 timeout）", async () => {
    const user = userEvent.setup();
    renderForm({
      initial: titled,
      onSave: vi.fn().mockRejectedValue(new Error("Request timed-out")),
      onTimeoutRefresh: vi.fn(),
    });
    await user.click(screen.getByTestId("task-form-submit"));
    expect(await screen.findByTestId("task-form-error")).not.toHaveTextContent(
      "Request timed-out",
    );
  });

  it("非超时的失败仍显示原因、没有刷新按钮", async () => {
    const user = userEvent.setup();
    renderForm({
      initial: titled,
      onSave: vi.fn().mockRejectedValue(new Error("没存上")),
      onTimeoutRefresh: vi.fn(),
    });
    await user.click(screen.getByTestId("task-form-submit"));
    const error = await screen.findByTestId("task-form-error");
    expect(error).toHaveTextContent("没存上");
    expect(within(error).queryByRole("button")).toBeNull();
  });

  it("不传 onTimeoutRefresh：超时与从前一样显示原文（桌面不变）", async () => {
    const user = userEvent.setup();
    renderForm({
      initial: titled,
      onSave: vi.fn().mockRejectedValue(timeout()),
    });
    await user.click(screen.getByTestId("task-form-submit"));
    const error = await screen.findByTestId("task-form-error");
    expect(error).toHaveTextContent("request timed out after 15000ms");
    // 错误块的版式也与从前一致：不是一行 flex。
    expect(error).not.toHaveClass("flex");
  });

  it("给了 onTimeoutRefresh 但不是超时：错误块版式与从前一致", async () => {
    const user = userEvent.setup();
    renderForm({
      initial: titled,
      onSave: vi.fn().mockRejectedValue(new Error("没存上")),
      onTimeoutRefresh: vi.fn(),
    });
    await user.click(screen.getByTestId("task-form-submit"));
    expect(await screen.findByTestId("task-form-error")).not.toHaveClass(
      "flex",
    );
  });
});
