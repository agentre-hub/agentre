import { render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AppRoot } from "../app-root";
import { useTabSettingsStore } from "@/stores/tab-settings-store";

vi.mock("../../wailsjs/runtime/runtime", async () => {
  const actual = await vi.importActual<
    typeof import("../../wailsjs/runtime/runtime")
  >("../../wailsjs/runtime/runtime");
  return {
    ...actual,
    EventsOn: vi.fn(() => () => {}),
    EventsOff: vi.fn(),
    // 没有标签页时就是新建对话页，输入框会登记拖放。
    OnFileDrop: vi.fn(),
    OnFileDropOff: vi.fn(),
  };
});

type Bindings = Record<string, (...args: unknown[]) => unknown>;

let phase = "booting";
const listChatAgents = vi.fn(() => Promise.resolve({ items: [] }));
const setUILanguage = vi.fn(() => Promise.resolve());

beforeEach(() => {
  phase = "booting";
  listChatAgents.mockClear();
  setUILanguage.mockClear();
  const bindings: Bindings = {
    BootStatus: () =>
      Promise.resolve({
        phase,
        step: "migrate",
        error: "",
        displayName: "Agentre",
        version: "dev",
        commit: "dev",
        platform: "darwin/arm64",
        logsDir: "",
        dataDir: "",
        dataDirExists: false,
      }),
    ListChatAgents: listChatAgents,
    SetUILanguage: setUILanguage,
  };
  Object.defineProperty(window, "go", {
    configurable: true,
    value: { app: { App: bindings } },
  });
});

afterEach(() => {
  Reflect.deleteProperty(window, "go");
  vi.restoreAllMocks();
});

describe("AppRoot", () => {
  it("Given boot is still running, Then the main app is not mounted and makes no data calls until boot is ready", async () => {
    const load = vi.spyOn(useTabSettingsStore.getState(), "load");
    render(<AppRoot />);

    expect(await screen.findByRole("status")).toBeInTheDocument();
    expect(
      screen.queryByRole("complementary", { name: "Primary navigation" }),
    ).not.toBeInTheDocument();
    expect(listChatAgents).not.toHaveBeenCalled();
    expect(load).not.toHaveBeenCalled();
    expect(setUILanguage).not.toHaveBeenCalled();

    phase = "ready";
    expect(
      await screen.findByRole("complementary", { name: "Primary navigation" }),
    ).toBeInTheDocument();
    await waitFor(() => expect(load).toHaveBeenCalledTimes(1));
    // 界面语言要等后端就绪才报（注入会话的记忆段落跟随它）。
    expect(setUILanguage).toHaveBeenCalledTimes(1);
    expect(setUILanguage).toHaveBeenCalledWith("en");
  });
});
