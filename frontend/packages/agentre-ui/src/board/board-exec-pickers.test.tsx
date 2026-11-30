import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import * as React from "react";
import { describe, expect, it, vi } from "vitest";

import * as pkg from "../index";
import { BoardDevicePill, type BoardDeviceOption } from "./board-device-pill";
import { BoardEnginePill, type BoardEngineOption } from "./board-engine-pill";

// 看板任务的「引擎配置」与「设备」两颗（规格 2026-11-25「看板任务」）：都可选；从任务开会话
// 时分别作本会话的引擎配置与手动指定的设备，规则同新会话。两端画的是这一份，候选由宿主算。

const PROFILES: BoardEngineOption[] = [
  { id: "1", name: "Standard", type: "claudecode", providerName: "Anthropic" },
  { id: "2", name: "Review", type: "codex" },
];

const DEVICES: BoardDeviceOption[] = [
  {
    fingerprint: "fp-self",
    name: "",
    kind: "desktop",
    isSelf: true,
    eligible: true,
    projectPath: "/Users/me/code/agentre",
  },
  {
    fingerprint: "fp-box",
    name: "build-server",
    kind: "agentred",
    eligible: false,
    reason: { code: "offline", lastSeen: 0 },
  },
];

describe("BoardEnginePill", () => {
  it("Given no engine profile on the task, When the pill renders, Then it follows the member in muted text; picking one hands its id to the host", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    const onChange = vi.fn();
    render(
      <BoardEnginePill
        className="pill"
        profiles={PROFILES}
        loaded
        value=""
        onChange={onChange}
      />,
    );
    const pill = screen.getByTestId("board-engine-pill");
    expect(pill).toHaveTextContent(/^Follow the member$/);
    expect(pill).toHaveAccessibleName(
      "Choose the engine profile this task uses",
    );
    expect(pill.querySelector("svg.lucide-cpu")).not.toBeNull();
    await user.click(pill);
    expect(await screen.findByText("Which engine profile")).toBeInTheDocument();
    expect(screen.getByTestId("board-engine-row-1")).toHaveTextContent(
      "Anthropic",
    );
    await user.click(screen.getByTestId("board-engine-row-2"));
    expect(onChange).toHaveBeenCalledWith("2");
  });

  it("Given a chosen profile, When the pill renders, Then it names it; choosing follow-member clears it", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    const onChange = vi.fn();
    render(
      <BoardEnginePill
        className="pill"
        profiles={PROFILES}
        loaded
        value="2"
        onChange={onChange}
      />,
    );
    expect(screen.getByTestId("board-engine-pill")).toHaveTextContent(
      /^Review$/,
    );
    await user.click(screen.getByTestId("board-engine-pill"));
    await user.click(await screen.findByTestId("board-engine-row-follow"));
    expect(onChange).toHaveBeenCalledWith("");
  });

  it("Given the task's profile was deleted, When the list loads, Then the choice is dropped; Given the list never loaded, Then it is left alone", async () => {
    const onChange = vi.fn();
    const { rerender } = render(
      <BoardEnginePill
        className="pill"
        profiles={[]}
        loaded={false}
        value="9"
        onChange={onChange}
      />,
    );
    expect(onChange).not.toHaveBeenCalled();
    rerender(
      <BoardEnginePill
        className="pill"
        profiles={PROFILES}
        loaded
        value="9"
        onChange={onChange}
      />,
    );
    await waitFor(() => expect(onChange).toHaveBeenCalledWith(""));
  });

  it("Given the host controls the open state, When the trigger is clicked, Then it asks the host and follows the host's answer", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    const onOpenChange = vi.fn();
    function Host() {
      const [open, setOpen] = React.useState(false);
      return (
        <>
          <button type="button" onClick={() => setOpen(false)}>
            host-close
          </button>
          <BoardEnginePill
            className="pill"
            profiles={PROFILES}
            loaded
            value=""
            onChange={() => {}}
            open={open}
            onOpenChange={(next) => {
              onOpenChange(next);
              setOpen(next);
            }}
          />
        </>
      );
    }
    render(<Host />);
    await user.click(screen.getByTestId("board-engine-pill"));
    expect(onOpenChange).toHaveBeenCalledWith(true);
    expect(
      await screen.findByTestId("board-engine-row-follow"),
    ).toBeInTheDocument();
    await user.click(screen.getByText("host-close"));
    await waitFor(() =>
      expect(screen.queryByTestId("board-engine-row-follow")).toBeNull(),
    );
  });
});

describe("BoardDevicePill", () => {
  it("Given no device on the task, When the picker opens, Then it says devices are picked automatically and lists every device in the host's order with paths and the reason it can't run", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(
      <BoardDevicePill
        className="pill"
        devices={DEVICES}
        value=""
        onChange={() => {}}
      />,
    );
    const pill = screen.getByTestId("board-device-pill");
    expect(pill).toHaveTextContent(/^Pick automatically$/);
    expect(pill).toHaveAccessibleName("Choose the device this task runs on");

    await user.click(pill);
    expect(
      await screen.findByText("Which device to run on"),
    ).toBeInTheDocument();
    const rows = screen
      .getAllByTestId(/^board-device-row-/)
      .map((row) => row.dataset.testid);
    expect(rows).toEqual([
      "board-device-row-auto",
      "board-device-row-fp-self",
      "board-device-row-fp-box",
    ]);
    const self = screen.getByTestId("board-device-row-fp-self");
    expect(self).toHaveTextContent("This computer");
    expect(self).toHaveTextContent("/Users/me/code/agentre");
    const box = screen.getByTestId("board-device-row-fp-box");
    expect(box).toHaveTextContent("build-server");
    expect(box).toHaveTextContent("Offline");
    expect(box).toBeDisabled();
  });

  it("Given a device is picked, When the pill renders, Then it names it; picking auto clears it", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    const onChange = vi.fn();
    render(
      <BoardDevicePill
        className="pill"
        devices={DEVICES}
        value="fp-self"
        onChange={onChange}
      />,
    );
    expect(screen.getByTestId("board-device-pill")).toHaveTextContent(
      /^This computer$/,
    );
    await user.click(screen.getByTestId("board-device-pill"));
    await user.click(await screen.findByTestId("board-device-row-auto"));
    expect(onChange).toHaveBeenCalledWith("");
  });

  it("Given the picked device is no longer a candidate, When the pill renders, Then it still shows the stored fingerprint rather than pretending it is automatic", () => {
    render(
      <BoardDevicePill
        className="pill"
        devices={[]}
        value="fp-gone"
        onChange={() => {}}
      />,
    );
    expect(screen.getByTestId("board-device-pill")).toHaveTextContent(
      /^fp-gone$/,
    );
  });

  it("Given two devices share a name, Then the closed pill and each row use the same kind plus fingerprint label", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    const devices: BoardDeviceOption[] = [
      {
        fingerprint: "sha256:aaaaaa1111",
        name: "build-server",
        kind: "agentred",
        eligible: true,
      },
      {
        fingerprint: "sha256:bbbbbb2222",
        name: "build-server",
        kind: "agentred",
        eligible: true,
      },
    ];
    render(
      <BoardDevicePill
        className="pill"
        devices={devices}
        value="sha256:aaaaaa1111"
        onChange={() => {}}
      />,
    );

    expect(screen.getByTestId("board-device-pill")).toHaveTextContent(
      "build-server (agentred · aaaaaa)",
    );
    await user.click(screen.getByTestId("board-device-pill"));
    expect(
      screen.getByTestId("board-device-row-sha256:aaaaaa1111"),
    ).toHaveTextContent("build-server (agentred · aaaaaa)");
    expect(
      screen.getByTestId("board-device-row-sha256:bbbbbb2222"),
    ).toHaveTextContent("build-server (agentred · bbbbbb)");
  });

  it("Given a local device without a fingerprint and an agentred with the same name, Then the pill and rows add only their kind", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    const devices: BoardDeviceOption[] = [
      { fingerprint: "", name: "box", kind: "desktop", eligible: true },
      {
        fingerprint: "sha256:aaaaaa1111",
        name: "box",
        kind: "agentred",
        eligible: true,
      },
    ];
    render(
      <BoardDevicePill
        className="pill"
        devices={devices}
        value="sha256:aaaaaa1111"
        onChange={() => {}}
      />,
    );

    expect(screen.getByTestId("board-device-pill")).toHaveTextContent(
      "box (agentred)",
    );
    await user.click(screen.getByTestId("board-device-pill"));
    const localRow = screen.getByTestId("board-device-row-");
    expect(localRow).toHaveTextContent("box (Desktop)");
    const suffix = within(localRow).getByText("(Desktop)");
    expect(suffix).toHaveClass("shrink-0");
    expect(suffix).not.toHaveClass("truncate");
    expect(screen.queryByText(/undefined/)).toBeNull();
  });

  it("Given an eligible device, When it is picked, Then the host gets its fingerprint", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    const onChange = vi.fn();
    render(
      <BoardDevicePill
        className="pill"
        devices={DEVICES}
        value=""
        onChange={onChange}
      />,
    );
    await user.click(screen.getByTestId("board-device-pill"));
    await user.click(await screen.findByTestId("board-device-row-fp-self"));
    expect(onChange).toHaveBeenCalledWith("fp-self");
  });
});

describe("public API", () => {
  it("exports both pills from the barrel", () => {
    expect(
      ["BoardDevicePill", "BoardEnginePill"].filter((name) => !(name in pkg)),
    ).toEqual([]);
  });
});
