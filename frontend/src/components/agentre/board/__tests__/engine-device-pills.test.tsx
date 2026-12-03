import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

const appMocks = vi.hoisted(() => ({
  ListNewSessionCandidates: vi.fn(),
}));
vi.mock("../../../../../wailsjs/go/app/App", () => appMocks);
vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: () => () => {},
}));

import { BoardDevicePill } from "../device-pill";
import { BoardEnginePill } from "../engine-pill";

// 看板任务的「引擎配置」与「设备」两项的桌面端接线（规格 2026-11-25「看板任务」）：呈现与
// 「删掉的引擎配置退回跟随成员」由共享包自己的测试钉住（agentre-ui
// src/board/board-exec-pickers.test.tsx）；这里钉的是本地 id 的数字 ↔ 字符串换算、派发函数
// 的入参与派发结果（本机、路径、原因）怎样换成包的候选。

const PROFILES = [
  { id: 1, name: "Standard", type: "claudecode", llmProviderName: "Anthropic" },
  { id: 2, name: "Review", type: "codex", llmProviderName: "" },
];

describe("BoardEnginePill", () => {
  it("Given no engine profile on the task, When the pill renders, Then it follows the member; picking one hands its id to the host", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    const onChange = vi.fn();
    render(
      <BoardEnginePill
        className="pill"
        profiles={PROFILES}
        loaded
        value={null}
        onChange={onChange}
      />,
    );
    const pill = screen.getByTestId("board-engine-pill");
    expect(pill).toHaveTextContent("Follow the member");
    await user.click(pill);
    await user.click(await screen.findByTestId("board-engine-row-2"));
    expect(onChange).toHaveBeenCalledWith(2);
  });

  it("Given a chosen profile, When the pill renders, Then it names it; choosing follow-member clears it", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    const onChange = vi.fn();
    render(
      <BoardEnginePill
        className="pill"
        profiles={PROFILES}
        loaded
        value={2}
        onChange={onChange}
      />,
    );
    await user.click(screen.getByTestId("board-engine-pill"));
    expect(screen.getByTestId("board-engine-pill")).toHaveTextContent("Review");
    await user.click(await screen.findByTestId("board-engine-row-follow"));
    expect(onChange).toHaveBeenCalledWith(null);
  });
});

function plan() {
  return {
    found: true,
    chosen: "fp-self",
    chosenBy: "account_order",
    manualUnavailable: false,
    engine: { id: 1, name: "Standard", runtime: "claudecode" },
    devices: [
      {
        fingerprint: "fp-self",
        name: "",
        kind: "desktop",
        isSelf: true,
        eligible: true,
        chosen: true,
        projectPath: "/Users/me/code/agentre",
      },
      {
        fingerprint: "fp-box",
        name: "build-server",
        kind: "agentred",
        isSelf: false,
        eligible: false,
        chosen: false,
        projectPath: "",
        reason: { code: "offline", lastSeen: 0 },
      },
    ],
  };
}

describe("BoardDevicePill", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    appMocks.ListNewSessionCandidates.mockResolvedValue(plan());
  });

  it("Given no device on the task, When the picker opens, Then it says devices are picked automatically and lists them in dispatch order with paths and reasons, asked with the task's engine profile", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(
      <BoardDevicePill
        className="pill"
        agentId={5}
        projectId={3}
        engineProfileId={2}
        value=""
        onChange={() => {}}
      />,
    );
    const pill = screen.getByTestId("board-device-pill");
    expect(pill).toHaveTextContent("Pick automatically");
    await waitFor(() =>
      expect(appMocks.ListNewSessionCandidates).toHaveBeenCalledWith(
        expect.objectContaining({
          agentId: 5,
          projectId: 3,
          engineProfileId: 2,
          manualDevice: "",
        }),
      ),
    );

    await user.click(pill);
    const self = await screen.findByTestId("board-device-row-fp-self");
    expect(self).toHaveTextContent("This computer");
    expect(self).toHaveTextContent("/Users/me/code/agentre");
    const box = screen.getByTestId("board-device-row-fp-box");
    expect(box).toHaveTextContent("Offline");
    expect(box).toBeDisabled();
  });

  it("Given a device is picked, When clicked, Then the host gets its fingerprint; picking auto clears it", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    const onChange = vi.fn();
    render(
      <BoardDevicePill
        className="pill"
        agentId={5}
        projectId={null}
        engineProfileId={null}
        value="fp-self"
        onChange={onChange}
      />,
    );
    await waitFor(() =>
      expect(screen.getByTestId("board-device-pill")).toHaveTextContent(
        "This computer",
      ),
    );
    await user.click(screen.getByTestId("board-device-pill"));
    await user.click(await screen.findByTestId("board-device-row-auto"));
    expect(onChange).toHaveBeenCalledWith("");
    expect(appMocks.ListNewSessionCandidates).toHaveBeenCalledWith(
      expect.objectContaining({ projectId: 0, engineProfileId: 0 }),
    );
  });
});
