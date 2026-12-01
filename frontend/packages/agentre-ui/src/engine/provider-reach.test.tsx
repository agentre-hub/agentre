import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { LlmProvidersPanel } from "./llm-providers";
import type {
  EngineSettingsPorts,
  ProviderReachPorts,
  ProviderReachView,
} from "./ports";

// 决策 14：供应商可选「谁能连到」——任何设备（默认）/ 只有这些设备，显示在供应商详情里。

const PROVIDER = {
  id: 8,
  providerKey: "p-8",
  name: "Local Ollama",
  type: "ollama",
  baseUrl: "http://localhost:11434",
  hasApiKey: false,
  enabled: true,
  defaultModelKey: "",
};

function setup(
  initial: ProviderReachView,
  overrides: Partial<ProviderReachPorts> = {},
) {
  let current = initial;
  const reach: ProviderReachPorts = {
    get: vi.fn(async () => current),
    set: vi.fn(async (_id, next) => {
      current = next;
      return next;
    }),
    devices: vi.fn().mockResolvedValue([
      { fingerprint: "fp-mac", name: "My Mac", kind: "desktop" },
      { fingerprint: "fp-box", name: "gpu-box", kind: "agentred" },
    ]),
    ...overrides,
  };
  const ports = {
    listProviders: vi.fn().mockResolvedValue([PROVIDER]),
    listModels: vi.fn().mockResolvedValue([]),
    listEngineProfiles: vi.fn().mockResolvedValue([]),
    providerReach: reach,
  } as unknown as EngineSettingsPorts;
  return { ports, reach };
}

async function renderDetail(ports: EngineSettingsPorts) {
  render(
    <LlmProvidersPanel
      ports={ports}
      layer="detail"
      selectedId={8}
      onSelect={vi.fn()}
    />,
  );
  return await screen.findByRole("group", { name: "Who can reach" });
}

describe("Provider reach control", () => {
  it("Given reach 'any', When the detail renders, Then 'Any device' is selected and no device chips show", async () => {
    const { ports, reach } = setup({ mode: "any", devices: [] });
    const group = await renderDetail(ports);

    expect(reach.get).toHaveBeenCalledWith(8);
    await waitFor(() =>
      expect(
        within(group).getByRole("tab", { name: "Any device" }),
      ).toHaveAttribute("aria-selected", "true"),
    );
    expect(within(group).queryByText("gpu-box")).toBeNull();
  });

  it("Given reach limited to a device, When the detail renders, Then its chip shows by device name", async () => {
    const { ports } = setup({ mode: "devices", devices: ["fp-box"] });
    const group = await renderDetail(ports);

    expect(await within(group).findByText("gpu-box")).toBeInTheDocument();
    expect(
      within(group).getByRole("tab", { name: "Only these devices" }),
    ).toHaveAttribute("aria-selected", "true");
  });

  it("Given 'any', When switching to 'Only these devices' and adding a device, Then the port saves mode devices with that fingerprint", async () => {
    const { ports, reach } = setup({ mode: "any", devices: [] });
    const user = userEvent.setup();
    const group = await renderDetail(ports);

    await user.click(
      within(group).getByRole("tab", { name: "Only these devices" }),
    );
    // 还没选设备：这只是草稿，不写（至少要有一台）。
    expect(reach.set).not.toHaveBeenCalled();

    await user.click(within(group).getByRole("button", { name: "Add device" }));
    await user.click(await screen.findByRole("menuitem", { name: "gpu-box" }));

    await waitFor(() =>
      expect(reach.set).toHaveBeenCalledWith(8, {
        mode: "devices",
        devices: ["fp-box"],
      }),
    );
    expect(await within(group).findByText("gpu-box")).toBeInTheDocument();
  });

  it("Given a limited provider with two devices, When one is removed, Then the remaining one is saved; with one left it cannot be removed", async () => {
    const { ports, reach } = setup({
      mode: "devices",
      devices: ["fp-mac", "fp-box"],
    });
    const user = userEvent.setup();
    const group = await renderDetail(ports);

    await user.click(
      await within(group).findByRole("button", { name: "Remove gpu-box" }),
    );
    await waitFor(() =>
      expect(reach.set).toHaveBeenCalledWith(8, {
        mode: "devices",
        devices: ["fp-mac"],
      }),
    );
    await waitFor(() =>
      expect(
        within(group).queryByRole("button", { name: /^Remove / }),
      ).toBeNull(),
    );
  });

  it("Given same-name devices, Then selected chips, remove labels and the add menu all use the label implied by the whole device list", async () => {
    const user = userEvent.setup();
    const { ports } = setup(
      {
        mode: "devices",
        devices: ["sha256:aaaaaa1111", "sha256:bbbbbb2222"],
      },
      {
        devices: vi.fn().mockResolvedValue([
          {
            fingerprint: "sha256:aaaaaa1111",
            name: "box",
            kind: "desktop",
          },
          {
            fingerprint: "sha256:bbbbbb2222",
            name: "box",
            kind: "desktop",
          },
          {
            fingerprint: "sha256:cccccc3333",
            name: "box",
            kind: "agentred",
          },
        ]),
      },
    );
    const group = await renderDetail(ports);

    expect(
      await within(group).findByText(/Desktop · aaaaaa/),
    ).toBeInTheDocument();
    expect(within(group).getByText(/Desktop · bbbbbb/)).toBeInTheDocument();
    expect(
      within(group).getByRole("button", {
        name: "Remove box (Desktop · aaaaaa)",
      }),
    ).toBeInTheDocument();

    await user.click(within(group).getByRole("button", { name: "Add device" }));
    expect(
      await screen.findByRole("menuitem", { name: "box (agentred)" }),
    ).toBeInTheDocument();
  });

  it("Given a local device without a fingerprint and an agentred with the same name, Then the chip and add menu add only their kind in separate elements", async () => {
    const user = userEvent.setup();
    const { ports } = setup(
      { mode: "devices", devices: [""] },
      {
        devices: vi.fn().mockResolvedValue([
          { fingerprint: "", name: "box", kind: "desktop" },
          {
            fingerprint: "sha256:aaaaaa1111",
            name: "box",
            kind: "agentred",
          },
        ]),
      },
    );
    const group = await renderDetail(ports);

    const name = await within(group).findByText("box");
    const suffix = within(group).getByText("(Desktop)");
    expect(name).toHaveClass("truncate");
    expect(suffix).toHaveClass("shrink-0");
    expect(suffix).not.toHaveClass("truncate");
    expect(within(group).queryByText(/undefined/)).toBeNull();

    await user.click(within(group).getByRole("button", { name: "Add device" }));
    expect(
      await screen.findByRole("menuitem", { name: "box (agentred)" }),
    ).toBeInTheDocument();
  });

  it("Given a limited provider, When 'Any device' is chosen, Then the port saves mode any with no devices", async () => {
    const { ports, reach } = setup({ mode: "devices", devices: ["fp-box"] });
    const user = userEvent.setup();
    const group = await renderDetail(ports);

    await within(group).findByText("gpu-box");
    await user.click(within(group).getByRole("tab", { name: "Any device" }));

    await waitFor(() =>
      expect(reach.set).toHaveBeenCalledWith(8, { mode: "any", devices: [] }),
    );
  });

  it("Given a saved value that reaches no device, When the detail renders, Then it says so and can be changed", async () => {
    const { ports, reach } = setup({ mode: "devices", devices: [] });
    const user = userEvent.setup();
    const group = await renderDetail(ports);

    expect(await within(group).findByRole("alert")).toHaveTextContent(
      "No device can reach this provider",
    );
    expect(
      within(group).getByRole("tab", { name: "Only these devices" }),
    ).toHaveAttribute("aria-selected", "true");

    await user.click(within(group).getByRole("tab", { name: "Any device" }));
    await waitFor(() =>
      expect(reach.set).toHaveBeenCalledWith(8, { mode: "any", devices: [] }),
    );
    await waitFor(() => expect(within(group).queryByRole("alert")).toBeNull());
  });

  it("Given 'any', When 'Only these devices' is only a draft, Then it does not claim that no device can reach it", async () => {
    const { ports } = setup({ mode: "any", devices: [] });
    const user = userEvent.setup();
    const group = await renderDetail(ports);

    await user.click(
      within(group).getByRole("tab", { name: "Only these devices" }),
    );
    expect(within(group).queryByRole("alert")).toBeNull();
  });

  it("Given the save fails, When switching to 'Any device', Then the control goes back to the saved value and says so", async () => {
    const { ports } = setup(
      { mode: "devices", devices: ["fp-box"] },
      { set: vi.fn().mockRejectedValue(new Error("no")) },
    );
    const user = userEvent.setup();
    const group = await renderDetail(ports);

    await within(group).findByText("gpu-box");
    await user.click(within(group).getByRole("tab", { name: "Any device" }));

    expect(
      await within(group).findByText(
        "Couldn't save who can reach this provider",
      ),
    ).toBeInTheDocument();
    expect(
      within(group).getByRole("tab", { name: "Only these devices" }),
    ).toHaveAttribute("aria-selected", "true");
  });

  it("Given reading the saved reach fails, When the detail renders, Then the control says it could not load instead of claiming 'Any device'", async () => {
    const { ports } = setup(
      { mode: "any", devices: [] },
      { get: vi.fn().mockRejectedValue(new Error("down")) },
    );
    const group = await renderDetail(ports);

    expect(
      await within(group).findByText(
        "Couldn't load who can reach this provider",
      ),
    ).toBeInTheDocument();
    expect(within(group).queryByRole("tab")).toBeNull();
  });

  it("Given a host without the port, When the detail renders, Then no reach control is shown", async () => {
    const { ports } = setup({ mode: "any", devices: [] });
    delete (ports as { providerReach?: unknown }).providerReach;
    render(
      <LlmProvidersPanel
        ports={ports}
        layer="detail"
        selectedId={8}
        onSelect={vi.fn()}
      />,
    );
    await screen.findByRole("region");
    expect(screen.queryByRole("group", { name: "Who can reach" })).toBeNull();
  });
});
