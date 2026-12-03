import { beforeEach, describe, expect, it } from "vitest";

import { useSettingsDialogStore } from "@/stores/settings-dialog-store";

import { openDeviceInSettings, useDeviceFocusStore } from "../device-focus";

// 引擎配置「各设备上」点一行：打开设置 › 设备，并让那台设备展开（设备页读这个请求）。
describe("openDeviceInSettings", () => {
  beforeEach(() => {
    useSettingsDialogStore.setState({ open: true, page: "engine-profile" });
    useDeviceFocusStore.setState({ fingerprint: null });
  });

  it("switches the settings dialog to the Devices page and records which device to expand", () => {
    openDeviceInSettings("sha256:box");

    expect(useSettingsDialogStore.getState().page).toBe("remote-devices");
    expect(useSettingsDialogStore.getState().open).toBe(true);
    expect(useDeviceFocusStore.getState().fingerprint).toBe("sha256:box");
  });

  it("the request is consumed once, so reopening the page later does not re-expand", () => {
    openDeviceInSettings("sha256:box");

    expect(useDeviceFocusStore.getState().consume()).toBe("sha256:box");
    expect(useDeviceFocusStore.getState().fingerprint).toBeNull();
    expect(useDeviceFocusStore.getState().consume()).toBeNull();
  });
});
