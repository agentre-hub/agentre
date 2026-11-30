import "@testing-library/jest-dom/vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { OrgExecConstraintField } from "./org-exec-constraint-field";

// 「在哪跑」（规格「成员详情『执行』栏」3）：三段切换 任意设备 / 带标签 / 指定设备。带标签时
// 显示标签芯片与「+ 标签」（候选来自设备已有标签）；指定设备时显示设备芯片、可多选。只有
// 完整的约束才交给宿主保存：带标签至少一个标签，指定设备至少一台。

const DEVICES = [
  { fingerprint: "fp-mac", name: "My Mac", isSelf: true },
  { fingerprint: "fp-box", name: "gpu-box" },
  { fingerprint: "fp-self-noname", name: "", isSelf: true },
];

describe("OrgExecConstraintField", () => {
  it("Given any device, When the user switches to specific devices and picks one, Then the constraint is saved only once a device is picked", async () => {
    const onChange = vi.fn();
    render(
      <OrgExecConstraintField
        value={{ mode: "any", labels: [], devices: [] }}
        labelCandidates={["gpu"]}
        devices={DEVICES.slice(0, 2)}
        onChange={onChange}
      />,
    );

    await userEvent.click(
      screen.getByRole("tab", { name: "Specific devices" }),
    );
    expect(onChange).not.toHaveBeenCalled();
    expect(
      screen.getByText("Takes effect once a device is picked"),
    ).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "gpu-box" }));
    expect(onChange).toHaveBeenLastCalledWith({
      mode: "devices",
      labels: [],
      devices: ["fp-box"],
    });
  });

  it("Given specific devices, When rendered, Then picked devices are pressed and toggling one off keeps the rest", async () => {
    const onChange = vi.fn();
    render(
      <OrgExecConstraintField
        value={{ mode: "devices", labels: [], devices: ["fp-mac", "fp-box"] }}
        labelCandidates={[]}
        devices={DEVICES.slice(0, 2)}
        onChange={onChange}
      />,
    );

    expect(screen.getByRole("button", { name: "My Mac" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await userEvent.click(screen.getByRole("button", { name: "My Mac" }));
    expect(onChange).toHaveBeenLastCalledWith({
      mode: "devices",
      labels: [],
      devices: ["fp-box"],
    });
  });

  it("Given a local device without a fingerprint and an agentred with the same name, Then each button adds only its kind", () => {
    render(
      <OrgExecConstraintField
        value={{ mode: "devices", labels: [], devices: [""] }}
        labelCandidates={[]}
        devices={[
          { fingerprint: "", name: "box", kind: "desktop", isSelf: true },
          {
            fingerprint: "sha256:aaaaaa1111",
            name: "box",
            kind: "agentred",
          },
        ]}
        onChange={vi.fn()}
      />,
    );

    const local = screen.getByRole("button", { name: "box (Desktop)" });
    expect(local).toHaveAttribute("aria-pressed", "true");
    expect(
      screen.getByRole("button", { name: "box (agentred)" }),
    ).toHaveAttribute("aria-pressed", "false");
    const suffix = within(local).getByText("(Desktop)");
    expect(suffix).toHaveClass("shrink-0");
    expect(suffix).not.toHaveClass("truncate");
  });

  it("Given labels mode, When the user adds a candidate label and removes another, Then each complete set is saved and candidates exclude chosen labels", async () => {
    const onChange = vi.fn();
    render(
      <OrgExecConstraintField
        value={{ mode: "labels", labels: ["gpu"], devices: [] }}
        labelCandidates={["gpu", "linux", "fast"]}
        devices={DEVICES}
        onChange={onChange}
      />,
    );

    expect(
      screen.getByText("A device must carry every selected label"),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Label" }));
    const menu = screen.getByRole("menu");
    expect(
      within(menu)
        .getAllByRole("menuitem")
        .map((i) => i.textContent),
    ).toEqual(["linux", "fast"]);
    await userEvent.click(
      within(menu).getByRole("menuitem", { name: "linux" }),
    );
    expect(onChange).toHaveBeenLastCalledWith({
      mode: "labels",
      labels: ["gpu", "linux"],
      devices: [],
    });
  });

  it("Given the last label is removed, When that happens, Then nothing is saved and the field asks for a label", async () => {
    const onChange = vi.fn();
    render(
      <OrgExecConstraintField
        value={{ mode: "labels", labels: ["gpu"], devices: [] }}
        labelCandidates={["gpu"]}
        devices={DEVICES}
        onChange={onChange}
      />,
    );

    await userEvent.click(
      screen.getByRole("button", { name: "Remove label gpu" }),
    );
    expect(onChange).not.toHaveBeenCalled();
    expect(
      screen.getByText("Takes effect once a label is picked"),
    ).toBeInTheDocument();
  });

  it("Given no device carries labels, When the label menu opens, Then it says there are none", async () => {
    render(
      <OrgExecConstraintField
        value={{ mode: "labels", labels: [], devices: [] }}
        labelCandidates={[]}
        devices={DEVICES}
        onChange={vi.fn()}
      />,
    );

    await userEvent.click(screen.getByRole("button", { name: "Label" }));
    expect(screen.getByText("No device has a label yet")).toBeInTheDocument();
  });

  it("Given a self device without an account name, When listed, Then it is called This computer", async () => {
    render(
      <OrgExecConstraintField
        value={{ mode: "devices", labels: [], devices: [] }}
        labelCandidates={[]}
        devices={[DEVICES[2]]}
        onChange={vi.fn()}
      />,
    );
    expect(
      screen.getByRole("button", { name: "This computer" }),
    ).toBeInTheDocument();
  });

  it("Given two same-name devices of the same kind and one of another kind, Then every chosen device button carries the label the whole list implies", async () => {
    const onChange = vi.fn();
    render(
      <OrgExecConstraintField
        value={{ mode: "devices", labels: [], devices: ["sha256:aaaaaa1111"] }}
        labelCandidates={[]}
        devices={[
          {
            fingerprint: "sha256:aaaaaa1111",
            name: "box",
            kind: "desktop",
          },
          {
            fingerprint: "sha256:bbbbbb2222",
            name: "box",
            kind: "desktop",
          },
          {
            fingerprint: "sha256:cccccc3333",
            name: "box",
            kind: "agentred",
          },
        ]}
        onChange={onChange}
      />,
    );

    expect(
      screen.getByRole("button", { name: "box (Desktop · aaaaaa)" }),
    ).toHaveAttribute("aria-pressed", "true");
    expect(
      screen.getByRole("button", { name: "box (Desktop · bbbbbb)" }),
    ).toHaveAttribute("aria-pressed", "false");
    expect(
      screen.getByRole("button", { name: "box (agentred)" }),
    ).toBeInTheDocument();
    await userEvent.click(
      screen.getByRole("button", { name: "box (Desktop · bbbbbb)" }),
    );
    expect(onChange).toHaveBeenLastCalledWith({
      mode: "devices",
      labels: [],
      devices: ["sha256:aaaaaa1111", "sha256:bbbbbb2222"],
    });
  });

  it("Given specific devices, When the user switches back to any device, Then the any constraint is saved at once", async () => {
    const onChange = vi.fn();
    render(
      <OrgExecConstraintField
        value={{ mode: "devices", labels: [], devices: ["fp-box"] }}
        labelCandidates={[]}
        devices={DEVICES}
        onChange={onChange}
      />,
    );
    await userEvent.click(screen.getByRole("tab", { name: "Any device" }));
    expect(onChange).toHaveBeenLastCalledWith({
      mode: "any",
      labels: [],
      devices: [],
    });
  });
});
