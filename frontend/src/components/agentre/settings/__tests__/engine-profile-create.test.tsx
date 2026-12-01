import { act, render } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { useSettingsDialogStore } from "@/stores/settings-dialog-store";

// 共享面板只看它收到的 createRequest：这里把它换成记录 props 的替身，测的是宿主那一段
// 「请求 → 打开设置 › 引擎配置 → 面板收到一次新建」。
const panelProps = vi.hoisted(() => [] as Array<{ createRequest?: number }>);
vi.mock("@agentre-hub/agentre-ui", async (importActual) => ({
  ...(await importActual<typeof import("@agentre-hub/agentre-ui")>()),
  EngineProfilesPanel: (props: { createRequest?: number }) => {
    panelProps.push(props);
    return null;
  },
}));
vi.mock("../../engine-ports-desktop", () => ({
  createDesktopEngineSettingsPorts: () => ({}),
}));
vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: () => () => {},
}));

import { EngineProfilesPanel } from "../../engine-profiles";
import {
  openEngineProfileCreate,
  useEngineProfileCreateStore,
} from "../engine-profile-create";

const lastCreateRequest = () => panelProps.at(-1)?.createRequest;

describe("openEngineProfileCreate", () => {
  beforeEach(() => {
    panelProps.length = 0;
    useSettingsDialogStore.setState({ open: false, page: "appearance" });
    useEngineProfileCreateStore.setState({ pending: null });
  });

  it("Given a request from elsewhere, When it is made, Then the settings dialog opens on Engine Profiles and the request waits to be consumed", () => {
    openEngineProfileCreate();

    expect(useSettingsDialogStore.getState()).toMatchObject({
      open: true,
      page: "engine-profile",
    });
    expect(useEngineProfileCreateStore.getState().consume()).not.toBeNull();
    expect(useEngineProfileCreateStore.getState().consume()).toBeNull();
  });

  it("Given a pending request, When the Engine Profiles panel mounts, Then it receives one create request and a later remount receives none", () => {
    openEngineProfileCreate();
    const first = render(<EngineProfilesPanel />);
    expect(lastCreateRequest()).toEqual(expect.any(Number));
    first.unmount();

    panelProps.length = 0;
    render(<EngineProfilesPanel />);
    expect(lastCreateRequest()).toBeUndefined();
  });

  it("Given the panel is already showing, When another request arrives, Then the panel receives a new create request value", () => {
    render(<EngineProfilesPanel />);
    expect(lastCreateRequest()).toBeUndefined();

    act(() => openEngineProfileCreate());
    const firstValue = lastCreateRequest();
    expect(firstValue).toEqual(expect.any(Number));

    act(() => openEngineProfileCreate());
    expect(lastCreateRequest()).not.toBe(firstValue);
  });
});
