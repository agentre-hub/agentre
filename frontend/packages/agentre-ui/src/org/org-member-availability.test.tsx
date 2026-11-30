import "@testing-library/jest-dom/vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { OrgMemberAvailability } from "./org-member-availability";
import type { EngineDeviceStatusView } from "../engine/ports";

// 「现在能跑在」（规格「成员详情『执行』栏」4）：按派发顺序列出每台设备的判定；能跑的写模型
// 来源，第一台能跑的带「默认」与左侧色条；不能跑的变灰写原因。点一行打开那台设备，标题行
// 右侧「调整顺序」。

const DEVICES: EngineDeviceStatusView[] = [
  {
    fingerprint: "fp-off",
    name: "Old laptop",
    kind: "desktop",
    eligible: false,
    reason: { code: "offline" },
  },
  {
    fingerprint: "fp-mac",
    name: "",
    kind: "desktop",
    isSelf: true,
    eligible: true,
  },
  { fingerprint: "fp-box", name: "gpu-box", kind: "agentred", eligible: true },
  {
    fingerprint: "fp-nolabel",
    name: "cpu-box",
    kind: "agentred",
    eligible: false,
    reason: { code: "label_missing", labels: ["gpu"] },
  },
];

describe("OrgMemberAvailability", () => {
  it("Given a dispatch result, When rendered, Then rows keep dispatch order, only the first eligible one is the default, and ineligible ones show their reason", () => {
    render(
      <OrgMemberAvailability
        state={{ kind: "ready", devices: DEVICES }}
        providerName="Anthropic"
      />,
    );

    const rows = screen.getAllByRole("listitem");
    expect(rows.map((r) => r.getAttribute("data-device"))).toEqual([
      "fp-off",
      "fp-mac",
      "fp-box",
      "fp-nolabel",
    ]);
    expect(within(rows[1]).getByText("This computer")).toBeInTheDocument();
    expect(within(rows[1]).getByText("Default")).toBeInTheDocument();
    expect(rows[1]).toHaveAttribute("data-default", "true");
    expect(within(rows[1]).getByText("via Anthropic")).toBeInTheDocument();
    expect(within(rows[2]).queryByText("Default")).toBeNull();
    expect(rows[2]).not.toHaveAttribute("data-default");
    expect(within(rows[0]).getByText("Offline")).toBeInTheDocument();
    expect(rows[0]).toHaveAttribute("data-eligible", "false");
    expect(within(rows[3]).getByText("Missing label gpu")).toBeInTheDocument();
  });

  it("Given a native-login profile, When a device can run it, Then the model source says native login", () => {
    render(
      <OrgMemberAvailability
        state={{ kind: "ready", devices: [DEVICES[2]] }}
      />,
    );
    expect(screen.getByText("native login")).toBeInTheDocument();
  });

  it("Given the host can open devices, When a row or Reorder is clicked, Then the host gets that device or the reorder request", async () => {
    const onOpenDevice = vi.fn();
    const onReorder = vi.fn();
    render(
      <OrgMemberAvailability
        state={{ kind: "ready", devices: DEVICES }}
        onOpenDevice={onOpenDevice}
        onReorder={onReorder}
      />,
    );

    await userEvent.click(screen.getByRole("button", { name: /gpu-box/ }));
    expect(onOpenDevice).toHaveBeenCalledWith("fp-box");
    await userEvent.click(screen.getByRole("button", { name: /Old laptop/ }));
    expect(onOpenDevice).toHaveBeenLastCalledWith("fp-off");
    await userEvent.click(screen.getByRole("button", { name: "Reorder" }));
    expect(onReorder).toHaveBeenCalledTimes(1);
  });

  it("Given two devices share a name, Then each row carries the kind and the fingerprint while a unique row stays plain", () => {
    render(
      <OrgMemberAvailability
        state={{
          kind: "ready",
          devices: [
            {
              fingerprint: "sha256:aaaaaa1111",
              name: "box",
              kind: "agentred",
              eligible: true,
            },
            {
              fingerprint: "sha256:bbbbbb2222",
              name: "box",
              kind: "agentred",
              eligible: true,
            },
            {
              fingerprint: "sha256:cccccc3333",
              name: "office-mac",
              kind: "desktop",
              eligible: true,
            },
          ],
        }}
      />,
    );

    const rows = screen.getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent("box (agentred · aaaaaa)");
    expect(rows[1]).toHaveTextContent("box (agentred · bbbbbb)");
    expect(rows[2]).toHaveTextContent(/^office-mac/);
    expect(rows[2].textContent).not.toContain("Desktop");
  });

  it("Given a local device without a fingerprint and an agentred with the same name, Then each row adds only its kind", () => {
    render(
      <OrgMemberAvailability
        state={{
          kind: "ready",
          devices: [
            {
              fingerprint: "",
              name: "box",
              kind: "desktop",
              isSelf: true,
              eligible: true,
            },
            {
              fingerprint: "sha256:aaaaaa1111",
              name: "box",
              kind: "agentred",
              eligible: true,
            },
          ],
        }}
      />,
    );

    const rows = screen.getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent("box (Desktop)");
    expect(rows[1]).toHaveTextContent("box (agentred)");
    const suffix = within(rows[0]).getByText("(Desktop)");
    expect(suffix).toHaveClass("shrink-0");
    expect(suffix).not.toHaveClass("truncate");
    expect(screen.queryByText(/undefined/)).toBeNull();
  });

  it("Given loading failed, When rendered, Then it says so and Retry asks the host again", async () => {
    const onRetry = vi.fn();
    render(
      <OrgMemberAvailability state={{ kind: "failed" }} onRetry={onRetry} />,
    );
    expect(
      screen.getByText("Couldn't read where it can run"),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("Given no device takes part, When rendered, Then the empty line shows", () => {
    render(<OrgMemberAvailability state={{ kind: "ready", devices: [] }} />);
    expect(
      screen.getByText("No device takes part in dispatch yet"),
    ).toBeInTheDocument();
  });
});
