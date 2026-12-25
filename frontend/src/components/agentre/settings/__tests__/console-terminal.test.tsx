import "@testing-library/jest-dom/vitest";

import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

const KEY = "device.console_terminal";

const getMock = vi.fn(
  (_req: { key: string }): Promise<{ value: string }> =>
    Promise.reject(new Error("nf")),
);
const updateMock = vi.fn(
  (_req: unknown): Promise<unknown> => Promise.resolve({}),
);
vi.mock("../../../../../wailsjs/go/app/App", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  GetAppSetting: (req: { key: string }) => getMock(req),
  UpdateAppSettings: (req: unknown) => updateMock(req),
}));
vi.mock("../../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: () => () => {},
}));
vi.mock("../../remote-devices/remote-devices-panel", () => ({
  RemoteDevicesPanel: () => null,
}));

const toast = vi.hoisted(() => ({ error: vi.fn(), success: vi.fn() }));
vi.mock("sonner", () => ({ toast }));

import { useSettingsDialogStore } from "@/stores/settings-dialog-store";
import i18n from "../../../../i18n";
import { SettingsPage } from "../page";

function renderDevicesPage() {
  useSettingsDialogStore.setState({ open: true, page: "remote-devices" });
  render(
    <MemoryRouter>
      <SettingsPage
        effectiveTheme="light"
        onThemePreferenceChange={() => {}}
        themePreference="system"
      />
    </MemoryRouter>,
  );
  return screen.findByRole("switch", { name: "允许控制台使用终端" });
}

beforeEach(async () => {
  vi.clearAllMocks();
  getMock.mockImplementation(() => Promise.reject(new Error("nf")));
  await i18n.changeLanguage("zh-CN");
});

describe("设置 → 设备：允许控制台使用终端", () => {
  it("没设置过时是关的", async () => {
    expect(await renderDevicesPage()).not.toBeChecked();
    expect(getMock).toHaveBeenCalledWith({ key: KEY });
  });

  it("已存 true 时是开的，关掉写回 false", async () => {
    getMock.mockImplementation(() => Promise.resolve({ value: "true" }));
    const toggle = await renderDevicesPage();
    await waitFor(() => expect(toggle).toBeChecked());
    await userEvent.click(toggle);
    expect(updateMock).toHaveBeenLastCalledWith({
      entries: [{ key: KEY, value: "false" }],
    });
    await waitFor(() => expect(toggle).not.toBeChecked());
  });

  it("写回失败时提示保存失败，开关留在原位", async () => {
    updateMock.mockImplementationOnce(() => Promise.reject(new Error("db")));
    const toggle = await renderDevicesPage();
    await userEvent.click(toggle);
    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith("保存失败", expect.anything()),
    );
    expect(toggle).not.toBeChecked();
  });

  it("英文文案", async () => {
    await renderDevicesPage();
    await i18n.changeLanguage("en");
    expect(
      await screen.findByRole("switch", {
        name: "Allow the console to use the terminal",
      }),
    ).toBeInTheDocument();
  });
});
