import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import i18n from "i18next";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { DeviceListRow } from "./device-list-row";
import type { DeviceFactsReportDTO, DeviceListItemView } from "./types";

// spec 2026-11-25「设备页」：每行显示在线状态、设备类型图标、名称、标签、类型与版本、
// 系统、装有的运行时摘要；离线时写「离线 · 上次在线 <时间>」。

const NOW = 1_800_000_000_000;
const HOUR = 3_600_000;

const FACTS: DeviceFactsReportDTO = {
  collected_at: NOW - 60_000,
  runtimes: [
    {
      runtime: "claudecode",
      found: true,
      version: "2.1.0",
      path: "/usr/local/bin/claude",
      below_minimum: false,
      native_login: "loggedIn",
    },
    { runtime: "codex", found: false, below_minimum: false },
    {
      runtime: "piagent",
      found: true,
      version: "0.4.0",
      path: "/opt/pi",
      below_minimum: false,
    },
  ],
  acp_engines: [],
  service_engines: [],
  skill_packs: [],
  local_paths: [],
};

function device(over: Partial<DeviceListItemView> = {}): DeviceListItemView {
  return {
    fingerprint: "sha256:box",
    name: "gpu-box",
    kind: "agentred",
    isSelf: false,
    online: true,
    lastSeenAt: NOW - 3 * HOUR,
    labels: ["gpu", "linux"],
    version: "0.9.0",
    platform: "linux/amd64",
    facts: FACTS,
    reportedAt: NOW - 60_000,
    ...over,
  };
}

function renderRow(
  props: Partial<React.ComponentProps<typeof DeviceListRow>> = {},
) {
  const onExpandedChange = vi.fn();
  render(
    <DeviceListRow
      device={device()}
      now={NOW}
      expanded={false}
      onExpandedChange={onExpandedChange}
      {...props}
    />,
  );
  return { onExpandedChange };
}

describe("DeviceListRow", () => {
  it("Given an online agentred, Then the row names it with its labels, type and version, system and installed runtimes", () => {
    renderRow();

    expect(screen.getByText("gpu-box")).toBeInTheDocument();
    expect(screen.getByText("gpu")).toBeInTheDocument();
    expect(screen.getByText("linux")).toBeInTheDocument();
    expect(screen.getByText("agentred")).toBeInTheDocument();
    expect(screen.getByText("0.9.0")).toBeInTheDocument();
    expect(screen.getByText("linux/amd64")).toBeInTheDocument();
    // 只列找到了的运行时；Codex 没找到不进摘要。
    expect(screen.getByTestId("device-runtime-summary")).toHaveTextContent(
      "Claude Code · Pi Agent",
    );
    expect(screen.getByLabelText("Online")).toBeInTheDocument();
    expect(screen.queryByText(/Last online/)).not.toBeInTheDocument();
  });

  it("Given this computer, Then it carries the This computer badge and a desktop type", () => {
    renderRow({
      device: device({ isSelf: true, kind: "desktop", name: "My Mac" }),
    });

    expect(screen.getByText("This computer")).toBeInTheDocument();
    expect(screen.getByText("Desktop")).toBeInTheDocument();
  });

  it("Given an offline agentred that was seen before, Then it says Offline · Last online <time>", () => {
    renderRow({ device: device({ online: false }) });

    expect(
      screen.getByText("Offline · Last online 3h ago"),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Offline")).toBeInTheDocument();
  });

  it("Given an offline agentred never seen online, Then it only says Offline", () => {
    renderRow({ device: device({ online: false, lastSeenAt: 0 }) });

    expect(screen.getByText("Offline")).toBeInTheDocument();
    expect(screen.queryByText(/Last online/)).not.toBeInTheDocument();
  });

  it("Given another desktop whose Agentre is closed, Then it names that instead of a bare offline", () => {
    renderRow({ device: device({ kind: "desktop", online: false }) });

    expect(
      screen.getByText("Agentre isn't running · Last online 3h ago"),
    ).toBeInTheDocument();
  });

  it("Given a device that never reported, Then the runtime summary says so instead of claiming nothing is installed", () => {
    renderRow({ device: device({ facts: null, reportedAt: 0 }) });

    expect(screen.getByTestId("device-runtime-summary")).toHaveTextContent(
      "Not reported yet",
    );
  });

  it("Given a report with no runtime found, Then the summary says no runtimes", () => {
    renderRow({
      device: device({
        facts: {
          ...FACTS,
          runtimes: [{ runtime: "codex", found: false, below_minimum: false }],
        },
      }),
    });

    expect(screen.getByTestId("device-runtime-summary")).toHaveTextContent(
      "No runtimes",
    );
  });

  it("Given a row without a fingerprint and a disambiguating label, Then its own name and the suffix are separate elements", () => {
    renderRow({
      device: device({
        fingerprint: "",
        name: "box",
        kind: "desktop",
        labels: [],
      }),
      label: { name: "box", kind: "desktop", fingerprint: "" },
    });

    const name = screen.getByText("box");
    const suffix = screen.getByText("(Desktop)");
    expect(name).toHaveClass("truncate");
    expect(suffix).toHaveClass("shrink-0");
    expect(suffix).not.toHaveClass("truncate");
    expect(screen.queryByText(/undefined/)).toBeNull();
  });

  it("When the expand toggle is pressed, Then the host is asked to open the row", async () => {
    const { onExpandedChange } = renderRow();

    await userEvent.click(
      screen.getByRole("button", { name: "Expand gpu-box" }),
    );

    expect(onExpandedChange).toHaveBeenCalledWith(true);
  });

  it("Given an expanded row, Then it shows the reported facts and its toggle collapses", async () => {
    const { onExpandedChange } = renderRow({ expanded: true });

    expect(screen.getByTestId("device-facts-detail")).toBeInTheDocument();
    await userEvent.click(
      screen.getByRole("button", { name: "Collapse gpu-box" }),
    );
    expect(onExpandedChange).toHaveBeenCalledWith(false);
  });

  it("Given reorder callbacks, Then the handle moves the row with the arrow keys", () => {
    const onMoveUp = vi.fn();
    const onMoveDown = vi.fn();
    renderRow({ onMoveUp, onMoveDown });

    const handle = screen.getByRole("button", { name: "Reorder gpu-box" });
    fireEvent.keyDown(handle, { key: "ArrowDown" });
    fireEvent.keyDown(handle, { key: "ArrowUp" });

    expect(onMoveDown).toHaveBeenCalledTimes(1);
    expect(onMoveUp).toHaveBeenCalledTimes(1);
  });

  it("Given a pinned row, Then it has no reorder handle and says it stays first", () => {
    renderRow({
      pinned: true,
      device: device({ isSelf: true, kind: "desktop" }),
    });

    expect(
      screen.queryByRole("button", { name: /Reorder/ }),
    ).not.toBeInTheDocument();
    expect(screen.getByLabelText("Pinned first")).toBeInTheDocument();
  });

  it("Given a label that was computed with another name, Then the row still shows its own name and only takes the suffix", () => {
    renderRow({
      label: { name: "other-box", kind: "agentred", fingerprint: "" },
    });

    expect(screen.getByText("gpu-box")).toBeInTheDocument();
    expect(screen.getByText("(agentred)")).toBeInTheDocument();
    expect(screen.queryByText("other-box")).toBeNull();
  });

  it("Given the list says this name is shared, Then the row keeps the name and adds the kind and fingerprint, and its buttons use the same full label", () => {
    renderRow({
      label: {
        name: "gpu-box",
        kind: "desktop",
        fingerprint: "aaaaaa",
      },
    });

    expect(screen.getByText("gpu-box")).toBeInTheDocument();
    expect(screen.getByText(/Desktop · aaaaaa/)).toBeInTheDocument();
    expect(
      screen.getByRole("button", {
        name: "Expand gpu-box (Desktop · aaaaaa)",
      }),
    ).toBeInTheDocument();
  });

  it("Given Chinese, Then the same shared name adds the Chinese kind word and the fingerprint", async () => {
    await i18n.changeLanguage("zh-CN");
    renderRow({
      label: {
        name: "gpu-box",
        kind: "agentred",
        fingerprint: "bbbbbb",
      },
    });

    expect(screen.getByText(/agentred · bbbbbb/)).toBeInTheDocument();
    expect(
      screen.getByRole("button", {
        name: "展开 gpu-box（agentred · bbbbbb）",
      }),
    ).toBeInTheDocument();
  });

  it("Given host slots, Then the badges, meta, menu and extra content render inside the row", () => {
    renderRow({
      badges: <span>TLS pinned</span>,
      meta: <span>192.168.1.5</span>,
      menu: <button type="button">More</button>,
      children: <p>host note</p>,
    });

    expect(screen.getByText("TLS pinned")).toBeInTheDocument();
    expect(screen.getByText("192.168.1.5")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "More" })).toBeInTheDocument();
    expect(screen.getByText("host note")).toBeInTheDocument();
  });
});
