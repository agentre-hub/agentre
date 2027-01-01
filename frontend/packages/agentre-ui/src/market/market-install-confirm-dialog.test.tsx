import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  createMockPluginsPort,
  sampleDevices,
} from "../plugins/__testing__/fixtures";
import type { MarketCatalogItemView, PluginsPort } from "../plugins/types";
import { installJobs } from "./install-jobs";
import { MarketInstallConfirmDialog } from "./market-install-confirm-dialog";

const item: MarketCatalogItemView = {
  id: "cat-relay",
  kind: "plugin",
  key: "relay",
  name: "Relay",
  version: "0.1.0",
  description: "Runs on one device",
  publisher: "nova-labs",
  categories: [],
  sourceSyncId: "src-team",
  sourceName: "Nova Labs",
  sourceSpec: { type: "index", sourceSyncId: "src-team", official: false },
  official: false,
  permissions: [],
  placementRequired: "device",
};

const freshDevices = (offline?: string) =>
  sampleDevices.map((device) =>
    device.fingerprint === offline ? { ...device, online: false } : device,
  );

function dialog(
  port: PluginsPort,
  props: Partial<React.ComponentProps<typeof MarketInstallConfirmDialog>> = {},
) {
  return (
    <MarketInstallConfirmDialog
      open
      onOpenChange={vi.fn()}
      item={item}
      devices={sampleDevices}
      port={port}
      {...props}
    />
  );
}

async function pick(name: RegExp) {
  await userEvent.click(screen.getByRole("combobox"));
  await userEvent.click(await screen.findByRole("option", { name }));
}

async function installedOn(port: PluginsPort) {
  await userEvent.click(screen.getByRole("button", { name: /^Install$/i }));
  await waitFor(() => expect(port.installFromMarket).toHaveBeenCalledTimes(1));
  return vi.mocked(port.installFromMarket).mock.calls[0][0].deviceFingerprint;
}

afterEach(() => {
  for (const job of installJobs.getSnapshot()) installJobs.dismiss(job.id);
});

describe("MarketInstallConfirmDialog: the device to install on", () => {
  it("Given another device was picked, When the device list is read again, Then it installs on the picked one", async () => {
    const port = createMockPluginsPort();
    const { rerender } = render(dialog(port));
    await pick(/build-server/i);

    rerender(dialog(port, { devices: freshDevices() }));

    expect(await installedOn(port)).toBe("dev-build");
  });

  it("Given the picked device goes offline, When the list is read again, Then an online one takes its place", async () => {
    const port = createMockPluginsPort();
    const { rerender } = render(dialog(port));
    await pick(/build-server/i);

    rerender(dialog(port, { devices: freshDevices("dev-build") }));

    expect(await installedOn(port)).toBe("dev-mac");
  });

  it("Given the list is empty when the dialog opens, When devices arrive, Then the current device is the default", async () => {
    const port = createMockPluginsPort();
    const { rerender } = render(dialog(port, { devices: [] }));

    rerender(dialog(port, { devices: freshDevices() }));

    expect(await installedOn(port)).toBe("dev-mac");
  });

  it("Given the current device already has it, Then the default is a device that does not", async () => {
    const port = createMockPluginsPort();
    render(dialog(port, { installedOn: ["dev-mac"] }));

    expect(await installedOn(port)).toBe("dev-build");
  });

  it("Given a device was picked, When the dialog is opened again, Then it starts from the default", async () => {
    const port = createMockPluginsPort();
    const { rerender } = render(dialog(port));
    await pick(/build-server/i);

    rerender(dialog(port, { open: false }));
    rerender(dialog(port));

    expect(await installedOn(port)).toBe("dev-mac");
  });
});
