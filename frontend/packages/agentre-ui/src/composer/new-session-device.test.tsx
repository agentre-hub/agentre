import "@testing-library/jest-dom/vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import * as pkg from "../index";
import {
  NewSessionDeviceLine,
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
  it("is exported from the package barrel", () => {
    expect("NewSessionDeviceLine" in pkg).toBe(true);
    expect("newSessionDeviceFix" in pkg).toBe(true);
  });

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

  it("Given a long name and suffix in the no-device panel, Then the name column grows within a limit and the reason still truncates", async () => {
    const plan: NewSessionPlanView = {
      found: false,
      chosen: "",
      chosenBy: "",
      engine: { name: "Review", providerName: "" },
      devices: [
        {
          fingerprint: "",
          name: "a-very-long-local-device-name",
          kind: "desktop",
          eligible: false,
          reason: { code: "offline", lastSeen: 0 },
        },
        {
          fingerprint: "sha256:aaaaaa1111",
          name: "a-very-long-local-device-name",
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
        onPickDevice={vi.fn()}
      />,
    );

    const panel = screen.getByTestId("new-session-no-device");
    const rows = within(panel).getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent("a-very-long-local-device-name");
    const name = within(rows[0]).getByText("a-very-long-local-device-name");
    const label = name.parentElement!;
    expect(label).toHaveClass("min-w-28", "max-w-[60%]");
    expect(label).not.toHaveClass("w-28");
    const suffix = within(rows[0]).getByText("(Desktop)");
    expect(suffix).toHaveClass("shrink-0");
    expect(suffix).not.toHaveClass("truncate");
    expect(within(rows[0]).getByText(/Offline/)).toHaveClass("truncate");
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

  it("Given no project default, When rendered, Then the chip shows the device icon", () => {
    render(
      <NewSessionDeviceLine
        state={ready()}
        agentName="Frontend"
        projectName="demo-app"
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
