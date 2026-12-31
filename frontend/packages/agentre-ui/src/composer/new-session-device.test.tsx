import "@testing-library/jest-dom/vitest";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import {
  NewSessionDeviceChip,
  NewSessionDeviceLine,
  NewSessionDeviceProblem,
  newSessionDeviceFix,
  type NewSessionPlanView,
} from "./new-session-device";

// 新会话「将在 [设备] 上运行」（规格 2026-11-25「会话」）：芯片可点，弹层按派发顺序列出每台
// 设备，能跑的写项目路径（无项目时写模型来源），不能跑的变灰写原因、不可选；绑定了项目时
// 底部「<项目> 总在这台跑？ 设为项目默认设备」。所有设备都不通过时换成「无处可跑」：逐设备
// 原因、能就地修复的带按钮、另一份引擎配置能跑时「这次改用「<配置名>」」。

const PLAN: NewSessionPlanView = {
  found: true,
  chosen: "fp-self",
  chosenBy: "account_order",
  engine: { name: "Standard", providerName: "" },
  devices: [
    {
      fingerprint: "fp-self",
      name: "MacBook Pro",
      kind: "desktop",
      isSelf: true,
      eligible: true,
      chosen: true,
      projectPath: "~/work/demo-app",
    },
    {
      fingerprint: "fp-build",
      name: "build-server",
      kind: "agentred",
      eligible: true,
      projectPath: "/srv/work/demo-app",
    },
    {
      fingerprint: "fp-office",
      name: "office-mac",
      kind: "desktop",
      eligible: false,
      reason: { code: "runtime_missing", runtime: "claudecode" },
    },
  ],
};

function ready(plan: NewSessionPlanView = PLAN) {
  return { kind: "ready" as const, plan };
}

describe("NewSessionDeviceLine", () => {
  it("Given a dispatch plan, When rendered, Then the chip names the chosen device and the popover lists every device in dispatch order with paths and greyed-out reasons", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    render(
      <NewSessionDeviceLine
        state={ready()}
        agentName="Frontend"
        projectName="demo-app"
        onPickDevice={onPick}
      />,
    );

    const chip = screen.getByTestId("new-session-device-chip");
    expect(chip).toHaveTextContent("This computer · MacBook Pro");
    expect(screen.getByTestId("new-session-device-line")).toHaveTextContent(
      /^Runs on\s*This computer · MacBook Pro$/,
    );
    await user.click(chip);

    const picker = await screen.findByTestId("new-session-device-picker");
    expect(picker).toHaveTextContent("Run on which device");
    expect(picker).toHaveTextContent("This session only");
    const radios = within(picker).getAllByRole("radio");
    expect(radios).toHaveLength(3);
    expect(radios[0]).toHaveAttribute("aria-checked", "true");
    expect(radios[0]).toHaveTextContent("~/work/demo-app");
    expect(radios[1]).toHaveTextContent("/srv/work/demo-app");
    expect(radios[2]).toBeDisabled();
    expect(radios[2]).toHaveTextContent("Claude Code is not installed");

    await user.click(radios[1]);
    expect(onPick).toHaveBeenCalledWith("fp-build");
    expect(screen.queryByTestId("new-session-device-picker")).toBeNull();
  });

  it("Given two devices share a name, Then the chip and the picker rows use the same kind plus fingerprint label", async () => {
    const user = userEvent.setup();
    const plan: NewSessionPlanView = {
      ...PLAN,
      chosen: "sha256:aaaaaa1111",
      devices: [
        {
          fingerprint: "sha256:aaaaaa1111",
          name: "build-box",
          kind: "agentred",
          eligible: true,
          chosen: true,
        },
        {
          fingerprint: "sha256:bbbbbb2222",
          name: "build-box",
          kind: "agentred",
          eligible: true,
        },
      ],
    };
    render(
      <NewSessionDeviceLine
        state={ready(plan)}
        agentName="Frontend"
        onPickDevice={vi.fn()}
      />,
    );

    const chip = screen.getByTestId("new-session-device-chip");
    expect(chip).toHaveTextContent("build-box (agentred · aaaaaa)");
    expect(chip).toHaveAccessibleName(
      "Where this session runs: build-box (agentred · aaaaaa)",
    );
    await user.click(chip);
    const radios = within(
      await screen.findByTestId("new-session-device-picker"),
    ).getAllByRole("radio");
    expect(radios[0]).toHaveTextContent("build-box (agentred · aaaaaa)");
    expect(radios[1]).toHaveTextContent("build-box (agentred · bbbbbb)");
  });

  it("Given the local computer and an agentred share a name, Then both rows add their kind while the local row keeps its prefix", async () => {
    const user = userEvent.setup();
    const plan: NewSessionPlanView = {
      ...PLAN,
      found: true,
      chosen: "fp-self",
      devices: [
        {
          fingerprint: "fp-self",
          name: "studio",
          kind: "desktop",
          isSelf: true,
          eligible: true,
          chosen: true,
        },
        {
          fingerprint: "sha256:aaaaaa1111",
          name: "studio",
          kind: "agentred",
          eligible: true,
        },
      ],
    };
    render(
      <NewSessionDeviceLine
        state={ready(plan)}
        agentName="Frontend"
        onPickDevice={vi.fn()}
      />,
    );

    const chip = screen.getByTestId("new-session-device-chip");
    expect(chip).toHaveTextContent("This computer · studio (Desktop)");
    expect(chip).toHaveAccessibleName(
      "Where this session runs: This computer · studio (Desktop)",
    );
    await user.click(chip);
    const radios = within(
      await screen.findByTestId("new-session-device-picker"),
    ).getAllByRole("radio");
    expect(radios[0]).toHaveTextContent("This computer · studio (Desktop)");
    expect(radios[1]).toHaveTextContent("studio (agentred)");
  });

  it("Given the shared name differs only by case and surrounding spaces, Then the kind suffix still applies to both rows", async () => {
    const user = userEvent.setup();
    const plan: NewSessionPlanView = {
      ...PLAN,
      found: true,
      chosen: "fp-self",
      devices: [
        {
          fingerprint: "fp-self",
          name: "studio",
          kind: "desktop",
          isSelf: true,
          eligible: true,
          chosen: true,
        },
        {
          fingerprint: "sha256:aaaaaa1111",
          name: " Studio ",
          kind: "agentred",
          eligible: true,
        },
      ],
    };
    render(
      <NewSessionDeviceLine
        state={ready(plan)}
        agentName="Frontend"
        onPickDevice={vi.fn()}
      />,
    );

    const chip = screen.getByTestId("new-session-device-chip");
    expect(chip).toHaveTextContent("This computer · studio (Desktop)");
    await user.click(chip);
    const radios = within(
      await screen.findByTestId("new-session-device-picker"),
    ).getAllByRole("radio");
    expect(radios[0]).toHaveTextContent("This computer · studio (Desktop)");
    expect(radios[1]).toHaveTextContent("Studio (agentred)");
  });

  it("Given the local computer and an agentred have different names, Then neither row adds a kind", async () => {
    const user = userEvent.setup();
    const plan: NewSessionPlanView = {
      ...PLAN,
      found: true,
      chosen: "fp-self",
      devices: [
        {
          fingerprint: "fp-self",
          name: "studio",
          kind: "desktop",
          isSelf: true,
          eligible: true,
          chosen: true,
        },
        {
          fingerprint: "sha256:aaaaaa1111",
          name: "other",
          kind: "agentred",
          eligible: true,
        },
      ],
    };
    render(
      <NewSessionDeviceLine
        state={ready(plan)}
        agentName="Frontend"
        onPickDevice={vi.fn()}
      />,
    );

    const chip = screen.getByTestId("new-session-device-chip");
    expect(chip).toHaveTextContent("This computer · studio");
    expect(within(chip).queryByText(/\(Desktop\)/)).toBeNull();
    await user.click(chip);
    const radios = within(
      await screen.findByTestId("new-session-device-picker"),
    ).getAllByRole("radio");
    expect(radios[1]).toHaveTextContent("other");
    expect(within(radios[1]).queryByText(/\(agentred\)/)).toBeNull();
  });

  it("Given a local device without a fingerprint and an agentred with the same name, Then the chip and picker rows add only their kind", async () => {
    const user = userEvent.setup();
    const plan: NewSessionPlanView = {
      ...PLAN,
      found: true,
      chosen: "",
      devices: [
        {
          fingerprint: "",
          name: "",
          kind: "desktop",
          isSelf: true,
          eligible: true,
        },
        {
          fingerprint: "sha256:aaaaaa1111",
          name: "This computer",
          kind: "agentred",
          eligible: true,
        },
      ],
    };
    render(
      <NewSessionDeviceLine
        state={ready(plan)}
        agentName="Frontend"
        onPickDevice={vi.fn()}
      />,
    );

    const chip = screen.getByTestId("new-session-device-chip");
    expect(chip).toHaveTextContent("This computer (Desktop)");
    expect(chip).toHaveAccessibleName(
      "Where this session runs: This computer (Desktop)",
    );
    const chipSuffix = within(chip).getByText("(Desktop)");
    expect(chipSuffix).toHaveClass("shrink-0");
    expect(chipSuffix).not.toHaveClass("truncate");

    await user.click(chip);
    const radios = within(
      await screen.findByTestId("new-session-device-picker"),
    ).getAllByRole("radio");
    expect(radios[0]).toHaveTextContent("This computer (Desktop)");
    expect(radios[1]).toHaveTextContent("This computer (agentred)");
    expect(screen.queryByText(/undefined/)).toBeNull();
  });

  it("Given no project, When the popover opens, Then eligible rows show the model source and there is no project-default footer", async () => {
    const user = userEvent.setup();
    const plan: NewSessionPlanView = {
      ...PLAN,
      engine: { name: "Standard", providerName: "Anthropic" },
      devices: PLAN.devices.map((d) => ({ ...d, projectPath: "" })),
    };
    render(
      <NewSessionDeviceLine
        state={ready(plan)}
        agentName="Frontend"
        onPickDevice={vi.fn()}
        onSetProjectDefault={vi.fn()}
      />,
    );
    await user.click(screen.getByTestId("new-session-device-chip"));
    const picker = await screen.findByTestId("new-session-device-picker");
    expect(within(picker).getAllByRole("radio")[1]).toHaveTextContent(
      "via Anthropic",
    );
    expect(within(picker).queryByText("Make it the project default")).toBe(
      null,
    );
  });

  it("Given a bound project, When the user makes the chosen device the project default, Then the host is asked for that device", async () => {
    const user = userEvent.setup();
    const onSetDefault = vi.fn();
    render(
      <NewSessionDeviceLine
        state={ready({ ...PLAN, chosen: "fp-build" })}
        agentName="Frontend"
        projectName="demo-app"
        projectDefault="fp-self"
        onPickDevice={vi.fn()}
        onSetProjectDefault={onSetDefault}
      />,
    );
    await user.click(screen.getByTestId("new-session-device-chip"));
    const picker = await screen.findByTestId("new-session-device-picker");
    expect(picker).toHaveTextContent("Always run demo-app here?");
    expect(within(picker).getAllByRole("radio")[0]).toHaveTextContent(
      "Project default",
    );
    await user.click(
      within(picker).getByRole("button", {
        name: "Make it the project default",
      }),
    );
    expect(onSetDefault).toHaveBeenCalledWith("fp-build");
  });

  it("Given the chosen device is already the project default, When the popover opens, Then the chip carries the project mark and no footer offers it again", async () => {
    const user = userEvent.setup();
    render(
      <NewSessionDeviceLine
        state={ready({ ...PLAN, chosenBy: "project_default" })}
        agentName="Frontend"
        projectName="demo-app"
        projectDefault="fp-self"
        onPickDevice={vi.fn()}
        onSetProjectDefault={vi.fn()}
      />,
    );
    const chip = screen.getByTestId("new-session-device-chip");
    expect(chip).toHaveAttribute("data-project-default", "true");
    await user.click(chip);
    await screen.findByTestId("new-session-device-picker");
    expect(screen.queryByText("Make it the project default")).toBeNull();
  });

  it("Given the user picked the project-default device by hand, When rendered, Then the chip still carries the project mark (the icon follows the device, not how it was chosen)", () => {
    render(
      <NewSessionDeviceLine
        state={ready({ ...PLAN, chosen: "fp-build", chosenBy: "manual" })}
        agentName="Frontend"
        projectName="demo-app"
        projectDefault="fp-build"
        onPickDevice={vi.fn()}
        onSetProjectDefault={vi.fn()}
      />,
    );
    expect(screen.getByTestId("new-session-device-chip")).toHaveAttribute(
      "data-project-default",
      "true",
    );
  });

  it("Given the plan says project_default but the chosen device is not the current project default, When rendered, Then the chip shows the device icon", () => {
    render(
      <NewSessionDeviceLine
        state={ready({ ...PLAN, chosenBy: "project_default" })}
        agentName="Frontend"
        projectName="demo-app"
        projectDefault="fp-build"
        onPickDevice={vi.fn()}
      />,
    );
    expect(screen.getByTestId("new-session-device-chip")).not.toHaveAttribute(
      "data-project-default",
    );
  });

  it("Given no device passes, When rendered, Then it lists each device's reason with in-place fixes and offers another engine profile that can run", async () => {
    const user = userEvent.setup();
    const onFix = vi.fn();
    const onAlt = vi.fn();
    const plan: NewSessionPlanView = {
      found: false,
      chosen: "",
      chosenBy: "",
      engine: { name: "Review", providerName: "" },
      devices: [
        {
          fingerprint: "fp-self",
          name: "",
          kind: "desktop",
          isSelf: true,
          eligible: false,
          reason: { code: "no_project_path", project: "infra" },
        },
        {
          fingerprint: "fp-build",
          name: "build-server",
          kind: "agentred",
          eligible: false,
          reason: { code: "not_logged_in", runtime: "codex" },
        },
        {
          fingerprint: "fp-gpu",
          name: "gpu-box",
          kind: "agentred",
          eligible: false,
          reason: { code: "offline", lastSeen: 0 },
        },
      ],
    };
    render(
      <NewSessionDeviceLine
        state={ready(plan)}
        agentName="Reviewer"
        projectName="infra"
        onPickDevice={vi.fn()}
        onFix={onFix}
        alternative={{ id: "7", name: "Standard", runtime: "claudecode" }}
        onUseAlternative={onAlt}
      />,
    );

    expect(screen.queryByTestId("new-session-device-chip")).toBeNull();
    const panel = screen.getByTestId("new-session-no-device");
    expect(panel).toHaveTextContent(
      "“Reviewer” has no device that can run it right now",
    );
    const rows = within(panel).getAllByRole("listitem");
    expect(rows).toHaveLength(3);
    expect(rows[0]).toHaveTextContent("This computer");
    expect(rows[0]).toHaveTextContent("No path for infra");
    expect(rows[2]).toHaveTextContent("gpu-box");
    expect(within(rows[2]).queryByRole("button")).toBeNull();

    await user.click(within(rows[0]).getByRole("button", { name: "Add path" }));
    expect(onFix).toHaveBeenCalledWith(
      expect.objectContaining({ fingerprint: "fp-self" }),
      "addPath",
    );
    await user.click(within(rows[1]).getByRole("button", { name: "Sign in" }));
    expect(onFix).toHaveBeenLastCalledWith(
      expect.objectContaining({ fingerprint: "fp-build" }),
      "login",
    );

    await user.click(
      within(panel).getByRole("button", { name: "Use “Standard” this time" }),
    );
    expect(onAlt).toHaveBeenCalledWith("7");
  });

  it("Given the plan is still loading, When rendered, Then nothing is drawn; Given it failed, Then a retry is offered", async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();
    const { rerender, container } = render(
      <NewSessionDeviceLine
        state={{ kind: "loading" }}
        agentName="Frontend"
        onPickDevice={vi.fn()}
      />,
    );
    expect(container).toBeEmptyDOMElement();
    rerender(
      <NewSessionDeviceLine
        state={{ kind: "failed" }}
        agentName="Frontend"
        onPickDevice={vi.fn()}
        onRetry={onRetry}
      />,
    );
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalled();
  });
});

describe("NewSessionDeviceChip", () => {
  it("Given a device was just picked, When the user is already typing in the editor by the time the list is gone, Then focus stays in the editor; Escape still returns it to the chip", async () => {
    const user = userEvent.setup();
    render(
      <>
        <NewSessionDeviceChip
          state={ready()}
          agentName="Builder"
          onPickDevice={vi.fn()}
        />
        <textarea aria-label="editor" />
      </>,
    );
    const settle = () => new Promise((resolve) => setTimeout(resolve, 20));
    const chip = screen.getByTestId("new-session-device-chip");
    await user.click(chip);
    // 选中与点进输入框之间不留空隙：浮层还没还焦点，人已经在写字了。
    fireEvent.click(await screen.findByRole("radio", { name: /build-server/ }));
    const editor = screen.getByRole("textbox", { name: "editor" });
    act(() => editor.focus());
    await act(settle);
    expect(editor).toHaveFocus();

    await user.click(chip);
    await user.keyboard("{Escape}");
    await act(settle);
    expect(chip).toHaveFocus();
  });

  it("Given a dispatch plan, Then the chip alone names the chosen device and opens the same picker content", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    render(
      <NewSessionDeviceChip
        state={ready()}
        agentName="Frontend"
        projectName="demo-app"
        projectDefault="fp-self"
        onPickDevice={onPick}
        onSetProjectDefault={vi.fn()}
      />,
    );

    expect(screen.queryByTestId("new-session-device-line")).toBeNull();
    const chip = screen.getByTestId("new-session-device-chip");
    expect(chip).toHaveTextContent("This computer · MacBook Pro");
    expect(chip).toHaveTextContent("MacBook Pro");
    await user.click(chip);

    const picker = await screen.findByTestId("new-session-device-picker");
    expect(picker).toHaveTextContent("Run on which device");
    const radios = within(picker).getAllByRole("radio");
    expect(radios).toHaveLength(3);
    expect(radios[0]).toHaveAttribute("aria-checked", "true");
    expect(radios[2]).toBeDisabled();
    expect(radios[2]).toHaveTextContent("Claude Code is not installed");
    expect(within(picker).queryByText("Make it the project default")).toBe(
      null,
    );

    await user.click(radios[1]);
    expect(onPick).toHaveBeenCalledWith("fp-build");
    expect(screen.queryByTestId("new-session-device-picker")).toBeNull();
  });

  it("Given no device can run it, Then the chip says so in the waiting colour with a warning icon and opens the same list with reasons", async () => {
    const user = userEvent.setup();
    const plan: NewSessionPlanView = {
      found: false,
      chosen: "",
      chosenBy: "",
      engine: { name: "Standard", providerName: "" },
      devices: [
        {
          fingerprint: "fp-self",
          name: "MacBook Pro",
          kind: "desktop",
          isSelf: true,
          eligible: false,
          reason: { code: "no_project_path", project: "infra" },
        },
        {
          fingerprint: "fp-gpu",
          name: "gpu-box",
          kind: "agentred",
          eligible: false,
          reason: { code: "offline", lastSeen: 0 },
        },
      ],
    };
    render(
      <NewSessionDeviceChip
        state={ready(plan)}
        agentName="Reviewer"
        projectName="infra"
        onPickDevice={vi.fn()}
        onSetProjectDefault={vi.fn()}
      />,
    );

    const chip = screen.getByTestId("new-session-device-chip");
    expect(chip).toHaveTextContent("No device can run it");
    expect(chip).toHaveClass("text-status-waiting-text");
    expect(chip.querySelector("svg")?.getAttribute("class") ?? "").toContain(
      "text-status-waiting",
    );
    await user.click(chip);
    const picker = screen.getByTestId("new-session-device-picker");
    const radios = within(picker).getAllByRole("radio");
    expect(radios).toHaveLength(2);
    expect(radios.every((r) => (r as HTMLButtonElement).disabled)).toBe(true);
    expect(radios[0]).toHaveTextContent("No path for infra");
    expect(radios[1]).toHaveTextContent("gpu-box");
    expect(within(picker).queryByText("Make it the project default")).toBe(
      null,
    );
  });

  it("Given loading, Then the chip shows skeleton text; Given failed, Then the chip says Device and retrying happens from its popover", async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();
    const { rerender, container } = render(
      <NewSessionDeviceChip
        state={{ kind: "loading" }}
        agentName="Frontend"
        onPickDevice={vi.fn()}
      />,
    );
    const loadingChip = screen.getByTestId("new-session-device-chip");
    expect(loadingChip).toHaveTextContent("");
    expect(container.querySelector(".animate-pulse")).not.toBeNull();

    rerender(
      <NewSessionDeviceChip
        state={{ kind: "failed" }}
        agentName="Frontend"
        onPickDevice={vi.fn()}
        onRetry={onRetry}
      />,
    );
    const failedChip = screen.getByTestId("new-session-device-chip");
    expect(failedChip).toHaveTextContent("Device");
    await user.click(failedChip);
    expect(screen.getByTestId("new-session-device-failed")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalled();
  });

  it("Given touch, Then the chip and device rows reach 44px", async () => {
    const user = userEvent.setup();
    render(
      <NewSessionDeviceChip
        state={ready()}
        agentName="Frontend"
        touch
        onPickDevice={vi.fn()}
      />,
    );
    const chip = screen.getByTestId("new-session-device-chip");
    expect(chip).toHaveClass("min-h-11");
    await user.click(chip);
    for (const radio of within(
      await screen.findByTestId("new-session-device-picker"),
    ).getAllByRole("radio")) {
      expect(radio).toHaveClass("min-h-11");
    }
  });
});

describe("NewSessionDeviceProblem", () => {
  it("Given a ready plan with a chosen device or a non-ready state, Then it renders nothing", () => {
    for (const state of [
      ready(),
      { kind: "loading" as const },
      { kind: "failed" as const },
    ]) {
      const { container, unmount } = render(
        <NewSessionDeviceProblem
          state={state}
          agentName="Frontend"
          onPickDevice={vi.fn()}
        />,
      );
      expect(container).toBeEmptyDOMElement();
      unmount();
    }
  });

  it("Given a ready plan with no device, Then it shows the reasons, in-place fixes and the alternative engine left aligned", async () => {
    const user = userEvent.setup();
    const onFix = vi.fn();
    const onAlt = vi.fn();
    const plan: NewSessionPlanView = {
      found: false,
      chosen: "",
      chosenBy: "",
      engine: { name: "Review", providerName: "" },
      devices: [
        {
          fingerprint: "fp-self",
          name: "",
          kind: "desktop",
          isSelf: true,
          eligible: false,
          reason: { code: "no_project_path", project: "infra" },
        },
        {
          fingerprint: "fp-build",
          name: "build-server",
          kind: "agentred",
          eligible: false,
          reason: { code: "not_logged_in", runtime: "codex" },
        },
        {
          fingerprint: "fp-gpu",
          name: "gpu-box",
          kind: "agentred",
          eligible: false,
          reason: { code: "offline", lastSeen: 0 },
        },
      ],
    };
    render(
      <NewSessionDeviceProblem
        state={ready(plan)}
        agentName="Reviewer"
        projectName="infra"
        onPickDevice={vi.fn()}
        onFix={onFix}
        alternative={{ id: "7", name: "Standard", runtime: "claudecode" }}
        onUseAlternative={onAlt}
        touch
      />,
    );

    const panel = screen.getByTestId("new-session-device-problem");
    expect(panel).toHaveClass("text-left");
    const rows = within(panel).getAllByRole("listitem");
    expect(rows).toHaveLength(3);
    expect(rows[0]).toHaveTextContent("This computer");
    expect(rows[0]).toHaveTextContent("No path for infra");
    expect(rows[2]).toHaveTextContent("gpu-box");
    expect(rows[2]).toHaveTextContent("Offline");
    expect(within(rows[2]).queryByRole("button")).toBeNull();

    const add = within(rows[0]).getByRole("button", { name: "Add path" });
    expect(add).toHaveClass("before:min-h-11");
    await user.click(add);
    expect(onFix).toHaveBeenCalledWith(
      expect.objectContaining({ fingerprint: "fp-self" }),
      "addPath",
    );
    await user.click(within(rows[1]).getByRole("button", { name: "Sign in" }));
    expect(onFix).toHaveBeenLastCalledWith(
      expect.objectContaining({ fingerprint: "fp-build" }),
      "login",
    );
    await user.click(
      within(panel).getByRole("button", { name: "Use “Standard” this time" }),
    );
    expect(onAlt).toHaveBeenCalledWith("7");
  });
});

describe("newSessionDeviceFix", () => {
  it("maps fixable reasons to their in-place fix and leaves the rest unfixable", () => {
    expect(newSessionDeviceFix({ code: "no_project_path" })).toBe("addPath");
    expect(newSessionDeviceFix({ code: "not_logged_in" })).toBe("login");
    expect(newSessionDeviceFix({ code: "runtime_missing" })).toBe("install");
    expect(newSessionDeviceFix({ code: "runtime_too_old" })).toBe("install");
    expect(newSessionDeviceFix({ code: "label_missing" })).toBe("constraint");
    expect(newSessionDeviceFix({ code: "not_in_devices" })).toBe("constraint");
    expect(newSessionDeviceFix({ code: "offline" })).toBeNull();
    expect(newSessionDeviceFix({ code: "app_not_running" })).toBeNull();
    expect(newSessionDeviceFix(undefined)).toBeNull();
  });
});

describe("NewSessionDeviceChip presentation=sheet", () => {
  it("Given the chip, When tapped, Then the devices come from the bottom and a pick applies and closes", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    render(
      <NewSessionDeviceChip
        state={ready()}
        agentName="Frontend"
        projectName="demo-app"
        onPickDevice={onPick}
        presentation="sheet"
        touch
      />,
    );
    await user.click(screen.getByTestId("new-session-device-chip"));
    const sheet = await screen.findByRole("dialog", {
      name: "Run on which device",
    });
    await user.click(
      within(sheet).getByRole("radio", { name: /build-server/ }),
    );
    expect(onPick).toHaveBeenCalledWith("fp-build");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("Given sending has started, When the chip is disabled, Then it cannot be opened", async () => {
    const user = userEvent.setup();
    render(
      <NewSessionDeviceChip
        state={ready()}
        agentName="Frontend"
        onPickDevice={vi.fn()}
        disabled
      />,
    );
    const chip = screen.getByTestId("new-session-device-chip");
    expect(chip).toBeDisabled();
    await user.click(chip);
    expect(screen.queryByTestId("new-session-device-picker")).toBeNull();
  });
});
