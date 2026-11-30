import "@testing-library/jest-dom/vitest";
import { render, screen, within } from "@testing-library/react";
import i18n from "i18next";
import { describe, expect, it, vi } from "vitest";

import { EngineProfileDevices } from "./engine-profile-devices";
import type { EngineDeviceStatusView, EngineSettingsPorts } from "./ports";
import { EngineSettingsPortsProvider } from "./ports-context";

// 「各设备上」按整份派发结果给同名设备加类型与指纹（spec 2026-11-30「同名设备」）。

function renderDevices(devices: EngineDeviceStatusView[]) {
  const ports = {
    engineProfiles: {
      deviceStatus: vi.fn().mockResolvedValue(devices),
    },
  } as unknown as EngineSettingsPorts;
  render(
    <EngineSettingsPortsProvider ports={ports}>
      <EngineProfileDevices profileId={1} />
    </EngineSettingsPortsProvider>,
  );
}

describe("EngineProfileDevices · same-name devices", () => {
  it("Given two devices with one name and kind, Then both rows add the kind and their own fingerprint while a unique device stays plain", async () => {
    renderDevices([
      {
        fingerprint: "sha256:aaaaaa1111",
        name: "build-box",
        kind: "agentred",
        eligible: true,
      },
      {
        fingerprint: "sha256:bbbbbb2222",
        name: "build-box",
        kind: "agentred",
        eligible: true,
      },
      {
        fingerprint: "sha256:cccccc3333",
        name: "office-mac",
        kind: "desktop",
        eligible: true,
      },
    ]);

    const section = await screen.findByRole("region", {
      name: "On each device",
    });
    expect(within(section).getAllByText("build-box")).toHaveLength(2);
    expect(within(section).getByText(/agentred · aaaaaa/)).toBeInTheDocument();
    expect(within(section).getByText(/agentred · bbbbbb/)).toBeInTheDocument();
    expect(within(section).getByText("office-mac")).toBeInTheDocument();
    expect(within(section).queryByText(/Desktop/)).toBeNull();
  });

  it("Given the same name but different kinds, Then each row adds only its kind", async () => {
    renderDevices([
      {
        fingerprint: "sha256:aaaaaa1111",
        name: "box",
        kind: "desktop",
        eligible: true,
      },
      {
        fingerprint: "sha256:bbbbbb2222",
        name: "box",
        kind: "agentred",
        eligible: true,
      },
    ]);

    const section = await screen.findByRole("region", {
      name: "On each device",
    });
    expect(within(section).getByText(/\(Desktop\)/)).toBeInTheDocument();
    expect(within(section).getByText(/\(agentred\)/)).toBeInTheDocument();
    expect(within(section).queryByText(/aaaaaa|bbbbbb/)).toBeNull();
  });

  it("Given a local device without a fingerprint and an agentred with the same name, Then both add only their kind and the suffix is separate", async () => {
    await i18n.changeLanguage("en");
    renderDevices([
      {
        fingerprint: "",
        name: "box",
        kind: "desktop",
        isSelf: true,
        eligible: true,
      },
      {
        fingerprint: "",
        name: "box",
        kind: "agentred",
        eligible: true,
      },
    ]);

    const section = await screen.findByRole("region", {
      name: "On each device",
    });
    const names = within(section).getAllByText("box");
    const desktop = within(section).getByText("(Desktop)");
    const agentred = within(section).getByText("(agentred)");
    expect(names).toHaveLength(2);
    for (const name of names) expect(name).toHaveClass("truncate");
    for (const suffix of [desktop, agentred]) {
      expect(suffix).toHaveClass("shrink-0");
      expect(suffix).not.toHaveClass("truncate");
    }
    expect(within(section).queryByText(/undefined|abcdef/)).toBeNull();
  });

  it("Given Chinese, Then the rows use the Chinese kind wording", async () => {
    await i18n.changeLanguage("zh-CN");
    renderDevices([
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
    ]);

    const section = await screen.findByRole("region", { name: "各设备上" });
    expect(within(section).getByText(/agentred · aaaaaa/)).toBeInTheDocument();
    expect(within(section).getByText(/agentred · bbbbbb/)).toBeInTheDocument();
    expect(within(section).queryByText(/Desktop/)).toBeNull();
  });
});
