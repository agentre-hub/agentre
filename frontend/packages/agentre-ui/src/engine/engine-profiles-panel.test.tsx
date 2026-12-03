// W9：Agent 后端清单读失败时不出「还没有后端」空态（会诱导重复新建），原位说明 + 重试。
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { TouchProvider } from "../ui/touch";
import { EngineProfilesPanel } from "./engine-profiles";
import type { EngineProfileView, EngineSettingsPorts } from "./ports";

const backend = {
  id: 7,
  syncId: "cc-7",
  name: "My Claude",
  type: "claudecode",
  llmProviderKey: "",
  llmModelKey: "",
  envJson: "{}",
  defaultModel: "",
  modelRoutes: {},
  agentCount: 0,
} as unknown as EngineProfileView;

function ports(listEngineProfiles: EngineSettingsPorts["listEngineProfiles"]) {
  return {
    listEngineProfiles,
    listProviders: vi.fn().mockResolvedValue([]),
    listModels: vi.fn().mockResolvedValue([]),
    hasLocalDevice: true,
    engineProfiles: {
      references: vi.fn().mockResolvedValue({ agents: [], departments: [] }),
      setAccountDefault: vi.fn(),
      deviceStatus: vi.fn().mockResolvedValue([]),
    },
  } as unknown as EngineSettingsPorts;
}

const failThenOk = () =>
  vi
    .fn()
    .mockRejectedValueOnce(new Error("request timed out after 15000ms"))
    .mockResolvedValue([backend]);

describe("EngineProfilesPanel 读失败（W9）", () => {
  it("清单读失败：不出空态与「添加第一个」，原位说明 + 重试，重试后出清单", async () => {
    const user = userEvent.setup();
    const listEngineProfiles = failThenOk();
    render(
      <TouchProvider>
        <EngineProfilesPanel ports={ports(listEngineProfiles)} />
      </TouchProvider>,
    );

    const notice = await screen.findByTestId("backend-load-failure");
    expect(notice).toHaveTextContent("Engine profiles didn't load");
    // 读失败只说本地化的人话：上面那条 flash 与它的「详情」都不再带原文。
    expect(document.body.textContent).not.toMatch(/timed out after|15000/);
    expect(screen.queryByText("No engine profiles yet")).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Add First Profile" }),
    ).toBeNull();

    await user.click(within(notice).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("My Claude")).toBeInTheDocument();
    expect(screen.queryByTestId("backend-load-failure")).toBeNull();
  });

  it("真的没有后端：仍是空态，没有失败说明", async () => {
    render(
      <EngineProfilesPanel ports={ports(vi.fn().mockResolvedValue([]))} />,
    );
    expect(
      await screen.findByText("No engine profiles yet"),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("backend-load-failure")).toBeNull();
  });

  it("触屏：重试 44px；桌面（不传触屏）保持原样：空态 + 条幅带原文详情", async () => {
    const { unmount } = render(
      <EngineProfilesPanel ports={ports(failThenOk())} />,
    );
    const banner = await screen.findByRole("status");
    expect(
      within(banner).getByText("Engine profiles didn't load"),
    ).toBeInTheDocument();
    expect(
      within(banner)
        .getByText("request timed out after 15000ms")
        .closest("details"),
    ).not.toBeNull();
    expect(screen.getByText("No engine profiles yet")).toBeInTheDocument();
    expect(screen.queryByTestId("backend-load-failure")).toBeNull();
    unmount();
    render(
      <TouchProvider>
        <EngineProfilesPanel ports={ports(failThenOk())} />
      </TouchProvider>,
    );
    expect(
      within(await screen.findByTestId("backend-load-failure")).getByRole(
        "button",
        { name: "Retry" },
      ),
    ).toHaveClass("min-h-11");
  });
});
